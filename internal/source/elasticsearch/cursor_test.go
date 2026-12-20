package elasticsearch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestCursorVisibilityPolicy(t *testing.T) {
	reader := Reader{endpoint: "registered", project: "P"}
	for _, refresh := range []bool{false, true} {
		q := source.Query{ObjectID: "R", StartUS: 0, EndUS: 10, AsOfUS: 11, Limit: 2, RefreshVisibility: refresh}
		token, err := json.Marshal(cursor{Scope: reader.scope(q), Key: sortKey{Time: 2, ID: "key"}})
		if err != nil {
			t.Fatal(err)
		}
		q.Cursor = base64.RawURLEncoding.EncodeToString(token)
		q.AsOfUS++
		if _, err = reader.cursor(q); (err == nil) != refresh {
			t.Fatal(refresh, err)
		}
		q.ObjectID = "different"
		if _, err = reader.cursor(q); !errors.Is(err, source.ErrInvalidCursor) {
			t.Fatal("cursor accepted another object", err)
		}
	}
}
