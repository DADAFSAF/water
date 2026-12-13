package main

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestCoreBoundary(t *testing.T) {
	for _, tc := range []struct {
		dep string
		ok  bool
	}{{core + "model", true}, {core + "metric", false}, {core + "analysis", false}, {"net/http", false}, {"database/sql", false}, {"github.com/DADAFSAF/water/internal/query", false}, {"time", true}} {
		if allowed("timeline", tc.dep) != tc.ok {
			t.Error(tc.dep)
		}
	}
}
func TestReadability(t *testing.T) {
	r := report{files: token.NewFileSet()}
	f, err := parser.ParseFile(r.files, "bad.go", "package demo; func MissingDoc(a,b,c,d,e,f,g int){if true{if true{if true{if true{if true{}}}}}}", parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	r.check("bad.go", f)
	if r.failures != 3 {
		t.Fatalf("want doc, parameter and depth errors, got %d", r.failures)
	}
}
