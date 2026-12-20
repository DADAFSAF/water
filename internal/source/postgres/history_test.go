package postgres

import (
	"database/sql"
	"math"
	"strings"
	"testing"
)

func TestHistoryBinding(t *testing.T) {
	t.Parallel()
	const config = `client: reader
publication: b32c2e9d-aed0-4cb3-aef5-c67e86d3e824
version: v1
keys: {sku: product}
binding:
  dataset: changes
  project_id: demo
  schema: public
  relation: journal
  project_column: tenant
  time_us_column: visible
  columns: {id: event, revision: rev, occurred_at_us: happened, from: prior, to: after}
`
	db := new(sql.DB)
	a, err := NewHistory(db, config)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewHistory(db, strings.Replace(config, "version: v1", "version: v2", 1))
	if err != nil || a.BindingDigest == b.BindingDigest {
		t.Fatal("version missing from binding digest")
	}
	for _, bad := range []string{strings.Replace(config, "journal", "invalid.name", 1), strings.Replace(config, "to: after", "position: n", 1), config + "unknown: bad"} {
		if _, err := NewHistory(db, bad); err == nil {
			t.Fatal("accepted invalid mapping")
		}
	}
	if _, err := a.Read(t.Context(), []string{"other"}, []string{"x"}, math.MaxInt64); err == nil {
		t.Fatal("read with invalid identity")
	}
}
