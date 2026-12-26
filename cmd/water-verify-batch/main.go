// Command water-verify-batch checks independent small PG and ES exports offline.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/jsoncheck"
)

type scope struct {
	Project string `json:"project_id"`
	Batch   string `json:"batch_id"`
	Grain   string `json:"grain"`
	Unit    string `json:"unit"`
	Start   *int64 `json:"start_us"`
	End     *int64 `json:"end_us"`
	Cutoff  *int64 `json:"as_of_us"`
}

type row struct {
	Fact   string `json:"fact_id"`
	ID     string `json:"record_id"`
	Amount string `json:"amount,omitempty"`
}

type page struct {
	Snapshot string `json:"snapshot_ref"`
	Cursor   string `json:"cursor"`
	Next     string `json:"next_cursor"`
	Rows     []row  `json:"rows"`
}

type export struct {
	scope
	Complete  bool   `json:"complete"`
	Watermark *int64 `json:"watermark_us"`
	Pages     []page `json:"pages"`
	Count     *int   `json:"count,omitempty"`
	Total     string `json:"total,omitempty"`
}

type manifest struct {
	PG       export `json:"pg"`
	ES       export `json:"es"`
	Expected []row  `json:"expected"`
}

var decimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

func main() {
	if err := verify(os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("PASS: PG facts, declared total and ES evidence match the supplied expectations")
}

func verify(input io.Reader) error {
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || len(data) > limit || !jsoncheck.Unambiguous(data) {
		return errors.New("invalid batch JSON or over 8 MiB")
	}
	var m manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || len(m.Expected) == 0 {
		return errors.New("invalid or missing benchmark")
	}
	if !m.PG.matches(m.ES) || m.PG.Count == nil || m.ES.Count != nil || m.ES.Total != "" {
		return errors.New("scope, coverage or aggregate metadata mismatch")
	}
	facts, details, err := benchmark(m.Expected)
	if err != nil {
		return err
	}
	if err = m.PG.reconcile(facts, true); err != nil {
		return fmt.Errorf("PG: %w", err)
	}
	return m.ES.reconcile(details, false)
}

func (e export) covered() bool {
	return e.Complete && e.Start != nil && e.End != nil && *e.Start < *e.End && e.Cutoff != nil && e.Watermark != nil && *e.Watermark >= *e.End && len(e.Pages) > 0
}

func (e export) matches(other export) bool {
	return e.covered() && other.covered() && strings.TrimSpace(e.Project) != "" && e.Project == other.Project &&
		strings.TrimSpace(e.Batch) != "" && e.Batch == other.Batch && strings.TrimSpace(e.Grain) != "" && e.Grain == other.Grain &&
		e.Unit == other.Unit && *e.Start == *other.Start && *e.End == *other.End && *e.Cutoff == *other.Cutoff
}

// One expected detail per record, with the same fact value repeated across its links.
func benchmark(rows []row) (map[string]row, map[string]row, error) {
	facts, details := map[string]row{}, map[string]row{}
	for _, r := range rows {
		if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Fact) == "" || details[r.ID].ID != "" {
			return nil, nil, errors.New("missing or repeated benchmark identity")
		}
		if prev, ok := facts[r.Fact]; ok && prev.Amount != r.Amount {
			return nil, nil, errors.New("inconsistent benchmark fact amount")
		}
		facts[r.Fact] = row{Fact: r.Fact, ID: r.Fact, Amount: r.Amount}
		details[r.ID] = row{Fact: r.Fact, ID: r.ID}
	}
	return facts, details, nil
}

func (e export) reconcile(expected map[string]row, pg bool) error {
	cursor := ""
	seen := map[string]bool{}
	sum := new(big.Rat)
	count := len(expected)
	for i, p := range e.Pages {
		if p.Snapshot == "" || strings.TrimSpace(p.Snapshot) != p.Snapshot || p.Snapshot != e.Pages[0].Snapshot || p.Cursor != cursor || seen[cursor] || len(p.Rows) == 0 ||
			(p.Next == "") != (i == len(e.Pages)-1) {
			return fmt.Errorf("inconsistent page %d", i+1)
		}
		seen[cursor] = true
		cursor = p.Next
		for _, r := range p.Rows {
			want, ok := expected[r.ID]
			if !ok || want != r {
				return fmt.Errorf("unmatched or repeated evidence on page %d", i+1)
			}
			delete(expected, r.ID)
			if pg && !add(sum, r.Amount, e.Unit) {
				return errors.New("invalid fact amount or unit")
			}
		}
	}
	if len(expected) != 0 {
		return fmt.Errorf("missing %d rows", len(expected))
	}
	if pg && (*e.Count != count || !equalTotal(sum, e.Total, e.Unit)) {
		return errors.New("aggregate differs from independent facts")
	}
	return nil
}

func add(sum *big.Rat, text, unit string) bool {
	if unit == "" {
		return text == ""
	}
	if len(text) > 128 || !decimal.MatchString(text) {
		return false
	}
	n, ok := new(big.Rat).SetString(text)
	if ok {
		sum.Add(sum, n)
	}
	return ok
}
func equalTotal(sum *big.Rat, total, unit string) bool {
	n := new(big.Rat)
	return add(n, total, unit) && sum.Cmp(n) == 0
}
