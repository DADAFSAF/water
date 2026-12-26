package workflow

import (
	"slices"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func validNames(keys []string) bool {
	seen := map[string]bool{}
	for _, k := range keys {
		if !model.ValidIdentityText(k) || seen[k] {
			return false
		}
		seen[k] = true
	}
	return len(keys) > 0
}

func matches(keys []model.KeyPart, names []string) bool {
	if len(keys) != len(names) {
		return false
	}
	for i, k := range keys {
		if k.Name != names[i] || len(k.Value) > 256 || !model.ValidIdentityText(k.Value) {
			return false
		}
	}
	return true
}

// Subject resolves one ordered identity from the pinned definition before any source read.
func (q Request) Subject(d semantic.Definition) (model.ObjectRef, error) {
	parts := q.Key
	if len(d.Identity) == 1 && q.Key == nil {
		parts = []model.KeyPart{{Name: d.Identity[0], Value: q.Object}}
	} else if len(d.Identity) < 2 || q.Object != "" {
		return model.ObjectRef{}, errSnapshot
	}
	if !matches(parts, d.Identity) {
		return model.ObjectRef{}, errSnapshot
	}
	ref := model.ObjectRef{Namespace: d.Namespace, TypeCode: d.Subject, Key: parts}
	_, err := ref.Index()
	return ref, err
}

func (e *execution) values() []string {
	values := make([]string, len(e.subject.Key))
	for i, k := range e.subject.Key {
		values[i] = k.Value
	}
	return values
}

// MatchesKey checks both ordered parts and whether the request uses a composite key.
// An empty array cannot stand in for an omitted key on a single-ID request.
func (q Request) MatchesKey(parts []model.KeyPart) bool {
	return (q.Key == nil) == (parts == nil) && slices.Equal(q.Key, parts)
}

// Composite entity keys are fixed by the binding, independently of the population key.
func (e *execution) rowIdentity(r Row) (string, error) {
	if !e.req.MatchesKey(r.Key) || (r.Entity != "" && !model.ValidIdentityText(r.Entity)) {
		return "", errSnapshot
	}
	if r.Total != nil || len(e.plan.EntityKeys) == 0 {
		if r.EntityKey != nil {
			return "", errSnapshot
		}
		return "", nil
	}
	if r.Entity != "" || !matches(r.EntityKey, e.plan.EntityKeys) {
		return "", errSnapshot
	}
	return (model.ObjectRef{Namespace: e.subject.Namespace, TypeCode: "entity", Key: r.EntityKey}).Index()
}

func (e *execution) scope() string {
	if e.req.Object != "" {
		return e.req.Object
	}
	key, _ := e.subject.Index()
	return key
}
