package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/doc/external"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

type contractOperation struct {
	ID        string `json:"operationId"`
	Responses map[string]struct {
		Headers map[string]struct {
			Ref string `json:"$ref"`
		} `json:"headers"`
		Content map[string]json.RawMessage `json:"content"`
	} `json:"responses"`
}

func contractPaths(t *testing.T) map[string]map[string]contractOperation {
	t.Helper()
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(external.Contract()), &spec); err != nil || len(spec.Paths) == 0 {
		t.Fatalf("missing or invalid embedded paths: %v", err)
	}
	paths := make(map[string]map[string]contractOperation)
	for path, item := range spec.Paths {
		paths[path] = make(map[string]contractOperation)
		for method, raw := range item {
			switch method {
			case "get", "post", "patch", "put", "delete", "head", "options", "trace":
				var operation contractOperation
				if err := json.Unmarshal(raw, &operation); err != nil || operation.ID == "" {
					t.Fatalf("invalid operation %s %s: %v", method, path, err)
				}
				paths[path][method] = operation
			}
		}
	}
	return paths
}

// Register all optional endpoints. Anonymous probes must stop before accessing a source.
func contractRouter(clients []Client) http.Handler {
	d := Directory{
		Store: new(directoryProbe), Bindings: new(bindingProbe),
		ObservationSources: new(httpobs.Registry), CountSources: new(postgres.CountRegistry),
		ProjectExists: func(context.Context, string) (bool, error) { return false, nil },
	}
	apply := func(context.Context, string, string, task.Request) (task.Result, *task.Problem) {
		panic("unexpected execution")
	}
	return d.Routes(nil, func(context.Context) error { return nil }, clients, apply, nil, new(task.Runner))
}

func TestPublishedContractRoutes(t *testing.T) {
	router := contractRouter(nil)
	parameter := regexp.MustCompile(`\{[^}]+\}`)
	for path, methods := range contractPaths(t) {
		for method, operation := range methods {
			t.Run(operation.ID, func(t *testing.T) {
				for status, response := range operation.Responses {
					if response.Headers["X-Request-ID"].Ref != "#/components/headers/RequestID" {
						t.Fatalf("missing request ID declaration for %s", status)
					}
				}
				code := http.StatusUnauthorized
				if path == "/openapi.json" || path == "/readyz" {
					code = http.StatusOK
				}
				req := httptest.NewRequest(strings.ToUpper(method), parameter.ReplaceAllString(path, "sample"), nil)
				req.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				if req.Pattern != strings.ToUpper(method)+" "+path || w.Code != code || w.Header().Get("X-Request-ID") == "" {
					t.Fatalf("unexpected route %q, status %d or missing request ID", req.Pattern, w.Code)
				}
				if _, ok := operation.Responses[strconv.Itoa(code)]; !ok {
					t.Fatalf("undocumented status %d", code)
				}
			})
		}
	}
}

func TestProjectErrorContract(t *testing.T) {
	token := strings.Repeat("x", 32)
	router := contractRouter([]Client{{Name: "check", Token: token, Scope: "P", Directory: true, Queries: true}})
	paths := contractPaths(t)
	for _, tc := range []struct {
		pattern, path string
		status        int
	}{
		{"/v1/projects/{project}/definitions/{code}/draft", "/v1/projects/P/definitions/-invalid/draft", 400},
		{"/v1/projects/{project}/elapsed-publications", "/v1/projects/P/elapsed-publications", 404},
	} {
		response := paths[tc.pattern]["get"].Responses[strconv.Itoa(tc.status)]
		for _, media := range []string{"application/json", "text/plain"} {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", media)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status || response.Content[media] == nil || !strings.HasPrefix(w.Header().Get("Content-Type"), media) || w.Header().Get("X-Request-ID") == "" {
				t.Fatalf("%s %s response outside contract: %d", tc.path, media, w.Code)
			}
			if media == "application/json" {
				var body struct {
					Code, Message string
					Status        int
				}
				if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != tc.status || body.Code == "" || body.Message == "" {
					t.Fatalf("invalid error response for %s", tc.path)
				}
			}
		}
	}
}
