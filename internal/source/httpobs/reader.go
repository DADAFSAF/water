// Package httpobs reads one page of observations from a configured read-only source.
package httpobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

const maxPageBytes = 1 << 20

// Reader holds a trusted service address resolved outside the query.
type Reader struct {
	endpoint      url.URL
	client        http.Client
	authoritative bool
	snapshots     string
	memberSums    bool
	analysis      bool
}

// New binds a read-only endpoint. Only a designated authority can confirm absence.
func New(address string, authoritative bool, transport http.RoundTripper) (*Reader, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path == "" {
		return nil, errors.New("invalid observation endpoint")
	}
	return &Reader{endpoint: *u, authoritative: authoritative, client: http.Client{
		Transport: transport, Timeout: budget.Query,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Query aliases the common observation request.
type Query = source.Query

// Record aliases the common observation record.
type Record = source.Record

// Coverage aliases the common observation coverage.
type Coverage = source.Coverage

// Page aliases the common observation page.
type Page = source.Page

var _ source.ObservationReader = (*Reader)(nil)

// Read fetches one page without following redirects or interpreting errors as absence.
func (r *Reader) Read(ctx context.Context, q Query) (Page, error) {
	if !q.Valid() {
		return Page{}, errors.New("invalid observation query")
	}
	args := url.Values{"object_id": {q.ObjectID}, "start_us": {strconv.FormatInt(q.StartUS, 10)},
		"end_us": {strconv.FormatInt(q.EndUS, 10)}, "as_of_us": {strconv.FormatInt(q.AsOfUS, 10)},
		"limit": {strconv.Itoa(q.Limit)}}
	if q.Cursor != "" {
		args.Set("cursor", q.Cursor)
	}
	var page Page
	if err := r.readJSON(ctx, args, &page); err != nil {
		return Page{}, err
	}
	if err := page.Validate(q, r.authoritative); err != nil {
		return Page{}, err
	}
	return page, nil
}

func (r *Reader) readJSON(ctx context.Context, args url.Values, dst any) error {
	u := r.endpoint
	u.RawQuery = args.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("create observation request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		// url.Error includes query values which may identify an object.
		return fmt.Errorf("read observation source: %w", errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("observation source returned HTTP %d", resp.StatusCode)
	}
	return decodeObservation(resp.Body, dst)
}

func decodeObservation(body io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(body, maxPageBytes+1))
	if err != nil {
		return fmt.Errorf("read observation response: %w", err)
	}
	if len(data) > maxPageBytes {
		return errors.New("observation page exceeds byte limit")
	}
	wire, _ := dst.(*analysisWire)
	if err := checkObservationFields(data, wire); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err = dec.Decode(dst)
	var bad *json.UnmarshalTypeError
	if errors.As(err, &bad) && bad.Field != "" {
		kind, _, _ := strings.Cut(bad.Value, " ")
		return &source.FieldDrift{Field: bad.Field, Column: bad.Field, Expected: bad.Type.Kind().String(), Actual: kind}
	}
	if err != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return errors.New("invalid observation response")
	}
	return nil
}

func checkObservationFields(data []byte, wire *analysisWire) error {
	var drift *source.FieldDrift
	valid := jsoncheck.Check(data, func(path []string) bool {
		if wire != nil && len(path) >= 2 && path[0] == "FACTS" {
			// Typed fact checks need available_at, which may follow the value.
			return true
		}
		if wire != nil && len(path) >= 2 && path[0] == "PERIODS" {
			if !wire.plan.ReferencesPeriod(strings.ToLower(path[1])) {
				return true
			}
		}
		kind := source.RequiredFieldKind(path)
		if wire != nil && len(path) == 2 && path[0] == "PERIODS" {
			kind = "object"
		}
		if kind == "" {
			return true
		}
		field := strings.ToLower(path[len(path)-1])
		if field == "[]" && len(path) > 1 {
			field = strings.ToLower(path[len(path)-2]) + "[]"
		}
		if wire != nil && path[0] == "PERIODS" {
			field = strings.ToLower(strings.Join(path, "."))
		}
		drift = &source.FieldDrift{Field: field, Column: field, Expected: kind, Actual: "null"}
		return false
	})
	if drift != nil {
		return drift
	}
	if !valid {
		return errors.New("invalid or ambiguous observation response")
	}
	return nil
}
