package model

// Mutability describes the property of a subject, independently of record revisions.
type Mutability string

// An unspecified property can be observed without inferring stability or changes.
const (
	Unspecified Mutability = ""
	Identity    Mutability = "identity"
	Fixed       Mutability = "fixed"
	Mutable     Mutability = "mutable"
)
