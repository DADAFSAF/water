package semantic

import "testing"

func TestRejectInvalid(t *testing.T) {
	base := "namespace: demo\nsubject: item\naxis: phase\nstart: A\ntarget: B\n"
	for _, s := range []string{"", "identity: [key]\nviews: {standard: 30m}", "identity: [key,key]", "identity: [site,null,id]", "identity: [key]\nexpectations: []", "identity: [key]\ninvalid: true", "identity: [key]\n---\n{}"} {
		if _, err := Parse([]byte(base + s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}

func TestOptionalStateAxis(t *testing.T) {
	base := "namespace: demo\nsubject: item\nidentity: [id]\n"
	plain, err := Parse([]byte(base))
	if err != nil || plain.HasAxis() || plain.AllowsState("A") {
		t.Fatal(plain, err)
	}
	axis := "axis: phase\nstart: A\ntarget: B\n"
	for _, bad := range []string{`axis: ""`, "start: null", "states: null", axis + "states: null", axis + "states: [A,null,B]", "axis: phase", "target: B", "states: [A, B]", axis + "states: [A, C]", axis + "states: [A, B, A]", axis + "states: []"} {
		if _, err = Parse([]byte(base + bad)); err == nil {
			t.Fatal(bad)
		}
	}
}
