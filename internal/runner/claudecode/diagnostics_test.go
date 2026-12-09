package claudecode

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// shown and byForm are the redaction every real-CLI test file of the repo
// prints a session's, the CLI's, or an account's folder's text through,
// testutil's own, which TestTheRealCLITestsPrintASessionsTextByItsForm holds.
var shown, byForm = testutil.Shown, testutil.ByForm

// printMethods are the methods of testing.TB that print what they are given,
// Attr's value among them; Run prints its name.
var printMethods = []string{"Log", "Logf", "Error", "Errorf", "Fatal", "Fatalf", "Skip", "Skipf", "Attr"}

// gates are the variables a test reads before it starts the real CLI.
var gates = []string{"SAASY_RUNNER_TEST", "SAASY_WALK_TEST"}

// pkg is one package as the check reads it: its files, parsed with the
// parser's object resolution, so that each name is judged by its
// declaration, and what its files declare at their top.
type pkg struct {
	fset     *token.FileSet
	files    map[string]*ast.File
	top      map[any]bool
	names    map[string]bool
	consts   map[string]string // a string constant's value, "" for another
	vars     map[string]value
	helpers  map[string]helper // a method's name after a dot
	gating   map[string]bool   // helpers that read a gate (reads)
	printing map[string]bool   // helpers that print anything raw (rawPrints)
}

// value is a variable's value and the file that declares it.
type value struct {
	expr ast.Expr
	file *ast.File
}

// helper is a function of the package's test files, the file that declares
// it, and the types of its parameters, one for each.
type helper struct {
	fn     *ast.FuncDecl
	file   *ast.File
	params []ast.Expr
}

// parsePackages parses each Go file of srcs, named by its path, into its
// package (newPkg), by the package's name.
func parsePackages(srcs map[string][]byte) (map[string]*pkg, error) {
	fset := token.NewFileSet()
	byName := map[string]map[string]*ast.File{}
	for path, src := range srcs {
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return nil, err
		}
		if byName[f.Name.Name] == nil {
			byName[f.Name.Name] = map[string]*ast.File{}
		}
		byName[f.Name.Name][path] = f
	}
	pkgs := map[string]*pkg{}
	for name, files := range byName {
		pkgs[name] = newPkg(fset, files)
	}
	return pkgs, nil
}

// newPkg is the package of files, its helpers' gates and prints found to the
// last helper that calls another.
func newPkg(fset *token.FileSet, files map[string]*ast.File) *pkg {
	p := &pkg{fset: fset, files: files, top: map[any]bool{}, names: map[string]bool{}, consts: map[string]string{}, vars: map[string]value{}, helpers: map[string]helper{}, gating: map[string]bool{}, printing: map[string]bool{}}
	for path, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				p.top[fn] = true
				key := fn.Name.Name
				if fn.Recv != nil {
					key = "." + key
				} else {
					p.names[key] = true
				}
				h := helper{fn: fn, file: f}
				for _, field := range fn.Type.Params.List {
					for range max(1, len(field.Names)) {
						h.params = append(h.params, field.Type)
					}
				}
				if strings.HasSuffix(path, "_test.go") {
					p.helpers[key] = h
				}
				continue
			}
			g := d.(*ast.GenDecl)
			for _, spec := range g.Specs {
				p.top[spec] = true
				if ts, ok := spec.(*ast.TypeSpec); ok {
					p.names[ts.Name.Name] = true
				}
				vs, ok := spec.(*ast.ValueSpec)
				for i := 0; ok && i < len(vs.Names); i++ {
					name := vs.Names[i].Name
					p.names[name] = true
					var expr ast.Expr
					if i < len(vs.Values) {
						expr = vs.Values[i]
					}
					if g.Tok == token.VAR {
						p.vars[name] = value{expr, f}
					} else {
						p.consts[name] = ""
						if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							p.consts[name], _ = strconv.Unquote(lit.Value)
						}
					}
				}
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for key, h := range p.helpers {
			if !p.gating[key] && p.reads(h.file, h.fn) {
				p.gating[key], changed = true, true
			}
			if !p.printing[key] && len(p.rawPrints(h.file, h.fn)) > 0 {
				p.printing[key], changed = true, true
			}
		}
	}
	return p
}

// global reports whether id names what the package declares at its top or a
// predeclared name, and no name of a function's own, which hides those.
func (p *pkg) global(id *ast.Ident) bool { return id.Obj == nil || p.top[id.Obj.Decl] }

// builtin reports whether e is the predeclared function name.
func (p *pkg) builtin(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name && id.Obj == nil && !p.names[name]
}

// imports reports whether e is the name under which f imports path, or,
// with path "", any package f imports.
func (p *pkg) imports(f *ast.File, e ast.Expr, path string) bool {
	id, ok := e.(*ast.Ident)
	if !ok || id.Obj != nil || p.names[id.Name] {
		return false
	}
	for _, imp := range f.Imports {
		got, _ := strconv.Unquote(imp.Path.Value)
		name := filepath.Base(got)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == id.Name && (path == "" || got == path) {
			return true
		}
	}
	return false
}

// reads reports whether node reads a gate, by os.Getenv or os.LookupEnv of a
// literal or a constant of the package, or calls a helper that does.
func (p *pkg) reads(f *ast.File, node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				found = found || p.global(fn) && p.gating[fn.Name]
			case *ast.SelectorExpr:
				found = found || p.imports(f, fn.X, "os") && (fn.Sel.Name == "Getenv" || fn.Sel.Name == "LookupEnv") && len(call.Args) == 1 && slices.Contains(gates, p.text(call.Args[0]))
			}
		}
		return !found
	})
	return found
}

// text is a string literal's value, or a string constant's of the package.
func (p *pkg) text(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		s, _ := strconv.Unquote(e.Value)
		return s
	case *ast.Ident:
		if p.global(e) {
			return p.consts[e.Name]
		}
	}
	return ""
}

// printed is what call prints of its arguments, and whether it prints: a
// print method of testing.TB called on anything but a package
// (printMethods), Run's name, fmt's Print and Fprint functions, log's and
// slog's, print, println, and panic, and a helper of the package's test
// files that prints anything raw, all of its arguments but a testing type's.
func (p *pkg) printed(f *ast.File, call *ast.CallExpr) ([]ast.Expr, bool) {
	key := ""
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		if p.builtin(fn, "print") || p.builtin(fn, "println") || p.builtin(fn, "panic") {
			return call.Args, true
		}
		if p.global(fn) {
			key = fn.Name
		}
	case *ast.SelectorExpr:
		switch name := fn.Sel.Name; {
		case p.imports(f, fn.X, "fmt") && strings.HasPrefix(name, "Fprint"):
			return call.Args[min(1, len(call.Args)):], true
		case p.imports(f, fn.X, "fmt") && strings.HasPrefix(name, "Print"), p.imports(f, fn.X, "log"), p.imports(f, fn.X, "log/slog"):
			return call.Args, true
		case p.imports(f, fn.X, ""):
			return nil, false
		case slices.Contains(printMethods, name):
			return call.Args, true
		case name == "Run" && len(call.Args) == 2:
			if _, ok := call.Args[1].(*ast.FuncLit); ok {
				return call.Args[:1], true
			}
		}
		key = "." + fn.Sel.Name
	}
	h, ok := p.helpers[key]
	if !ok || !p.printing[key] {
		return nil, false
	}
	var handed []ast.Expr
	for i, arg := range call.Args {
		t := ast.Expr(nil)
		if i < len(h.params) {
			t = h.params[i]
		}
		if star, ok := t.(*ast.StarExpr); ok {
			t = star.X
		}
		if sel, ok := t.(*ast.SelectorExpr); !ok || !p.imports(h.file, sel.X, "testing") {
			handed = append(handed, arg)
		}
	}
	return handed, true
}

// formed reports whether arg prints nothing a session can choose: a literal,
// a constant of the package, a call of len or cap, or a call of the shared
// redaction, testutil's Shown or ByForm, directly or through a variable of
// the package that is one, each judged by its declaration.
func (p *pkg) formed(f *ast.File, arg ast.Expr) bool {
	switch a := arg.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		_, ok := p.consts[a.Name]
		return ok && p.global(a)
	case *ast.ParenExpr:
		return p.formed(f, a.X)
	case *ast.BinaryExpr:
		return p.formed(f, a.X) && p.formed(f, a.Y)
	case *ast.CallExpr:
		fn, in := a.Fun, f
		if id, ok := fn.(*ast.Ident); ok && p.global(id) && p.vars[id.Name].expr != nil {
			fn, in = p.vars[id.Name].expr, p.vars[id.Name].file
		}
		sel, ok := fn.(*ast.SelectorExpr)
		return ok && (sel.Sel.Name == "Shown" || sel.Sel.Name == "ByForm") && p.imports(in, sel.X, "github.com/saasyville/saasy-cli/internal/testutil") ||
			p.builtin(a.Fun, "len") || p.builtin(a.Fun, "cap")
	}
	return false
}

// rawPrints lists, by position, each argument a print in node prints as it
// is (printed, formed), and each print used as a value, whose arguments
// cannot be judged.
func (p *pkg) rawPrints(f *ast.File, node ast.Node) []string {
	called := map[ast.Expr]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			called[call.Fun] = true
		}
		return true
	})
	var found []string
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			args, _ := p.printed(f, n)
			for _, arg := range args {
				if !p.formed(f, arg) {
					found = append(found, p.fset.Position(arg.Pos()).String()+": an argument printed as it is")
				}
			}
		case *ast.SelectorExpr:
			if _, prints := p.printed(f, &ast.CallExpr{Fun: n}); prints && !called[n] {
				found = append(found, p.fset.Position(n.Pos()).String()+": a print used as a value")
			}
		}
		return true
	})
	return found
}

// realFile is a real-CLI test file and its package.
type realFile struct {
	p *pkg
	f *ast.File
}

// realCLIFiles are the repo's test files that start the real CLI, by their
// paths from the module's root: each reads a gate, or calls a helper of its
// package that does (reads). Only a folder one of whose test files names a
// gate is parsed.
func realCLIFiles(t *testing.T) map[string]realFile {
	t.Helper()
	root := filepath.Join("..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	found := map[string]realFile{}
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		switch {
		case err != nil || !d.IsDir():
			return err
		case dir != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")):
			return filepath.SkipDir
		}
		entries, err := os.ReadDir(dir)
		srcs, gated := map[string][]byte{}, false
		for _, e := range entries {
			if err != nil || e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			src, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			srcs[filepath.Join(dir, e.Name())], err = src, rerr
			gated = gated || strings.HasSuffix(e.Name(), "_test.go") && slices.ContainsFunc(gates, func(g string) bool { return bytes.Contains(src, []byte(g)) })
		}
		if err != nil || !gated {
			return err
		}
		pkgs, err := parsePackages(srcs)
		for _, p := range pkgs {
			for path, f := range p.files {
				if rel, rerr := filepath.Rel(root, path); strings.HasSuffix(path, "_test.go") && p.reads(f, f) && rerr == nil {
					found[filepath.ToSlash(rel)] = realFile{p, f}
				}
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Every diagnostic of the repo's real-CLI test files prints what a session,
// the CLI, or an account's folder can choose by its form alone, so that a raw
// print added later fails here: whatever a print of testing.TB, fmt, log, or
// the language, or a helper of the package's test files that prints anything
// raw, is handed is a literal, a constant, a number's len or cap, or a text
// through the shared redaction, testutil's, each name judged by its
// declaration, and no print is used as a value. The files are every test file
// of the repo that reads SAASY_RUNNER_TEST or SAASY_WALK_TEST, or calls a
// helper of its package that does, held by their count and their names. The
// control rows hold the rule to each form, a raw one failing and a formed one
// passing, and the files' finding to a gate read in the file or in a helper.
func TestTheRealCLITestsPrintASessionsTextByItsForm(t *testing.T) {
	var names []string
	for path, r := range realCLIFiles(t) {
		names = append(names, path)
		for _, at := range r.p.rawPrints(r.f, r.f) {
			t.Errorf("%s, not through testutil.Shown or testutil.ByForm", at)
		}
	}
	slices.Sort(names)
	want := []string{"internal/pin/untested_integration_test.go", "internal/runner/claudecode/loadproof_real_test.go", "internal/runner/claudecode/real_probe_test.go",
		"internal/runner/claudecode/real_protected_test.go", "internal/runner/claudecode/real_subscription_test.go", "internal/runner/claudecode/real_test.go",
		"internal/runner/claudecode/skills_probe_test.go", "internal/templates/walk_test.go"}
	if !slices.Equal(names, want) {
		t.Errorf("%d real-CLI test files found, %q; want %d, %q", len(names), names, len(want), want)
	}

	// control is the package of a file of a test function with body, beside a
	// file of helpers, and the first file.
	control := func(body string) (*pkg, *ast.File) {
		t.Helper()
		pkgs, err := parsePackages(map[string][]byte{
			"helpers_test.go": []byte("package claudecode\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"github.com/saasyville/saasy-cli/internal/testutil\"\n)\n\nconst loadedFile = \"settings-loaded\"\n\nvar shown, byForm = testutil.Shown, testutil.ByForm\n\n" +
				"func gate(t *testing.T) { _ = os.Getenv(\"SAASY_RUNNER_TEST\") }\n\nfunc say(t *testing.T, s string) { t.Log(s) }\n\nfunc tell(t *testing.T, s string) { t.Log(byForm(s)) }\n"),
			"row_test.go": []byte("package claudecode\n\nimport (\n\t\"fmt\"\n\t\"log\"\n\t\"os\"\n\t\"strings\"\n\t\"testing\"\n\n\t\"github.com/saasyville/saasy-cli/internal/testutil\"\n)\n\nfunc f(t *testing.T, s, name string, err error) {\n\t" + body + "\n}\n"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return pkgs["claudecode"], pkgs["claudecode"].files["row_test.go"]
	}
	for _, row := range []struct {
		body string
		raw  int
	}{
		{`t.Fatal(err)`, 1},
		{`t.Errorf("the path %s and %d turns", name, len(s))`, 1},
		{`d.t.Skipf("%v", err)`, 1},
		{`t.Fatal(shown("%v", err))`, 0},
		{`t.Errorf("%s: %d of %d", byForm(name), len(s), cap([]int{}))`, 0},
		{`t.Logf(loadedFile + " is " + "there")`, 0},
		{`t.Error()`, 0},
		{`_ = fmt.Errorf("%v", err)`, 0},
		{"emit := t.Logf\n\temit(\"%s\", s)", 1},
		{"emit := t.Name\n\t_ = emit()", 0},
		{`fmt.Println(s)`, 1},
		{`fmt.Printf("%s", byForm(s))`, 0},
		{`fmt.Fprintf(os.Stderr, "%s", s)`, 1},
		{`fmt.Fprintln(t.Output(), s)`, 1},
		{`fmt.Fprintln(t.Output(), shown("%s", s))`, 0},
		{`log.Printf("%s", s)`, 1},
		{`log.Print(byForm(s))`, 0},
		{`println(s)`, 1},
		{`panic(err)`, 1},
		{`panic("unreachable")`, 0},
		{`t.Attr("key", s)`, 1},
		{`t.Attr("key", byForm(s))`, 0},
		{`t.Run(name, func(t *testing.T) {})`, 1},
		{`t.Run(byForm(name), func(t *testing.T) {})`, 0},
		{"loadedFile := s\n\tt.Log(loadedFile)", 1},
		{"shown := fmt.Sprintf\n\tt.Log(shown(\"%s\", s))", 1},
		{"byForm := strings.TrimSpace\n\tt.Log(byForm(s))", 1},
		{"len := func(s string) string { return s }\n\tt.Log(len(s))", 1},
		{"cap := func(s string) string { return s }\n\tt.Log(cap(s))", 1},
		{`t.Log(testutil.ByForm(s))`, 0},
		{"testutil := struct{ ByForm func(string) string }{strings.TrimSpace}\n\tt.Log(testutil.ByForm(s))", 1},
		{`say(t, s)`, 1},
		{`say(t, "a literal")`, 0},
		{`tell(t, s)`, 0},
	} {
		p, f := control(row.body)
		if got := p.rawPrints(f, f); len(got) != row.raw {
			t.Errorf("%s: %d raw prints found, want %d: %v", row.body, len(got), row.raw, got)
		}
	}
	for body, starts := range map[string]bool{`gate(t)`: true, `_ = os.Getenv("SAASY_WALK_TEST")`: true, `_ = os.Getenv("HOME")`: false} {
		if p, f := control(body); p.reads(f, f) != starts {
			t.Errorf("%s: taken as starting the real CLI: %v", body, !starts)
		}
	}
}
