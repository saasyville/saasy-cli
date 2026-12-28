package cli

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

const (
	modulePath = "github.com/saasyville/saasy-cli"
	formPath   = modulePath + "/internal/cli"
)

var codeForm = regexp.MustCompile(`^[a-z]+(-[a-z]+)+$`)

type givenCode struct{ code, name, at string }

func TestEveryErrorCodeIsOnTheOneListAndNamesOneCause(t *testing.T) {
	var fset *token.FileSet
	files := map[string]*ast.File{}
	if err := testutil.ScanSources(testutil.ModuleRoot(t), func(set *token.FileSet, rel string, f *ast.File) {
		fset, files[rel] = set, f
	}); err != nil {
		t.Fatal(err)
	}
	given, wrong := codesGiven(fset, files)
	if len(given) == 0 {
		t.Fatal("no code was found, so this test reads nothing")
	}
	for _, why := range append(wrong, codesWrong(given, errorCodes)...) {
		t.Error(why)
	}
}

func TestAnErrorCodeOffTheListOrGivenTwiceIsFound(t *testing.T) {
	const (
		form = `package cli
type ErrorCode string
type codeRow struct { Code ErrorCode }
type CodedError struct { Code ErrorCode }
func WithHint(code ErrorCode, message error, join, hint string) *CodedError { return nil }
func ExitWith(status int, general ErrorCode, err error) error { return nil }
`
		imports = `; import "` + formPath + `"; import "` + modulePath + `/internal/a"; import "cmp"; import "errors"; import "example.com/gone"` + "\n"
		good    = "package a; import \"" + formPath + "\"\nconst Busy cli.ErrorCode = \"repository-busy\"\nvar busy = cli.CodedError{Code: Busy}\n"
		inPlace = "internal/b/b.go:2 writes a code in place"
	)
	list := []codeRow{{Code: "repository-busy"}}
	alone := map[string]string{"internal/a/a.go": good}
	with := func(src string) map[string]string {
		return map[string]string{"internal/a/a.go": good, "internal/b/b.go": "package b" + imports + src + "\n"}
	}
	for _, row := range []struct {
		name  string
		files map[string]string
		list  []codeRow
		want  []string
	}{
		{"a code on the list", alone, list, nil},
		{"an unused row marked", alone, append(slices.Clone(list), codeRow{Code: "old-cause", Unused: true}), nil},
		{"the form's own package", map[string]string{"internal/cli/a.go": "package cli\nconst busy ErrorCode = \"repository-busy\"\nvar e = CodedError{Code: busy}\n"}, list, nil},
		{"the list itself", map[string]string{"internal/a/a.go": good, "internal/cli/a.go": "package cli\nvar errorCodes = []codeRow{{Code: \"repository-busy\"}}\n"}, list, nil},
		{"another type of that name", with("type ErrorCode string\nconst other ErrorCode = \"Not One\""), list, nil},
		{"a field of that name and another type", with("type exit struct{ Code string }\nvar e = exit{Code: \"another-form\"}"), list, nil},
		{"a constant used", with("var e = cli.CodedError{Code: a.Busy}"), list, nil},
		{"a constant that converts its text", with("const Idle = cli.ErrorCode(\"builder-idle\")\nvar e = cli.CodedError{Code: Idle}"), append(slices.Clone(list), codeRow{Code: "builder-idle"}), nil},
		{"a converting constant off the list", with("const Idle = cli.ErrorCode(\"builder-idle\")\nvar e = cli.CodedError{Code: Idle}"), list, []string{"builder-idle is on no row"}},
		{"a code off the list", alone, nil, []string{"repository-busy is on no row"}},
		{"a row in no code", alone, append(slices.Clone(list), codeRow{Code: "old-cause"}), []string{"old-cause is in no code"}},
		{"a row marked and still used", alone, []codeRow{{Code: "repository-busy", Unused: true}}, []string{"repository-busy is marked"}},
		{"a constant that nothing uses", with("const Idle cli.ErrorCode = \"builder-idle\""), append(slices.Clone(list), codeRow{Code: "builder-idle"}), []string{"nothing uses Idle"}},
		{"two features' one code", map[string]string{"internal/a/a.go": good, "internal/b/b.go": strings.ReplaceAll(good, "package a", "package b")}, list, []string{"repository-busy is given by"}},
		{"a value left out, which is the one above", with("const (\n\tIdle cli.ErrorCode = \"builder-idle\"\n\tAsleep\n)\nvar e = []cli.ErrorCode{Idle, Asleep}"), append(slices.Clone(list), codeRow{Code: "builder-idle"}), []string{"builder-idle is given by"}},
		{"one code on two rows", alone, append(slices.Clone(list), list...), []string{"repository-busy has 2 rows"}},
		{"one word", map[string]string{"internal/a/a.go": strings.ReplaceAll(good, "repository-busy", "going")}, []codeRow{{Code: "going"}}, []string{"going is not lowercase words"}},
		{"capitals and spaces", map[string]string{"internal/a/a.go": strings.ReplaceAll(good, "repository-busy", "Repository busy")}, []codeRow{{Code: "Repository busy"}}, []string{"Repository busy is not lowercase words"}},
		{"an unused row's form", alone, append(slices.Clone(list), codeRow{Code: "old_cause", Unused: true}), []string{"old_cause is not lowercase words"}},
		{"a code in a value", with("var e = cli.CodedError{Code: \"written-here\"}"), list, []string{inPlace}},
		{"a code converted", with("var e = f(cli.ErrorCode(\"written-here\"))"), list, []string{inPlace}},
		{"a code converted while the program runs", with("func f(text string) error { return cli.WithHint(cli.ErrorCode(text), nil, \"\", \"\") }"), list, []string{inPlace}},
		{"a code handed to a constructor", with("var e = cli.WithHint(\"written-here\", errors.New(\"no\"), \": \", \"mend it\")"), list, []string{inPlace}},
		{"a code beside an error of a package that is not read", with("var e = cli.WithHint(\"written-here\", gone.Err(), \": \", \"mend it\")"), list, []string{inPlace}},
		{"a general code handed to an exit", with("var e = cli.ExitWith(2, \"written-here\", errors.New(\"no\"))"), list, []string{inPlace}},
		{"no code handed to a constructor", with("var e = cli.WithHint(\"\", errors.New(\"no\"), \": \", \"mend it\")"), list, nil},
		{"a code handed to a local helper", with("func f() { says := func(code cli.ErrorCode, text string) {}; says(\"written-here\", \"no\") }"), list, []string{inPlace}},
		{"a code handed to a generic function", with("var e = cli.CodedError{Code: cmp.Or(a.Busy, \"written-here\")}"), list, []string{inPlace}},
		{"a text returned as a code", with("func f() (cli.ErrorCode, error) { return \"written-here\", errors.New(\"no\") }"), list, []string{inPlace}},
		{"a map's value", with("var codes = map[string]cli.ErrorCode{\"busy\": \"written-here\"}"), list, []string{inPlace}},
		{"a field assigned", with("func f(e *cli.CodedError) { e.Code = \"written-here\" }"), list, []string{inPlace}},
		{"a constant with no type of its own", with("var e = cli.CodedError{Code: busy}\nconst busy = \"written-here\""), list, []string{inPlace}},
		{"the form's package under another name", map[string]string{"internal/a/a.go": good, "internal/b/b.go": "package b; import form \"" + formPath + "\"\nvar e = form.CodedError{Code: \"written-here\"}\n"}, list, []string{inPlace}},
		{"a variable", with("var code cli.ErrorCode = \"written-here\""), list, []string{inPlace}},
		{"a constant built from parts", with("const code cli.ErrorCode = \"written\" + \"-here\"\nvar e = cli.CodedError{Code: code}"), list, []string{inPlace}},
	} {
		fset, files := token.NewFileSet(), map[string]*ast.File{}
		srcs := maps.Clone(row.files)
		srcs["internal/cli/form.go"] = form
		for name, src := range srcs {
			file, err := parser.ParseFile(fset, name, src, 0)
			if err != nil {
				t.Fatalf("%s: %v", row.name, err)
			}
			files[name] = file
		}
		given, got := codesGiven(fset, files)
		got = append(got, codesWrong(given, row.list)...)
		if len(got) != len(row.want) {
			t.Errorf("%s: %q, want %q", row.name, got, row.want)
			continue
		}
		for i, want := range row.want {
			if !strings.Contains(got[i], want) {
				t.Errorf("%s: %q lacks %q", row.name, got[i], want)
			}
		}
	}
}

// moduleTypes passes over what does not type-check: other modules' packages
// are not read, and two platforms' files declare one name twice.
type moduleTypes struct {
	fset  *token.FileSet
	dirs  map[string][]*ast.File
	found map[string]*types.Package
	info  *types.Info
}

func (m *moduleTypes) Import(name string) (*types.Package, error) {
	if p := m.found[name]; p != nil {
		return p, nil
	}
	files, info := m.dirs[strings.TrimPrefix(name, modulePath+"/")], m.info
	if files == nil {
		var err error
		if files, err = m.standard(name); err != nil {
			return nil, err
		}
		info = nil
	}
	conf := types.Config{Importer: m, Error: func(error) {}, IgnoreFuncBodies: info == nil}
	p, _ := conf.Check(name, m.fset, files, info)
	// The checker imports no package that is left incomplete, as one with an
	// error is.
	p.MarkComplete()
	m.found[name] = p
	return p, nil
}

// standard is read from Go's own sources, because a generic function of it
// gives a text the type of the arguments beside it.
func (m *moduleTypes) standard(name string) ([]*ast.File, error) {
	if first, _, _ := strings.Cut(name, "/"); strings.Contains(first, ".") {
		return nil, fmt.Errorf("%s is another module's", name)
	}
	ctx := build.Default
	ctx.CgoEnabled = false
	p, err := ctx.Import(name, "", 0)
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, file := range p.GoFiles {
		f, err := parser.ParseFile(m.fset, filepath.Join(p.Dir, file), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// codesGiven goes by the type that each constant text ends up with, however
// it gets there.
func codesGiven(fset *token.FileSet, files map[string]*ast.File) (given []givenCode, wrong []string) {
	m := &moduleTypes{fset: fset, dirs: map[string][]*ast.File{}, found: map[string]*types.Package{},
		info: &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}}
	paths := slices.Sorted(maps.Keys(files))
	for _, name := range paths {
		dir := path.Dir(name)
		m.dirs[dir] = append(m.dirs[dir], files[name])
		if other := m.dirs[dir][0].Name.Name; files[name].Name.Name != other {
			wrong = append(wrong, fmt.Sprintf("%s is not read: it is of package %s, in the folder of %s", name, files[name].Name.Name, other))
		}
	}
	for dir := range m.dirs {
		if _, err := m.Import(modulePath + "/" + dir); err != nil {
			return nil, append(wrong, err.Error())
		}
	}
	form := m.found[formPath].Scope()
	code, listRow := form.Lookup("ErrorCode").Type(), form.Lookup("codeRow").Type()
	isCode := func(t types.Type) bool { return t != nil && types.Identical(t, code) }
	isConst := func(e ast.Expr) bool {
		id, ok := ast.Unparen(e).(*ast.Ident)
		if sel, qualified := ast.Unparen(e).(*ast.SelectorExpr); qualified {
			id, ok = sel.Sel, true
		}
		if !ok {
			return false
		}
		c, ok := m.info.Uses[id].(*types.Const)
		return ok && isCode(c.Type())
	}
	used := map[types.Object]bool{}
	for _, o := range m.info.Uses {
		used[o] = true
	}

	for _, name := range paths {
		at := func(n ast.Node) string { return fmt.Sprintf("%s:%d", name, fset.Position(n.Pos()).Line) }
		declared := map[ast.Expr]bool{}
		ast.Inspect(files[name], func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, id := range n.Names {
					c, ok := m.info.Defs[id].(*types.Const)
					if !ok || !isCode(c.Type()) {
						continue
					}
					if !used[c] {
						wrong = append(wrong, fmt.Sprintf("nothing uses %s at %s: take the constant out, or have the refusal it names give it", id.Name, at(id)))
					}
					// A constant with no value has the one above it.
					whole := len(n.Values) == 0
					if !whole {
						text := n.Values[i]
						if call, ok := text.(*ast.CallExpr); ok && m.info.Types[call.Fun].IsType() {
							text = call.Args[0]
						}
						_, whole = text.(*ast.BasicLit)
						// The checker gives the text inside a conversion the code's
						// type too.
						declared[n.Values[i]], declared[text] = whole, whole
					}
					if whole {
						given = append(given, givenCode{constant.StringVal(c.Val()), id.Name, at(id)})
					}
				}
			case *ast.CompositeLit:
				if t := m.info.TypeOf(n); t != nil && types.Identical(t, listRow) {
					return false
				}
			case ast.Expr:
				tv := m.info.Types[n]
				if !isCode(tv.Type) || tv.IsType() || declared[n] {
					return true
				}
				if tv.Value == nil {
					call, ok := n.(*ast.CallExpr)
					if !ok || !m.info.Types[call.Fun].IsType() || isCode(m.info.TypeOf(call.Args[0])) {
						return true
					}
				} else if constant.StringVal(tv.Value) == "" || isConst(n) {
					return true
				}
				wrong = append(wrong, at(n)+" writes a code in place: give it a constant beside its feature, of cli's type for a code, and a row in the list of them")
				return false
			}
			return true
		})
	}
	return given, wrong
}

func codesWrong(given []givenCode, list []codeRow) (wrong []string) {
	rows, unused, by := map[string]int{}, map[string]bool{}, map[string][]givenCode{}
	for _, r := range list {
		rows[string(r.Code)]++
		unused[string(r.Code)] = r.Unused
	}
	for _, g := range given {
		by[g.code] = append(by[g.code], g)
	}
	all := slices.Collect(maps.Keys(rows))
	for code := range by {
		if rows[code] == 0 {
			all = append(all, code)
		}
	}
	slices.Sort(all)
	for _, code := range all {
		var at []string
		for _, g := range by[code] {
			at = append(at, g.name+" at "+g.at)
		}
		where := strings.Join(at, " and ")
		switch {
		case !codeForm.MatchString(code):
			wrong = append(wrong, fmt.Sprintf("%s is not lowercase words joined by hyphens, two or more, which name a cause that stands alone (%s)", code, where))
		case rows[code] == 0:
			wrong = append(wrong, fmt.Sprintf("%s is on no row of the list of codes: add one for %s", code, where))
		case rows[code] > 1:
			wrong = append(wrong, fmt.Sprintf("%s has %d rows in the list of codes: keep one", code, rows[code]))
		case len(at) > 1:
			wrong = append(wrong, fmt.Sprintf("%s is given by %s: a code names one cause, so have one of them use the other's constant, or name its own cause", code, where))
		case len(at) == 0 && !unused[code]:
			wrong = append(wrong, code+" is in no code: a code once released keeps its row, marked as unused")
		case len(at) > 0 && unused[code]:
			wrong = append(wrong, fmt.Sprintf("%s is marked as unused, and %s gives it", code, where))
		}
	}
	return wrong
}
