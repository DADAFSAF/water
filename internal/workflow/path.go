package workflow

import (
	"slices"
	"time"

	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Hop freezes one named traversal and the ordered identity of its destination.
type Hop struct {
	Relation semantic.Relation `json:"relation"`
	Via      string            `json:"via"`
	Keys     []string          `json:"target_keys"`
}

// Traversal retains both cardinality checks and the evidence for this hop.
type Traversal struct {
	Position int              `json:"position"`
	Via      string           `json:"via"`
	From     model.ObjectRef  `json:"from"`
	To       *model.ObjectRef `json:"to,omitempty"`
	Match    hierarchy.Match  `json:"match"`
	Gap      string           `json:"gap,omitempty"`
}

func (h Hop) ends() (semantic.Direction, semantic.Direction) {
	if h.Via == h.Relation.Inverse.Name {
		return h.Relation.Inverse, h.Relation.Forward
	}
	return h.Relation.Forward, h.Relation.Inverse
}

func (p Plan) validPath() bool {
	if p.Path == nil {
		return true
	}
	if p.Relation != nil || len(p.Path) == 0 || len(p.Path) > 16 {
		return false
	}
	seen := map[string]bool{}
	var previous semantic.Direction
	for i, h := range p.Path {
		from, to := h.ends()
		if h.Relation.Validate() != nil || h.Via != from.Name || !validNames(h.Keys) || seen[h.Relation.Forward.Name] {
			return false
		}
		if from.Namespace != to.Namespace || i > 0 && (from.Namespace != previous.Namespace || from.TypeCode != previous.TypeCode) {
			return false
		}
		seen[h.Relation.Forward.Name] = true
		previous = to
	}
	return p.Includes("relations") || p.Includes("scope_total")
}

// AcceptsRoot checks that a published route starts at the declaration's subject.
func (p Plan) AcceptsRoot(d semantic.Definition) bool {
	if !validNames(d.Identity) || p.Includes("timeline") && !d.HasAxis() {
		return false
	}
	for _, step := range p.Steps {
		if step.aggregatesKey(d.Identity) {
			return false
		}
	}
	if p.Relation != nil {
		return p.Relation.Forward.Namespace == d.Namespace && p.Relation.Forward.TypeCode == d.Subject
	}
	return len(p.Path) == 0 || p.acceptsPathIdentity(d)
}

func (p Plan) acceptsPathIdentity(d semantic.Definition) bool {
	from, _ := p.Path[0].ends()
	if from.Namespace != d.Namespace || from.TypeCode != d.Subject {
		return false
	}
	// Revisiting a type must not reinterpret its ordered identity.
	identities := map[string][]string{d.Subject: d.Identity}
	for _, h := range p.Path {
		_, target := h.ends()
		if prior, ok := identities[target.TypeCode]; ok && !slices.Equal(prior, h.Keys) {
			return false
		}
		identities[target.TypeCode] = h.Keys
	}
	return true
}

// A single relation declares the root identity only. A self-link uses that
// same declaration on both ends, just like a path revisiting the root.
func (e *execution) validRootKeys(rel semantic.Relation) bool {
	var target []string
	if rel.Inverse.Namespace == e.def.Namespace && rel.Inverse.TypeCode == e.def.Subject {
		target = e.def.Identity
	}
	return validLinkKeys(rel, e.def.Identity, target, e.data.Links, e.cutoff)
}

func (e *execution) traverse() error {
	byName := make(map[string][]observation.Link)
	for _, h := range e.plan.Path {
		byName[h.Relation.Forward.Name] = nil
	}
	for _, link := range e.data.Links {
		if link.Available.After(e.cutoff) {
			continue
		}
		if _, ok := byName[link.Name]; !ok {
			return errSnapshot
		}
		byName[link.Name] = append(byName[link.Name], link)
	}
	current := e.subject
	keys := e.def.Identity
	for i, h := range e.plan.Path {
		links := byName[h.Relation.Forward.Name]
		if !h.validKeys(keys, links, e.cutoff) {
			return errSnapshot
		}
		idx, err := hierarchy.Build(h.Relation, e.at, e.cutoff, links)
		if err != nil {
			return err
		}
		// A gap ends traversal, but all supplied visible revisions still
		// belong to the snapshot. Check later hops without inventing a path.
		keys = h.Keys
		if e.pathGap() != "" {
			continue
		}
		match, err := idx.Lookup(h.Via, current)
		if err != nil {
			return err
		}
		step := Traversal{Position: i + 1, Via: h.Via, From: current, Match: match}
		step.resolve(h)
		e.report.Path = append(e.report.Path, step)
		if step.To != nil {
			current = *step.To
		}
	}
	return nil
}

func (h Hop) validKeys(keys []string, links []observation.Link, cutoff time.Time) bool {
	left, right := keys, h.Keys
	if h.Via == h.Relation.Inverse.Name {
		left, right = right, left
	}
	return validLinkKeys(h.Relation, left, right, links, cutoff)
}

func validLinkKeys(rel semantic.Relation, left, right []string, links []observation.Link, cutoff time.Time) bool {
	for _, l := range links {
		if l.Available.After(cutoff) {
			continue
		}
		if !matchesEndpoint(l.Subject, rel.Forward, left) || l.Target != nil && !matchesEndpoint(*l.Target, rel.Inverse, right) {
			return false
		}
	}
	return true
}

func matchesEndpoint(ref model.ObjectRef, dir semantic.Direction, keys []string) bool {
	return ref.Namespace == dir.Namespace && ref.TypeCode == dir.TypeCode && (keys == nil || matches(ref.Key, keys))
}

func (t *Traversal) resolve(h Hop) {
	switch {
	case len(t.Match.Links) == 0:
		t.Gap = "missing_link"
	case len(t.Match.Links) > 1:
		t.Gap = "multiple_links"
	case !t.Match.Usable():
		t.Gap = "cardinality_conflict"
	case h.Via == h.Relation.Forward.Name:
		t.To = t.Match.Links[0].Target
	default:
		t.To = &t.Match.Links[0].Subject
	}
}

func (e *execution) pathGap() string {
	if len(e.report.Path) == 0 {
		return ""
	}
	return e.report.Path[len(e.report.Path)-1].Gap
}

func (e *execution) checks() []hierarchy.Match {
	if e.report.Relations != nil {
		return []hierarchy.Match{*e.report.Relations}
	}
	checks := make([]hierarchy.Match, len(e.report.Path))
	for i, t := range e.report.Path {
		checks[i] = t.Match
	}
	return checks
}

func (e *execution) relationGap() string {
	if e.report.Relations != nil && !e.report.Relations.Usable() {
		return "unresolved_relationship"
	}
	return e.pathGap()
}
