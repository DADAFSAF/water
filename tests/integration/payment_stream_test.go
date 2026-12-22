//go:build integration && stream_smoke

package integration

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestPaymentStream starts its own loopback KRaft broker. No external topic is used.
func TestPaymentStream(t *testing.T) {
	verifyPaymentStream(t, streamFixture(t, "PaymentStream"))
}

// TestPaymentRecovery keeps Kafka open while watermarks advance and a failed
// operator restores its keyed state, event timers and consumer offsets.
func TestPaymentRecovery(t *testing.T) {
	verifyPaymentStream(t, streamFixture(t, "PaymentRecovery"))
}

// TestPaymentFailover replaces the TaskManager JVM after a completed checkpoint.
func TestPaymentFailover(t *testing.T) {
	verifyPaymentStream(t, streamFixture(t, "failover"))
}

func verifyPaymentStream(t *testing.T, rows [][]string) {
	t.Helper()
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		const all = "20/A/2/100.00,20/B/1/20.00,30/A/2/95.00,30/B/1/20.00"
		r := loadUpstream(t, db, "payment", all)
		_, err := db.ExecContext(t.Context(), "CREATE TABLE streamed(occurred bigint,available bigint,payload text)")
		requireDirectorySQL(t, err)
		for _, row := range rows {
			_, err = db.ExecContext(t.Context(), "INSERT INTO streamed VALUES ($1::text::bigint,$2::text::bigint,$3)", row[0], row[1], row[2])
			requireDirectorySQL(t, err)
		}
		// Compare the full multiset, including both time axes, before switching to Flink rows.
		var equal bool
		err = db.QueryRowContext(t.Context(), `WITH expected AS (SELECT occurred,available,payload FROM facts WHERE project='P' AND occurred<40)
SELECT NOT EXISTS ((TABLE expected EXCEPT ALL TABLE streamed) UNION ALL (TABLE streamed EXCEPT ALL TABLE expected))`).Scan(&equal)
		requireDirectorySQL(t, err)
		if !equal {
			t.Fatal("Flink snapshots differ from independent PostgreSQL calculation")
		}
		_, err = db.ExecContext(t.Context(), "DELETE FROM facts WHERE project='P' AND occurred<40; INSERT INTO facts(occurred,available,payload) SELECT * FROM streamed")
		requireDirectorySQL(t, err)
		verifyUpstream(t, store, r, snapshotCheck{19, 20, 30, "20/A/2/100.00,20/B/1/20.00", all})
	})
}

func streamFixture(t *testing.T, mainClass string) [][]string {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	libs := filepath.Join(streamPath(t, "WATER_KAFKA_HOME"), "libs", "*")
	cp := strings.Join([]string{root, filepath.Join(streamPath(t, "WATER_FLINK_HOME"), "lib", "*"), streamPath(t, "WATER_FLINK_CONNECTOR")}, string(os.PathListSeparator))
	runStreamTool(t, exec.CommandContext(ctx, "javac", "--release", "11", "-cp", cp, "-d", root, "../../testdata/lifecycle/PaymentStream.java", "../../testdata/lifecycle/PaymentRecovery.java"))
	port := startKraft(t, ctx, root, libs)
	output := filepath.Join(root, "snapshots.csv")
	if mainClass == "failover" {
		runFlinkFailover(t, ctx, root, cp, port)
	} else {
		runStreamTool(t, exec.CommandContext(ctx, "java", "-Xmx768m", "-cp", cp, mainClass, port, output))
	}
	data, err := os.ReadFile(output)
	requireDirectorySQL(t, err)
	input := csv.NewReader(strings.NewReader(string(data)))
	input.FieldsPerRecord = 3
	rows, err := input.ReadAll()
	requireDirectorySQL(t, err)
	return rows
}

func streamPath(t *testing.T, key string) string {
	t.Helper()
	path := os.Getenv(key)
	if !filepath.IsAbs(path) {
		t.Fatalf("set %s to an absolute path", key)
	}
	_, err := os.Stat(path)
	requireDirectorySQL(t, err)
	return path
}

func runStreamTool(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", cmd.Args[0], err, out)
	}
}

func startKraft(t *testing.T, ctx context.Context, root, libs string) string {
	t.Helper()
	broker, err := net.Listen("tcp4", "127.0.0.1:0")
	requireDirectorySQL(t, err)

	controller, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = broker.Close()
		t.Fatal(err)
	}

	brokerAddress, controllerAddress := broker.Addr().String(), controller.Addr().String()
	released := false
	defer func() {
		if !released {
			_ = broker.Close()
			_ = controller.Close()
		}
	}()
	settings := fmt.Sprintf(`process.roles=broker,controller
node.id=1
controller.quorum.voters=1@%s
listeners=PLAINTEXT://%s,CONTROLLER://%s
advertised.listeners=PLAINTEXT://%s
controller.listener.names=CONTROLLER
listener.security.protocol.map=CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT
log.dirs=%s
num.partitions=1
offsets.topic.replication.factor=1
group.initial.rebalance.delay.ms=0
`, controllerAddress, brokerAddress, controllerAddress, brokerAddress, filepath.ToSlash(filepath.Join(root, "kraft")))
	cfg := filepath.Join(root, "broker.properties")
	requireDirectorySQL(t, os.WriteFile(cfg, []byte(settings), 0600))
	uuid, err := exec.CommandContext(ctx, "java", "-cp", libs, "kafka.tools.StorageTool", "random-uuid").Output()
	requireDirectorySQL(t, err)
	runStreamTool(t, exec.CommandContext(ctx, "java", "-cp", libs, "kafka.tools.StorageTool", "format", "-t", strings.TrimSpace(string(uuid)), "-c", cfg))
	_, port, err := net.SplitHostPort(brokerAddress)
	requireDirectorySQL(t, err)

	released = true
	brokerErr := broker.Close()
	controllerErr := controller.Close()
	requireDirectorySQL(t, brokerErr)
	requireDirectorySQL(t, controllerErr)
	cmd := exec.CommandContext(ctx, "java", "-Xmx384m", "-cp", libs, "kafka.Kafka", cfg)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	requireDirectorySQL(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return port
}
