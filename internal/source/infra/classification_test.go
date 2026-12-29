package infra

import (
	"errors"
	"strings"
	"testing"
)

func TestProjectCategories(t *testing.T) {
	kinds := func(n int) string { return `["x"` + strings.Repeat(`,"x"`, n-1) + "]" }
	for _, tc := range []struct {
		json       string
		known, mcp bool
	}{
		{`[]`, true, false}, {`["backend"]`, true, false}, {`["mcp_code_extra"]`, true, false},
		{`["backend","mcp_code"]`, true, true}, {`["mcp_code","backend"]`, true, true},
		{kinds(32), true, false}, {kinds(33), false, false},
		{`[" mcp_code"]`, false, false}, {`["web","mcp_code "]`, false, false}, {`[" "]`, false, false},
		{`[".mcp_code"]`, false, false}, {`["mcp_code/extra"]`, false, false}, {`["A-z.0_b"]`, true, false},
		{`["` + strings.Repeat("x", 80) + `"]`, true, false}, {`["` + strings.Repeat("x", 81) + `"]`, false, false},
		{`null`, false, false}, {`[null]`, false, false}, {`"mcp_code"`, false, false}, {`["mcp_code"],"category_codes":[]`, false, false},
	} {
		got, err := registration(strings.NewReader(`{"project_id":"P","category_codes":`+tc.json+"}"), "P")
		if err != nil || !got.Exists || got.Classified != tc.known || got.MCP != tc.mcp {
			t.Fatal(tc, got, err)
		}
	}
	got, err := registration(strings.NewReader(`{"project_id":"P"}`), "P")
	if err != nil || !got.Exists || got.Classified {
		t.Fatal(got, err)
	}
	if _, err := registration(strings.NewReader(`{"project_id":"Q","category_codes":[]}`), "P"); !errors.Is(err, ErrIdentity) {
		t.Fatal(err)
	}
}
