// Package testutil holds fixtures shared across feature tests: a temporary
// config root, throwaway git repos, and (later) a fake vendor CLI.
// It imports no feature package, so every feature's tests may import it.
package testutil

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

// TempHome points SAASY_HOME at a fresh temporary directory for the test
// and returns it.
//
// It also unsets SAASY_SESSION (config.EnvSession) for the test, so a command
// run in the root is a terminal's whatever shell the tests were started from:
// from the Architect's session, every `saasy ticket` would otherwise look for
// the session's records clone in the root. A test that wants the session's
// form sets the variable itself, after this.
func TempHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SAASY_HOME", dir)
	// t.Setenv first, so that what was there is put back when the test ends.
	t.Setenv("SAASY_SESSION", "")
	if err := os.Unsetenv("SAASY_SESSION"); err != nil {
		t.Fatal(err)
	}
	return dir
}

// SaysEach holds text, which what names in a failure, to each of facts, one by
// one, so that a failure tells which fact is gone and the words between two
// facts stay free to change.
func SaysEach(t *testing.T, what, text string, facts ...string) {
	t.Helper()
	for _, fact := range facts {
		if !strings.Contains(text, fact) {
			t.Errorf("%s does not say %q:\n%s", what, fact, text)
		}
	}
}

// RequireFoldingDisk skips the test where the disk its temporary folder is on
// minds the case of a name, as a Linux one does and a Mac's as it comes does
// not.
func RequireFoldingDisk(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "letters"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "LETTERS")); err != nil {
		t.Skip("the disk minds letter case")
	}
}

// RequireGit skips the test when git is not on PATH.
func RequireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// Git runs git in dir with identity and hooks pinned, housekeeping off
// (housekeepingOff), and neither the system nor the global config read, so
// the test never depends on the machine's git config. It fails the test on
// error and returns combined output.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitCmd(dir, args).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

// GitOut is Git returning stdout alone, trimmed: for a value the test goes
// on to use, such as a commit ID, which a warning on stderr must not join.
func GitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := gitCmd(dir, args)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// housekeepingOff are the two keys that keep git from starting its automatic
// housekeeping. A commit, a merge, a fetch, or the receive-pack a push starts
// in the repository it lands in otherwise starts a maintenance run that goes
// on writing in that repository's .git/objects after the call has returned,
// and t.TempDir's removal at the test's end then fails with "directory not
// empty" (gotchas, "No git a test starts may start git's housekeeping";
// vcs.heldConfig pins the same keys on a held repository). A git a test runs
// carries them: through Git, as -c pairs on a direct call, or in a
// repository's own config (NoHousekeeping), the one way to reach a push's
// receive-pack. TestNoTestStartsGitsHousekeeping holds the tests'
// direct git and the vcs.Repos they build to it.
var housekeepingOff = []string{"gc.auto=0", "maintenance.auto=false"}

func gitCmd(dir string, args []string) *exec.Cmd {
	pinned := []string{"-C", dir, "-c", "core.hooksPath=/dev/null"}
	for _, kv := range housekeepingOff {
		pinned = append(pinned, "-c", kv)
	}
	pinned = append(pinned, "-c", "user.name=test", "-c", "user.email=test@example.invalid")
	cmd := exec.Command("git", append(pinned, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	return cmd
}

// GitRepoWithCommit creates a repository with one commit containing README.md
// and returns its path.
func GitRepoWithCommit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "add", "README.md")
	Git(t, dir, "commit", "-q", "-m", "fixture")
	return dir
}

// Charter makes a project's charter at dir, the place config.Paths.Charter
// names: a repository on branch main with one commit that holds charter.toml
// with the given text, and no origin. dir's parent is made when it is
// missing. A test that goes on to change the charter writes the file and
// commits with Git.
func Charter(t *testing.T, dir, toml string) {
	t.Helper()
	CharterWith(t, dir, toml, nil)
}

// CharterWith is Charter with more files in the first commit, by their path
// from the charter's top: the project's own templates, under templates/.
func CharterWith(t *testing.T, dir, toml string, files map[string]string) {
	t.Helper()
	RequireGit(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "init", "-q", "-b", "main", "--template=")
	all := map[string]string{"charter.toml": toml}
	for path, content := range files {
		all[path] = content
	}
	CharterCommit(t, dir, all, "charter")
}

// CharterCommit writes files into the charter at dir, by their path from its
// top, and commits them: what a Chief's edit and `charter sync` would do. A
// charter.toml among them is completed first (Completed), unless the files
// hold a roster.toml of the test's own.
func CharterCommit(t *testing.T, dir string, files map[string]string, message string) {
	t.Helper()
	if text, ok := files["charter.toml"]; ok {
		if _, own := files["roster.toml"]; !own {
			files = maps.Clone(files)
			var roster string
			if files["charter.toml"], roster = Completed(text); roster != "" {
				files["roster.toml"] = roster
			}
		}
	}
	for path, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	Git(t, dir, "add", "-A")
	Git(t, dir, "commit", "-q", "-m", message)
}

// CharterBuilder is the text of one Builder's table in a charter.toml, with
// everything a Builder must have, its account ClaudeAccountName's.
func CharterBuilder(name, remote, policy string) string {
	return "\n[builders." + name + "]\nremote = \"" + remote + "\"\nharness = \"claudecode\"\nkind = \"code\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\npolicy = \"" + policy + "\"\naccount = \"" + ClaudeAccountName + "\"\n"
}

// ClaudeAccountName is the account CharterBuilder's Builders name, an
// anthropic account of kind api_key in a test's machine config, and
// ClaudeSecret the name of its secret, an Anthropic API key's.
const (
	ClaudeAccountName = "claude"
	ClaudeSecret      = "ANTHROPIC_API_KEY"
)

// CharterHead is the top of a charter.toml with the given ticket prefix.
func CharterHead(prefix string) string {
	return "schema_version = 1\nticket_prefix = \"" + prefix + "\"\n"
}

// The Architect's table a completed charter is given where its text has
// none, and the tier and day of every entry of the roster beside it.
const (
	ArchitectModel  = "claude-opus-5-5"
	ArchitectEffort = "xhigh"
	fixtureTier     = 5
	fixtureDay      = "2026-10-29"
)

// Completed is a charter.toml's text with what every charter holds that the
// text leaves out: threat_level 5 at its top, and the [architect]'s model and
// effort, ArchitectModel and ArchitectEffort; and the text of a roster.toml
// that turns on, at tier 5 and by saasy, the entry of the Architect's table
// and of every Builder's. A text that is not TOML is the test's own, and is
// left as it is, with no roster.
func Completed(text string) (charterText, roster string) {
	var doc map[string]any
	if _, err := toml.Decode(text, &doc); err != nil {
		return text, ""
	}
	if _, set := doc["threat_level"]; !set {
		text = "threat_level = 5\n" + text
	}
	architect, ok := doc["architect"].(map[string]any)
	if !ok {
		architect = map[string]any{}
		text += "\n[architect]\n"
	}
	for _, key := range []string{"effort", "model"} {
		if _, set := architect[key]; !set {
			value := map[string]string{"model": ArchitectModel, "effort": ArchitectEffort}[key]
			architect[key] = value
			text = strings.Replace(text, "[architect]\n", "[architect]\n"+key+" = \""+value+"\"\n", 1)
		}
	}
	str := func(table map[string]any, key, otherwise string) string {
		if s, ok := table[key].(string); ok && s != "" {
			return s
		}
		return otherwise
	}
	var b strings.Builder
	seen := map[string]bool{}
	entry := func(role string, table map[string]any, kind string) {
		fields := []string{role, str(table, "kind", kind), str(table, "harness", "claudecode"), str(table, "model", ""), str(table, "effort", "")}
		if key := strings.Join(fields, ";"); fields[3] != "" && fields[4] != "" && !seen[key] {
			seen[key] = true
			b.WriteString(RosterEntry(key))
		}
	}
	entry("architect", architect, "design")
	builders, _ := doc["builders"].(map[string]any)
	names := make([]string, 0, len(builders))
	for name := range builders {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if table, ok := builders[name].(map[string]any); ok {
			entry("builder", table, "code")
		}
	}
	return text, b.String()
}

// RosterEntry is the text of a roster.toml's entry of key, written
// role;kind;harness;model;effort: turned on, at tier 5, by saasy.
func RosterEntry(key string) string {
	f := strings.Split(key, ";")
	return fmt.Sprintf("[[entry]]\nrole = %q\nkind = %q\nharness = %q\nmodel = %q\neffort = %q\ntier = %d\nsince = %s\nreason = \"a test's fixture\"\nactive = true\nby = \"saasy\"\n\n", f[0], f[1], f[2], f[3], f[4], fixtureTier, fixtureDay)
}

// ShadowBatch is the text of a charter.toml's [[shadow_batch]] table for
// builder, written after the Builders' tables: every level, room for ten
// tickets, from the day the fixture's roster opens every entry on
// (RosterEntry), and no ended.
func ShadowBatch(builder string) string {
	return "\n[[shadow_batch]]\nbuilder = \"" + builder + "\"\nlevels = [1, 2, 3, 4, 5]\ncount = 10\nfrom = " + fixtureDay + "\n"
}

// PlantFilter plants a filter in the own git config of the repository at
// dir, and the attributes that apply it to every file, and returns the
// marker file the filter writes when git runs it. The repository must hold a
// tracked file: file, by its path from dir, is given a new timestamp, which
// is what makes git read it again through the filter: git takes a file whose
// stat data match its index as unchanged, and does not read it.
func PlantFilter(t *testing.T, dir, file string) (marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "filter-ran")
	Git(t, dir, "config", "--local", "filter.planted.clean", "sh -c 'echo ran >> "+marker+"; cat'")
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* filter=planted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(file)), later, later); err != nil {
		t.Fatal(err)
	}
	return marker
}

// PlainStatus runs `git status` in dir the plain way, with none of what
// saasy pins on its own git calls: the control for a planted vector. It
// reports whether the marker file was written.
func PlainStatus(t *testing.T, dir, marker string) bool {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "status", "--porcelain")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("plain git status in %s: %v\n%s", dir, err, out)
	}
	_, err := os.Stat(marker)
	return err == nil
}

// FakeCLI writes an executable named name that stands in for a vendor CLI:
// it records its arguments (one per line), its environment, and its stdin
// in the returned directory as args, env, and stdin, prints stdout, and
// exits with status exit. It returns the binary's path and that directory.
func FakeCLI(t *testing.T, name, stdout string, exit int) (binary, record string) {
	t.Helper()
	return FakeCLIWith(t, name, "", stdout, exit)
}

// FakeCLIWith is FakeCLI with prelude, shell text that runs first and may
// exit: for a CLI that is called in more than one way, where only one of
// the calls is the one to record. The text {record} in prelude stands for
// the record directory.
func FakeCLIWith(t *testing.T, name, prelude, stdout string, exit int) (binary, record string) {
	t.Helper()
	record = t.TempDir()
	out := filepath.Join(record, "stdout")
	if err := os.WriteFile(out, []byte(stdout), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		strings.ReplaceAll(prelude, "{record}", record) +
		"for a in \"$@\"; do printf '%s\\n' \"$a\"; done > '" + filepath.Join(record, "args") + "'\n" +
		"env > '" + filepath.Join(record, "env") + "'\n" +
		"pwd > '" + filepath.Join(record, "cwd") + "'\n" +
		"cat > '" + filepath.Join(record, "stdin") + "'\n" +
		"cat '" + out + "'\n" +
		"exit " + strconv.Itoa(exit) + "\n"
	binary = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

// BareRemote creates an empty bare repository to stand in for GitHub. Its own
// config holds the housekeeping keys: a push starts receive-pack there, which
// starts housekeeping after the push as a commit does, and reads no -c pair
// of the pushing git.
func BareRemote(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "remote.git")
	Git(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", dir)
	return NoHousekeeping(t, dir)
}

// NoHousekeeping writes the housekeeping keys (housekeepingOff) into the own
// config of the repository at dir, and returns dir: for a repository whose
// git a test does not start with them, a repository a test pushes into, of
// whatever kind, or a vcs.Repo that is not held (vcs drops the environment's
// GIT_* variables, so its own config is the one way in). A held vcs.Repo pins
// the keys itself, and its guard refuses them in its own config.
func NoHousekeeping(t *testing.T, dir string) string {
	t.Helper()
	for _, kv := range housekeepingOff {
		key, value, _ := strings.Cut(kv, "=")
		Git(t, dir, "config", "--local", key, value)
	}
	return dir
}

// CrissCross makes, in the repository at dir, two branches off its HEAD,
// ours and theirs, whose merge bases (`git merge-base --all ours theirs`) are
// n commits none of which descends from another, each adding a file of its
// own. With under, each of the n starts from a merge of its own of that many
// commits off HEAD, which are then the merge bases of any of the n with
// those before it. Each branch merges the n and then writes its content at
// path.
func CrissCross(t *testing.T, dir string, n, under int, path, ours, theirs string) {
	t.Helper()
	head := GitOut(t, dir, "rev-parse", "HEAD")
	commit := func(file, content, message string) {
		full := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		Git(t, dir, "add", "-A")
		Git(t, dir, "commit", "-q", "-m", message)
	}
	var roots, bases []string
	for i := range under {
		name := "under" + strconv.Itoa(i)
		Git(t, dir, "checkout", "-q", "-B", name, head)
		commit(name+".txt", name+"\n", name)
		roots = append(roots, name)
	}
	for i := range n {
		name := "base" + strconv.Itoa(i)
		Git(t, dir, "checkout", "-q", "-B", name, head)
		if len(roots) > 0 {
			Git(t, dir, append([]string{"merge", "-q", "--no-ff", "-m", "under " + name}, roots...)...)
		}
		commit(name+".txt", name+"\n", name)
		bases = append(bases, name)
	}
	for _, side := range [][2]string{{"ours", ours}, {"theirs", theirs}} {
		Git(t, dir, "checkout", "-q", "-B", side[0], head)
		Git(t, dir, append([]string{"merge", "-q", "--no-ff", "-m", side[0]}, bases...)...)
		commit(path, side[1], side[0]+"'s "+path)
	}
	if got := strings.Fields(GitOut(t, dir, "merge-base", "--all", "ours", "theirs")); len(got) != n {
		t.Fatalf("the criss-cross's merge bases: %v; want %d", got, n)
	}
}

// CloneOf clones remote into a fresh directory on branch main, creating the
// branch locally when the remote is still empty.
func CloneOf(t *testing.T, remote string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	Git(t, t.TempDir(), "clone", "-q", "--", remote, dir)
	Git(t, dir, "checkout", "-q", "-B", "main")
	return dir
}
