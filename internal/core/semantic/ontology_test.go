package semantic

import (
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
)

func declaredProperty(name string, kind model.Kind, role model.Mutability, required bool) PropertySpec {
	return PropertySpec{
		Property: Property{Name: name, Mutability: role, Type: model.Scalar{Code: name, Kind: kind, Identifier: role == model.Identity}},
		Required: required,
	}
}

func typeWithID(code string, properties ...PropertySpec) TypeSpec {
	return TypeSpec{Code: code, Keys: []string{"id"}, Properties: append([]PropertySpec{declaredProperty("id", model.Text, model.Identity, true)}, properties...)}
}

func testOntology() OntologySpec {
	return OntologySpec{
		Ref: SchemaRef{Namespace: "demo", Code: "services", Version: "v1"},
		Types: []TypeSpec{
			typeWithID("interface", declaredProperty("name", model.Text, model.Mutable, true), declaredProperty("callback", model.Text, model.Mutable, false)),
			typeWithID("request", declaredProperty("failed", model.Boolean, model.Mutable, true)),
			typeWithID("attempt", declaredProperty("failed", model.Boolean, model.Mutable, true)),
		},
		Relations: []Relation{{
			Forward: Direction{Name: "attempts", Namespace: "demo", TypeCode: "request"},
			Inverse: Direction{Name: "request", Namespace: "demo", TypeCode: "attempt"},
		}},
	}
}

func testInstance(kind, id string, properties map[string]model.Value) model.Thing {
	return model.Thing{Ref: model.ObjectRef{Namespace: "demo", TypeCode: kind, Key: []model.KeyPart{{Name: "id", Value: id}}}, Properties: properties}
}

func TestReusableInterfaceDeclaration(t *testing.T) {
	spec := testOntology()
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	spec.Types[0].Keys[0] = "changed"
	m, err := o.BindMetric(MetricRef{Code: "failure_rate", Schema: spec.Ref, FactType: "request", FactKeys: []string{"id"}, Conditions: []ConditionRef{{Property: "failed", Equals: model.Value{TypeCode: "failed", Text: "true"}}}})
	if err != nil {
		t.Fatal(err)
	}
	sync := testInstance("interface", "101", map[string]model.Value{"name": {TypeCode: "name", Text: "first"}})
	async := testInstance("interface", "102", map[string]model.Value{"name": {TypeCode: "name", Text: "second"}, "callback": {TypeCode: "callback", Text: "/events"}})
	for _, obj := range []model.Thing{sync, async} {
		if err := o.ValidateInstance(obj); err != nil {
			t.Fatal(err)
		}
	}
	first, err := sync.Ref.Index()
	if err != nil {
		t.Fatal(err)
	}
	sync.Properties["name"] = model.Value{TypeCode: "name", Text: "renamed"}
	renamed, err := sync.Ref.Index()
	if err != nil || renamed != first || len(sync.Properties) != 1 {
		t.Fatal("rename changed identity or synthesized a property")
	}
	second, err := async.Ref.Index()
	if err != nil || second == first {
		t.Fatal("separate instances share a key")
	}
	if m.Definition().Conditions[0].Property != "failed" {
		t.Fatal("metric changed after instance edit")
	}
	delete(sync.Properties, "name")
	if o.ValidateInstance(sync) == nil {
		t.Fatal("accepted missing required property")
	}
}

func TestRequestAndAttemptGrains(t *testing.T) {
	spec := testOntology()
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	request := MetricRef{Code: "failed_requests", Schema: spec.Ref, FactType: "request", FactKeys: []string{"id"}, Path: []string{"attempts"},
		Conditions: []ConditionRef{{Property: "failed", Equals: model.Value{TypeCode: "failed", Text: "true"}}}}
	req, err := o.BindMetric(request)
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := o.BindMetric(MetricRef{Code: "failed_attempts", Schema: spec.Ref, FactType: "attempt", FactKeys: []string{"id"}, Conditions: request.Conditions})
	if err != nil {
		t.Fatal(err)
	}
	checkFactCounts(t, o, req, attempts)
	request.Path[0] = "request"
	if req.Definition().Path[0] != "attempts" {
		t.Fatal("bound path mutated")
	}
	if _, err = o.BindMetric(request); err == nil {
		t.Fatal("accepted incompatible path direction")
	}
	request.Path[0] = "attempts"
	request.Schema.Version = "v2"
	if _, err = o.BindMetric(request); err == nil {
		t.Fatal("silently accepted another version")
	}
	request.Schema = spec.Ref
	request.Conditions[0].Property = "other"
	if _, err = o.BindMetric(request); err == nil {
		t.Fatal("accepted unknown condition")
	}
}

func checkFactCounts(t *testing.T, o Ontology, req, attempts BoundMetric) {
	t.Helper()
	requests, tries := map[string]bool{}, map[string]bool{}
	for _, id := range []string{"T1", "T2", "T3"} {
		row := testInstance("attempt", id, map[string]model.Value{"failed": {TypeCode: "failed", Text: "true"}})
		if err := o.ValidateInstance(row); err != nil {
			t.Fatal(err)
		}
		key, err := attempts.FactIdentity(row.Ref)
		if err != nil {
			t.Fatal(err)
		}
		tries[key] = true
		key, err = req.FactIdentity(testInstance("request", "R", nil).Ref)
		if err != nil {
			t.Fatal(err)
		}
		requests[key] = true
	}
	if len(requests) != 1 || len(tries) != 3 {
		t.Fatal(requests, tries)
	}
}

func TestOntologyRelationSnapshot(t *testing.T) {
	spec := testOntology()
	one := 1
	spec.Relations[0].Inverse.Max = &one
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	one = 2
	r, ok := o.Relation("request")
	if !ok || *r.Inverse.Max != 1 {
		t.Fatal("lost relation bound")
	}
	*r.Inverse.Max = 3
	r, ok = o.Relation("attempts")
	if !ok || *r.Inverse.Max != 1 {
		t.Fatal("relation output aliases snapshot")
	}
	spec.Relations[0].Inverse.TypeCode = "missing"
	if _, err := CompileOntology(spec); err == nil {
		t.Fatal("unknown endpoint accepted")
	}
}

func TestBlankMetricCode(t *testing.T) {
	spec := testOntology()
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.BindMetric(MetricRef{Code: "   ", Schema: spec.Ref, FactType: "request", FactKeys: []string{"id"}}); err == nil {
		t.Fatal("accepted blank metric code")
	}
	m := MetricRef{Code: "   ", Schema: spec.Ref, FactType: "request", FactKeys: []string{"id"}}
	_, err = o.BindRelatedMetric(m, "attempt", [][]string{{"attempts"}, {"attempts", "request", "attempts"}})
	var prompt *PathRequired
	if err == nil || errors.As(err, &prompt) {
		t.Fatal("invalid metric reached path selection", err)
	}
}
