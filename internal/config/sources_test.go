package config

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var sourceTrees = []string{"internal", "cmd"}

// Read all platforms and build tags. Object resolution lets a scan follow
// local names without confusing two declarations that spell a name alike.
func scanSources(root string, visit func(*token.FileSet, string, *ast.File)) error {
	fset := token.NewFileSet()
	for _, top := range sourceTrees {
		start := filepath.Join(root, top)
		err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			unbuilt := strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".")
			if d.IsDir() {
				if path != start && (unbuilt || name == "testdata" || name == "vendor") {
					return fs.SkipDir
				}
				switch _, err := os.Stat(filepath.Join(path, "go.mod")); {
				case err == nil:
					return fs.SkipDir
				case !errors.Is(err, fs.ErrNotExist):
					return err
				}
				return nil
			}
			if unbuilt || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(fset, rel, src, 0)
			if err != nil {
				return err
			}
			visit(fset, rel, f)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

type declared struct {
	decl string
	node ast.Node
}

func topLevel(f *ast.File) []declared {
	var out []declared
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = receiver(d.Recv.List[0].Type) + "." + name
			}
			out = append(out, declared{name, d})
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec:
					out = append(out, declared{spec.Names[0].Name, spec})
				case *ast.TypeSpec:
					out = append(out, declared{spec.Name.Name, spec})
				}
			}
		}
	}
	return out
}

func receiver(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's folder")
		}
		dir = parent
	}
}
