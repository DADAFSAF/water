package model

import (
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind is the physical representation behind a declared type code.
type Kind string

// Scalar representations accepted by Water.
const (
	Boolean  Kind = "boolean"
	Integer  Kind = "integer"
	Decimal  Kind = "decimal"
	Text     Kind = "text"
	Date     Kind = "date"
	Instant  Kind = "instant"
	Duration Kind = "duration"
)

// Scalar declares a stable type code, representation and target unit. Validate before use.
type Scalar struct {
	Code       string
	Kind       Kind
	Unit       string
	Identifier bool
}

// Gap explains why a value could not contribute to a calculation.
type Gap string

// The empty gap denotes a valid value, including zero, false or empty text.
const (
	NullValue     Gap = "null"
	WrongType     Gap = "wrong_type"
	InvalidFormat Gap = "invalid_format"
	MissingUnit   Gap = "missing_unit"
	WrongUnit     Gap = "wrong_unit"
)

// Validate checks a declaration once before processing its samples.
func (s Scalar) Validate() error {
	if strings.TrimSpace(s.Code) == "" || strings.TrimSpace(s.Unit) != s.Unit {
		return errors.New("invalid type code or unit")
	}
	switch s.Kind {
	case Duration:
		if durationScale(s.Unit) == 0 {
			return errors.New("invalid duration unit")
		}
	case Decimal, Integer:
	// Empty unit means a dimensionless quantity, never a default source unit.
	case Boolean, Text, Date, Instant:
		if s.Unit != "" {
			return errors.New("unexpected unit for non-quantity")
		}
	default:
		return errors.New("unknown scalar kind")
	}
	return nil
}

// Numeric reports whether a declaration can participate in arithmetic.
func (s Scalar) Numeric() bool {
	return !s.Identifier && (s.Kind == Integer || s.Kind == Decimal || s.Kind == Duration)
}

// AcceptsBoundUnit checks an optional fallback on a validated numeric declaration.
func (s Scalar) AcceptsBoundUnit(unit string) bool {
	return unit == "" || s.Numeric() && (unit == s.Unit || s.Kind == Duration && durationScale(unit) > 0)
}

func durationScale(unit string) int64 {
	switch unit {
	case "us":
		return 1
	case "ms":
		return 1000
	case "s":
		return 1000000
	case "min":
		return 60000000
	case "h":
		return 3600000000
	}
	return 0
}

var decimalSyntax = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?$`)

// Parse checks a value against a validated declaration. Only quantities return
// a number. The caller owns the exact result in the target unit.
func (s Scalar) Parse(v Value, boundUnit string) (*big.Rat, Gap) {
	if v.TypeCode != s.Code {
		return nil, WrongType
	}
	if v.Null {
		if v.Text != "" {
			return nil, InvalidFormat
		}
		return nil, NullValue
	}
	number, ok := parseText(s.Kind, v.Text)
	if !ok {
		return nil, InvalidFormat
	}
	unit := v.Unit
	if unit == "" {
		unit = boundUnit
	}
	return s.normalize(number, unit)
}

func parseText(kind Kind, text string) (*big.Rat, bool) {
	switch kind {
	case Integer, Instant:
		n, err := strconv.ParseInt(text, 10, 64)
		var number *big.Rat
		if kind == Integer && err == nil {
			number = new(big.Rat).SetInt64(n)
		}
		return number, err == nil
	case Decimal, Duration:
		// Exclude fractions, exponent expansion and non-finite representations.
		if decimalSyntax.MatchString(text) {
			return new(big.Rat).SetString(text)
		}
	case Date:
		_, err := time.Parse(time.DateOnly, text)
		return nil, err == nil
	case Boolean:
		return nil, text == "true" || text == "false"
	case Text:
		return nil, utf8.ValidString(text)
	}
	return nil, false
}

func (s Scalar) normalize(n *big.Rat, unit string) (*big.Rat, Gap) {
	if unit == s.Unit {
		return n, ""
	}
	if unit == "" {
		return nil, MissingUnit
	}
	if s.Kind != Duration || durationScale(unit) == 0 || durationScale(s.Unit) == 0 {
		return nil, WrongUnit
	}
	return n.Mul(n, big.NewRat(durationScale(unit), durationScale(s.Unit))), ""
}

// ElapsedUS subtracts signed Unix microseconds without overflowing int64.
// The result is a duration expressed in the specified unit.
func ElapsedUS(startUS, endUS int64, unit string) (*big.Rat, error) {
	scale := durationScale(unit)
	if scale == 0 {
		return nil, errors.New("invalid duration unit")
	}
	difference := new(big.Int).Sub(big.NewInt(endUS), big.NewInt(startUS))
	return new(big.Rat).SetFrac(difference, big.NewInt(scale)), nil
}

// ComparisonText normalizes validated values in the declared unit without changing identifier spelling.
func (s Scalar) ComparisonText(text string) string {
	if s.Identifier {
		return text
	}
	switch s.Kind {
	case Instant, Integer:
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return text
		}
		return strconv.FormatInt(n, 10)
	case Decimal, Duration:
		whole, fraction, _ := strings.Cut(strings.TrimLeft(text, "+-"), ".")
		whole = strings.TrimLeft(whole, "0")
		if whole == "" {
			whole = "0"
		}
		if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
			whole += "." + fraction
		}
		if strings.HasPrefix(text, "-") && whole != "0" {
			return "-" + whole
		}
		return whole
	}
	return text
}
