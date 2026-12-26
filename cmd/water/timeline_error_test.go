package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/transport"
)

func TestTimelineCLIDiagnostic(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(transport.Handler(nil, nil, "fixed", "secret"))
	defer server.Close()
	body := strings.Replace(string(raw), `"state":"B"`, `"state":"private-state"`, 1)
	var out, diagnostic bytes.Buffer
	err = execute([]string{"query", "--mode", "timeline"}, server.URL, "secret", strings.NewReader(body), &out, &diagnostic)
	msg := diagnostic.String()
	if err == nil || out.Len() != 0 || strings.Contains(msg, "private-state") ||
		!strings.Contains(msg, "HTTP 422 request_id=") || !strings.Contains(msg, "timeline_state_unknown") ||
		!strings.Contains(msg, "events[1]") {
		t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), msg)
	}
}
