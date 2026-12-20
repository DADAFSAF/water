package semantic

import (
	"errors"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// Property binds a named scalar to its lifecycle rule. Validate before use.
type Property struct {
	Name       string
	Type       model.Scalar
	Mutability model.Mutability
}

// Validate rejects unknown rules and prevents identity properties from being summed.
func (p Property) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("missing property name")
	}
	if err := p.Type.Validate(); err != nil {
		return err
	}
	switch p.Mutability {
	case model.Identity:
		if !p.Type.Identifier {
			return errors.New("identity property requires an identifier type")
		}
	case model.Fixed, model.Mutable, model.Unspecified:
	default:
		return errors.New("unknown property mutability")
	}
	return nil
}
