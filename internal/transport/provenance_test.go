package transport

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/task"
)

func TestEvolutionProvenance(t *testing.T) {
	t.Parallel()
	const prefix = `{"definition":"namespace: demo\nsubject: item\nidentity: [key]\naxis: phase\nstart: A\ntarget: B",
 "values":["x"],"initial_state":"A","as_of_us":40,"window_start_us":0,"window_end_us":30,"changes":[`
	const prior = `{"id":"a","revision":1,"from":"A","to":"B","occurred_at_us":6,"available_at_us":10}`
	const step = `{"id":"a","revision":2,"from":"A","to":"B","occurred_at_us":9,"available_at_us":20}`
	const later = `{"id":"a","revision":3,"available_at_us":41,"retracted":true}`
	replay := func(header, rows string) task.Provenance {
		t.Helper()
		body := runEvolution(t, header+rows+"]}", strings.Repeat("x", 32), 200)
		var r task.Result
		if json.Unmarshal([]byte(body), &r) != nil || r.Provenance == nil {
			t.Fatal(body)
		}
		p := *r.Provenance
		r.Provenance = nil
		b, err := json.Marshal(r)
		if err != nil || fmt.Sprintf("sha256:%x", sha256.Sum256(b)) != p.ResultDigest {
			t.Fatal(body, err)
		}
		return p
	}
	base := replay(prefix, prior+","+step)
	if got := replay(prefix, step+","+later+","+prior+","+step); got != base {
		t.Fatal("delivery order, redelivery or invisible data changed history")
	}
	if got := replay(prefix, step); got.DataVersion == base.DataVersion ||
		got.InputDigest == base.InputDigest || got.ResultDigest != base.ResultDigest {
		t.Fatal("superseded record not accounted for")
	}
	changed := strings.NewReplacer("start: A", "start: B", "target: B", "target: A").Replace(prefix)
	if got := replay(changed, prior+","+step); got.RuleVersion == base.RuleVersion ||
		got.DataVersion != base.DataVersion || got.InputDigest == base.InputDigest ||
		got.ResultDigest != base.ResultDigest {
		t.Fatal("rule change hidden by identical result")
	}
}
