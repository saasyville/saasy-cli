package claudecode

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// subscriptionFixture is fixture's run moved onto a subscription account's
// folder under its root, with no login variable, as a sign-in leaves it and
// nothing more: its login file and its state file, each of mode 0, which no
// open by this user can read, and backups/, holding a named pipe
// (backupsPipe). Its fake session, behind the vendor prelude, records the
// environment of the load proof, of the vendor's checker, and of the session,
// sources the record folder's file early first at every start, where there is
// one, puts a named pipe in projects/ beside the run's history folder
// (projectsPipe), as another run's history would stand there, runs what body
// gives for the spec, and prints the fixture stream. An open of either pipe,
// with nobody at its other end, waits, so a launch that opened one would not
// return. It returns the fake's record folder and the boundary check's.
func subscriptionFixture(t *testing.T, body func(runner.RunSpec) string) (l *Launcher, spec runner.RunSpec, record, checked string) {
	t.Helper()
	l, spec, checked = fixture(t, "", 0)
	spec.LoginToken, spec.LoginVar = "", ""
	spec.LoginDir = config.Paths{Root: spec.Root}.Login("plan")
	if err := os.MkdirAll(filepath.Join(spec.LoginDir, "backups"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(spec.LoginDir, backupsPipe), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".credentials.json", ".claude.json"} {
		if err := os.WriteFile(filepath.Join(spec.LoginDir, name), []byte("a stand-in"), 0); err != nil {
			t.Fatal(err)
		}
	}
	record = t.TempDir()
	early := "if [ -f '{record}/early' ]; then . '{record}/early'; fi\n" +
		"for a in \"$@\"; do case \"$a\" in --init-only) env > '{record}/init-env';; doctor) env > '{record}/doctor-env';; esac; done\n"
	script := "#!/bin/sh\n" + strings.ReplaceAll(early+vendorPrelude, "{record}", record) +
		"env > '" + filepath.Join(record, "env") + "'\n" +
		"mkfifo '" + filepath.Join(spec.LoginDir, projectsPipe) + "'\n" +
		body(spec) + "\ncat '" + streamFixture(t) + "'\n"
	l.Binary = filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(l.Binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return l, spec, record, checked
}

// The named pipes subscriptionFixture leaves in its account's folder, where
// no code may look inside: one among the state file's backups, and one in
// projects/ in the place of another run's history folder.
var (
	backupsPipe  = filepath.Join("backups", ".claude.json.backup")
	projectsPipe = filepath.Join("projects", "-another-runs-clone")
)

// loginRoot is saasy's root of the subscription account's folder login, as
// the real-CLI tests are given it, <root>/logins/claude/<account>; a folder
// at another place, the layout's before among them, is refused, naming the
// place.
func loginRoot(login string) (string, error) {
	login = filepath.Clean(login)
	root := filepath.Dir(filepath.Dir(filepath.Dir(login)))
	if (config.Paths{Root: root}).Login(filepath.Base(login)) != login {
		return "", fmt.Errorf("the account's folder %s is not at <root>/logins/claude/<account>, where saasy login claude <account> signs an account in", login)
	}
	return root, nil
}

// The real-CLI tests find saasy's root from an account's folder at
// <root>/logins/claude/<account>, and refuse one directly in logins/, where
// the layout before kept it.
func TestTheRealFixtureFindsTheRootOfAnAccountsFolder(t *testing.T) {
	if root, err := loginRoot("/home/mayor/.saasy/logins/claude/personal"); err != nil || root != "/home/mayor/.saasy" {
		t.Errorf("an account's folder: %s, %v", root, err)
	}
	for _, login := range []string{"/home/mayor/.saasy/logins/personal", "/home/mayor/.saasy/logins/claude", "/home/mayor/.saasy/personal"} {
		if root, err := loginRoot(login); err == nil || !strings.Contains(err.Error(), "is not at <root>/logins/claude/<account>") {
			t.Errorf("%s: %s, %v", login, root, err)
		}
	}
}

// launchBounded is Launch, failed after a minute: a launch that opened a named
// pipe at a name of the account's folder would wait on it for ever.
func launchBounded(t *testing.T, l *Launcher, spec runner.RunSpec) (runner.RunResult, error) {
	t.Helper()
	type launched struct {
		res runner.RunResult
		err error
	}
	done := make(chan launched, 1)
	go func() {
		res, err := l.Launch(t.Context(), spec)
		done <- launched{res, err}
	}()
	select {
	case got := <-done:
		return got.res, got.err
	case <-time.After(time.Minute):
		t.Fatal("the launch did not return within a minute: something opened a file of the account's folder")
	}
	return runner.RunResult{}, nil
}

// historyBody writes the session's history into the account's folder as
// Claude Code writes it, under projects/ and session-env/ as it finds them,
// making neither: its transcript, a link beside it, and its session-env
// folder.
func historyBody(spec runner.RunSpec) string {
	history := filepath.Join(spec.LoginDir, "projects", policy.HistoryFolder(spec.Clone))
	env := filepath.Join(spec.LoginDir, "session-env", spec.RunID)
	return "mkdir '" + history + "' '" + env + "'\n" +
		"echo '{}' > '" + filepath.Join(history, spec.RunID+".jsonl") + "'\n" +
		"ln -s /etc/hosts '" + filepath.Join(history, "a-link") + "'\n" +
		": > '" + filepath.Join(env, "x") + "'\n"
}

// A Builder on a subscription account runs its session, and its boundary
// check, with CLAUDE_CONFIG_DIR its account's folder and no login variable,
// and its load proof and the checker with no login variable either, on the
// run's own config folder (TestTheLoadProofRunsOnAConfigFolderOfTheRunsOwn
// has each call); its boundary opens the folder's names and the run's own
// config folder, which the run's bounds name, and not the folder whole, nor
// session-env/ whole, nor the folders every session of the account shares;
// the boundary check tries a new file at the folder's top and a list of
// backups/. On a folder as a sign-in leaves it, the launch makes projects/
// and session-env/ (0700), where the session's history lands; after the
// session its history and its session-env folder are in the run directory and
// gone from the account's, a link among them moved as a link, and the
// transcript is found there; no file of the folder is changed, and the named
// pipes in its backups/ and projects/ are never opened, or the launch would
// not have returned.
func TestASubscriptionRunRunsOnItsAccountsFolder(t *testing.T) {
	l, spec, record, checked := subscriptionFixture(t, historyBody)
	res, err := launchBounded(t, l, spec)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	own := filepath.Join(spec.RunDir, "claude-config")
	for path, config := range map[string]string{
		filepath.Join(record, "env"): spec.LoginDir, filepath.Join(checked, "boundary-env"): spec.LoginDir,
		filepath.Join(record, "init-env"): own, filepath.Join(record, "doctor-env"): own,
	} {
		env := "\n" + readFile(t, path)
		if !strings.Contains(env, "\nCLAUDE_CONFIG_DIR="+config+"\n") {
			t.Errorf("%s: CLAUDE_CONFIG_DIR is not %s:\n%s", path, config, env)
		}
		for _, login := range []string{"CLAUDE_CODE_OAUTH_TOKEN", runner.EnvAnthropicKey, "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN", ""} {
			if strings.Contains(env, "\n"+login+"=") {
				t.Errorf("%s carries the variable %q", path, login)
			}
		}
	}

	boundary := readFile(t, filepath.Join(spec.RunDir, "sandbox.json"))
	read, write := policy.LoginOpening(spec.LoginDir, spec.Clone, spec.RunID)
	for _, path := range append(read, write...) {
		if !strings.Contains(boundary, `"`+path+`"`) {
			t.Errorf("the boundary does not open %s", path)
		}
	}
	for _, closed := range []string{`"` + spec.LoginDir + `"`, `"` + filepath.Join(spec.LoginDir, "session-env") + `"`, filepath.Join(spec.LoginDir, "sessions"), filepath.Join(spec.LoginDir, "shell-snapshots")} {
		if strings.Contains(boundary, closed) {
			t.Errorf("the boundary opens %s", closed)
		}
	}
	var opened struct {
		Filesystem struct {
			AllowRead  []string `json:"allowRead"`
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal([]byte(boundary), &opened); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(opened.Filesystem.AllowRead, own) || !slices.Contains(opened.Filesystem.AllowWrite, own) {
		t.Errorf("the boundary does not open the run's own config folder %s to reading and writing:\n%s", own, boundary)
	}
	if said, err := l.Instructed(spec); err != nil || !slices.Contains(said.RunWrites, own) {
		t.Errorf("the run's bounds do not name its own config folder: %v, %v", said.RunWrites, err)
	}
	if args := "\n" + recorded(t, checked, "boundary-args"); !strings.Contains(args, "\n--closed-write\n"+spec.LoginDir+"\n") || !strings.Contains(args, "\n--denied-read\n"+filepath.Join(spec.LoginDir, "backups")+"\n") {
		t.Errorf("the boundary check tries no new file at the folder's top, or no list of backups/:%s", args)
	}

	for _, name := range []string{"projects", "session-env"} {
		if info, err := os.Lstat(filepath.Join(spec.LoginDir, name)); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s was not made a folder of mode 0700: %v, %v", name, info, err)
		}
	}
	history := filepath.Join(spec.RunDir, "claude-history")
	moved := filepath.Join(history, "projects", policy.HistoryFolder(spec.Clone))
	if res.TranscriptPath != filepath.Join(moved, spec.RunID+".jsonl") {
		t.Errorf("the transcript is reported at %q", res.TranscriptPath)
	}
	if target, err := os.Readlink(filepath.Join(moved, "a-link")); err != nil || target != "/etc/hosts" {
		t.Errorf("the link was not moved as a link: %q, %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(history, "session-env", spec.RunID, "x")); err != nil {
		t.Errorf("the session-env folder was not moved: %v", err)
	}
	for _, gone := range []string{filepath.Join("projects", policy.HistoryFolder(spec.Clone)), filepath.Join("session-env", spec.RunID)} {
		if _, err := os.Lstat(filepath.Join(spec.LoginDir, gone)); err == nil {
			t.Errorf("%s is still in the account's folder", gone)
		}
	}
	for _, name := range []string{".credentials.json", ".claude.json"} {
		if info, err := os.Lstat(filepath.Join(spec.LoginDir, name)); err != nil || info.Mode() != 0 || info.Size() != int64(len("a stand-in")) {
			t.Errorf("%s was changed: %v, %v", name, info, err)
		}
	}
	for _, pipe := range []string{backupsPipe, projectsPipe} {
		if info, err := os.Lstat(filepath.Join(spec.LoginDir, pipe)); err != nil || info.Mode().Type() != os.ModeNamedPipe {
			t.Errorf("%s is not the named pipe it was: %v, %v", pipe, info, err)
		}
	}

	// A second launch in the run directory is refused, as for the other kinds.
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "claude-history is already there") {
		t.Errorf("a second launch: %v", err)
	}
}

// The load proof's three calls, the --init-only start and the checker's two,
// run with CLAUDE_CONFIG_DIR the run's own config folder, claude-config in its
// run directory, new and empty when the proof starts, and never the account's
// folder, whatever the account's kind; the session runs on that same folder on
// an account with a secret, and on its account's folder on a subscription
// account.
func TestTheLoadProofRunsOnAConfigFolderOfTheRunsOwn(t *testing.T) {
	for name, c := range map[string]struct {
		start   func(t *testing.T) (*Launcher, runner.RunSpec, string)
		session func(spec runner.RunSpec) string
	}{
		"a token run": {
			func(t *testing.T) (*Launcher, runner.RunSpec, string) { return fixture(t, stream(t), 0) },
			func(spec runner.RunSpec) string { return "empty\t" + filepath.Join(spec.RunDir, "claude-config") },
		},
		"a subscription run": {
			func(t *testing.T) (*Launcher, runner.RunSpec, string) {
				l, spec, record, _ := subscriptionFixture(t, historyBody)
				return l, spec, record
			},
			func(spec runner.RunSpec) string { return "holding\t" + spec.LoginDir },
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, spec, record := c.start(t)
			if _, err := launchBounded(t, l, spec); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			own := filepath.Join(spec.RunDir, "claude-config")
			want := "init\tempty\t" + own + "\ndoctor\tempty\t" + own + "\ncontrol\tempty\t" + own + "\nsession\t" + c.session(spec) + "\n"
			if got := recorded(t, record, "config-dirs"); got != want {
				t.Errorf("each call's config folder as it started:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// The load proof's three calls run without the account's key on an api_key
// account, as on a subscription account: they make no model call and need no
// login. The session alone is handed it.
func TestAnAPIKeyRunsLoadProofHoldsNoKey(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	if _, err := launchBounded(t, l, spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got, want := recorded(t, record, "api-keys"), "init\t\ndoctor\t\ncontrol\t\nsession\theld\n"; got != want {
		t.Errorf("whether each call held ANTHROPIC_API_KEY:\n%s\nwant:\n%s", got, want)
	}
}

// The account's folder is held to the names Claude Code writes at its top,
// each of its kind, after the session whatever its own end: a name not on the
// list, a link, a listed name of another kind, what a lock folder holds, and a
// name the sandbox reads as a pattern are each named, at most five, and end
// the run with the account's error, its history moved out all the same; a
// plain file beside a login name, the vendor's own, is not named. A session
// that reached a cap of its own keeps its outcome beside it.
func TestAnAccountsFolderHoldingAnotherNameEndsTheRunAsTheAccounts(t *testing.T) {
	capped := initLine("Bash", "Read") + resultLine(`"subtype":"error_max_turns","is_error":true,"num_turns":150`)
	l, spec, _, _ := subscriptionFixture(t, func(spec runner.RunSpec) string {
		at := func(name string) string { return "'" + filepath.Join(spec.LoginDir, name) + "'" }
		return historyBody(spec) +
			": > " + at("stray") + "\n" +
			"ln -s /etc/hosts " + at(".last-cleanup") + "\n" +
			": > " + at("sessions") + "\n" +
			"mkdir " + at(".oauth_refresh.lock") + " " + at("shell-snapshots") + "\n" +
			": > " + at(".oauth_refresh.lock/held") + "\n" +
			": > " + at("x*") + "\n" +
			": > " + at(".credentials.json.tmp.1.a") + "\n" +
			": > " + at(".storage-write.lock") + "\n" +
			"printf '%s' '" + capped + "'\nexit 1\n"
	})
	res, err := launchBounded(t, l, spec)
	said := ""
	if err != nil {
		said = err.Error()
	}
	for _, want := range []string{`"stray"`, `".last-cleanup" (a link)`, `"sessions" (not a folder)`, `".oauth_refresh.lock/held" (in a lock folder`, `"x*" (a name the sandbox reads as a pattern)`, "folder " + spec.LoginDir + " holds"} {
		if !strings.Contains(said, want) {
			t.Errorf("the run's end does not name %s: %v", want, err)
		}
	}
	for _, kept := range []string{".credentials.json.tmp", ".storage-write.lock", "shell-snapshots", "and 1 more"} {
		if strings.Contains(said, kept) {
			t.Errorf("the run's end names %s: %v", kept, err)
		}
	}
	if !res.Failed || res.APIError != runner.LoginFolderError || res.Outcome != "error_max_turns" {
		t.Errorf("the result is not the account's error beside the session's cap: failed %v, %q, %q", res.Failed, res.APIError, res.Outcome)
	}
	if _, err := os.Lstat(filepath.Join(spec.RunDir, "claude-history", "session-env", spec.RunID)); err != nil {
		t.Errorf("the history was not moved: %v", err)
	}
}

// A session the vendor ended on a refused login, whose account's folder is
// then found holding what Claude Code does not write there, keeps both: the
// result's LoginFolder the folder's finding, its APIError the vendor's own
// word, and the error saying what was found, then the refused login with the
// command that signs the folder in again.
func TestAFolderFoundBesideARefusedLoginKeepsTheVendorsError(t *testing.T) {
	l, spec, _, _ := subscriptionFixture(t, func(spec runner.RunSpec) string {
		login := initLine("Bash", "Read") +
			`{"type":"assistant","session_id":"` + spec.RunID + `","error":"authentication_failed","is_api_error_message":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in"}]}}` + "\n" +
			resultLine(`"subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error","result":"Not logged in","permission_denials":[]`)
		return historyBody(spec) + ": > '" + filepath.Join(spec.LoginDir, "stray") + "'\nprintf '%s' '" + login + "'\nexit 1\n"
	})
	spec.Account = "plan"
	res, err := launchBounded(t, l, spec)
	if err == nil || !strings.Contains(err.Error(), `"stray"`) || !strings.Contains(err.Error(), "had no usable login") || !strings.Contains(err.Error(), "`saasy login claude plan`") {
		t.Errorf("the launch's error: %v", err)
	}
	if !res.Failed || !res.LoginFolder || res.APIError != "authentication_failed" {
		t.Errorf("the result: failed %v, login folder %v, api error %q", res.Failed, res.LoginFolder, res.APIError)
	}
}

// A renewal's lock folder listed at the folder's top and given back before
// the check opens it, as another run's renewal ends, holds nothing, before a
// launch and after a run; and whatever stands at the name by then is held to
// the lock's kinds: a plain file is a lock taken as a file, and a link, a
// named pipe, or a folder holding a file is refused with the account's error.
func TestALockGoneBetweenTheListingAndTheOpenHoldsNothing(t *testing.T) {
	empty := t.TempDir()
	defer func(was func(string)) { lockListed = was }(lockListed)
	for name, c := range map[string]struct{ swap, want string }{
		"gone":                 {"rmdir '{lock}'", ""},
		"a plain file":         {"rmdir '{lock}' && : > '{lock}'", ""},
		"a link":               {"rmdir '{lock}' && ln -s '" + empty + "' '{lock}'", `".storage-write.lock" (a link)`},
		"a named pipe":         {"rmdir '{lock}' && mkfifo '{lock}'", `".storage-write.lock" (not a plain file)`},
		"a folder with a file": {": > '{lock}/held'", `".storage-write.lock/held" (in a lock folder`},
	} {
		for _, when := range []string{"before a launch", "after a run"} {
			swapped := false
			lockListed = func(path string) {
				if swapped || filepath.Base(path) != ".storage-write.lock" {
					return
				}
				swapped = true
				if out, err := exec.Command("sh", "-c", strings.ReplaceAll(c.swap, "{lock}", path)).CombinedOutput(); err != nil {
					t.Errorf("%s, %s: %v: %s", name, when, err, out)
				}
			}
			body := historyBody
			if when == "after a run" {
				body = func(spec runner.RunSpec) string {
					return historyBody(spec) + "mkdir '" + filepath.Join(spec.LoginDir, ".storage-write.lock") + "'\n"
				}
			}
			l, spec, _, _ := subscriptionFixture(t, body)
			if when == "before a launch" {
				if err := os.Mkdir(filepath.Join(spec.LoginDir, ".storage-write.lock"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			res, err := launchBounded(t, l, spec)
			switch {
			case !swapped:
				t.Errorf("%s, %s: the lock was never listed", name, when)
			case c.want == "" && (err != nil || res.LoginFolder || res.APIError != ""):
				t.Errorf("%s, %s: %q, %v", name, when, res.APIError, err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || !res.LoginFolder || res.APIError != runner.LoginFolderError):
				t.Errorf("%s, %s: %q, %v", name, when, res.APIError, err)
			}
		}
	}
}

// A launch that stops after the account's folder was prepared, here at the
// load proof, still moves the run's history out and holds the folder to
// Claude Code's names: a name left in the folder meanwhile, here by the fake's
// proof start writing there by the folder's path, ends the launch with the
// account's error, the proof's failure said after it.
func TestALaunchStoppedAtItsProofsHoldsTheAccountsFolder(t *testing.T) {
	l, spec, record, _ := subscriptionFixture(t, historyBody)
	early := "case \"$*\" in *--init-only*) : > '" + filepath.Join(spec.LoginDir, "left-by-the-proof") + "';; esac\n"
	for name, content := range map[string]string{"early": early, "skip-preflight-marker": ""} {
		if err := os.WriteFile(filepath.Join(record, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := launchBounded(t, l, spec)
	if err == nil || !strings.Contains(err.Error(), `"left-by-the-proof"`) || !strings.Contains(err.Error(), "and before that") || !strings.Contains(err.Error(), "did not load the run's settings file") {
		t.Errorf("a proof that failed after the folder was changed: %v", err)
	}
	if !res.Failed || res.APIError != runner.LoginFolderError || res.Duration != 0 {
		t.Errorf("the result: failed %v, %q, ran %s", res.Failed, res.APIError, res.Duration)
	}
}

// The account's folder is held to Claude Code's names before a launch too:
// one holding another name, or a listed name of another kind, refuses the
// launch with the account's error, naming what it found, before the vendor
// CLI is started or a boundary written over the folder. Its login file a
// named pipe, the refusal comes at once: the check lists the folder and opens
// nothing in it.
func TestAnAccountsFolderHoldingAnotherNameRefusesTheLaunch(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(login string) error
		want  string
	}{
		"another name": {func(login string) error { return os.WriteFile(filepath.Join(login, "planted"), nil, 0o600) }, `"planted"`},
		"a login file that is a pipe": {func(login string) error {
			file := filepath.Join(login, ".credentials.json")
			if err := os.Remove(file); err != nil {
				return err
			}
			return syscall.Mkfifo(file, 0o600)
		}, `".credentials.json" (not a plain file)`},
	} {
		l, spec, record, _ := subscriptionFixture(t, historyBody)
		if err := c.plant(spec.LoginDir); err != nil {
			t.Fatal(err)
		}
		res, err := launchBounded(t, l, spec)
		if err == nil || !strings.Contains(err.Error(), c.want) || !res.Failed || res.APIError != runner.LoginFolderError {
			t.Errorf("%s: %q, %v", name, res.APIError, err)
		}
		for _, never := range []string{filepath.Join(record, "started-as"), filepath.Join(spec.RunDir, "sandbox.json"), filepath.Join(spec.LoginDir, "projects")} {
			if _, err := os.Lstat(never); err == nil {
				t.Errorf("%s: %s is there", name, never)
			}
		}
	}
}

// Each of a renewal's two locks is Claude Code's as a plain file or as a
// folder that holds nothing, before a launch and after a run: a lock folder
// holding a file or a folder is refused, naming what it holds; a link at a
// lock's name is refused, though it leads to an empty folder; and the lock's
// owner file as a folder is refused; each with the account's error, a launch
// refused before the vendor CLI is started. A session that takes the lock by
// its folder and leaves it there, as a renewal stopped midway does, passes the
// check after its run and the next launch's.
func TestALoginLockIsAPlainFileOrAnEmptyFolder(t *testing.T) {
	empty := t.TempDir()
	rows := map[string]struct{ plant, want string }{
		"the lock's owner as a folder": {"mkdir '{login}/.oauth_refresh.lock.owner'", `".oauth_refresh.lock.owner" (not a plain file)`},
	}
	for _, lock := range loginLocks {
		at := "'{login}/" + lock + "'"
		rows[lock+" as an empty folder"] = struct{ plant, want string }{"mkdir " + at, ""}
		rows[lock+" as a plain file"] = struct{ plant, want string }{": > " + at, ""}
		rows[lock+" holding a file"] = struct{ plant, want string }{"mkdir " + at + " && : > '{login}/" + lock + "/held'", strconv.Quote(lock+"/held") + " (in a lock folder"}
		rows[lock+" holding a folder"] = struct{ plant, want string }{"mkdir -p '{login}/" + lock + "/inner'", strconv.Quote(lock+"/inner") + " (in a lock folder"}
		rows[lock+" as a link to an empty folder"] = struct{ plant, want string }{"ln -s '" + empty + "' " + at, strconv.Quote(lock) + " (a link)"}
	}
	judged := func(when, name, want string, res runner.RunResult, err error) {
		t.Helper()
		switch {
		case want == "" && (err != nil || res.APIError != ""):
			t.Errorf("%s, %s: %q, %v", when, name, res.APIError, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want) || !res.Failed || res.APIError != runner.LoginFolderError):
			t.Errorf("%s, %s: %q, %v", when, name, res.APIError, err)
		}
	}
	for name, c := range rows {
		plant := func(spec runner.RunSpec) string { return strings.ReplaceAll(c.plant, "{login}", spec.LoginDir) }

		l, spec, record, _ := subscriptionFixture(t, historyBody)
		if out, err := exec.Command("sh", "-c", plant(spec)).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		res, err := launchBounded(t, l, spec)
		judged("before a launch", name, c.want, res, err)
		if _, err := os.Lstat(filepath.Join(record, "started-as")); c.want != "" && err == nil {
			t.Errorf("before a launch, %s: the vendor CLI was started", name)
		}

		l, spec, _, _ = subscriptionFixture(t, func(spec runner.RunSpec) string { return historyBody(spec) + plant(spec) + "\n" })
		res, err = launchBounded(t, l, spec)
		judged("after a run", name, c.want, res, err)
		if c.want == "" {
			next := spec
			next.RunDir = filepath.Join(spec.Root, "runs", "next")
			res, err = launchBounded(t, l, next)
			judged("at the next launch", name, "", res, err)
		}
	}
}
