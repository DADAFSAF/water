// Package infra reads project registrations.
package infra

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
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
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+"/infra/api/project-registrations/"+url.PathEscape(id), nil)
	if err != nil {
		return false, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == 404 {
		return false, nil
	}
	if resp.StatusCode != 200 {
		return false, errors.New("project registration unavailable")
	}
	return checkProject(resp.Body, id)
}

func checkProject(body io.Reader, id string) (bool, error) {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	var row struct {
		ID string `json:"project_id"`
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &row) != nil || row.ID != id {
		return false, errors.New("invalid Infra registration response")
	}
	return true, nil
}
