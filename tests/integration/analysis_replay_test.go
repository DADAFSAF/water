//go:build integration

package integration

import (
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// Read the public wire independently of workflow and metric implementations.
type periodAudit struct {
	Report struct {
		Complete *bool
		Request  struct {
			Object string `json:"object_id"`
			Cutoff *int64 `json:"as_of_us"`
			Role   string `json:"time_role"`
		}
		Records []struct {
			Source    string
			Revision  int
			Available *int64            `json:"available_at_us"`
			Total     json.RawMessage   `json:"total_for"`
			ID        string            `json:"record_id"`
			Times     map[string]*int64 `json:"times_us"`
			Group     string
			Values    map[string]struct{ Text, Unit string }
		}
		Steps []struct {
			Used      []string `json:"input_refs"`
			Output    string   `json:"output_ref"`
			Value     string
			Semantics struct {
				Role      string `json:"time_role"`
				Unit      string
				Cutoff    *int64 `json:"as_of_us"`
				CanDerive bool   `json:"can_derive"`
				Available bool
				Coverage  string
				Refs      []int `json:"record_refs"`
				Windows   []struct {
					Start int64 `json:"start_us"`
					End   int64 `json:"end_us"`
				}
			}
			Comparison struct {
				Previous, Current, Converted, Delta, Percent string
				Applied                                      struct {
					Version                string
					Numerator, Denominator int
				}
			}
			Contributions map[string]struct{ Previous, Current, Delta, Share string }
		}
	}
}

func (audit periodAudit) valid() bool {
	r := audit.Report
	if len(r.Steps) != 5 || len(r.Records) != 4 || r.Complete == nil || *r.Complete {
		return false
	}
	if r.Request.Object != "G" || r.Request.Cutoff == nil || *r.Request.Cutoff != 20 || r.Request.Role != "finish" {
		return false
	}
	for idx, name := range []string{"covered", "a", "b", "change", "groups"} {
		s := r.Steps[idx]
		m := s.Semantics
		numeric := idx >= 1 && idx <= 3
		if s.Output != name || !m.Available || m.CanDerive != numeric || m.Coverage != "complete" || m.Cutoff == nil || *m.Cutoff != 20 {
			return false
		}
	}
	if !slices.Equal(r.Steps[3].Used, []string{"covered", "a", "b"}) || !slices.Contains(r.Steps[4].Used, "change") {
		return false
	}
	before, after := audit.amount(1, 0, 3, "cent"), audit.amount(2, 5, 8, "USD")
	return before != nil && after != nil && audit.balances(before, after)
}

// Re-select from every row, including the two records on excluded right edges.
// Never use the reported indices to decide what should have been selected.
func (audit periodAudit) amount(index int, start, end int64, unit string) *big.Rat {
	s := audit.Report.Steps[index]
	m := s.Semantics
	if len(m.Windows) != 1 || m.Windows[0].Start != start || m.Windows[0].End != end || m.Role != "finish" || m.Unit != unit {
		return nil
	}
	var selected []int
	sum := new(big.Rat)
	for pos, row := range audit.Report.Records {
		at := row.Times["finish"]
		if row.Source != "meter" || row.Revision != 1 || row.Total != nil || row.Available == nil || *row.Available > 20 || at == nil {
			return nil
		}
		if *at < start || *at >= end {
			continue
		}
		v := row.Values["price"]
		amount, ok := new(big.Rat).SetString(v.Text)
		if !ok || v.Unit != unit || row.Group != "west" || row.ID != []string{"", "1", "2"}[index] {
			return nil
		}
		selected = append(selected, pos)
		sum.Add(sum, amount)
	}
	if !slices.Equal(selected, m.Refs) || len(selected) != 1 || sum.RatString() != s.Value {
		return nil
	}
	return sum
}

func (audit periodAudit) balances(before, after *big.Rat) bool {
	steps := audit.Report.Steps
	c, g := steps[3].Comparison, steps[4].Contributions["west"]
	rule := c.Applied
	if rule.Version != "v3" || rule.Numerator != 1 || rule.Denominator != 100 {
		return false
	}
	// Hand-checked control values are independent of the source and response.
	if before.RatString() != "500" || after.RatString() != "7" {
		return false
	}
	hundred := big.NewRat(100, 1)
	converted := new(big.Rat).Quo(before, hundred)
	delta := new(big.Rat).Sub(after, converted)
	percent := new(big.Rat).Quo(new(big.Rat).Mul(delta, hundred), converted)
	return c.Previous == before.RatString() && c.Current == after.RatString() && c.Converted == converted.RatString() &&
		c.Delta == delta.RatString() && c.Percent == percent.RatString() && steps[3].Value == c.Delta &&
		len(steps[4].Contributions) == 1 && g.Previous == c.Converted && g.Current == c.Current && g.Delta == c.Delta && g.Share == "1"
}

func checkPeriodEvidence(t *testing.T, response map[string]any) {
	t.Helper()
	wire, err := json.Marshal(response)
	requireDirectorySQL(t, err)
	var audit periodAudit
	requireDirectorySQL(t, json.Unmarshal(wire, &audit))
	if !audit.valid() {
		t.Fatal("published evidence does not reproduce the hand calculation", string(wire))
	}
	for index, mutate := range []func(*periodAudit){
		func(a *periodAudit) { a.Report.Records[0].Available = nil },
		func(a *periodAudit) { a.Report.Records[0].Available = new(int64(21)) },
		func(a *periodAudit) { a.Report.Steps[2].Semantics.Cutoff = new(int64(21)) },
		func(a *periodAudit) { a.Report.Request.Object = "other" },
		func(a *periodAudit) { a.Report.Records[1].Total = json.RawMessage(`"foreign"`) },
		func(a *periodAudit) { a.Report.Records[0].Total = json.RawMessage(`""`) },
		func(a *periodAudit) { a.Report.Records[0].Total = json.RawMessage(`null`) },
		func(a *periodAudit) { a.Report.Records[0].Revision = 2 },
		func(a *periodAudit) { a.Report.Records[2].Times["finish"] = new(int64(1)) },
		func(a *periodAudit) { a.Report.Steps[3].Used = []string{"covered", "b", "a"} },
		func(a *periodAudit) { a.Report.Steps[3].Comparison.Applied.Version = "v1" },
		func(a *periodAudit) { a.Report.Steps[1].Semantics.CanDerive = false },
		func(a *periodAudit) { a.Report.Steps[1].Semantics.Refs = []int{2} },
		func(a *periodAudit) { a.Report.Steps[2].Semantics.Refs = []int{1, 1} },
		func(a *periodAudit) { a.Report.Steps[2].Semantics.Refs = []int{4} },
		func(a *periodAudit) { a.Report.Steps[2].Semantics.Windows[0].End = 10 },
		func(a *periodAudit) { a.Report.Steps[3].Comparison.Converted = "500" },
		func(a *periodAudit) { delete(a.Report.Steps[4].Contributions, "west") },
	} {
		var bad periodAudit
		requireDirectorySQL(t, json.Unmarshal(wire, &bad))
		mutate(&bad)
		if bad.valid() {
			t.Errorf("accepted modified evidence, mutation %d", index)
		}
	}
}

func verifyPeriodRestart(t *testing.T, store postgres.Store, path string, body, expected map[string]any) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/infra/api/project-registrations/demo":
			_, _ = w.Write([]byte(`{"project_id":"demo","category_codes":[]}`))
		case "/read":
			periodResponse(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	binary := buildCatalogWaterd(t, store)
	binary.workDir = t.TempDir()
	binary.infraURL = server.URL
	cfg := `[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`
	for _, registration := range []string{cfg, "", cfg} {
		binary.httpSources = registration
		binary.withServer(t, "", func(s listingServer) {
			if registration == "" {
				failure := s.mallCall(t, path, body, 503)
				if failure["code"] != "source_unconfigured" || failure["report"] != nil {
					t.Fatal(failure)
				}
				return
			}
			got := s.mallCall(t, path, body, 200)
			if !reflect.DeepEqual(got, expected) {
				t.Fatal("changed evidence after restart", got)
			}
		})
	}
}
