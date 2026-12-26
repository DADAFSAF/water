package elasticsearch

import (
	"strings"
	"testing"
)

func TestRegistryFieldIntegrity(t *testing.T) {
	const start = `[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":"http://127.0.0.1:8099","index":"idx"`
	for _, bad := range []string{`,"live_paging":null`, `,"SCOPE":"Q"`, `,"project_field":" "`, `,"version":"2"`, `,"dedicated":null`} {
		if _, err := NewRegistry(start + bad + "}]"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	r, err := NewRegistry(start + "}]")
	if err != nil {
		t.Fatal(err)
	}
	b := mappedLogs("project")
	b.Adapter = "postgres"
	if _, err := r.Resolve("P", b); err == nil {
		t.Error("ES accepted PG binding")
	}
	const reply = `{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[]},"terminated_early":`
	if _, err := decodeSearch(strings.NewReader(reply + "null}")); err == nil {
		t.Error("unknown termination accepted")
	}
	if _, err := decodeSearch(strings.NewReader(reply + "false}")); err != nil {
		t.Fatal(err)
	}
}
