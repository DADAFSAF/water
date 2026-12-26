package timeline

import "fmt"

// InputIssue classifies timeline failures independently of transport status.
type InputIssue string

// Timeline input categories distinguish incomplete evidence from contradictory evidence.
const (
	MissingAxis         InputIssue = "timeline_axis_missing"
	InvalidIdentity     InputIssue = "timeline_identity_invalid"
	MissingAt           InputIssue = "timeline_at_missing"
	MissingCutoff       InputIssue = "timeline_cutoff_invalid"
	MissingAvailability InputIssue = "timeline_availability_missing"
	MissingEventID      InputIssue = "timeline_event_id_missing"
	InvalidRevision     InputIssue = "timeline_revision_invalid"
	MissingOccurrence   InputIssue = "timeline_occurrence_missing"
	RevisionConflict    InputIssue = "timeline_revision_conflict"
	AmbiguousSequence   InputIssue = "timeline_sequence_ambiguous"
	UnknownState        InputIssue = "timeline_state_unknown"
)

// InputError locates the original events without copying their contents.
type InputError struct {
	Kind      InputIssue
	Positions []int
}

func eventError(kind InputIssue, positions ...int) *InputError {
	return &InputError{Kind: kind, Positions: positions}
}

// Error identifies a category and positions without including observation values.
func (e *InputError) Error() string {
	if len(e.Positions) == 0 {
		return string(e.Kind)
	}
	return fmt.Sprintf("%s at event indexes %v", e.Kind, e.Positions)
}
