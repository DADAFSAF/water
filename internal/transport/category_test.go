package transport

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/task"
)

func categoryFixture(t *testing.T, kind string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/lifecycle/category-" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCategoryEvidence(t *testing.T) {
	t.Parallel()
	raw := categoryFixture(t, "observations")
	var q observationQuery
	if err := json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cut   string
		codes []string
	}{
		{"10:10:59.999999", []string{"A"}},
		{"10:11:00", []string{"A", "B"}},
		{"10:49:59.999999", []string{"A", "B"}},
		{"10:50:00", []string{"A"}},
		{"10:30:00", []string{"A", "B"}},
	} {
		rows := q.query(t, tc.cut, 200)
		if len(rows) != len(tc.codes) {
			t.Fatalf("%s: got %d facts", tc.cut, len(rows))
		}
		for i, code := range tc.codes {
			row := rows[i]
			target := model.ObjectRef{Namespace: "demo", TypeCode: "category", Key: []model.KeyPart{{Name: "category_id", Value: code}}}
			if !reflect.DeepEqual(row.Subject, q.Subject) || row.Name != "member_of" || row.Value != nil ||
				!reflect.DeepEqual(row.Target, &target) || row.ID != "link-"+code || row.Revision != 1 ||
				row.Evidence != "catalog/"+code+"/v1" {
				t.Fatalf("%s: unexpected membership %+v", tc.cut, row)
			}
		}
		slices.Reverse(q.Facts)
	}
	runEvolution(t, string(raw), strings.Repeat("x", 32), 400)
}

func TestCategoryTransfers(t *testing.T) {
	t.Parallel()
	raw := categoryFixture(t, "changes")
	var in evolutionRequest
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("x", 32)
	send := func(status int) string {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return runEvolution(t, string(b), token, status)
	}
	if in.Cutoff == nil {
		t.Fatal("missing cutoff")
	}
	visible := *in.Cutoff
	*in.Cutoff = visible - 1
	early := send(422)
	var problem task.Problem
	if json.Unmarshal([]byte(early), &problem) != nil || problem.Code != "broken_chain" ||
		!slices.Equal(problem.IDs, []string{"back-to-A"}) || strings.Contains(early, "applied") ||
		strings.Contains(early, "move-to-B") {
		t.Fatal(early)
	}
	*in.Cutoff = visible
	current := send(200)
	var got task.Result
	if err := json.Unmarshal([]byte(current), &got); err != nil {
		t.Fatal(err)
	}
	key := model.ObjectRef{Namespace: "demo", TypeCode: "product", Key: []model.KeyPart{{Name: "sku", Value: "SKU-17"}}}
	id, err := key.Index()
	if err != nil {
		t.Fatal(err)
	}
	if got.Object != id || got.Axis != "primary_category" || got.Initial != "A" || got.Final != "A" ||
		len(got.Applied) != 2 || got.Applied[0].ID != "move-to-B" || got.Applied[0].To != "B" ||
		got.Applied[1].ID != "back-to-A" || got.Applied[1].From != "B" {
		t.Fatal(current)
	}
	slices.Reverse(in.Changes)
	if send(200) != current {
		t.Fatal("delivery order changed the path")
	}
	*in.Cutoff = visible - 1
	if send(422) != early {
		t.Fatal("late evidence rewrote the earlier result")
	}
}
