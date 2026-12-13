package semantic

import "testing"

func TestRejectInvalid(t *testing.T) {
	base := "namespace: demo\nsubject: item\naxis: phase\nstart: A\ntarget: B\n"
	for _, s := range []string{"", "identity: [key]\nviews: {standard: 30m}", "identity: [key,key]", "identity: [key]\nexpectations: []", "identity: [key]\ninvalid: true", "identity: [key]\n---\n{}"} {
		if _, err := Parse([]byte(base + s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}
