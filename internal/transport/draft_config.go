package transport

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

func decodeDraft(w http.ResponseWriter, r *http.Request, dst any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err == nil && jsoncheck.Decode(raw, dst, catalog.BindingNull) {
		return true
	}
	// Only inspect rejected input for known, safe field names. Never echo SQL or credentials.
	if err == nil {
		if kind, field := conflictingField(raw); field != "" {
			rejectBindingField(w, r, kind, field, 400)
			return false
		}
	}
	fail(w, r, "invalid project draft", 400)
	return false
}

func conflictingField(raw []byte) (string, string) {
	var form struct {
		HTTP     []map[string]json.RawMessage `json:"http"`
		Datasets []map[string]json.RawMessage `json:"datasets"`
	}
	if json.Unmarshal(raw, &form) != nil {
		return "", ""
	}
	for _, b := range form.HTTP {
		for _, name := range slices.Sorted(maps.Keys(b)) {
			switch key := strings.ToLower(name); key {
			case "adapter", "version", "resource_ref", "source_ref", "query_template", "query_templates", "fields", "tool", "index", "sql":
				return "http", key
			}
		}
	}
	for _, b := range form.Datasets {
		for _, name := range slices.Sorted(maps.Keys(b)) {
			switch key := strings.ToLower(name); key {
			case "path", "service", "contract", "projection", "analysis", "member_sum", "tool", "index", "sql":
				return "dataset", key
			}
		}
	}
	return "", ""
}

func rejectBindingField(w http.ResponseWriter, r *http.Request, kind, field string, status int) {
	msg := kind + " binding does not accept " + field
	respondFailure(w, r, status, "source_config_invalid", msg, msg)
}

// Candidate and save requests must reject the same fields before looking up a project.
func validDraftBindings(w http.ResponseWriter, r *http.Request, bound catalog.BoundDraft) bool {
	for _, b := range bound.Datasets {
		if field := b.ConflictingTemplate(); field != "" {
			rejectBindingField(w, r, b.Adapter, field, 422)
			return false
		}
	}
	return !bindingFailure(w, r, bound.Validate())
}
