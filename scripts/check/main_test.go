package main

import (
	"go/parser"
	"go/token"
	"testing"
	"testing/fstest"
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

func TestRepositoryScan(t *testing.T) {
	r := report{files: token.NewFileSet()}
	files := fstest.MapFS{"testdata/bad.go": {Data: []byte("invalid")}}
	if _, err := r.scan(files); err == nil {
		t.Fatal("empty scan passed")
	}
	files["internal/core/hierarchy/check.go"] = &fstest.MapFile{Data: []byte("package hierarchy\nimport \"" + core + "observation\"")}
	if n, err := r.scan(files); err != nil || n != 1 || r.failures != 0 {
		t.Fatal(n, err, r.failures)
	}
	if !allowed("analysis", core+"hierarchy") || allowed("hierarchy", core+"metric") || allowed("metric", core+"hierarchy") {
		t.Fatal("hierarchy must be K2")
	}
}
