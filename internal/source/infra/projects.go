// Package infra reads project registrations.
package infra

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/requestid"

	"github.com/DADAFSAF/water/internal/jsoncheck"
)

// Projects reads Infra registrations at a configured base URL.
type Projects struct {
	base   string
	client http.Client
}

// NewProjects validates the base URL and disables redirects.
func NewProjects(base string) (*Projects, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("invalid Infra base URL")
	}
	return &Projects{base: strings.TrimRight(u.String(), "/"), client: http.Client{Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Exists checks registration identity independently of deployment activation.
func (p *Projects) Exists(ctx context.Context, id string) (bool, error) {
	info, err := p.Lookup(ctx, id)
	return info.Exists, err
}

// Registration separates identity from usable classification.
type Registration struct{ Exists, Classified, MCP bool }

// ErrIdentity means the authority did not return the requested project.
var ErrIdentity = errors.New("invalid Infra registration response")

// Lookup reads one bounded detail without interpreting missing labels as HTTP.
func (p *Projects) Lookup(ctx context.Context, id string) (Registration, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return Registration{}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+"/infra/api/project-registrations/"+url.PathEscape(id), nil)
	if err != nil {
		return Registration{}, err
	}
	requestid.Attach(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return Registration{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	return registrationResponse(resp, id)
}

func registrationResponse(resp *http.Response, id string) (Registration, error) {
	switch resp.StatusCode {
	case http.StatusOK:
		return registration(resp.Body, id)
	case http.StatusNotFound:
		return Registration{}, nil
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return Registration{}, context.DeadlineExceeded
	default:
		return Registration{}, errors.New("project registration unavailable")
	}
}

func checkProject(body io.Reader, id string) (bool, error) {
	info, err := registration(body, id)
	return info.Exists, err
}

func registration(body io.Reader, id string) (Registration, error) {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	var row struct {
		ID registrationID `json:"project_id"`
	}
	if err != nil {
		return Registration{}, err
	}
	if len(data) > limit || json.Unmarshal(data, &row) != nil || row.ID.value != id {
		return Registration{}, ErrIdentity
	}
	out := Registration{Exists: true}
	var codes []string
	var fields map[string]json.RawMessage
	if jsoncheck.Check(data, nil) && json.Unmarshal(data, &fields) == nil && jsoncheck.Decode(fields["category_codes"], &codes, jsoncheck.NonNull) && validCategories(codes) {
		out.Classified = true
		out.MCP = slices.Contains(codes, "mcp_code")
	}
	return out, nil
}

// Infra registration accepts up to 32 ASCII codes. Never trim an invalid
// label into a protocol selection or treat a malformed list as HTTP.
var categoryCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

func validCategories(codes []string) bool {
	return codes != nil && len(codes) <= 32 && !slices.ContainsFunc(codes, func(code string) bool { return !categoryCode.MatchString(code) })
}

// A registration has one identity. Reject duplicates before encoding/json can
// overwrite the first value, including escaped and case-folded field aliases.
type registrationID struct {
	value string
}

// UnmarshalJSON accepts exactly one non-empty string for the project ID.
func (id *registrationID) UnmarshalJSON(data []byte) error {
	if id.value != "" || json.Unmarshal(data, &id.value) != nil || id.value == "" {
		return errors.New("invalid or repeated project_id")
	}
	return nil
}
