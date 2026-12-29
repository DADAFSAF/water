package acceptance

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
)

type elapsedResponse struct {
	ElapsedQuery
	Publication string          `json:"publication_id"`
	Unit        string          `json:"elapsed_unit"`
	Value       json.RawMessage `json:"elapsed_value"`
	Duration    json.RawMessage `json:"elapsed_us"`
	Reason      string          `json:"reason"`
	Start       elapsedSide     `json:"start"`
	End         elapsedSide     `json:"end"`
}

type elapsedSide struct {
	Adapter  string          `json:"adapter,omitempty"`
	Pages    json.RawMessage `json:"pages_read"`
	Dataset  string          `json:"dataset"`
	Service  string          `json:"service"`
	Contract string          `json:"contract"`
	Binding  string          `json:"binding_id"`
	Digest   string          `json:"binding_digest"`
	Reason   string          `json:"reason"`
	Page     *evidencePage   `json:"page"`
}

func compareElapsed(got elapsedResponse, publication string, c ElapsedCase) error {
	if got.Publication != publication || got.Object != c.Query.Object || !equalInt(got.ElapsedQuery.Start, c.Query.Start) ||
		!equalInt(got.ElapsedQuery.End, c.Query.End) || !equalInt(got.AsOf, c.Query.AsOf) {
		return errors.New("response does not match the query scope")
	}
	var actual, want *int64
	if json.Unmarshal(got.Duration, &actual) != nil || json.Unmarshal(c.Duration, &want) != nil || !equalInt(actual, want) || got.Reason != c.Reason {
		return errors.New("elapsed value or reason differs from expectation")
	}
	if !got.matchesDisplay(want, c.Unit) {
		return errors.New("elapsed unit or decimal value differs from expectation")
	}
	if err := compareSide(got.Start, c.Start, c.Query); err != nil {
		return fmt.Errorf("start evidence: %w", err)
	}
	if err := compareSide(got.End, c.End, c.Query); err != nil {
		return fmt.Errorf("end evidence: %w", err)
	}
	return nil
}

func equalInt(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

type evidenceRow struct {
	RetractionUnknown bool `json:"retraction_unknown,omitempty"`
	ExpectedRecord
	Object    string `json:"object_id"`
	Retracted bool   `json:"retracted"`
}

var displayScale = map[string]int64{"us": 1, "ms": 1000, "s": 1000000, "min": 60000000, "h": 3600000000}
var displayDecimal = regexp.MustCompile(`^[0-9]{1,19}(\.[0-9]{1,12})?$`)

// Use the hand-checked microseconds, independent of Water's unit converter.
func (got elapsedResponse) matchesDisplay(want *int64, unit string) bool {
	scale := displayScale[got.Unit]
	var value *string
	if scale == 0 || (unit != "" && got.Unit != unit) || json.Unmarshal(got.Value, &value) != nil {
		return false
	}
	if want == nil || value == nil {
		return want == nil && value == nil
	}
	if !displayDecimal.MatchString(*value) {
		return false
	}
	actual, ok := new(big.Rat).SetString(*value)
	expected := big.NewRat(*want, scale)
	return ok && actual.FloatString(12) == expected.FloatString(12)
}
