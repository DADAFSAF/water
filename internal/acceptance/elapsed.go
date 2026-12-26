// Package acceptance compares Water's read-only responses with independent expectations.
package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

const maxResponse = 8 << 20

var projectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var publicationID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

// ElapsedQuery specifies the order and both observation time boundaries.
type ElapsedQuery struct {
	Object string `json:"object_id"`
	Start  *int64 `json:"start_us"`
	End    *int64 `json:"end_us"`
	AsOf   *int64 `json:"as_of_us"`
}

// ExpectedRecord identifies the exact observation revision used for acceptance.
type ExpectedRecord struct {
	ID        string `json:"record_id"`
	Module    string `json:"module_id,omitempty"`
	Endpoint  string `json:"endpoint_id,omitempty"`
	Revision  int    `json:"revision"`
	Occurred  *int64 `json:"occurred_at_us"`
	Available *int64 `json:"available_at_us"`
}

// ExpectedSide describes either a known observation or a known reason it is unavailable.
type ExpectedSide struct {
	Dataset  string          `json:"dataset"`
	Service  string          `json:"service,omitempty"`
	Contract string          `json:"contract,omitempty"`
	Binding  string          `json:"binding_id,omitempty"`
	Digest   string          `json:"binding_digest,omitempty"`
	Record   *ExpectedRecord `json:"record,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// ElapsedCase is one independently prepared acceptance case.
type ElapsedCase struct {
	Name     string          `json:"name"`
	Unit     string          `json:"elapsed_unit,omitempty"`
	Query    ElapsedQuery    `json:"query"`
	Duration json.RawMessage `json:"elapsed_us"`
	Reason   string          `json:"reason,omitempty"`
	Start    ExpectedSide    `json:"start"`
	End      ExpectedSide    `json:"end"`
}

// ElapsedPlan contains bounded acceptance cases for one published metric.
type ElapsedPlan struct {
	Cases []ElapsedCase `json:"cases"`
}

// ReadElapsedPlan checks the manifest before contacting Water.
func ReadElapsedPlan(input io.Reader) (ElapsedPlan, error) {
	var plan ElapsedPlan
	const maxManifest = 128 << 10
	data, err := io.ReadAll(io.LimitReader(input, maxManifest+1))
	if err != nil || len(data) > maxManifest {
		return plan, errors.New("elapsed acceptance manifest is unreadable or too large")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !jsoncheck.Unambiguous(data) || dec.Decode(&plan) != nil || dec.Decode(new(any)) != io.EOF || len(plan.Cases) == 0 || len(plan.Cases) > 32 {
		return plan, errors.New("invalid elapsed acceptance manifest")
	}
	seen := make(map[string]bool)
	for i, c := range plan.Cases {
		if seen[c.Name] || !c.valid() {
			return plan, fmt.Errorf("invalid acceptance case at position %d", i+1)
		}
		seen[c.Name] = true
	}
	return plan, nil
}

func (c ElapsedCase) valid() bool {
	q := c.Query
	if (c.Unit != "" && displayScale[c.Unit] == 0) || !projectID.MatchString(c.Name) || q.Object == "" || strings.TrimSpace(q.Object) != q.Object || len(q.Object) > 512 ||
		q.Start == nil || q.End == nil || q.AsOf == nil || *q.Start >= *q.End ||
		!c.Start.valid(q) || !c.End.valid(q) || c.Start.Dataset == c.End.Dataset {
		return false
	}
	var elapsed *int64
	if json.Unmarshal(c.Duration, &elapsed) != nil {
		return false
	}
	if c.Start.Record == nil || c.End.Record == nil {
		return elapsed == nil && c.Reason == "incomplete_evidence"
	}
	return c.matchesDuration(elapsed)
}

func (c ElapsedCase) matchesDuration(elapsed *int64) bool {
	// Compare the full unsigned distance, including windows spanning the Unix epoch.
	start, end := *c.Start.Record.Occurred, *c.End.Record.Occurred
	if end < start {
		return elapsed == nil && c.Reason == "end_before_start"
	}
	distance := uint64(end) - uint64(start)
	if distance > math.MaxInt64 {
		return elapsed == nil && c.Reason == "duration_overflow"
	}
	return elapsed != nil && *elapsed == int64(distance) && c.Reason == ""
}

func (s ExpectedSide) valid(q ElapsedQuery) bool {
	if s.Dataset == "" || len(s.Dataset) > 128 || !s.validReferences() {
		return false
	}
	if s.Record == nil {
		return knownSideFailure(s.Reason)
	}
	r := s.Record
	return r.validDirectory() && s.Reason == "" && strings.TrimSpace(r.ID) != "" && r.Revision > 0 && r.Occurred != nil && r.Available != nil && *r.Occurred >= *q.Start && *r.Occurred < *q.End && *r.Occurred <= *q.AsOf && *r.Available <= *q.AsOf
}

// ElapsedVerifier performs the acceptance query without altering any configuration.
type ElapsedVerifier struct {
	endpoint    string
	publication string
	token       string
	client      http.Client
}

// NewElapsedVerifier uses only operator-provided addresses and credentials.
func NewElapsedVerifier(base, project, publication, token string) (*ElapsedVerifier, error) {
	u, err := url.Parse(base)
	if err != nil || !validAcceptanceURL(u) || !projectID.MatchString(project) ||
		!publicationID.MatchString(publication) || len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("invalid Water address, project, publication ID or query credential")
	}
	endpoint := strings.TrimRight(u.String(), "/") + "/v1/projects/" + url.PathEscape(project) + "/publications/" + publication + "/elapsed"
	return &ElapsedVerifier{endpoint: endpoint, publication: publication, token: token, client: http.Client{
		Timeout: budget.Client, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func validAcceptanceURL(u *url.URL) bool {
	return u != nil && u.Hostname() != "" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == "" &&
		(u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")))
}

// Verify reads and compares one case. Errors omit source records and credentials.
func (v *ElapsedVerifier) Verify(ctx context.Context, c ElapsedCase) error {
	if !c.valid() {
		return errors.New("invalid elapsed acceptance case")
	}
	data, err := v.read(ctx, c.Query)
	if err != nil {
		return err
	}
	return compareElapsed(data, v.publication, c)
}

func (v *ElapsedVerifier) read(ctx context.Context, q ElapsedQuery) (elapsedResponse, error) {
	var result elapsedResponse
	body, err := json.Marshal(q)
	if err != nil {
		return result, errors.New("could not encode query")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint, bytes.NewReader(body))
	if err != nil {
		return result, errors.New("could not create Water request")
	}
	req.Header.Set("Authorization", "Bearer "+v.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return result, errors.New("could not query Water")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("unexpected Water HTTP status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || !jsoncheck.Check(data, validEvidenceNull) || json.Unmarshal(data, &result) != nil {
		return result, errors.New("invalid Water response")
	}
	return result, nil
}

// The verifier must not interpret an unknown withdrawal as a live record.
func validEvidenceNull(path []string) bool {
	if len(path) == 0 {
		return false
	}
	switch path[len(path)-1] {
	case "[]":
		return len(path) < 2 || path[len(path)-2] != "MISSING_PARTITIONS"
	case "RETRACTED", "MISSING_PARTITIONS", "SNAPSHOT_AS_OF_US", "OBSERVED_MAX_AVAILABLE_US", "WATERMARK_US", "NEXT_CURSOR", "SNAPSHOT_REF":
		return false
	}
	return true
}
