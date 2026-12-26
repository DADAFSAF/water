package transport

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRejectAmbiguousRequestBeforeImport(t *testing.T) {
	for _, body := range []string{
		`{"apply":false,"apply":true}`,
		`{"apply":false,"APPLY":true}`,
		`{"apply":false,"appl\u0079":true}`,
		`{"items":[{"name":"a","name":"b"}]}`,
		"{\"items\":[{\"name\":\"\xff\"}]}",
	} {
		var input importRequest
		if decode(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(body)), &input) {
			t.Errorf("accepted %q", body)
		}
	}
}
