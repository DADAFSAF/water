package source

// FieldDrift describes a broken dependency without returning SQL or source rows.
type FieldDrift struct {
	Dataset  string `json:"dataset"`
	Metric   string `json:"metric"`
	Field    string `json:"field"`
	Column   string `json:"column"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

// Error omits physical names and values from generic diagnostics.
func (d *FieldDrift) Error() string { return "source field does not match binding" }

// MissingField describes an absent or unusable required wire value.
func MissingField(name, expected string) error {
	return &FieldDrift{Field: name, Column: name, Expected: expected, Actual: "missing_or_invalid"}
}
