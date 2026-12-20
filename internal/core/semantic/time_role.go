package semantic

import (
	"errors"
	"slices"
	"strings"
)

// TimeRoles declares the timestamp fields a measure can use.
type TimeRoles struct {
	Allowed []string
	Default string
}

// RoleRequired gives the caller the declared choices when no role can be selected.
type RoleRequired struct{ Choices []string }

// Error describes why a time role could not be resolved.
func (e *RoleRequired) Error() string { return "select a declared time role" }

// Resolve validates the declaration and returns the role to record in the result.
func (r TimeRoles) Resolve(request string) (string, error) {
	seen := make(map[string]bool, len(r.Allowed))
	for _, name := range r.Allowed {
		if strings.TrimSpace(name) == "" || seen[name] {
			return "", errors.New("invalid declared time role")
		}
		seen[name] = true
	}
	if len(seen) == 0 || (r.Default != "" && !seen[r.Default]) {
		return "", errors.New("invalid time role declaration")
	}
	if request == "" {
		request = r.Default
	}
	if request != "" {
		if !seen[request] {
			return "", errors.New("time role not declared")
		}
		return request, nil
	}
	if len(r.Allowed) == 1 {
		return r.Allowed[0], nil
	}
	return "", &RoleRequired{Choices: slices.Clone(r.Allowed)}
}
