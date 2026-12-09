package markdown

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// home is this package's folder, by its path from the module's top: the one
// place a regular expression may read Markdown's syntax.
const home = "internal/markdown"

// allowedPattern is a regular expression over Markdown's syntax outside this
// package that the scan lets stand: the file, by its path from the module's
// top, the top-level declaration it is compiled in (a function, a method as
// Type.Name, or the first name of a variable's line), why, and whether it
// lasts. One that lasts reads a vendor's syntax that shares Markdown's marks
// and no document's structure, and stays where it is; one that does not
// stands for now, a reading of a document still to move into this package.
type allowedPattern struct {
	file, decl, why string
	lasting         bool
}

var allowedPatterns = []allowedPattern{
	// Lasting: a vendor's syntax, never a document's structure.
	{"internal/skill/skill.go", "shellBlockRe", "the vendor's syntax for a shell command in a skill's text, refused wherever it stands, fenced or not: what is refused is never a document's structure", true},

	// Standing for now, each to move into this package: none.
}

// TestNoRegularExpressionReadsMarkdownOutsideItsPackage holds Markdown's
// reading to this package: no non-test Go file under the module's cmd/ and
// internal/ but this package's compiles a regular expression over
// Markdown's syntax, which reads a document otherwise than its renderer does
// (a heading in fenced code, a link in an HTML comment). It reads every such
// file, whatever its build constraint, skipping a testdata folder, a vendor
// folder, a nested module, and a folder or file whose name starts with _ or
// ., as Go does; a file that does not parse fails it, and so does reading
// none.
//
// A pattern is read where it is the first argument of a call to the regexp
// package's Compile, MustCompile, their POSIX forms, Match, MatchString, or
// MatchReader, the package's import aliased or not: a string literal, a
// package-level string constant of the file's package, or parts of those
// joined with +, another part standing for any text it may hold. It is
// parsed as Go's regexp parses it, and read for the kinds markdownKinds
// names. Not seen: a pattern kept in a variable, built by a function, or
// held by a constant of another package.
//
// Each such pattern let stand, lasting or for now, is in allowedPatterns
// with its reason, and an entry that matches nothing fails it, so the list
// stays the uses there are.
func TestNoRegularExpressionReadsMarkdownOutsideItsPackage(t *testing.T) {
	root := moduleRoot(t)
	found, read, err := scanPatterns(root, "cmd", "internal")
	if err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Fatalf("the scan read no Go file under %s's cmd/ and internal/, and proves nothing", root)
	}
	used := make([]bool, len(allowedPatterns))
	var refused []string
	for _, u := range found {
		i := slices.IndexFunc(allowedPatterns, func(a allowedPattern) bool { return a.file == u.file && a.decl == u.decl })
		if i >= 0 {
			used[i] = true
			continue
		}
		refused = append(refused, u.String())
	}
	if len(refused) > 0 {
		t.Errorf("%d regular expression(s) read Markdown's syntax outside %s: read the document through that package instead:\n%s", len(refused), home, strings.Join(refused, "\n"))
	}
	for i, a := range allowedPatterns {
		if !used[i] {
			t.Errorf("allowedPatterns lets %s's %s read Markdown by a pattern, and it reads it so no more: take the entry out", a.file, a.decl)
		}
	}
}

// goldmark is the parser's module, whose packages this package alone
// imports.
const goldmark = "github.com/yuin/goldmark"

// No Go file under the module's cmd/ and internal/ but this package's
// imports goldmark, test files and files of any build constraint among them:
// every reading of Markdown goes through this package.
func TestNoPackageButThisOneImportsGoldmark(t *testing.T) {
	root := moduleRoot(t)
	read, ours := 0, 0
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			read++
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				switch {
				case p != goldmark && !strings.HasPrefix(p, goldmark+"/"):
				case filepath.ToSlash(filepath.Dir(rel)) == home:
					ours++
				default:
					t.Errorf("%s imports %s: read Markdown through %s instead", rel, p, home)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if read == 0 || ours == 0 {
		t.Fatalf("the scan read %d Go file(s), %d import(s) of goldmark in %s, and proves nothing", read, ours, home)
	}
}

// The pattern of a skill's shell syntax is let stand as lasting, its reason
// saying it reads no document's structure; every entry says why it stands.
func TestTheShellSyntaxPatternIsMarkedLasting(t *testing.T) {
	i := slices.IndexFunc(allowedPatterns, func(a allowedPattern) bool { return a.file == "internal/skill/skill.go" && a.decl == "shellBlockRe" })
	if i < 0 || !allowedPatterns[i].lasting || !strings.Contains(allowedPatterns[i].why, "never a document's structure") {
		t.Errorf("the shell syntax's entry is not marked lasting with its reason: %+v", allowedPatterns)
	}
	for _, a := range allowedPatterns {
		if a.why == "" {
			t.Errorf("%s's %s stands with no reason", a.file, a.decl)
		}
	}
}

// The scan's own control: a pattern of each kind it refuses, in each form it
// reads, and patterns that are not Markdown's, which it passes.
func TestThePatternScanReadsEachKind(t *testing.T) {
	for _, c := range []struct {
		name, src string
		kinds     []string
	}{
		{"a heading", "var _ = regexp.MustCompile(`^(#{1,6})[ \\t]+(.*?)$`)", []string{"heading"}},
		{"a second-level heading", "var _ = regexp.MustCompile(`^##\\s`)", []string{"heading"}},
		{"a heading after spaces, at any line", "var _ = regexp.MustCompile(`(?m)^ {0,3}#+ `)", []string{"heading"}},
		{"a link", "var _ = regexp.MustCompile(`\\]\\(\\./([^/()\\s]+)/\\)`)", []string{"link"}},
		{"a table's opening pipe", "var _ = regexp.MustCompile(`^\\s*\\|`)", []string{"table"}},
		{"a table's closing pipe", "var _ = regexp.MustCompile(`:?-+:?\\s*\\|?$`)", []string{"table"}},
		{"a table's delimiter row", "var _ = regexp.MustCompile(`^\\|?[ \\t]*:?-+:?[ \\t]*(\\|[ \\t]*:?-+:?[ \\t]*)*\\|?$`)", []string{"table"}},
		{"a pipe between cells, blanks it may skip beside it", "var _ = regexp.MustCompile(`(\\w+)\\s*\\|\\s*(\\w+)`)", []string{"table"}},
		{"a pipe between cells, a blank before it", "var _ = regexp.MustCompile(`\\w \\|\\w`)", []string{"table"}},
		{"a cell's text read up to its pipe", "var _ = regexp.MustCompile(`\\|([^|]*)\\|`)", []string{"table"}},
		{"a cell's text read lazily between pipes", "var _ = regexp.MustCompile(`\\|(.+?)\\|`)", []string{"table"}},
		{"a pipe between cells, any text beside it", "var _ = regexp.MustCompile(`(.*)\\|(.*)`)", []string{"table"}},
		{"a cell's text read as a run of no blank between pipes", "var _ = regexp.MustCompile(`\\|\\S+\\|`)", []string{"table"}},
		{"a cell's word read between pipes", "var _ = regexp.MustCompile(`\\|\\w+\\|`)", []string{"table"}},
		{"a pipe between names", "var _ = regexp.MustCompile(`[a-z]+\\|[a-z]+`)", nil},
		{"a pipe between names of word characters", "var _ = regexp.MustCompile(`\\w+\\|\\w+`)", nil},
		{"bold in asterisks", "var _ = regexp.MustCompile(`\\*\\*[^*]+\\*\\*`)", []string{"bold"}},
		{"bold in underscores", "var _ = regexp.MustCompile(`__(.+?)__`)", []string{"bold"}},
		{"bold counted out", "var _ = regexp.MustCompile(`\\*{2}\\w+\\*{2}`)", []string{"bold"}},
		{"a backtick fence", "var _ = regexp.MustCompile(\"^```\")", []string{"code"}},
		{"a tilde fence", "var _ = regexp.MustCompile(`^~{3,}`)", []string{"code"}},
		{"a code span", "var _ = regexp.MustCompile(\"`[^`]*`\")", []string{"code"}},
		{"a list item", "var _ = regexp.MustCompile(`^[ \\t]*([-*+]|[0-9]+[.)])[ \\t]+\\S`)", []string{"list item"}},
		{"a list item written out", "var _ = regexp.MustCompile(`^- (.*)`)", []string{"list item"}},
		{"several kinds", "var _ = regexp.MustCompile(\"^\\\\s*[-*+]\\\\s+\\\\*\\\\*[^*]+\\\\*\\\\* \\\\(`([^`]*)`\\\\)\")", []string{"bold", "code", "list item"}},
		{"Compile", "var _, _ = regexp.Compile(`\\]\\(`)", []string{"link"}},
		{"MatchString", "func f(s string) bool { ok, _ := regexp.MatchString(`^## `, s); return ok }", []string{"heading"}},
		{"an aliased import", "import re \"regexp\"\nvar _ = re.MustCompilePOSIX(`\\]\\(`)", []string{"link"}},
		{"a package constant", "const open = `\\]`\nvar _ = regexp.MustCompile(open + `\\(`)", []string{"link"}},
		{"a part of any text", "func f(name string) { regexp.MustCompile(`^## ` + name) }", []string{"heading"}},
		{"the policy's glob star and its pipe between names", "var _ = regexp.MustCompile(`^(\\*|[A-Za-z_][A-Za-z0-9_]*(\\|[A-Za-z_][A-Za-z0-9_]*)*)?$`)", nil},
		{"the policy's alternation", "var _ = regexp.MustCompile(`^Bash\\([A-Za-z0-9_./-]+(:\\*| [^()]+)?\\)$`)", nil},
		{"a ** glob", "var _ = regexp.MustCompile(`^\\*\\*/[^/]+$`)", nil},
		{"the rules' closing marker", "const tag = \"repo-file\"\nvar _ = regexp.MustCompile(`(?i)<\\s*/\\s*` + tag)", nil},
		{"the hook's patch lines", "var _ = regexp.MustCompile(`^\\*\\*\\* (Add|Update|Delete) File: (.+)$`)", nil},
		{"the front matter's fences and keys", "var _ = regexp.MustCompile(`^---$|^[a-z0-9-]+: `)", nil},
		{"a YAML comment", "var _ = regexp.MustCompile(`^\\s*#.*$|\\s#`)", nil},
		{"a dash before digits", "var _ = regexp.MustCompile(`^-\\d{8}$`)", nil},
		{"a heading's numbering", "var _ = regexp.MustCompile(`^[0-9]+(\\.[0-9]+)*\\.?[ \\t]+`)", nil},
		{"an alternation of words", "var _ = regexp.MustCompile(`(?i)repository not found|authentication failed`)", nil},
		{"Markdown in a string no regexp reads", "func f(p string) string { return strings.ReplaceAll(p, \"**\", \"*\") + \"## \" }", nil},
		{"another package's Parse", "var _ = template.Must(template.New(\"x\").Parse(\"## {{.}}\"))", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := c.src
			if !strings.HasPrefix(src, "import") {
				src = "import \"regexp\"\n\n" + src
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "x.go", "package x\n\n"+src+"\n", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			found, err := patternsIn(fset, "x.go", f, constants([]*ast.File{f}))
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, u := range found {
				kinds = append(kinds, u.kinds...)
			}
			if !slices.Equal(kinds, c.kinds) {
				t.Errorf("%s: kinds %v, want %v", c.src, kinds, c.kinds)
			}
		})
	}
}

// patternUse is one regular expression over Markdown's syntax: the file it
// is in by its path from the module's top, its top-level declaration as
// allowedPattern names it, its place, its pattern, and the kinds it reads.
type patternUse struct {
	file, decl, pattern string
	at                  token.Position
	kinds               []string
}

func (u patternUse) String() string {
	return u.at.String() + ": " + u.decl + " compiles " + strconv.Quote(u.pattern) + ", which reads " + strings.Join(u.kinds, ", ")
}

// scanPatterns is patternsIn over the non-test Go files of the packages
// ./<top>/... names under root, for each of tops, this package left out: it
// skips a testdata folder, a vendor folder, a folder that holds a go.mod of
// its own, and a folder or file whose name starts with _ or ., as Go does,
// and reads a file whatever its build constraint. A file that does not parse
// fails it. read is how many files it read.
func scanPatterns(root string, tops ...string) (found []patternUse, read int, err error) {
	fset := token.NewFileSet()
	type pkg struct {
		files []*ast.File
		rels  []string
	}
	var dirs []string
	pkgs := map[string]*pkg{}
	for _, top := range tops {
		start := filepath.Join(root, top)
		if _, err := os.Stat(start); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			unbuilt := strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".")
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if path != start && (unbuilt || name == "testdata" || name == "vendor") || rel == home {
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
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			dir := filepath.Dir(path)
			if pkgs[dir] == nil {
				pkgs[dir] = &pkg{}
				dirs = append(dirs, dir)
			}
			pkgs[dir].files = append(pkgs[dir].files, f)
			pkgs[dir].rels = append(pkgs[dir].rels, rel)
			read++
			return nil
		})
		if err != nil {
			return nil, read, err
		}
	}
	for _, dir := range dirs {
		p := pkgs[dir]
		consts := constants(p.files)
		for i, f := range p.files {
			uses, err := patternsIn(fset, p.rels[i], f, consts)
			if err != nil {
				return nil, read, err
			}
			found = append(found, uses...)
		}
	}
	return found, read, nil
}

// constants are the package-level string constants files declare, by name,
// each a literal or literals and other such constants joined with +.
func constants(files []*ast.File) map[string]string {
	exprs := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				for i, name := range v.Names {
					if i < len(v.Values) {
						exprs[name.Name] = v.Values[i]
					}
				}
			}
		}
	}
	consts := map[string]string{}
	var eval func(e ast.Expr, depth int) (string, bool)
	eval = func(e ast.Expr, depth int) (string, bool) {
		switch e := e.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				s, err := strconv.Unquote(e.Value)
				return s, err == nil
			}
		case *ast.ParenExpr:
			return eval(e.X, depth)
		case *ast.BinaryExpr:
			if e.Op == token.ADD {
				x, okX := eval(e.X, depth)
				y, okY := eval(e.Y, depth)
				return x + y, okX && okY
			}
		case *ast.Ident:
			if v, ok := exprs[e.Name]; ok && depth < 16 {
				return eval(v, depth+1)
			}
		}
		return "", false
	}
	for name, e := range exprs {
		if s, ok := eval(e, 0); ok {
			consts[name] = s
		}
	}
	return consts
}

// regexpCalls are the regexp package's functions whose first argument is a
// pattern.
var regexpCalls = []string{"Compile", "MustCompile", "CompilePOSIX", "MustCompilePOSIX", "Match", "MatchString", "MatchReader"}

// patternsIn lists where f, the file at rel, compiles a regular expression
// over Markdown's syntax, in the forms
// TestNoRegularExpressionReadsMarkdownOutsideItsPackage reads, consts being
// its package's string constants. A pattern every part of which is known and
// that does not parse fails it.
func patternsIn(fset *token.FileSet, rel string, f *ast.File, consts map[string]string) ([]patternUse, error) {
	names := map[string]bool{}
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "regexp" {
			name := "regexp"
			if imp.Name != nil {
				name = imp.Name.Name
			}
			names[name] = true
		}
	}
	var found []patternUse
	var failed error
	for _, part := range topLevel(f) {
		ast.Inspect(part.node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || !names[pkg.Name] || !slices.Contains(regexpCalls, sel.Sel.Name) {
				return true
			}
			pattern, whole := joined(call.Args[0], consts)
			re, err := syntax.Parse(pattern, syntax.Perl)
			if err != nil {
				if whole {
					failed = errors.New(fset.Position(call.Pos()).String() + ": " + err.Error())
				}
				return true
			}
			if kinds := markdownKinds(re); len(kinds) > 0 {
				found = append(found, patternUse{file: rel, decl: part.decl, pattern: pattern, at: fset.Position(call.Pos()), kinds: kinds})
			}
			return true
		})
	}
	return found, failed
}

// joined is a pattern's text: its literals and its package's constants as
// they are, each other part an empty group, which stands for any text it may
// hold as far as the kinds are read; whole is whether every part was known.
func joined(e ast.Expr, consts map[string]string) (pattern string, whole bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if s, err := strconv.Unquote(e.Value); e.Kind == token.STRING && err == nil {
			return s, true
		}
	case *ast.ParenExpr:
		return joined(e.X, consts)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			x, okX := joined(e.X, consts)
			y, okY := joined(e.Y, consts)
			return x + y, okX && okY
		}
	case *ast.Ident:
		if s, ok := consts[e.Name]; ok {
			return s, true
		}
	}
	return "(?:)", false
}

// markdownKinds are the kinds of Markdown's syntax re reads, sorted:
//   - heading: at a line's start, after blanks it may skip, one or more #
//     and then a blank or the line's end;
//   - link: ]( in a run of literal text;
//   - table: a literal | opening a line, after blanks it may skip, or closing
//     one, before blanks it may skip; or one between cells anywhere in a
//     line, a blank it may skip, any character, or a class broad enough for
//     a cell's text, as that text is read up to it, beside it on either
//     side; or two literal pipes with classes alone between them, of any
//     kind, as a cell's text is read between them;
//   - bold: two runs of exactly ** or of exactly __, the pair a bold text is
//     written between: one alone, or three in a row, is a glob's or a
//     patch's;
//   - code: a literal backtick, or three tildes or more;
//   - list item: at a line's start, after blanks it may skip, a bullet, -,
//     *, or +, and a blank it may not skip.
//
// A # elsewhere, a pipe between alternatives or between names, and a number
// before a dot are none of these.
func markdownKinds(re *syntax.Regexp) []string {
	found := map[string]bool{}
	stars, unders := 0, 0
	// Each node is read once, as an atom of the one sequence it stands in:
	// a group's or a repeat's insides are sequences of their own.
	var walk func(re *syntax.Regexp)
	walk = func(re *syntax.Regexp) {
		seq := flatten(re)
		for _, run := range runs(seq) {
			text := string(run)
			if strings.Contains(text, "](") {
				found["link"] = true
			}
			if strings.Contains(text, "~~~") {
				found["code"] = true
			}
			stars += pairs(text, '*')
			unders += pairs(text, '_')
		}
		lineKinds(seq, found)
		cellPipes(seq, found)
		for _, atom := range seq {
			if atom.Op == syntax.OpLiteral && slices.Contains(atom.Rune, '`') || repeated(atom, '~') && atom.Op == syntax.OpRepeat && atom.Min >= 3 {
				found["code"] = true
			}
			for _, sub := range atom.Sub {
				walk(sub)
			}
		}
	}
	walk(re)
	if stars >= 2 || unders >= 2 {
		found["bold"] = true
	}
	var kinds []string
	for k := range found {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	return kinds
}

// flatten is re as a sequence: a concatenation's parts and a group's, each
// flattened in turn, inner alternatives and repeats as they are.
func flatten(re *syntax.Regexp) []*syntax.Regexp {
	switch {
	case re.Op == syntax.OpConcat:
		var seq []*syntax.Regexp
		for _, sub := range re.Sub {
			seq = append(seq, flatten(sub)...)
		}
		return seq
	case re.Op == syntax.OpCapture && len(re.Sub) == 1:
		return flatten(re.Sub[0])
	}
	return []*syntax.Regexp{re}
}

// runs are seq's runs of literal text: each literal's characters, and a
// literal repeated a fixed number of times written out, a run broken by
// anything else.
func runs(seq []*syntax.Regexp) [][]rune {
	var out [][]rune
	var run []rune
	for _, re := range seq {
		switch {
		case re.Op == syntax.OpLiteral:
			run = append(run, re.Rune...)
		case re.Op == syntax.OpRepeat && re.Min == re.Max && re.Sub[0].Op == syntax.OpLiteral:
			for range re.Min {
				run = append(run, re.Sub[0].Rune...)
			}
		default:
			if len(run) > 0 {
				out = append(out, run)
			}
			run = nil
		}
	}
	if len(run) > 0 {
		out = append(out, run)
	}
	return out
}

// pairs counts text's runs of exactly two of c.
func pairs(text string, c rune) int {
	n, count := 0, 0
	for _, r := range text + "\x00" {
		if r == c {
			count++
			continue
		}
		if count == 2 {
			n++
		}
		count = 0
	}
	return n
}

// lineKinds finds in seq the kinds read from a line's start or to its end:
// a heading, a list item, and a table's pipe.
func lineKinds(seq []*syntax.Regexp, found map[string]bool) {
	for i, re := range seq {
		if re.Op == syntax.OpEndLine || re.Op == syntax.OpEndText {
			j := i - 1
			for j >= 0 && blank(seq[j]) == optional {
				j--
			}
			if j >= 0 && edgeRune(seq[j], true) == '|' {
				found["table"] = true
			}
			continue
		}
		if re.Op != syntax.OpBeginLine && re.Op != syntax.OpBeginText {
			continue
		}
		j := i + 1
		for j < len(seq) && blank(seq[j]) == optional {
			j++
		}
		if j == len(seq) {
			continue
		}
		first, rest := seq[j], seq[j+1:]
		if edgeRune(first, false) == '|' {
			found["table"] = true
		}
		// What follows the first atom's own marker: the rest of a literal
		// that holds more, or the next atom.
		follows := func(marker func(rune) bool) bool {
			if first.Op == syntax.OpLiteral && len(first.Rune) > 1 {
				k := 0
				for k < len(first.Rune) && marker(first.Rune[k]) {
					k++
				}
				return k == len(first.Rune) && (len(rest) == 0 || blank(rest[0]) == required || ends(rest[0])) ||
					k < len(first.Rune) && (first.Rune[k] == ' ' || first.Rune[k] == '\t')
			}
			return len(rest) == 0 || blank(rest[0]) == required || ends(rest[0])
		}
		if hashes(first) && follows(func(r rune) bool { return r == '#' }) {
			found["heading"] = true
		}
		if bullet(first) && follows(func(r rune) bool { return false }) {
			found["list item"] = true
		}
		if first.Op == syntax.OpLiteral && len(first.Rune) > 1 && strings.ContainsRune("-*+", first.Rune[0]) && (first.Rune[1] == ' ' || first.Rune[1] == '\t') {
			found["list item"] = true
		}
	}
}

// cellPipes finds in seq a table's pipe between cells, wherever it stands in
// a line: a literal |, alone or repeated, beside which, on either side,
// stands a blank, one it may skip among them, or a broad class, as a cell's
// text is read up to it; and two literal pipes with a run of classes alone
// between them, whatever the classes, as a cell's text is read between
// them. A pipe between names, a letter or a name's class on each side, is
// none.
func cellPipes(seq []*syntax.Regexp, found map[string]bool) {
	beside := func(re *syntax.Regexp) bool { return blank(re) != none || broad(re) }
	// open is whether a literal pipe ended an atom before i with classes
	// alone since, and between how many.
	open, between := false, 0
	for i, re := range seq {
		lit := re
		if re.Op != syntax.OpLiteral {
			if len(re.Sub) != 1 || re.Sub[0].Op != syntax.OpLiteral || !repeated(re, '|') && re.Op != syntax.OpQuest {
				if open && classOf(re) != nil {
					between++
				} else {
					open = false
				}
				continue
			}
			lit = re.Sub[0]
		}
		runes := lit.Rune
		if open && between > 0 && runes[0] == '|' {
			found["table"] = true
		}
		for k, r := range runes {
			if r != '|' {
				continue
			}
			before := k > 0 && (runes[k-1] == ' ' || runes[k-1] == '\t') || k == 0 && i > 0 && beside(seq[i-1])
			after := k < len(runes)-1 && (runes[k+1] == ' ' || runes[k+1] == '\t') || k == len(runes)-1 && i < len(seq)-1 && beside(seq[i+1])
			if before || after {
				found["table"] = true
			}
		}
		open, between = runes[len(runes)-1] == '|', 0
	}
}

// classOf is the class re matches, through a repeat: re itself where it is a
// class or any character, nil where it is neither.
func classOf(re *syntax.Regexp) *syntax.Regexp {
	switch re.Op {
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		return classOf(re.Sub[0])
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return re
	}
	return nil
}

// broad reports whether re is any character, or a class, or a repeat of
// either, that matches the characters on both sides of |, whether or not it
// matches | itself: ., a negated class of |, or \S, never a name's class.
func broad(re *syntax.Regexp) bool {
	class := classOf(re)
	switch {
	case class == nil:
		return false
	case class.Op != syntax.OpCharClass:
		return true
	}
	holds := func(c rune) bool {
		for i := 0; i < len(class.Rune); i += 2 {
			if class.Rune[i] <= c && c <= class.Rune[i+1] {
				return true
			}
		}
		return false
	}
	return holds('{') && holds('}')
}

// The ways an atom may match blanks alone.
const (
	none = iota
	optional
	required
)

// blank is whether re matches only spaces and tabs, or other white space,
// and whether it may match none.
func blank(re *syntax.Regexp) int {
	switch re.Op {
	case syntax.OpLiteral:
		if strings.Trim(string(re.Rune), " \t") == "" {
			return required
		}
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				if !strings.ContainsRune(" \t\n\v\f\r", r) {
					return none
				}
			}
		}
		return required
	case syntax.OpStar, syntax.OpQuest:
		if blank(re.Sub[0]) != none {
			return optional
		}
	case syntax.OpPlus, syntax.OpRepeat:
		switch {
		case blank(re.Sub[0]) == none:
		case re.Op == syntax.OpRepeat && re.Min == 0:
			return optional
		default:
			return required
		}
	case syntax.OpEmptyMatch:
		return optional
	}
	return none
}

// ends reports whether re is a line's end.
func ends(re *syntax.Regexp) bool {
	return re.Op == syntax.OpEndLine || re.Op == syntax.OpEndText
}

// edgeRune is the literal character re matches first, or last where last,
// through repeats and groups; 0 where it is none.
func edgeRune(re *syntax.Regexp, last bool) rune {
	switch re.Op {
	case syntax.OpLiteral:
		if last {
			return re.Rune[len(re.Rune)-1]
		}
		return re.Rune[0]
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat, syntax.OpCapture:
		return edgeRune(re.Sub[0], last)
	case syntax.OpConcat:
		if last {
			return edgeRune(re.Sub[len(re.Sub)-1], last)
		}
		return edgeRune(re.Sub[0], last)
	}
	return 0
}

// repeated reports whether re repeats the literal c: a star, a plus, or a
// counted repeat of it, its fewest in Min.
func repeated(re *syntax.Regexp, c rune) bool {
	return (re.Op == syntax.OpRepeat || re.Op == syntax.OpPlus || re.Op == syntax.OpStar) &&
		re.Sub[0].Op == syntax.OpLiteral && string(re.Sub[0].Rune) == string(c)
}

// hashes reports whether re opens with one # or more and matches at least
// one: a literal opening with #, or a repeat of # that may not match none.
func hashes(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral:
		return re.Rune[0] == '#'
	case syntax.OpPlus:
		return repeated(re, '#')
	case syntax.OpRepeat:
		return repeated(re, '#') && re.Min >= 1
	}
	return false
}

// bullet reports whether re matches a list item's bullet alone: -, *, or +,
// written alone, in a small class, or as one alternative of a group.
func bullet(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune) == 1 && strings.ContainsRune("-*+", re.Rune[0])
	case syntax.OpCharClass:
		size := 0
		holds := false
		for i := 0; i < len(re.Rune); i += 2 {
			size += int(re.Rune[i+1]-re.Rune[i]) + 1
			for _, b := range "-*+" {
				holds = holds || re.Rune[i] <= b && b <= re.Rune[i+1]
			}
		}
		return holds && size <= 8
	case syntax.OpCapture:
		return bullet(re.Sub[0])
	case syntax.OpAlternate:
		return slices.ContainsFunc(re.Sub, bullet)
	}
	return false
}

// declared is a top-level declaration of a file, by the name allowedPattern
// gives it.
type declared struct {
	decl string
	node ast.Node
}

// topLevel are f's declarations: a function by its name, a method as
// Type.Name, and each line of a const, var, or type block by its first name.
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

// receiver is a method's receiver's type's name, its pointer and its type
// parameters taken off.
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

// moduleRoot is the folder of go.mod, found upward from the package's.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's folder")
		}
		dir = parent
	}
}
