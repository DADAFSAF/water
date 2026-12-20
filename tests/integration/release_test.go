//go:build integration

package integration

import (
	"strings"
	"testing"
)

func verifyReleaseSwitch(t *testing.T, req func(string, string, string, string, int) map[string]any, token, peer string, registry func(bool)) {
	t.Helper()
	const root = "/v1/projects/Infra-P01/definitions/"
	draft := root + "elapsed/draft"
	current := req("GET", draft, token, "", 200)
	prefix := root + current["definition_id"].(string)
	history := prefix + "/history"
	tip := current["active_publication"].(string)
	first := req("GET", history+"?limit=1", token, "", 200)
	if first["next_before"] != tip {
		t.Fatal(first)
	}
	older := req("GET", history+"?before="+tip, token, "", 200)
	pub := older["items"].([]any)[0].(map[string]any)["publication_id"].(string)
	req("GET", history+"/"+pub, peer, "", 403)
	req("GET", strings.Replace(history, "Infra-P01", "Infra-P02", 1)+"/"+pub, peer, "", 404)
	req("GET", root+tip+"/history/"+pub, token, "", 404)
	action := prefix + "/rollback"
	body := `{"target_publication":"` + pub + `","revision":2,"expected_publication":"` + tip + `","request_id":"rollback-live"}`
	registry(false)
	view := req("GET", history+"/"+pub, token, "", 200)
	if view["compatible"] != false {
		t.Fatal(view)
	}
	req("POST", action, token, body, 422)
	if req("GET", draft, token, "", 200)["active_publication"] != tip {
		t.Fatal("rejected rollback changed publication")
	}
	registry(true)
	req("POST", action, token, strings.Replace(body, `"revision":2`, `"revision":1`, 1), 409)
	changed := req("POST", action, token, body, 201)
	id := changed["publication_id"].(string)
	if id == pub || id == tip || changed["version_id"] != view["version_id"] || changed["active_revision"] != float64(1) {
		t.Fatal(changed)
	}
	req("POST", action, token, body, 409)
	after := req("GET", draft, token, "", 200)
	if after["revision"] != float64(2) || after["active_publication"] != id || after["active_revision"] != float64(1) {
		t.Fatal(after)
	}
	snapshot := req("GET", history+"/"+id, token, "", 200)
	if snapshot["action"] != "rollback" || snapshot["compatible"] != true || snapshot["http"].([]any)[0].(map[string]any)["path"] != "/pay" {
		t.Fatal(snapshot)
	}
}
