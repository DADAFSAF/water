package semantic

import (
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
)

func TestPropertyDeclaration(t *testing.T) {
	p := Property{Name: "id", Type: model.Scalar{Kind: model.Integer, Code: "id"}}
	for _, rule := range []model.Mutability{model.Unspecified, model.Fixed, model.Mutable} {
		p.Mutability = rule
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, rule := range []model.Mutability{model.Identity, "typo"} {
		p.Mutability = rule
		if p.Validate() == nil {
			t.Fatalf("accepted %s", rule)
		}
	}
	p.Mutability = model.Identity
	p.Type.Identifier = true
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}
