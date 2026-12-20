//go:build integration

package integration

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/source"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

func outcomeSpec(t *testing.T) pg.OutcomeSpec {
	t.Helper()
	ref := semantic.SchemaRef{Namespace: "demo", Code: "observations", Version: "v1"}
	o, err := semantic.CompileOntology(semantic.OntologySpec{Ref: ref, Types: []semantic.TypeSpec{{
		Code: "request", Keys: []string{"id"}, Properties: []semantic.PropertySpec{{Property: semantic.Property{
			Name: "id", Type: model.Scalar{Code: "id", Kind: model.Text, Identifier: true}, Mutability: model.Identity,
		}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := o.BindMetric(semantic.MetricRef{Code: "failure_rate", FactType: "request", FactKeys: []string{"id"}, Schema: ref})
	if err != nil {
		t.Fatal(err)
	}
	return pg.OutcomeSpec{Metric: m, Roles: semantic.TimeRoles{Allowed: []string{"occurred"}}, Dimensions: []string{"endpoint"}}
}

func outcomeFixtureDB(t *testing.T) *sql.DB {
	t.Helper()
	db := attributionDB(t)
	db.SetMaxOpenConns(1)
	_, err := db.ExecContext(t.Context(), `
 CREATE TEMP TABLE outcome_fixture(project text, id int, endpoint text, occurred bigint, available bigint, status text);
 INSERT INTO outcome_fixture
 SELECT p,n,CASE WHEN n<=10 THEN 'A' ELSE 'B' END,1,2,
 CASE WHEN n=101 AND p='http' THEN '999' WHEN n=101 THEN NULL
      WHEN p='http' AND n=1 THEN '500' WHEN p='http' THEN '200'
      WHEN n=1 THEN 'ERR' ELSE 'OK' END
 FROM generate_series(1,101) AS n CROSS JOIN (VALUES ('http'),('business'),('duplicate')) AS projects(p);
 UPDATE outcome_fixture SET available=3 WHERE id=101;
 INSERT INTO outcome_fixture VALUES ('http',102,'A',10,1,'500'),('duplicate',1,'B',1,2,'ERR');`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func outcomeFixture(t *testing.T) func(pg.OutcomeRequest, pg.OutcomeBinding, bool) ([]pg.OutcomeGroup, error) {
	t.Helper()
	db := outcomeFixtureDB(t)
	spec := outcomeSpec(t)
	return func(r pg.OutcomeRequest, b pg.OutcomeBinding, strict bool) ([]pg.OutcomeGroup, error) {
		plan, err := pg.GenerateOutcomes(spec, b, r)
		if err != nil {
			return nil, err
		}
		return pg.ReadOutcomes(t.Context(), db, plan, strict)
	}
}

func TestOutcomePostgres(t *testing.T) {
	read := outcomeFixture(t)
	for _, tc := range []struct{ project, success, failure string }{{"http", "200", "500"}, {"business", "OK", "ERR"}} {
		t.Run(tc.project, func(t *testing.T) {
			b := pg.OutcomeBinding{Binding: pg.Binding{Dataset: "requests", ProjectID: tc.project, Schema: "pg_temp", Relation: "outcome_fixture", Project: "project",
				Columns: map[string]string{"id": "id", "endpoint": "endpoint", "occurred": "occurred", "available": "available", "status": "status"}},
				Available: "available", Code: "status", Success: []string{tc.success}, Failure: []string{tc.failure}}
			start, end, cut := int64(0), int64(10), int64(2)
			r := pg.OutcomeRequest{Request: pg.Request{ProjectID: tc.project, StartUS: &start, EndUS: &end}, AsOfUS: &cut, Group: "endpoint"}
			grouped, err := read(r, b, false)
			if err != nil || len(grouped) != 2 || *grouped[0].Key != "A" || *grouped[1].Key != "B" {
				t.Fatal(grouped, err)
			}
			if grouped[0].Rate.FailureRate.RatString() != "1/10" || grouped[1].Rate.FailureRate.Sign() != 0 {
				t.Fatal(grouped)
			}
			r.Group = ""
			early, err := read(r, b, false)
			if err != nil || len(early) != 1 || early[0].Rate.Total != 100 || early[0].Rate.FailureRate.RatString() != "1/100" {
				t.Fatal(early, err)
			}
			cut = 3
			checkOutcomeCoverage(t, read, r, b)
		})
	}
}

func checkOutcomeCoverage(t *testing.T, read func(pg.OutcomeRequest, pg.OutcomeBinding, bool) ([]pg.OutcomeGroup, error), r pg.OutcomeRequest, b pg.OutcomeBinding) {
	t.Helper()
	normal, err := read(r, b, false)
	if err != nil || normal[0].Rate.Total != 101 || normal[0].Rate.Unknown != 1 ||
		normal[0].Rate.FailureRate.RatString() != "1/100" || normal[0].Rate.Coverage.RatString() != "100/101" {
		t.Fatal(normal, err)
	}
	strict, err := read(r, b, true)
	if err != nil || strict[0].Rate.FailureRate != nil {
		t.Fatal(strict, err)
	}
	r.UnknownOnly = true
	unknown, err := read(r, b, false)
	if err != nil || unknown[0].Rate.Total != 1 || unknown[0].Rate.Known != 0 || unknown[0].Rate.FailureRate != nil {
		t.Fatal(unknown, err)
	}
	r.UnknownOnly = false
	r.ProjectID, b.ProjectID = "duplicate", "duplicate"
	r.Group = "endpoint"
	if _, err := read(r, b, false); err == nil {
		t.Fatal("accepted a fact that belongs to two groups")
	}
	r.ProjectID = "unauthorized"
	if _, err := read(r, b, false); err == nil {
		t.Fatal("accepted a project outside the binding")
	}
}

func TestAggregateReaderCoverage(t *testing.T) {
	db := outcomeFixtureDB(t)
	binding := pg.OutcomeBinding{
		Binding: pg.Binding{Dataset: "requests", ProjectID: "http", Schema: "pg_temp", Relation: "outcome_fixture", Project: "project",
			Columns: map[string]string{"id": "id", "endpoint": "endpoint", "occurred": "occurred", "available": "available", "status": "status"}},
		Available: "available", Code: "status", Success: []string{"200"}, Failure: []string{"500"},
	}
	var reader source.AggregateReader = pg.OutcomeReader{DB: db, Spec: outcomeSpec(t), Binding: binding}
	q := source.AggregateQuery{Project: "http", StartUS: 0, EndUS: 10, AsOfUS: 2, RequireComplete: true}
	unknown, err := reader.Aggregate(t.Context(), q)
	if err != nil || len(unknown.Groups) != 1 || unknown.Groups[0].Rate.Total != 100 || unknown.Groups[0].Rate.FailureRate != nil || unknown.Coverage.Complete != nil {
		t.Fatalf("unknown coverage treated as complete: %+v %v", unknown, err)
	}
	q.StartUS = 2
	empty, err := reader.Aggregate(t.Context(), q)
	if err != nil || len(empty.Groups) != 1 || empty.Groups[0].Rate.Total != 0 || empty.Coverage.Complete != nil {
		t.Fatal(empty, err)
	}
}
