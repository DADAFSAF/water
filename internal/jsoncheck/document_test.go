package jsoncheck

import (
	"strings"
	"testing"
)

func TestDocumentBoundary(t *testing.T) {
	for _, bad := range []string{`{"key":true,"\u212aey":false}`, `{"a":1,"A":2}`, `[] {}`, `{"x":`, strings.Repeat("[", 101) + strings.Repeat("]", 101), string([]byte{34, 255, 34})} {
		if Unambiguous([]byte(bad)) {
			t.Errorf("accepted invalid document %q", bad)
		}
	}
	for _, good := range []string{`[{"id":1},{"id":1}]`, `{"a":null,"b":{"a":true}}`, strings.Repeat("[", 100) + strings.Repeat("]", 100)} {
		if !Unambiguous([]byte(good)) {
			t.Errorf("rejected valid document %q", good)
		}
	}
}
