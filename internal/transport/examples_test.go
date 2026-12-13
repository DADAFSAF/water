package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

func TestPublishedExamples(t *testing.T) {
	h := Handler(nil, nil, "demo", "example")
	for path, file := range map[string]string{"queries": "facts-request", "timeline": "request"} {
		body, err := os.ReadFile("../../testdata/lifecycle/" + file + ".json")
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile("../../doc/external/" + path + "-response.json")
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/v1/"+path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var expected, actual any
		if w.Code != 200 || json.Unmarshal(want, &expected) != nil || json.Unmarshal(w.Body.Bytes(), &actual) != nil || !reflect.DeepEqual(expected, actual) {
			t.Fatalf("published %s example differs from handler: %s", path, w.Body.String())
		}
	}
}
