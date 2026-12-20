package observation

import (
	"errors"
	"slices"
	"sort"
	"time"
)

// Link is one revision of a directed relationship valid from Occurred
// through, but not including, Until. A zero Until leaves the interval open.
type Link struct {
	Fact
	Until time.Time
}

// Clone returns independent object keys for both ends.
func (l Link) Clone() Link {
	l.Subject.Key = slices.Clone(l.Subject.Key)
	if l.Target != nil {
		target := *l.Target
		target.Key = slices.Clone(target.Key)
		l.Target = &target
	}
	return l
}

// ActiveLinks selects the visible revision before checking either effective
// boundary. A batch contains one declared relation in its forward direction.
func ActiveLinks(name string, at, cutoff time.Time, rows []Link) ([]Link, error) {
	if name == "" || at.IsZero() || cutoff.IsZero() {
		return nil, errors.New("missing relation or time")
	}
	selected := newRevisionSet[Link]()
	for _, l := range rows {
		if l.Available.IsZero() {
			return nil, errors.New("missing relationship availability")
		}
		if l.Available.After(cutoff) {
			continue
		}
		key, err := l.Subject.Index()
		if err != nil {
			return nil, err
		}
		if err := l.normalize(name); err != nil {
			return nil, err
		}
		if err := selected.add(key, l.Fact, l); err != nil {
			return nil, err
		}
	}
	return active(selected, at), nil
}

func active(s revisionSet[Link], at time.Time) []Link {
	var keys []version
	for _, v := range s.latest {
		l := s.seen[v]
		if !l.Retracted && !l.Occurred.After(at) && (l.Until.IsZero() || at.Before(l.Until)) {
			keys = append(keys, v)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := s.seen[keys[i]], s.seen[keys[j]]
		if !a.Occurred.Equal(b.Occurred) {
			return a.Occurred.Before(b.Occurred)
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return keys[i].subject < keys[j].subject
	})
	out := make([]Link, len(keys))
	for i, k := range keys {
		out[i] = s.seen[k].Clone()
	}
	return out
}

func (l *Link) normalize(name string) error {
	if l.Name != name || !l.valid() || (!l.Retracted && l.Target == nil) {
		return errors.New("invalid relationship assertion")
	}
	l.Occurred = l.Occurred.UTC()
	l.Available = l.Available.UTC()
	l.Until = l.Until.UTC()
	if !l.Retracted && !l.Until.IsZero() && !l.Occurred.Before(l.Until) {
		return errors.New("empty or reversed relationship interval")
	}
	return nil
}
