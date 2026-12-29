package elasticsearch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

type pitSessions struct {
	base, index string
	mu          sync.Mutex
	entries     map[string]pitState
}

type pitState struct {
	expected       [sha256.Size]byte
	limit          int
	id, scope, ref string
	cutoff         int64
	progress       *int64
	after          []any
	expires        time.Time
}

func (s *pitSessions) searchURL() string {
	return s.base + "/_search?allow_partial_search_results=false"
}

func (r Reader) take(q source.Query) (pitState, error) {
	s := r.pit
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[q.Cursor]
	if q.ImplicitLimit {
		q.Limit = entry.limit
	}
	if !ok || entry.scope != r.scope(q) || !time.Now().Before(entry.expires) {
		return pitState{}, source.ErrInvalidCursor
	}
	delete(s.entries, q.Cursor)
	return entry, nil
}

func (s *pitSessions) save(entry pitState) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.entries {
		if !now.Before(v.expires) {
			delete(s.entries, k)
		}
	}
	if len(s.entries) >= 256 {
		return "", errors.New("too many Elasticsearch snapshots")
	}
	entry.expires = now.Add(time.Minute)
	token := rand.Text()
	s.entries[token] = entry
	return token, nil
}

func (r Reader) startPIT(ctx context.Context, q source.Query) (pitState, error) {
	scope := r.scope(q)
	if q.Cursor != "" {
		return r.take(q)
	}
	url := r.pit.base + "/" + r.pit.index + "/_pit?keep_alive=1m&allow_partial_search_results=false"
	resp, err := r.exchange(ctx, http.MethodPost, url, nil)
	if err != nil {
		return pitState{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	var open struct {
		ID     string `json:"id"`
		Shards struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes || !jsoncheck.Unambiguous(data) || json.Unmarshal(data, &open) != nil || open.ID == "" {
		return pitState{}, errors.New("invalid Elasticsearch snapshot")
	}
	if open.Shards.Failed != 0 {
		r.closePIT(ctx, open.ID)
		return pitState{}, errors.New("partial Elasticsearch snapshot")
	}
	return pitState{limit: q.Limit, id: open.ID, scope: scope, cutoff: q.AsOfUS, ref: rand.Text()}, nil
}

func (r Reader) closePIT(parent context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"id": id})
	resp, err := r.exchange(ctx, http.MethodDelete, r.pit.base+"/_pit", body)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (r Reader) searchPIT(ctx context.Context, q source.Query, state pitState) (searchResponse, error) {
	request := struct {
		search
		PIT  map[string]string `json:"pit"`
		Aggs map[string]any    `json:"aggs,omitempty"`
	}{search: r.search(q, state.after), PIT: map[string]string{"id": state.id, "keep_alive": "1m"}}
	request.Sort = append(request.Sort, map[string]string{"_shard_doc": "asc"})
	if q.Cursor == "" {
		request.Aggs = map[string]any{"progress": map[string]any{"max": map[string]string{"field": r.fields.Available}}}
	}
	body, err := json.Marshal(request)
	if err != nil {
		return searchResponse{}, err
	}
	resp, err := r.exchange(ctx, http.MethodPost, r.pit.searchURL(), body)
	if err != nil {
		return searchResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	return decodeSearch(resp.Body)
}

func (r Reader) readPIT(ctx context.Context, q source.Query) (source.Page, error) {
	state, err := r.startPIT(ctx, q)
	if err != nil {
		return source.Page{}, err
	}
	saved := false
	defer func() {
		if !saved {
			r.closePIT(ctx, state.id)
		}
	}()
	q.AsOfUS, q.Limit = state.cutoff, state.limit
	result, err := r.searchPIT(ctx, q, state)
	if err != nil {
		return source.Page{}, err
	}
	if result.PITID != "" {
		state.id = result.PITID
	}
	page, err := r.page(result, q, state.after)
	if err != nil {
		return source.Page{}, err
	}
	if err = state.checkProgress(result, page); err != nil {
		return source.Page{}, err
	}
	page.Snapshot, page.SnapshotAsOf = state.ref, &q.AsOfUS
	// Do not expose the mutable pointer retained for the next cursor.
	if state.progress != nil {
		progress := *state.progress
		page.ObservedMax = &progress
	}
	if page.Next != "" && !q.SinglePage {
		page.Next, err = r.saveNext(state, page, result)
		if err != nil {
			return source.Page{}, err
		}
		saved = true
	}
	return page, nil
}

func (r Reader) saveNext(state pitState, page source.Page, result searchResponse) (string, error) {
	last := page.Items[len(page.Items)-1]
	var tie int64
	if err := json.Unmarshal(result.Hits.Rows[len(page.Items)-1].Sort[2], &tie); err != nil {
		return "", err
	}
	// Check the lookahead hit on continuation without retaining its business fields.
	state.expected = hitDigest(result.Hits.Rows[len(page.Items)])
	state.after = []any{*last.Occurred, last.ID, tie}
	return r.pit.save(state)
}

func hitDigest(row hit) [sha256.Size]byte {
	data, _ := json.Marshal(row)
	return sha256.Sum256(data)
}

// Observed progress is scoped to the matching hits. It cannot certify completeness.
func (s *pitState) checkProgress(result searchResponse, page source.Page) error {
	if s.after != nil && (len(page.Items) == 0 || hitDigest(result.Hits.Rows[0]) != s.expected) {
		return source.ErrInvalidCursor
	}
	if s.after == nil && len(page.Items) > 0 {
		v := result.Aggs.Progress.Value
		if v == nil || math.Abs(*v) >= 1<<53 || math.Trunc(*v) != *v || int64(*v) > s.cutoff {
			return errors.New("invalid Elasticsearch progress")
		}
		us := int64(*v)
		s.progress = &us
	}
	for _, item := range page.Items {
		if s.progress == nil || *item.Available > *s.progress {
			return errors.New("inconsistent Elasticsearch progress")
		}
	}
	return nil
}

func (r Reader) validTie(values []json.RawMessage, key *sortKey) bool {
	if r.pit == nil {
		return len(values) == 2
	}
	return len(values) == 3 && string(values[2]) != "null" && json.Unmarshal(values[2], &key.Tie) == nil && key.Tie >= 0
}
