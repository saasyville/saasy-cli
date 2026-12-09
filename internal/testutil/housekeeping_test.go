package testutil

import (
	"errors"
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
)

// At the gate, a test command that exits with a failure is the work's to
// mend. A test whose git leaves housekeeping running after it, and whose
// temporary folder's removal then fails, would send a ticket back as a round
// for a failure it did not make.

// Every Git, GitOut, CloneOf, BareRemote, and GitRepoWithCommit call goes
// through gitCmd, which passes the two keys before the test's own arguments,
// so that a test's own -c pair after them has the last word.
func TestTheFixturesGitPinsHousekeepingOff(t *testing.T) {
	args := gitCmd("/repo", []string{"commit", "-q"}).Args
	sub := slices.Index(args, "commit")
	for _, kv := range []string{"gc.auto=0", "maintenance.auto=false"} {
		if i := slices.Index(args, kv); i < 1 || args[i-1] != "-c" || i > sub {
			t.Errorf("gitCmd's arguments %q do not pass -c %s before the command", args, kv)
		}
	}
}

// TestNoTestStartsGitsHousekeeping holds the git that the test files
// of ./internal/... and ./cmd/... start directly, and the vcs.Repos they
// build, to the keys (housekeepingOff), beside testutil's own, which the row
// above holds. It reads the test files of the packages those patterns name,
// both tiers' (the integration tag's included), and skips a testdata folder,
// a vendor folder, a nested module, and a folder or file whose name starts
// with _ or ., as Go does (scanTree). It reads a test file whatever its build
// constraint, one that no tier builds included, so a file there that does not
// parse fails it; and it fails when it reads no file at all.
//
// It reads each file's syntax, not its types, so it sees what is written in
// these forms and nothing else:
//   - git started directly: exec.Command or exec.CommandContext with the
//     program written as "git" in the call. It reads the arguments as git
//     does (gitCommand): the options before the command, of which -C, -c,
//     and the long ones in takesValue take the next argument, then the
//     command, or the command a query in queries runs in its place. It
//     passes when the command is none of housekeepers, or when the -c pairs
//     before it, the last of each key having the last word, leave gc.auto=0
//     and maintenance.auto=false; a --config-env that names a key leaves it
//     not kept until a later pair. The keys anywhere else, a commit's
//     message or a path, keep nothing. Arguments passed as []string{...}...
//     or append([]string{...}, args...)... are read as far as they are
//     written; a command not written in the call, or an argument before it
//     built elsewhere, is one the scan cannot read, and needs the keys.
//   - a vcs.Repo a test builds: a composite literal, vcs.Repo{...} or, in
//     package vcs, Repo{...}, or one whose type a list or map of them leaves
//     out ([]vcs.Repo{{Dir: d}}), which passes with Held: true or a call of
//     NoHousekeeping inside it; and an assignment of false to a Held field,
//     which passes with a call of NoHousekeeping in the same statement.
//
// A push's target is out of its reach, and a push passes here, keys or
// none. A push, however it is started, starts receive-pack in the repository
// it lands in, which reads the config where it runs and never the pushing
// git's -c pairs, so only the target's own config stops the housekeeping it
// starts (BareRemote, or NoHousekeeping on any other), and nothing here reads
// which repository a push lands in.
//
// Not seen: git started by a shell script, by its program written as a path
// or held in a variable or a constant, through a stand-in git on the PATH,
// or from a file that is not a _test.go (testutil's own is the row above's);
// a command that starts housekeeping through a child it does not list, and
// an alias, whose command the scan reads as the alias's name; the keys given
// or undone through the environment (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT
// and its pairs); a -c pair built elsewhere, or among arguments built
// elsewhere, which may undo the keys written before it; a vcs.Repo declared
// with var, given its fields one by one, built in a list or map of a named
// type, or returned by code outside the tests (production's are held); vcs
// or exec imported under another name; a vcs.BuilderRepo, whose git is
// production code's; and git that production code starts in a test's
// folder. A key's value written otherwise than testutil writes it
// (maintenance.auto=no) is read as not kept.
func TestNoTestStartsGitsHousekeeping(t *testing.T) {
	root := moduleRoot(t)
	found, read, err := scanTree(root, "internal", "cmd")
	if err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Fatalf("the scan read no test file under %s's internal/ and cmd/, and proves nothing", root)
	}
	if len(found) > 0 {
		t.Errorf("%d place(s) in the tests can start git's housekeeping, which writes in .git/objects after the call returns and races the test's temporary folder's removal:\n%s", len(found), strings.Join(found, "\n"))
	}
}

// The scan's own control: each form it reads, written to be found and
// written to pass.
func TestTheHousekeepingScanReadsEachForm(t *testing.T) {
	for _, c := range []struct {
		name, pkg, expr string
		found           bool
	}{
		{"a direct commit", "x", `exec.Command("git", "-C", dir, "commit", "-q", "-m", "m")`, true},
		{"a direct commit with both keys", "x", `exec.Command("git", "-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "commit")`, false},
		{"a direct merge with one key", "x", `exec.Command("git", "-c", "gc.auto=0", "merge", "y")`, true},
		{"a direct fetch under a context", "x", `exec.CommandContext(ctx, "git", "fetch", "origin")`, true},
		{"a read that names fetch as its argument", "x", `exec.Command("git", "rev-parse", "fetch")`, false},
		{"git with arguments built elsewhere", "x", `exec.Command("git", args...)`, true},
		{"a direct read", "x", `exec.Command("git", "-C", dir, "rev-parse", "HEAD")`, false},
		{"another program", "x", `exec.Command("sleep", "commit")`, false},
		{"a read of a commit object", "x", `exec.Command("git", "-C", dir, "cat-file", "commit", id)`, false},
		{"a read the old list did not name", "x", `exec.Command("git", "-C", dir, "rev-list", "--count", "HEAD")`, false},
		{"a pull", "x", `exec.Command("git", "-C", dir, "pull", "origin")`, true},
		{"an am", "x", `exec.Command("git", "-C", dir, "am", patch)`, true},
		{"a rebase", "x", `exec.Command("git", "-C", dir, "rebase", "main")`, true},
		{"a cherry-pick", "x", `exec.Command("git", "-C", dir, "cherry-pick", id)`, true},
		{"a revert", "x", `exec.Command("git", "-C", dir, "revert", id)`, true},
		{"a gc", "x", `exec.Command("git", "-C", dir, "gc", "--auto")`, true},
		{"a maintenance run", "x", `exec.Command("git", "-C", dir, "maintenance", "run", "--auto")`, true},
		{"a command built elsewhere", "x", `exec.Command("git", "-C", dir, command)`, true},
		{"a command built elsewhere with both keys", "x", `exec.Command("git", "-c", "gc.auto=0", "-c", "maintenance.auto=false", command)`, false},
		{"an option that takes the next argument", "x", `exec.Command("git", "--git-dir", "commit", "rev-parse", "HEAD")`, false},
		{"a commit behind an option that takes the next argument", "x", `exec.Command("git", "--git-dir", dir, "--no-pager", "commit")`, true},
		{"a push with no keys", "x", `exec.Command("git", "-C", dir, "push", "origin", "main")`, false},
		{"a remote add that fetches", "x", `exec.Command("git", "-C", dir, "remote", "add", "-f", "origin", url)`, true},
		{"a remote update", "x", `exec.Command("git", "-C", dir, "remote", "update")`, true},
		{"a remote add that fetches with both keys", "x", `exec.Command("git", "-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "remote", "add", "-f", "origin", url)`, false},
		{"a submodule update", "x", `exec.Command("git", "-C", dir, "submodule", "update", "--init")`, true},
		{"a submodule update with both keys", "x", `exec.Command("git", "-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "submodule", "update", "--init")`, false},
		{"--shallow-file, which takes the next argument", "x", `exec.Command("git", "--shallow-file", "commit", "rev-parse", "HEAD")`, false},
		{"--super-prefix, which git no longer has, before a commit", "x", `exec.Command("git", "--super-prefix", "commit", "rev-parse", "HEAD")`, true},
		{"--version", "x", `exec.Command("git", "--version")`, false},
		{"-v", "x", `exec.Command("git", "-v")`, false},
		{"--help before a command", "x", `exec.Command("git", "--help", "commit")`, false},
		{"-h before a command", "x", `exec.Command("git", "-h", "commit")`, false},
		{"a bare --exec-path", "x", `exec.Command("git", "--exec-path")`, false},
		{"a bare --html-path", "x", `exec.Command("git", "--html-path")`, false},
		{"a bare --man-path", "x", `exec.Command("git", "--man-path")`, false},
		{"a bare --info-path", "x", `exec.Command("git", "--info-path")`, false},
		{"--exec-path with its value before a commit", "x", `exec.Command("git", "--exec-path=/usr/libexec/git-core", "commit")`, true},
		{"a key from the environment after the pairs", "x", `exec.Command("git", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "--config-env", "gc.auto=AUTO", "commit")`, true},
		{"the other key from the environment after the pairs, with =", "x", `exec.Command("git", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "--config-env=Maintenance.Auto=AUTO", "commit")`, true},
		{"a key from the environment before the pairs", "x", `exec.Command("git", "--config-env", "gc.auto=AUTO", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "commit")`, false},
		{"another key from the environment after the pairs", "x", `exec.Command("git", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "--config-env", "core.editor=EDITOR", "commit")`, false},
		{"the keys as a commit's message", "x", `exec.Command("git", "-C", dir, "commit", "-m", "gc.auto=0", "-m", "maintenance.auto=false")`, true},
		{"the keys as pairs after the command", "x", `exec.Command("git", "commit", "-c", "gc.auto=0", "-c", "maintenance.auto=false")`, true},
		{"a key as a path", "x", `exec.Command("git", "-C", "gc.auto=0", "-c", "maintenance.auto=false", "merge", "y")`, true},
		{"a key turned back on by a later pair", "x", `exec.Command("git", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "gc.auto=6700", "commit")`, true},
		{"a key in git's other case", "x", `exec.Command("git", "-c", "GC.auto=0", "-c", "Maintenance.Auto=false", "commit")`, false},
		{"the keys before arguments built elsewhere", "x", `exec.Command("git", append([]string{"-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)`, false},
		{"one key before arguments built elsewhere", "x", `exec.Command("git", append([]string{"-c", "gc.auto=0"}, args...)...)`, true},
		{"a commit in a written list", "x", `exec.Command("git", []string{"-C", dir, "commit"}...)`, true},
		{"a read in a written list", "x", `exec.Command("git", append([]string{"-C", dir}, "rev-parse", "HEAD")...)`, false},
		{"a vcs.Repo not held", "x", `&vcs.Repo{Dir: dir}`, true},
		{"a vcs.Repo held false", "x", `vcs.Repo{Dir: dir, Held: false}`, true},
		{"a vcs.Repo held", "x", `vcs.Repo{Dir: dir, Held: true}`, false},
		{"a vcs.Repo given the keys", "x", `vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}`, false},
		{"a Repo in package vcs", "vcs", `Repo{Dir: dir}`, true},
		{"a Repo of another package", "codehost", `Repo{Host: "github.com"}`, false},
		{"a list of repositories built elsewhere", "vcs", `[]Repo{a, b}`, false},
		{"a held repository let loose", "x", `func() { r.Held = false }`, true},
		{"a held repository let loose with the keys", "x", `func() { r.Held, r.Dir = false, testutil.NoHousekeeping(t, r.Dir) }`, false},
		{"a vcs.Repo whose type its list leaves out", "x", `[]vcs.Repo{{Dir: d}}`, true},
		{"a held vcs.Repo whose type its list leaves out", "x", `[]vcs.Repo{{Dir: d, Held: true}}`, false},
		{"a Repo in package vcs whose type its list of pointers leaves out", "vcs", `[]*Repo{{Dir: d}}`, true},
		{"a vcs.Repo whose type a map's value leaves out", "x", `map[string]vcs.Repo{"a": {Dir: d}}`, true},
		{"a vcs.Repo whose type two lists leave out", "x", `[][]vcs.Repo{{{Dir: d}}}`, true},
		{"a literal of another type a list leaves out", "x", `[]vcs.Remote{{Dir: d}}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "x_test.go", "package "+c.pkg+"\n\nvar _ = "+c.expr+"\n", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := housekeeping(fset, f); (len(got) > 0) != c.found {
				t.Errorf("%s: found %q, want found %v", c.expr, got, c.found)
			}
		})
	}
}

// The scan's control for the files it reads: a test file of a package
// ./internal/... or ./cmd/... names, under either tier or under a build
// constraint no tier meets, written to be found, and one Go never builds
// there, written to pass, though it holds the same commit; and a file the
// scan reads that does not parse, which fails it.
func TestTheHousekeepingScanReadsTheFilesGoBuilds(t *testing.T) {
	write := func(t *testing.T, root, file, src string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, file string
		// constraint is the file's //go:build line; module, a folder given a
		// go.mod of its own.
		constraint, module string
		found              bool
	}{
		{"a package's test file", "internal/a/a_test.go", "", "", true},
		{"a test file under cmd", "cmd/a/a_test.go", "", "", true},
		{"a test file of the integration tier", "internal/a/a_integration_test.go", "integration", "", true},
		{"a test file no tier builds", "internal/a/a_test.go", "ignore", "", true},
		{"a test file under testdata", "internal/a/testdata/a_test.go", "", "", false},
		{"a test file under testdata's own folder", "internal/a/testdata/b/a_test.go", "", "", false},
		{"a test file in a folder Go skips by its _", "internal/_old/a_test.go", "", "", false},
		{"a test file in a folder Go skips by its .", "internal/a/.cache/a_test.go", "", "", false},
		{"a test file Go skips by its own _", "internal/a/_a_test.go", "", "", false},
		{"a file that is no test", "internal/a/a.go", "", "", false},
		{"a test file under vendor", "internal/a/vendor/b/b_test.go", "", "", false},
		{"a test file under a vendor folder at the top", "cmd/vendor/b/b_test.go", "", "", false},
		{"a test file of a nested module", "internal/m/a/a_test.go", "", "internal/m", false},
		{"a test file of a nested module at the top", "cmd/a_test.go", "", "cmd", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			src := "package a\n\nvar _ = exec.Command(\"git\", \"commit\")\n"
			if c.constraint != "" {
				src = "//go:build " + c.constraint + "\n\n" + src
			}
			write(t, root, c.file, src)
			if c.module != "" {
				write(t, root, c.module+"/go.mod", "module example.com/m\n")
			}
			found, read, err := scanTree(root, "internal", "cmd")
			if err != nil {
				t.Fatal(err)
			}
			if (len(found) > 0) != c.found || (read == 1) != c.found {
				t.Errorf("%s: found %q in %d file(s) read, want found %v", c.file, found, read, c.found)
			}
		})
	}

	root := t.TempDir()
	write(t, root, "internal/a/a_test.go", "//go:build linux && !linux\n\npackage a\n\nvar _ = (\n")
	if _, _, err := scanTree(root, "internal", "cmd"); err == nil {
		t.Error("a test file that does not parse, under a constraint no tier meets, passed the scan")
	}
}

// housekeepers are the git commands that can start housekeeping: each
// commits, merges, fetches, or runs it, or, as remote (remote add -f, remote
// update) and submodule (submodule update) do, starts a git fetch as a child
// (TestARemoteAddThatFetchesStartsHousekeepingInItsChild).
var housekeepers = []string{"commit", "merge", "fetch", "pull", "am", "rebase", "cherry-pick", "revert", "gc", "maintenance", "remote", "submodule"}

// takesValue are git's long options, before its command, that take the next
// argument as their value when not written with = (git.c's handle_options at
// 2.54.0, which has no --super-prefix and reads --shallow-file's value only
// as the next argument).
var takesValue = []string{"--git-dir", "--work-tree", "--namespace", "--config-env", "--attr-source", "--shallow-file"}

// queries are git's options that run no command of the call's, met before
// one, and what git runs in its place: --version and -v are git version,
// --help and -h git help, and a bare --exec-path, --html-path, --man-path, or
// --info-path prints a path and exits, which git's trace names _query_ (git.c
// at 2.54.0).
var queries = map[string]string{
	"--version": "version", "-v": "version", "--help": "help", "-h": "help",
	"--exec-path": "_query_", "--html-path": "_query_", "--man-path": "_query_", "--info-path": "_query_",
}

// scanTree is housekeeping over the test files of the packages ./<top>/...
// names under root, for each of tops, both tiers' (the integration tag's
// included): it skips a testdata folder, a vendor folder, a folder that holds
// a go.mod of its own, a nested module's, and a folder or file whose name
// starts with _ or ., as Go does. It reads a test file whatever its build
// constraint, one that no tier builds (another system's, or ignore) too, and
// a file that does not parse fails it. read is how many files it read.
func scanTree(root string, tops ...string) (found []string, read int, err error) {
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
			if unbuilt || !strings.HasSuffix(name, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			read++
			found = append(found, housekeeping(fset, f)...)
			return nil
		})
		if err != nil {
			return nil, read, err
		}
	}
	return found, read, nil
}

// housekeeping lists, by position, what in f can start git's housekeeping
// (TestNoTestStartsGitsHousekeeping).
func housekeeping(fset *token.FileSet, f *ast.File) []string {
	var found []string
	say := func(n ast.Node, what string) {
		found = append(found, fset.Position(n.Pos()).String()+": "+what)
	}
	inferred := elided(f)
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			at, ok := startsGit(n)
			if !ok {
				break
			}
			command, kept := gitCommand(n, at)
			switch {
			case kept:
			case command == "":
				say(n, "git started directly with its command not written in the call: pass -c gc.auto=0 -c maintenance.auto=false before the command, or run it through testutil.Git")
			case slices.Contains(housekeepers, command):
				say(n, "git "+command+" started directly, which can start housekeeping: pass -c gc.auto=0 -c maintenance.auto=false before the command, or run it through testutil.Git")
			}
		case *ast.CompositeLit:
			typ := n.Type
			if typ == nil {
				typ = inferred[n]
			}
			if isRepo(f, typ) && !heldLiteral(n) && !callsNoHousekeeping(n) {
				say(n, "a vcs.Repo neither held nor given the housekeeping keys: set Held: true and its Origin, or, where the test needs one that is not held, its Dir through testutil.NoHousekeeping")
			}
		case *ast.AssignStmt:
			if letsLoose(n) && !callsNoHousekeeping(n) {
				say(n, "a vcs.Repo made not held without the housekeeping keys: set its Dir through testutil.NoHousekeeping in the same statement")
			}
		}
		return true
	})
	return found
}

// startsGit reports whether call is exec.Command or exec.CommandContext of
// the program "git", and at which argument the program is.
func startsGit(call *ast.CallExpr) (int, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !isIdent(sel.X, "exec") {
		return 0, false
	}
	program := map[string]int{"Command": 0, "CommandContext": 1}
	at, ok := program[sel.Sel.Name]
	if !ok || len(call.Args) <= at {
		return 0, false
	}
	s, ok := literal(call.Args[at])
	return at, ok && s == "git"
}

// gitCommand reads the arguments of a git call after its program, at, as
// git reads them: the options before the command, of which -C, -c, and
// takesValue take the next argument, then the command; a query met first is
// the command git runs in its place. command is "" where the call does not
// write it, or writes an argument before it the scan cannot read. kept is
// whether the -c pairs before the command, the last of each key having the
// last word as in git, leave gc.auto=0 and maintenance.auto=false: a
// --config-env that names a key takes its value from the environment, which
// the scan does not read, so it leaves that key not kept until a later pair.
func gitCommand(call *ast.CallExpr, at int) (command string, kept bool) {
	args := call.Args[at+1:]
	if call.Ellipsis.IsValid() {
		args = slices.Concat(args[:len(args)-1], spread(args[len(args)-1]))
	}
	set := map[string]string{}
	// fromEnv is a --config-env's <key>=<variable>, split at its last =.
	fromEnv := func(spec string) {
		if i := strings.LastIndex(spec, "="); i > 0 {
			delete(set, strings.ToLower(spec[:i]))
		}
	}
	for i := 0; i < len(args); i++ {
		s, ok := literal(args[i])
		if !ok {
			break
		}
		if query, ok := queries[s]; ok {
			command = query
			break
		}
		if !strings.HasPrefix(s, "-") {
			command = s
			break
		}
		if spec, ok := strings.CutPrefix(s, "--config-env="); ok {
			fromEnv(spec)
			continue
		}
		if s != "-C" && s != "-c" && !slices.Contains(takesValue, s) {
			continue
		}
		i++
		if i == len(args) {
			continue
		}
		value, ok := literal(args[i])
		if !ok {
			continue
		}
		switch s {
		case "-c":
			key, v, _ := strings.Cut(value, "=")
			set[strings.ToLower(key)] = v
		case "--config-env":
			fromEnv(value)
		}
	}
	return command, set["gc.auto"] == "0" && set["maintenance.auto"] == "false"
}

// spread is the arguments a slice passed as args... holds, as far as the
// call writes them: a []string{...}, or an append to one. What it cannot
// read stays in the list as it is, and ends the reading there.
func spread(e ast.Expr) []ast.Expr {
	switch e := e.(type) {
	case *ast.CompositeLit:
		return e.Elts
	case *ast.CallExpr:
		if !isIdent(e.Fun, "append") || len(e.Args) == 0 {
			break
		}
		args := slices.Concat(spread(e.Args[0]), e.Args[1:])
		if e.Ellipsis.IsValid() && len(e.Args) > 1 {
			args = slices.Concat(args[:len(args)-1], spread(e.Args[len(e.Args)-1]))
		}
		return args
	}
	return []ast.Expr{e}
}

// literal is e's text when e is a string literal.
func literal(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// elided gives each composite literal in f whose type is left out, as the
// one in []vcs.Repo{{Dir: d}}, the type its parent gives it: a list's
// element, or a map's key or value, a pointer's taken off.
func elided(f *ast.File) map[*ast.CompositeLit]ast.Expr {
	types := map[*ast.CompositeLit]ast.Expr{}
	give := func(e, typ ast.Expr) {
		lit, ok := e.(*ast.CompositeLit)
		if !ok || lit.Type != nil || typ == nil {
			return
		}
		if star, ok := typ.(*ast.StarExpr); ok {
			typ = star.X
		}
		types[lit] = typ
	}
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		typ := lit.Type
		if typ == nil {
			typ = types[lit]
		}
		var key, elt ast.Expr
		switch t := typ.(type) {
		case *ast.ArrayType:
			elt = t.Elt
		case *ast.MapType:
			key, elt = t.Key, t.Value
		}
		for _, e := range lit.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				give(kv.Key, key)
				give(kv.Value, elt)
			} else {
				give(e, elt)
			}
		}
		return true
	})
	return types
}

// isRepo reports whether typ names vcs.Repo: Repo in package vcs, vcs.Repo
// elsewhere.
func isRepo(f *ast.File, typ ast.Expr) bool {
	if sel, ok := typ.(*ast.SelectorExpr); ok {
		return isIdent(sel.X, "vcs") && sel.Sel.Name == "Repo"
	}
	return f.Name.Name == "vcs" && isIdent(typ, "Repo")
}

func heldLiteral(lit *ast.CompositeLit) bool {
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok && isIdent(kv.Key, "Held") && isIdent(kv.Value, "true") {
			return true
		}
	}
	return false
}

// letsLoose reports whether the assignment sets a Held field to false.
func letsLoose(a *ast.AssignStmt) bool {
	if len(a.Lhs) != len(a.Rhs) {
		return false
	}
	for i, lhs := range a.Lhs {
		if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Held" && isIdent(a.Rhs[i], "false") {
			return true
		}
	}
	return false
}

func callsNoHousekeeping(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NoHousekeeping" || isIdent(call.Fun, "NoHousekeeping") {
				found = true
			}
		}
		return !found
	})
	return found
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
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
