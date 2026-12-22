package timeline

import (
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// PropertyHistory retains all selected evidence. A nil count means no explicit
// change history is available. A count concerns only confirmed source events.
type PropertyHistory struct {
	Observations     []observation.PropertyRecord
	ConfirmedChanges *int
	FixedConflict    *bool // nil when stability was not checked
}

// InspectProperty reconstructs evidence at an effective time with an independent
// knowledge cutoff. A revision supersedes its old record without adding an event.
func InspectProperty(p semantic.Property, subject model.ObjectRef, at, cutoff time.Time, rows []observation.PropertyRecord) (PropertyHistory, error) {
	if err := p.Validate(); err != nil {
		return PropertyHistory{}, err
	}
	key, err := identityValue(p, subject)
	if err != nil {
		return PropertyHistory{}, err
	}
	visible, err := observation.PropertyAt(subject, p.Name, at, cutoff, rows)
	if err != nil {
		return PropertyHistory{}, err
	}
	result := PropertyHistory{Observations: visible}
	var first string
	haveFirst := false
	changes := 0
	for _, row := range visible {
		value, err := propertyValue(p, *row.Value, key)
		if err != nil {
			return PropertyHistory{}, fmt.Errorf("property record %s: %w", row.ID, err)
		}
		if row.Value.Null {
			continue
		}
		switch p.Mutability {
		case model.Fixed:
			if haveFirst && first != value {
				conflict := true
				result.FixedConflict = &conflict
			}
			first, haveFirst = value, true
		case model.Mutable:
			if row.Change {
				changes++
			}
		}
	}
	if haveFirst && result.FixedConflict == nil {
		result.FixedConflict = new(bool)
	}
	if changes > 0 {
		result.ConfirmedChanges = &changes
	}
	return result, nil
}

func identityValue(p semantic.Property, subject model.ObjectRef) (string, error) {
	if p.Mutability != model.Identity {
		return "", nil
	}
	for _, part := range subject.Key {
		if part.Name == p.Name {
			return part.Value, nil
		}
	}
	return "", errors.New("identity property is not in the subject key")
}

func propertyValue(p semantic.Property, v model.Value, key string) (string, error) {
	if p.Mutability == model.Identity && (v.Null || v.Text != key) {
		return "", errors.New("identity mismatch requires record correction")
	}
	n, gap := p.Type.Parse(v, "")
	if gap != "" && gap != model.NullValue {
		return "", fmt.Errorf("invalid property: %s", gap)
	}
	if n != nil && p.Mutability == model.Fixed && !p.Type.Identifier {
		return n.RatString(), nil
	}
	return p.Type.ComparisonText(v.Text), nil
}
