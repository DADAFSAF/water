//go:build integration && console_smoke

package integration

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestConsoleParitySmoke(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		_, err := db.ExecContext(t.Context(), parityDirectory)
		requireDirectorySQL(t, err)
		withListingSource(t, store, listingSource.verifyConsoleParity)
	})
}

const parityDirectory = `
INSERT INTO modules(id,project_id,name,active_from) OVERRIDING SYSTEM VALUE
VALUES (1,'demo','Alpha','epoch'),(2,'demo','Beta','epoch');
INSERT INTO endpoints(id,module_id,name,description,method,path,active_from) OVERRIDING SYSTEM VALUE
SELECT i,CASE WHEN i<102 THEN 1 ELSE 2 END,'Route '||i,'','GET','/r/'||i,'epoch'
FROM generate_series(100,224) AS i;`

const parityCounts = `
CREATE TABLE counts(project text,occurred bigint,visible bigint,channel text,
 row_id text, module bigint, endpoint bigint, known boolean, failed boolean, duration bigint,
 PRIMARY KEY(project,row_id));
INSERT INTO counts VALUES
 ('demo',1,2,'x','baseline',1,100,true,false,50),
 ('demo',86400000001,86400000002,'x','first',1,100,true,false,50),
 ('demo',86400000002,86400000003,'y','second',1,101,true,false,50),
 ('other',86400000003,86400000004,'y','foreign',1,101,true,true,50);
INSERT INTO counts
SELECT 'demo',172800000000+i,172800000000+i,'x','page-'||i,
 CASE WHEN i<102 THEN 1 ELSE 2 END,i,i<>100,i=101,i
FROM generate_series(100,224) AS i;
-- UTC 09:59, 10:00, 10:01 and 10:02 on the fourth business day.
INSERT INTO counts VALUES
 ('demo',295140000000,295140000000,'x','r1',1,101,true,true,80),
 ('demo',295200000000,295200000000,'x','r2',2,102,true,false,60),
 ('demo',295260000000,295260000000,'y','r3',2,102,true,false,40),
 ('demo',295320000000,295320000000,'x','r4',1,100,true,true,20);
CREATE TABLE slice_progress(project_id text,window_start_us bigint,window_end_us bigint,
 available_at_us bigint,watermark_us bigint,required_partitions text[],ready_partitions text[]);
INSERT INTO slice_progress VALUES
 ('demo',0,86400000000,86400000000,86400000000,'{a}','{a}'),
 ('demo',86400000000,172800000000,172800000000,172800000000,'{a}','{a}'),
 ('demo',172800000000,259200000000,259200000000,259200000000,'{a}','{a}'),
 ('demo',259200000000,345600000000,345600000000,345600000000,'{a}','{a}'),
 ('demo',345600000000,432000000000,381840000000,381840000000,'{a}','{a}');
` + assignmentRows + `
-- January 5. Two distinct facts share the exact handoff microsecond.
INSERT INTO counts VALUES
 ('demo',381599999999,381599999999,'x','before',2,103,true,true,80),
 ('demo',381600000000,381600000000,'x','at-a',2,103,true,false,60),
 ('demo',381600000000,381600000000,'x','at-b',2,103,true,true,90),
 ('demo',381660000000,381660000000,'x','after',2,103,true,true,40);
INSERT INTO assignments VALUES
 ('demo',2,103,'prior',1,0,0,381600000000,false,2,103,'before-move'),
 ('demo',2,103,'transfer',1,381900000000,381600000000,NULL,false,1,100,'after-move');
ALTER TABLE counts ADD COLUMN rev bigint DEFAULT 1, ADD COLUMN withdrawn boolean DEFAULT false,
 ADD COLUMN covered boolean DEFAULT true, ADD COLUMN finished bigint;
UPDATE counts SET finished=occurred+7 WHERE row_id='first';
GRANT SELECT ON counts,slice_progress,track_coverage,assignments TO `

func publishParityCounts(t *testing.T, store postgres.Store) (string, string) {
	t.Helper()
	binding := catalog.DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "fixture",
		DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{
			"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "visible", "dimension_channel": "channel",
			"record_id": "row_id", "module_id": "module", "endpoint_id": "endpoint",
			"outcome_known": "known", "outcome_failed": "failed", "duration_us": "duration",
		}}}
	data := []byte("namespace: demo\nsubject: request\nidentity: [id]\naxis: request\nstart: open\ntarget: closed")
	draft := catalog.BoundDraft{Scope: "demo", Datasets: []catalog.DatasetBinding{binding},
		HTTP: []catalog.HTTPBinding{
			{Dataset: "logs", Service: "events", Path: "/records", Contract: "events-v1"},
			{Dataset: "checks", Service: "devices", Path: "/checks", Contract: "snapshot-v1"},
			{Dataset: "current", Service: "devices", Path: "/current", Contract: "snapshot-v1"},
		}}
	id, err := store.SaveBound(t.Context(), "tester", "stats", data, 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "stats", Revision: 1})
	requireDirectorySQL(t, err)
	return id, pub
}

func (f listingSource) verifyConsoleParity(t *testing.T, store postgres.Store) {
	t.Helper()
	_, err := f.owner.ExecContext(t.Context(), deviceTrack+trackPages+parityCounts+f.role)
	requireDirectorySQL(t, err)
	pub := publishListing(t, store, "listing", "", 1)
	def, statsPub := publishParityCounts(t, store)
	_, upstream := memberServer(t)
	binary := f.buildWaterd(t, store)
	binary.infraURL = upstream.URL
	binary.httpSources = paritySources(t, upstream.URL)
	binary.workDir = t.TempDir()
	binary.directoryToken = rand.Text() + rand.Text()
	binary.mapping += "coverage_relation: track_coverage\n"
	binary.analytics = fmt.Sprintf(`[{"scope":"demo","source_ref":"pg","resource_ref":"fixture","version":"v1","schema":%q,"relation":"counts","assignment_relation":"assignments","details":true,"progress_relation":"slice_progress"}]`, f.schema)
	cli := buildConsoleCLI(t)
	binary.withServer(t, pub, func(s listingServer) {
		addr, err := url.Parse(s.base)
		requireDirectorySQL(t, err)
		script, err := filepath.Abs("../../scripts/console-parity.mjs")
		requireDirectorySQL(t, err)
		cmd := exec.CommandContext(t.Context(), "node", script)
		cmd.Dir = os.Getenv("WATER_SMOKE_CONSOLE_ROOT")
		for _, item := range os.Environ() {
			name := strings.ToUpper(item)
			if !strings.HasPrefix(name, "WATER_") && !strings.HasPrefix(name, "PGPASSWORD=") && !strings.HasPrefix(name, "NODE_EXTRA_CA_CERTS=") && !strings.HasPrefix(name, "NODE_TLS_REJECT_UNAUTHORIZED=") {
				cmd.Env = append(cmd.Env, item)
			}
		}
		cmd.Env = append(cmd.Env, gatewayTLSFiles(t)...)
		cmd.Env = append(cmd.Env, "WATER_LOCAL_PORT="+addr.Port(), "WATER_LOCAL_PROJECT=demo", "WATER_LOCAL_TOKEN="+s.token,
			"WATER_LOCAL_EVOLUTION_TOKEN="+s.token, "WATER_LOCAL_DIRECTORY_TOKEN="+binary.directoryToken,
			"WATER_SMOKE_CLI="+cli, "WATER_SMOKE_PUBLICATION="+pub, "WATER_SMOKE_DEFINITION="+def, "WATER_SMOKE_STATS_PUBLICATION="+statsPub)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Console parity: %v: %s", err, out)
		}
	})
}

// One real Water HTTP source, separate from the member and Infra fixtures.
// Keep the time filter strict so a fresh cutoff cannot silently replace the trend's.
func paritySources(t *testing.T, members string) string {
	t.Helper()
	logs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/records" || q.Get("limit") != "20" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if q.Get("object_id") == "host-8" {
			currentLogSample(w, q)
			return
		}
		if q.Get("object_id") != "host-7" ||
			q.Get("start_us") != "345600000000" || q.Get("end_us") != "381840000000" ||
			q.Get("as_of_us") != "381900000000" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// A repeated delivery and an ID-only record must survive a directory rename.
		const old = `{"object_id":"host-7","record_id":"log-7","revision":2,"occurred_at_us":381839999999,"available_at_us":381900000000,"retracted":true,"module_id":"1","endpoint_id":"101","endpoint_name":"Route 101"}`
		const idOnly = `{"object_id":"host-7","record_id":"log-8","revision":1,"occurred_at_us":381839999999,"available_at_us":381900000000,"retracted":false,"module_id":"1","endpoint_id":"101"}`
		_, _ = fmt.Fprintf(w, `{"object_id":"host-7","existence":"present","coverage":{"complete":false,"reason":"partial_source"},"items":[%s,%s,%s]}`, old, old, idOnly)
	}))
	t.Cleanup(logs.Close)
	snapshots := httptest.NewServer(new(snapshotFixture))
	t.Cleanup(snapshots.Close)
	var services []map[string]any
	requireDirectorySQL(t, json.Unmarshal([]byte(memberConfig(t, members)), &services))
	services = append(services, map[string]any{"scope": "demo", "service": "events", "url": logs.URL + "/records", "contract": "events-v1"})
	services = append(services,
		map[string]any{"scope": "demo", "service": "devices", "url": snapshots.URL + "/checks", "contract": "snapshot-v1", "snapshots": "history"},
		map[string]any{"scope": "demo", "service": "devices", "url": snapshots.URL + "/current", "contract": "snapshot-v1", "snapshots": "current"})
	raw, err := json.Marshal(services)
	requireDirectorySQL(t, err)
	return string(raw)
}

// The record occurred on Jan 5 UTC and became visible one microsecond after midnight.
func currentLogSample(w http.ResponseWriter, q url.Values) {
	cutoff, err := strconv.ParseInt(q.Get("as_of_us"), 10, 64)
	if err != nil || q.Get("start_us") != "345600000000" || q.Get("end_us") != "432000000000" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	items := "[]"
	if cutoff >= 432000000001 {
		items = `[{"object_id":"host-8","record_id":"late-sample","revision":1,"occurred_at_us":381840000000,"available_at_us":432000000001,"retracted":false}]`
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"object_id":"host-8","existence":"present","coverage":{"complete":true},"items":%s}`, items)
}

func buildConsoleCLI(t *testing.T) string {
	t.Helper()
	cli := filepath.Join(t.TempDir(), "water.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", cli, "../../cmd/water").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v %s", err, out)
	}
	return cli
}

// Trust an ephemeral loopback certificate only in the smoke-test child.
// t.TempDir removes both files after the Node gateway has exited.
func gatewayTLSFiles(t *testing.T) []string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	requireDirectorySQL(t, err)
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	requireDirectorySQL(t, err)
	private, err := x509.MarshalPKCS8PrivateKey(key)
	requireDirectorySQL(t, err)
	root := t.TempDir()
	crt, path := filepath.Join(root, "loopback.pem"), filepath.Join(root, "key.pem")
	requireDirectorySQL(t, os.WriteFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
	requireDirectorySQL(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0600))
	return []string{"NODE_EXTRA_CA_CERTS=" + crt, "WATER_SMOKE_TLS_KEY=" + path}
}
