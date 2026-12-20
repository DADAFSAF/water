package catalog

import (
	"errors"
	"regexp"
	"strings"
)

// EndpointSpec is the descriptive subset of an OpenAPI operation.
type EndpointSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Method      string `json:"method"`
	Path        string `json:"path"`
}

// EndpointBatch shares one parent and effective interval.
type EndpointBatch struct {
	Project string
	Module  int64
	Period
	Apply bool
	Items []EndpointSpec
}

// EndpointDecision preserves input order. ID is empty for a new preview item.
type EndpointDecision struct {
	EndpointSpec
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
}

var parameter = regexp.MustCompile(`\{[^/{}]+\}`)

// RouteKey treats renamed path parameters as the same route within a module.
func (s EndpointSpec) RouteKey() string {
	return s.Method + " " + parameter.ReplaceAllString(s.Path, "{}")
}

// Validate rejects ambiguous operations before accessing storage.
func (b EndpointBatch) Validate() error {
	if len(b.Items) == 0 || len(b.Items) > 500 {
		return errors.New("expected 1 to 500 operations")
	}
	seen := map[string]bool{}
	for _, s := range b.Items {
		switch s.Method {
		case "GET", "PUT", "POST", "DELETE", "OPTIONS", "HEAD", "PATCH", "TRACE":
		default:
			return errors.New("invalid HTTP method")
		}
		if strings.TrimSpace(s.Name) == "" || !strings.HasPrefix(s.Path, "/") || strings.ContainsAny(s.Path, " \t\r\n?#") || strings.ContainsRune(s.Name+s.Path+s.Description, 0) {
			return errors.New("invalid endpoint metadata")
		}
		key := s.RouteKey()
		if seen[key] {
			return errors.New("duplicate operation in batch: " + key)
		}
		seen[key] = true
	}
	return nil
}
