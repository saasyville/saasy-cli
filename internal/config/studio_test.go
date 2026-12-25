package config

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// studioHome is the file that holds the studio's layout, by its path from the
// module's top.
const studioHome = "internal/config/studio.go"

// allowedSpelling is a use of a studio folder's word, in a path or a part of
// one, that is not the studio's folder: the file, by its path from the
// module's top, the top-level declaration it is written in (a function, a
// method as Type.Name, or the first name of a constant's or a variable's
// line), the word, and why it is not the studio's.
type allowedSpelling struct {
	file, decl, name, why string
}

var allowedSpellings = []allowedSpelling{
	{"internal/codehost/app.go", "workflowsWrite", "workflows", "a GitHub App's permission, by GitHub's name for it"},
	{"internal/codehost/github.go", "GitHub.CheckRule", "rules", "a part of an address of GitHub's API, a branch's rules"},
	{"internal/config/paths.go", "Paths.Skills", "skills", "saasy's own root's retired skills folder"},
	{"internal/config/paths.go", "WorkspaceSkillsDir", "skills", "Claude Code's project skills folder, .claude/skills, in the Architect's workspace"},
	{"internal/config/paths.go", "Paths.Builders", "builders", "saasy's own root's folder of a project's Builders' clones"},
	{"internal/policy/claude.go", "CheckForLaunch", "builders", "a Builder's clone under saasy's own root, in the launch check's stand-in paths"},
	{"internal/run/inputs.go", "SourceBlueprints", "blueprints", "the Inputs table's source word, a word of the ticket's format that does not follow the folder's name"},
	{"internal/run/run.go", "builtinSkillsDir", "skills", "the run directory's folder the built-in skills are written into, saasy's own"},
	{"internal/runner/claudecode/skills.go", "buildPlugin", "skills", "the skills folder of a Claude Code plugin, the vendor's layout"},
	{"internal/runner/codex/home.go", "skillsDir", "skills", "the skills folder of a Codex run's home, the vendor's layout"},
	{"internal/runner/codex/home.go", "repoSkills", "skills", "the clone's .agents/skills and .codex/skills, the folders Codex loads a repository's skills from"},
	{"internal/runner/codex/home.go", "rulesDir", "rules", "the folder of command rules in a Codex run's home, the vendor's layout"},
	{"internal/runner/codex/proofs.go", "proofSkills", "skills", "skills/list, a method of Codex's app server"},
	{"internal/runner/codex/proofs.go", "boxed.appServer", "skills", "skills/list, a method of Codex's app server"},
	{"internal/templates/rules.go", "SafetyFile", "rules", "the folder of saasy's own rules in the embedded templates' tree"},
	{"internal/templates/rules.go", "DefaultRulesFile", "rules", "the folder of saasy's own rules in the embedded templates' tree"},
	{"internal/templates/rules.go", "RolesFile", "rules", "the folder of saasy's own rules in the embedded templates' tree"},
	{"internal/templates/templates.go", "SkillsDir", "skills", "the folder of the built-in skills in the embedded templates' tree"},
	{"internal/templates/templates.go", "RepoDecisionsDir", "blueprints", "a code repository's own .saasy/blueprints/ (templates.RepoDir), not the studio's"},
	{"internal/templates/templates.go", "RepoDecisionsDir", "decisions", "a code repository's own decision log under its .saasy/blueprints/, not the studio's"},
	{"internal/templatescmd/cmd.go", "RegisterCommands", "blueprints", "a code repository's own .saasy/blueprints/ (templates.RepoDir), not the studio's"},
}

// TestNoStudioFolderIsSpelledOutsideItsHome holds the names of the studio's
// folders to their one home, studio.go: every non-test Go file under the
// module's cmd/ and internal/ but that one takes them from there. The names
// are the home's own: each part of each string it writes, split at its
// slashes, that names no file (a part with no dot), so that a folder the home
// gains is held at once. It reads every non-test Go file of those packages,
// whatever its build constraint, and skips a testdata folder, a vendor
// folder, a nested module, and a folder or file whose name starts with _ or .,
// as Go does; a file that does not parse fails it, and so does reading none.
//
// It reads each file's string literals, not its comments, its imports, or a
// struct's tags, which are the encoder's, and finds a name spelled in these
// forms:
//   - as a part of a written path: the name, whole, beside a slash, as in
//     "results/marks.md" or "under blueprints/ such as"; a name right after a
//     hidden folder's part, as in ".saasy/blueprints/testing.md", is that
//     folder's, a code repository's or a vendor's, never the studio's, whose
//     folders are at its top.
//   - alone, where it is made a path or a part of one: an argument of a
//     function of path, path/filepath, os, io/fs, or safefs; a method named
//     as an os.Root method; an operand of +; a declared or assigned value
//     (including :=); a return value; or a composite literal's element or
//     field value, never its key. Import aliases are read too.
//
// Each other use of a word in those forms is in allowedSpellings with its
// reason, and an entry that matches nothing fails it, so the list stays the
// uses there are. This is a syntax scan, not a type check: a method sharing
// an os.Root method's name is read too. Not seen: a name built from parts,
// passed alone to another function, used as a key or a label, or compared.
func TestNoStudioFolderIsSpelledOutsideItsHome(t *testing.T) {
	root := moduleRoot(t)
	names, err := studioFolders(filepath.Join(root, filepath.FromSlash(studioHome)))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatalf("%s names no folder, and the scan would prove nothing", studioHome)
	}
	found, read, err := scanStudioNames(root, names, "internal", "cmd")
	if err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Fatalf("the scan read no Go file under %s's internal/ and cmd/, and proves nothing", root)
	}
	used := make([]bool, len(allowedSpellings))
	var spelled []string
	for _, s := range found {
		i := slices.IndexFunc(allowedSpellings, func(a allowedSpelling) bool {
			return a.file == s.file && a.decl == s.decl && a.name == s.name
		})
		if i >= 0 {
			used[i] = true
			continue
		}
		spelled = append(spelled, s.String())
	}
	if len(spelled) > 0 {
		t.Errorf("%d place(s) spell a folder of the studio's layout (%s) outside %s: take the name from there, or, where the word is not the studio's folder, add the place to allowedSpellings with why:\n%s", len(spelled), strings.Join(names, ", "), studioHome, strings.Join(spelled, "\n"))
	}
	for i, a := range allowedSpellings {
		if !used[i] {
			t.Errorf("allowedSpellings lets %s's %s spell %q, and it spells it no more: take the entry out", a.file, a.decl, a.name)
		}
	}
}

// The scan's own control: each form it reads, written to be found and
// written to pass, under the names "skills" and "reviewers".
func TestTheStudioNamesScanReadsEachForm(t *testing.T) {
	for _, c := range []struct {
		name, decl string
		found      bool
	}{
		{"a part of a joined path", `var _ = filepath.Join(studio, "skills")`, true},
		{"a part of a path's join", `var _ = path.Join("skills", name)`, true},
		{"a path's first part", `const reads = "reviewers/reads.csv"`, true},
		{"a path's middle part", `var _ = "results/reviewers/reads.csv"`, true},
		{"a path's last part, with its slash", `var _ = "skills/"`, true},
		{"a path in a message", `var _ = fmt.Errorf("no spec under skills/ such as %s", ref)`, true},
		{"a path in a raw help text", "var _ = `the studio's\nresults/reviewers/reads.csv, as`", true},
		{"a part joined with +", `var _ = dir + "/" + "skills"`, true},
		{"a constant kept to be joined", `const skillsDir = "skills"`, true},
		{"a variable kept to be joined", `var dir = "skills"`, true},
		{"a short declaration", `func f() { dir := "skills" }`, true},
		{"an assignment", `func f() { dir = "skills" }`, true},
		{"a return value", `func f() string { return "skills" }`, true},
		{"a slice element", `var _ = []string{"skills"}`, true},
		{"an array element", `var _ = [1]string{"skills"}`, true},
		{"a map value", `var _ = map[string]string{"key": "skills"}`, true},
		{"a struct field value", `var _ = place{Dir: "skills"}`, true},
		{"an unkeyed struct field", `var _ = place{"skills"}`, true},
		{"an os argument", `var _ = os.Open("skills")`, true},
		{"an fs argument", `var _ = fs.ReadDir(tree, "skills")`, true},
		{"a safefs argument", `var _ = safefs.OpenDir(root, "skills", false)`, true},
		{"a root method argument", `func f(root *os.Root) { root.Open("skills") }`, true},
		{"an inferred root method argument", `func f() { root, _ := os.OpenRoot(dir); root.Lstat("skills") }`, true},
		{"an aliased package argument", "import disk \"os\"\nvar _ = disk.Open(\"skills\")", true},
		{"an aliased fs argument", "import tree \"io/fs\"\nvar _ = tree.ReadDir(root, \"skills\")", true},
		{"an aliased safefs argument", "import safe \"github.com/saasyville/saasy-cli/internal/safefs\"\nvar _ = safe.Read(\"skills\", 10)", true},
		{"a parenthesized assignment", `func f() { dir = ("skills") }`, true},
		{"a hidden folder's part", `var _ = ".saasy/skills/testing.md"`, false},
		{"a hidden folder's part in a message", "var _ = \"a test `.codex/skills` protects\"", false},
		{"a part after a hidden folder's own part", `var _ = "../skills/x"`, true},
		{"the word in prose", `var _ = fmt.Sprintf("the Architect's skills were not installed: %v", err)`, false},
		{"the word ending a sentence", `var _ = fmt.Sprintf("a session is given the studio's skills.")`, false},
		{"the word inside another word", `var _ = path + "/requested_reviewers"`, false},
		{"the word with a file's ending", `var _ = "skills.md/"`, false},
		{"the word as a map's key", `var _ = map[string][]string{"reviewers": {login}}`, false},
		{"the word passed to another function", `var _ = md.IsDefined("reviewers", name)`, false},
		{"the word compared", `func f(k string) bool { return k == "reviewers" }`, false},
		{"the word in a struct tag", "type x struct{ R []string `json:\"reviewers/\"` }", false},
		{"an import's path", "import _ \"example.com/skills/x\"", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "x.go", "package x\n\n"+c.decl+"\n", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := studioNames(fset, "x.go", f, []string{"skills", "reviewers"}); (len(got) > 0) != c.found {
				t.Errorf("%s: found %v, want found %v", c.decl, got, c.found)
			}
		})
	}
}

// The names a home gives the scan: every folder its strings write, a folder
// inside another and one after a joined name among them, each once, and no
// file.
func TestTheStudioNamesAreTheHomesFolders(t *testing.T) {
	home := filepath.Join(t.TempDir(), "studio.go")
	src := "package config\n\nconst (\n\tA = \"top\"\n\tB = \"index.md\"\n\tC = A + \"/inner/rows.csv\"\n\tD = \"other/deeper/notes.md\"\n\tE = \"other/kept.csv\"\n)\n"
	if err := os.WriteFile(home, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	names, err := studioFolders(home)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"deeper", "inner", "other", "top"}; !slices.Equal(names, want) {
		t.Errorf("the home's folders = %v, want %v", names, want)
	}
}

// The subagents' folder is at the studio's top, named in the home, so that the
// guard reads its name among the home's folders and finds it spelled
// anywhere else.
func TestTheSubagentsFolderIsHeldByTheStudioNamesGuard(t *testing.T) {
	names, err := studioFolders(filepath.Join(moduleRoot(t), filepath.FromSlash(studioHome)))
	if err != nil {
		t.Fatal(err)
	}
	if StudioSubagentsDir != "subagents" || !slices.Contains(names, StudioSubagentsDir) {
		t.Fatalf("the subagents' folder is %q, and the home's folders are %v", StudioSubagentsDir, names)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", "package x\n\nvar _ = filepath.Join(studio, \"subagents\")\n", parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if got := studioNames(fset, "x.go", f, names); len(got) != 1 || got[0].name != StudioSubagentsDir {
		t.Errorf("the guard does not find the folder spelled outside its home: %v", got)
	}
}

// The studio's layout as a person sees it: each folder and file at its place,
// the criteria and the project's rules at the studio's top, and the folder the
// criteria left, whose name a refusal alone gives.
func TestTheStudioLayoutKeepsItsPlaces(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{StudioBlueprintsDir, "blueprints"},
		{StudioSpecsDir, "specs"},
		{StudioSpecsIndexFile, "specs/index.md"},
		{StudioRetiredFile, "specs/retired.toml"},
		{StudioDecisionsDir, "blueprints/decisions"},
		{StudioTracksDir, "tracks"},
		{StudioResearchDir, "research"},
		{StudioTrackFile, "track.md"},
		{StudioPlanFile, "plan.toml"},
		{StudioBoardFile, "plan.md"},
		{StudioEndedFile, "ended.toml"},
		{StudioGotchasFile, "blueprints/gotchas.md"},
		{StudioGotchasDir, "blueprints/gotchas"},
		{StudioDomainDir, "blueprints/domain"},
		{StudioGlossaryFile, "blueprints/domain/glossary.md"},
		{StudioCriteriaDir, "criteria"},
		{StudioOldCriteriaDir, "blueprints/criteria"},
		{StudioSubagentsDir, "subagents"},
		{StudioHandbookFile, "blueprints/domain/layers/handbook.md"},
		{StudioHandbookDir, "blueprints/domain/layers/handbook"},
		{StudioRulesDir, "rules"},
		{StudioRulesFile, "rules/project.md"},
		{StudioRuleRolesFile, "rules/roles.toml"},
		{StudioIndexFile, "index.md"},
		{StudioSkillsDir, "skills"},
		{SkillsShared, "shared"},
		{StudioResultsDir, "results"},
		{StudioReviewersDir, "results/reviewers"},
		{StudioReadsFile, "results/reviewers/reads.csv"},
		{StudioFindingsFile, "results/reviewers/findings.csv"},
		{StudioEvaluationsDir, "results/evaluations"},
		{StudioMarksFile, "criteria/tiers.md"},
		{StudioReaderShadowsFile, "criteria/reader-shadows.toml"},
		{StudioWorkflowsDir, "workflows"},
		{StudioRunsFile, "results/builders/runs.csv"},
	} {
		if c.got != c.want {
			t.Errorf("the studio's %s is at %q", c.want, c.got)
		}
	}
}

// spelled is one place a studio folder's name is spelled.
type spelled struct {
	// file is the path from the module's top; decl the top-level declaration
	// the name is written in, as allowedSpelling names it; at the literal's
	// place, and text the line of it the name is on.
	file, decl, name string
	at               token.Position
	text             string
}

func (s spelled) String() string {
	return s.at.String() + ": " + s.decl + " spells " + strconv.Quote(s.name) + " in " + strconv.Quote(s.text)
}

// studioFolders are the folder names the home's strings write, sorted, each
// once: every part of each, split at its slashes, with no dot in it.
func studioFolders(home string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), home, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var names []string
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := stringLit(n)
		if !ok {
			return true
		}
		for _, part := range strings.Split(s, "/") {
			if part != "" && !strings.Contains(part, ".") && !slices.Contains(names, part) {
				names = append(names, part)
			}
		}
		return true
	})
	slices.Sort(names)
	return names, nil
}

// scanStudioNames is studioNames over the non-test Go files of the packages
// ./<top>/... names under root, for each of tops, the home left out: it skips
// a testdata folder, a vendor folder, a folder that holds a go.mod of its own,
// and a folder or file whose name starts with _ or ., as Go does, and reads a
// file whatever its build constraint. A file that does not parse fails it.
// read is how many files it read.
func scanStudioNames(root string, names []string, tops ...string) (found []spelled, read int, err error) {
	fset := token.NewFileSet()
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
			if rel == studioHome {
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
			read++
			found = append(found, studioNames(fset, rel, f, names)...)
			return nil
		})
		if err != nil {
			return nil, read, err
		}
	}
	return found, read, nil
}

// studioNames lists where f, the file at rel, spells one of names in the
// forms TestNoStudioFolderIsSpelledOutsideItsHome reads.
func studioNames(fset *token.FileSet, rel string, f *ast.File, names []string) []spelled {
	packages := map[string]bool{"path": true, "filepath": true, "os": true, "fs": true, "safefs": true}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if imp.Name != nil && (p == "path" || p == "path/filepath" || p == "os" || p == "io/fs" || p == "github.com/saasyville/saasy-cli/internal/safefs") {
			packages[imp.Name.Name] = true
		}
	}
	rootMethods := map[string]bool{}
	rootType := reflect.TypeFor[*os.Root]()
	for i := 0; i < rootType.NumMethod(); i++ {
		rootMethods[rootType.Method(i).Name] = true
	}
	var found []spelled
	for _, part := range topLevel(f) {
		joined := map[ast.Node]bool{}
		mark := func(values ...ast.Expr) {
			for _, v := range values {
				joined[ast.Unparen(v)] = true
			}
		}
		ast.Inspect(part.node, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
					pkg, _ := sel.X.(*ast.Ident)
					if rootMethods[sel.Sel.Name] || pkg != nil && packages[pkg.Name] {
						mark(n.Args...)
					}
				}
			case *ast.BinaryExpr:
				if n.Op == token.ADD {
					mark(n.X, n.Y)
				}
			case *ast.ValueSpec:
				mark(n.Values...)
			case *ast.AssignStmt:
				mark(n.Rhs...)
			case *ast.ReturnStmt:
				mark(n.Results...)
			case *ast.CompositeLit:
				for _, e := range n.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						mark(kv.Value)
					} else {
						mark(e)
					}
				}
			}
			return true
		})
		ast.Inspect(part.node, func(n ast.Node) bool {
			// A struct tag is the encoder's, never a path; a field's type and
			// names hold no string.
			if _, ok := n.(*ast.Field); ok {
				return false
			}
			s, ok := stringLit(n)
			if !ok {
				return true
			}
			for _, name := range names {
				at, ok := inPath(s, name)
				if !ok && (s != name || !joined[n]) {
					continue
				}
				// The line of the literal the name is on, for the report.
				line := s[strings.LastIndex(s[:at], "\n")+1:]
				line, _, _ = strings.Cut(line, "\n")
				found = append(found, spelled{file: rel, decl: part.decl, name: name, at: fset.Position(n.Pos()), text: line})
			}
			return true
		})
	}
	return found
}

// declared is a top-level declaration of a file, by the name allowedSpelling
// gives it.
type declared struct {
	decl string
	node ast.Node
}

// topLevel are f's declarations: a function by its name, a method as
// Type.Name, and each line of a const, var, or type block by its first name.
// Imports are left out: an import's path is Go's, never the studio's.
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

// inPath reports whether s holds name as a whole part of a written path, and
// where: beside a slash, with no other character of a name on either side,
// and not right after a hidden folder's part.
func inPath(s, name string) (int, bool) {
	for from := 0; ; {
		i := strings.Index(s[from:], name)
		if i < 0 {
			return 0, false
		}
		at, end := from+i, from+i+len(name)
		var before, after byte
		if at > 0 {
			before = s[at-1]
		}
		if end < len(s) {
			after = s[end]
		}
		if !nameByte(before) && !nameByte(after) && (before == '/' || after == '/') && !afterHidden(s[:at]) {
			return at, true
		}
		from = at + 1
	}
}

// afterHidden reports whether prefix ends with a hidden folder's part and its
// slash, as ".saasy/" does.
func afterHidden(prefix string) bool {
	part, ok := strings.CutSuffix(prefix, "/")
	if !ok {
		return false
	}
	i := len(part)
	for i > 0 && nameByte(part[i-1]) {
		i--
	}
	part = part[i:]
	return strings.HasPrefix(part, ".") && part != "." && part != ".."
}

// nameByte reports whether c may be written in a file's or a folder's name
// as the code spells them: a letter, a digit, _, -, or a dot.
func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
}

// stringLit is n's text when n is a string literal.
func stringLit(n ast.Node) (string, bool) {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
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
