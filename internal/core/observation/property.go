package observation

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

// PropertyRecord distinguishes a source-confirmed change from a snapshot.
// Occurred is the change's effective time or the snapshot's observation time.
type PropertyRecord struct {
	Fact
	Change bool
}

// PropertyAt selects visible revisions, then checks the property and effective time.
// The returned values and key slices are independent of the source records.
func PropertyAt(subject model.ObjectRef, name string, at, cutoff time.Time, rows []PropertyRecord) ([]PropertyRecord, error) {
	selected, err := selectVisible(subject, at, cutoff, slices.Values(rows))
	if err != nil {
		return nil, err
	}
	out := selected[:0]
	for _, r := range selected {
		if r.Name != name {
			continue
		}
		if r.Value == nil {
			return nil, errors.New("expected property value")
		}
		out = append(out, r.clone())
	}
	return slices.Clip(out), nil
}

func (r PropertyRecord) clone() PropertyRecord {
	r.Fact = r.Fact.clone()
	return r
}

func (r Fact) clone() Fact {
	r.Subject.Key = slices.Clone(r.Subject.Key)
	if r.Value != nil {
		v := *r.Value
		r.Value = &v
	}
	if r.Target != nil {
		target := *r.Target
		target.Key = slices.Clone(target.Key)
		r.Target = &target
	}
	return r
}

// Reassignment points to one original record and its corrected owner.
// A new destination ID avoids overwriting a record local to the other object.
type Reassignment struct {
	From, To          model.ObjectRef
	Source, ID, NewID string
	Revision          int
	Available         time.Time
	Evidence          string
}

// Apply returns the original history plus a paired withdrawal and new assertion.
// It refuses stale or ambiguous corrections and leaves the input unchanged.
func (c Reassignment) Apply(rows []PropertyRecord) ([]PropertyRecord, error) {
	from, err := c.From.Index()
	if err != nil {
		return nil, err
	}
	to, err := c.To.Index()
	if err != nil || from == to || c.From.Namespace != c.To.Namespace || c.From.TypeCode != c.To.TypeCode {
		return nil, errors.New("invalid ownership correction")
	}
	if c.Revision < 1 || c.Revision == math.MaxInt || c.Evidence == "" || c.NewID == "" || c.Available.IsZero() {
		return nil, errors.New("incomplete correction")
	}
	original, err := c.original(rows, from, to)
	if err != nil {
		return nil, err
	}
	withdrawn := original.clone()
	withdrawn.Revision++
	withdrawn.Available = c.Available
	withdrawn.Evidence = c.Evidence
	withdrawn.Retracted = true
	withdrawn.Value = nil
	withdrawn.Change = false
	moved := original.clone()
	moved.Subject = c.To
	moved.Subject.Key = slices.Clone(c.To.Key)
	moved.ID = c.NewID
	moved.Revision = 1
	moved.Available = c.Available
	moved.Evidence = c.Evidence
	out := make([]PropertyRecord, 0, len(rows)+2)
	for _, row := range rows {
		out = append(out, row.clone())
	}
	return append(out, withdrawn, moved), nil
}

func (c Reassignment) original(rows []PropertyRecord, from, to string) (PropertyRecord, error) {
	var match PropertyRecord
	for _, r := range rows {
		if r.Source != c.Source || (r.ID != c.ID && r.ID != c.NewID) {
			continue
		}
		key, err := r.Subject.Index()
		if err != nil {
			return PropertyRecord{}, err
		}
		if key == to && r.ID == c.NewID {
			return PropertyRecord{}, errors.New("destination record already exists")
		}
		if key != from || r.ID != c.ID {
			continue
		}
		if r.Revision > c.Revision {
			return PropertyRecord{}, errors.New("stale correction")
		}
		if r.Revision == c.Revision {
			if match.Revision != 0 && !reflect.DeepEqual(match.utc(), r.utc()) {
				return PropertyRecord{}, errors.New("ambiguous correction")
			}
			match = r
		}
	}
	if !match.valid() || match.Value == nil || match.Available.IsZero() || c.Available.Before(match.Available) {
		return PropertyRecord{}, errors.New("missing original property record")
	}
	return match, nil
}
