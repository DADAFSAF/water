// Command check enforces Water's package boundaries and readability budget.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"

	"strconv"
	"strings"
)

const core = "github.com/DADAFSAF/water/internal/core/"

var layers = map[string]int{"model": 0, "temporal": 0, "semantic": 1, "observation": 1, "timeline": 2, "metric": 2, "hierarchy": 2, "analysis": 3}

type report struct {
	files    *token.FileSet
	failures int
}

func (r *report) issue(pos token.Pos, format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", r.files.Position(pos), fmt.Sprintf(format, args...))
	r.failures++
}

func main() {
	r := report{files: token.NewFileSet()}
	count, err := r.scan(os.DirFS("."))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Printf("checked %d Go files\n", count)
	if r.failures != 0 {
		os.Exit(1)
	}
}

// Stat the root through the filesystem so a Windows junction is traversed.
func (r *report) scan(root fs.FS) (int, error) {
	count := 0
	err := fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata") {
			return fs.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(r.files, path, data, parser.ParseComments)
		if err != nil {
			return err
		}
		r.check(path, f)
		count++
		return nil
	})
	if err == nil && count == 0 {
		return 0, fmt.Errorf("no Go files checked")
	}
	return count, err
}

func (r *report) check(path string, f *ast.File) {
	test := strings.HasSuffix(path, "_test.go")
	if strings.HasPrefix(path, "internal/core/") && !test {
		pkg := strings.Split(path, "/")[2]
		for _, spec := range f.Imports {
			dep, _ := strconv.Unquote(spec.Path.Value)
			if !allowed(pkg, dep) {
				r.issue(spec.Pos(), "core/%s cannot import %s", pkg, dep)
			}
		}
	}
	if ast.IsGenerated(f) {
		return
	}
	r.limit(f.Pos(), "GOM006 file lines", r.files.File(f.Pos()).LineCount(), 500)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				r.measure(d)
			}
			if !test && d.Name.IsExported() && d.Doc == nil {
				r.issue(d.Pos(), "GOS001 document %s", d.Name)
			}
		case *ast.GenDecl:
			if !test && d.Doc == nil {
				r.checkDocs(d)
			}
		}
	}
}

func allowed(pkg, dep string) bool {
	level, known := layers[pkg]
	if !known {
		return false
	}
	if strings.HasPrefix(dep, core) {
		lower, ok := layers[strings.TrimPrefix(dep, core)]
		return ok && lower < level
	}
	root, _, _ := strings.Cut(dep, "/")
	if strings.Contains(root, ".") {
		return pkg == "semantic" && dep == "gopkg.in/yaml.v3"
	}
	return root != "net" && root != "database" && root != "os" && root != "C"
}

func (r *report) checkDocs(d *ast.GenDecl) {
	for _, s := range d.Specs {
		switch v := s.(type) {
		case *ast.TypeSpec:
			if v.Doc == nil && v.Name.IsExported() {
				r.issue(v.Pos(), "GOS001 document %s", v.Name)
			}
		case *ast.ValueSpec:
			for _, name := range v.Names {
				if v.Doc == nil && name.IsExported() {
					r.issue(name.Pos(), "GOS001 document %s", name)
				}
			}
		}
	}
}

func (r *report) limit(pos token.Pos, rule string, n, max int) {
	if n > max {
		r.issue(pos, "%s: %d exceeds %d", rule, n, max)
	}
}

func (r *report) measure(d *ast.FuncDecl) {
	branches, returns, depth, maxDepth := 0, 0, 0, 0
	var stack []bool
	ast.Inspect(d.Body, func(node ast.Node) bool {
		if node == nil {
			last := len(stack) - 1
			if stack[last] {
				depth--
			}
			stack = stack[:last]
			return true
		}
		nested := false
		switch n := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			branches++
			nested = true
		case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			nested = true
		case *ast.CaseClause:
			if n.List != nil {
				branches++
			}
		case *ast.CommClause:
			if n.Comm != nil {
				branches++
			}
		case *ast.ReturnStmt:
			returns++
		}
		stack = append(stack, nested)
		if nested {
			depth++
			maxDepth = max(depth, maxDepth)
		}
		return true
	})
	lines := r.files.Position(d.Body.End()).Line - r.files.Position(d.Body.Pos()).Line + 1
	r.limit(d.Pos(), "GOM001 body lines", lines, 80)
	r.limit(d.Pos(), "GOM002 branches", branches, 12)
	r.limit(d.Pos(), "GOM003 parameters", d.Type.Params.NumFields(), 6)
	r.limit(d.Pos(), "GOM004 returns", returns, 6)
	r.limit(d.Pos(), "GOM005 nesting", maxDepth, 4)
}
