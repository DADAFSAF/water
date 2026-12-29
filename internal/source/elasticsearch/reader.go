// Package elasticsearch reads scoped observations from a configured index.
package elasticsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/DADAFSAF/water/internal/requestid"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

const maxResponseBytes = 2 << 20

// Reader reads one page from one operator-configured index.
type Reader struct {
	pit                        *pitSessions
	registration               registeredResource
	dedicated                  bool
	projectField, projectValue string
	endpoint                   string
	project                    string
	fields                     fields
	client                     *http.Client
	credential                 string
}

type fields struct {
	Project, Object, Record, Occurred, Available, Revision, Message string
	Module, Endpoint, EndpointName                                  string
}

type search struct {
	Size        int                 `json:"size"`
	TrackTotal  bool                `json:"track_total_hits"`
	FetchSource bool                `json:"_source"`
	Fields      []string            `json:"fields"`
	Sort        []map[string]string `json:"sort"`
	Query       map[string]any      `json:"query"`
	After       []any               `json:"search_after,omitempty"`
}

func (r Reader) search(q source.Query, after []any) search {
	f := r.fields
	selected := []string{f.Object, f.Record, f.Occurred, f.Available, f.Revision}
	for _, name := range []string{f.Message, f.Module, f.Endpoint, f.EndpointName} {
		if name != "" {
			selected = append(selected, name)
		}
	}
	filters := []map[string]any{}
	if !r.dedicated {
		selected = append(selected, f.Project)
		filters = append(filters, map[string]any{"term": map[string]string{f.Project: r.projectValue}})
	}
	filters = append(filters, map[string]any{"term": map[string]string{f.Object: q.ObjectID}},
		map[string]any{"range": map[string]any{f.Occurred: map[string]int64{"gte": q.StartUS, "lt": q.EndUS}}},
		map[string]any{"range": map[string]any{f.Available: map[string]int64{"lte": q.AsOfUS}}})
	return search{Size: q.Limit + 1, Fields: selected, Sort: []map[string]string{{f.Occurred: "asc"}, {f.Record: "asc"}}, After: after, Query: map[string]any{
		"bool": map[string]any{"filter": filters},
	}}
}

// Read preserves every hit. Index visibility cannot prove business-window coverage.
func (r Reader) Read(ctx context.Context, q source.Query) (source.Page, error) {
	if !q.Valid() {
		return source.Page{}, errors.New("invalid Elasticsearch observation query")
	}
	if r.pit != nil {
		return r.readPIT(ctx, q)
	}
	// Legacy live paging follows the current publication when the physical mapping is unchanged.
	q.BindingScope = ""
	after, err := r.cursor(q)
	if err != nil {
		return source.Page{}, err
	}
	body, err := json.Marshal(r.search(q, after))
	if err != nil {
		return source.Page{}, err
	}
	resp, err := r.send(ctx, body)
	if err != nil {
		return source.Page{}, err
	}
	return r.page(resp, q, after)
}

func (r Reader) send(ctx context.Context, body []byte) (searchResponse, error) {
	resp, err := r.exchange(ctx, http.MethodPost, r.endpoint, body)
	if err != nil {
		return searchResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	return decodeSearch(resp.Body)
}

func (r Reader) exchange(ctx context.Context, method, endpoint string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.credential != "" {
		req.Header.Set("Authorization", "ApiKey "+r.credential)
	}
	requestid.Attach(req)
	resp, err := r.client.Do(req)
	if err != nil {
		var transport *url.Error
		if errors.As(err, &transport) {
			return nil, transport.Err
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, r.statusError(endpoint, resp.StatusCode)
	}
	return resp, nil
}

func (r Reader) statusError(endpoint string, status int) error {
	switch {
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		return fmt.Errorf("search returned HTTP %d: %w", status, context.DeadlineExceeded)
	case status == http.StatusNotFound && r.pit != nil && endpoint == r.pit.searchURL():
		return source.ErrInvalidCursor
	default:
		return fmt.Errorf("search returned HTTP %d", status)
	}
}

func decodeSearch(body io.Reader) (searchResponse, error) {
	var result searchResponse
	data, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return result, err
	}
	if len(data) > maxResponseBytes || !jsoncheck.Check(data, searchNull) || json.Unmarshal(data, &result) != nil || result.TimedOut == nil || result.Shards.Failed == nil || result.Hits.Rows == nil {
		return result, errors.New("invalid Elasticsearch response")
	}
	return result, nil
}

func readClient() *http.Client {
	return &http.Client{Timeout: budget.Query, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// A missing early termination flag is optional, an unknown flag cannot attest to a full search.
func searchNull(path []string) bool {
	return len(path) != 1 || path[0] != "TERMINATED_EARLY" && path[0] != "PIT_ID"
}
