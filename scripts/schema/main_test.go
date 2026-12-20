package main

import (
	"bytes"
	"os"
	"testing"
)

func TestStandaloneSchemaMatchesMigrations(t *testing.T) {
	want, err := render(os.DirFS("../../migrations"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../sql/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("run go run ./scripts/schema from the repository root and include sql/schema.sql")
	}
}
