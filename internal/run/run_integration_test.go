//go:build integration

package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	scratchPR  = "https://github.com/org/api/pull/7"
	summaryMsg = "Added thing.txt.\n\n| File | Level | Why |\n|---|---|---|\n| thing.txt | 1 | a text file |"
)

// fakeHost stands in for GitHub: it records the pull request it is asked to
// open.
type fakeHost struct {
	// mu is held through each call, its callbacks among it, so that two runs
	// at once may share the host
	// (TestTheCheckoutsLockIsHeldThroughTheWholeSetup); a callback calls no
	// method of the host's. A test reads and sets the fields directly, never
	// while a call of another goroutine's can be going.
	mu          sync.Mutex
	opened      []codehost.PullRequest
	openErr     error
	accessErr   error
	protectErr  error
	identityErr error
	warnings    []string
	// onOpen runs as a pull request is opened, before the answer comes back.
	onOpen func()
	// hour is the host's clock, which a session may move: a credential is a
	// token of the hour, as an App's runs an hour. given is each call in the
	// order it was made, git's to the repository among them, with the token
	// it was handed.
	hour  int
	given []string
	// state is the rule's answer, held when empty; remote is where git
	// reaches the repository; gitAsked the token each git call was handed;
	// credErr what Credential answers once the session has ended.
	state    string
	remote   string
	gitAsked []string
	credErr  error
	ended    bool
	// head, when set, is the head OpenPR answers in place of the remote's;
	// commented is each text said on a pull request (Comment); requested each
	// reviewer asked again (RequestReview), refused with requestErr.
	head       string
	commented  []string
	requested  []string
	requestErr error
	// pull and reviews are what a round reads of its pull request, and onRule
	// runs as the rule is asked, before the base's fetch. pull, when set and
	// open, is what the host lists open for any head, as a test plays it;
	// listed are the pull requests it opened, by head, open while the head's
	// branch is on the remote, and a second for a head is refused with
	// GitHub's 422; unlisted asks are answered with none all the same, a pull
	// request another writer opened between the ask and the open.
	pull     *codehost.PullState
	reviews  *codehost.ReviewList
	onRule   func()
	listed   map[string]codehost.PullState
	unlisted int
	// pullAsked counts the asks for a pull request by its number
	// (PullRequest), and all is what the host lists of a head's pull requests
	// in any state (PullsFor). listErr is what the next ask for the open one
	// answers, once, as a host that did not answer it. onPull, when set, runs
	// as a pull request is asked for by its number, before the answer, and an
	// error it returns is the answer.
	pullAsked int
	all       []codehost.PullState
	listErr   error
	onPull    func() error
}

// OpenPullFor lists the pull request open for head: pull where a test gives
// one open, else the one the host opened for head while its branch is on the
// remote, its head the branch's tip there, or head where a test moves it;
// into base, as the adapter answers one, and none into another. Asked under a
// context that has ended, it answers that context's error, as Comment does.
func (f *fakeHost) OpenPullFor(ctx context.Context, _ codehost.Repo, head, base string) (codehost.PullState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return codehost.PullState{}, err
	}
	if err := f.listErr; err != nil {
		f.listErr = nil
		return codehost.PullState{}, err
	}
	if f.unlisted > 0 {
		f.unlisted--
		return codehost.PullState{}, nil
	}
	pr := f.openFor(head)
	switch {
	case pr.Number > 0 && pr.BaseBranch == "":
		pr.BaseBranch = base
	case pr.BaseBranch != base:
		return codehost.PullState{}, nil
	}
	return pr, nil
}

// openFor is the pull request the host holds open for head, number 0 for
// none (OpenPullFor), asked with mu held.
func (f *fakeHost) openFor(head string) codehost.PullState {
	pr, ok := f.listed[head]
	if f.pull != nil {
		pr, ok = *f.pull, f.pull.State == codehost.PullOpen
	}
	tip, err := exec.Command("git", "-C", f.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+head).Output()
	if !ok || (f.pull == nil && err != nil) {
		return codehost.PullState{}
	}
	if pr.URL == "" {
		pr.URL = scratchPR
	}
	if pr.Head = f.head; pr.Head == "" {
		pr.Head = strings.TrimSpace(string(tip))
	}
	return pr
}

func (f *fakeHost) Comment(ctx context.Context, _ codehost.Repo, number int, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.commented = append(f.commented, fmt.Sprintf("%d: %s", number, text))
	return nil
}

func (f *fakeHost) PullsFor(ctx context.Context, _ codehost.Repo, _, _ string) ([]codehost.PullState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.all, ctx.Err()
}

func (f *fakeHost) RequestReview(_ context.Context, _ codehost.Repo, number int, login string) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requested = append(f.requested, fmt.Sprintf("%d: %s", number, login))
	return time.Time{}, f.requestErr
}

func (f *fakeHost) Identity(context.Context, codehost.Repo) (codehost.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.given = append(f.given, "Identity")
	return codehost.Identity{Mode: config.IdentityToken, Login: "mayor", Weaker: true}, f.identityErr
}

func (f *fakeHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.credential()
}

// credential is Credential's answer, asked with mu held (CheckRule).
func (f *fakeHost) credential() (codehost.Credential, error) {
	if f.ended && f.credErr != nil {
		return codehost.Credential{}, f.credErr
	}
	return codehost.Credential{Token: runner.Secret(fmt.Sprintf("ghs_installationTokenOfHour%02d", f.hour))}, nil
}

func (f *fakeHost) CheckAccess(_ context.Context, _ codehost.Repo, cred codehost.Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.given = append(f.given, "CheckAccess "+cred.Token.Reveal())
	return f.accessErr
}

func (f *fakeHost) OpenPR(_ context.Context, cred codehost.Credential, pr codehost.PullRequest) (codehost.Opened, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.given = append(f.given, "OpenPR "+cred.Token.Reveal())
	if f.openErr != nil {
		return codehost.Opened{}, f.openErr
	}
	if f.onOpen != nil {
		f.onOpen()
	}
	if f.openFor(pr.Head).Number > 0 {
		return codehost.Opened{}, &codehost.PullExistsError{Repo: pr.Repo, Head: pr.Head, Status: 422}
	}
	f.opened = append(f.opened, pr)
	if f.listed == nil {
		f.listed = map[string]codehost.PullState{}
	}
	f.listed[pr.Head] = codehost.PullState{Number: 7, URL: scratchPR, State: codehost.PullOpen, HeadBranch: pr.Head, HeadRepo: "org/api", HeadRepoID: 1, BaseRepoID: 1}
	// The head the branch is at on the remote, as GitHub answers it, or the
	// one a test plays the host moving it to.
	head := f.head
	if out, err := exec.Command("git", "-C", f.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+pr.Head).Output(); err == nil && head == "" {
		head = strings.TrimSpace(string(out))
	}
	return codehost.Opened{URL: scratchPR, Number: 7, Head: head}, nil
}

// CheckRule asks its own credential, as an adapter does. The rule is held
// unless state says otherwise.
func (f *fakeHost) CheckRule(context.Context, codehost.Repo, string) (codehost.Rule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cred, _ := f.credential()
	f.given = append(f.given, "CheckRule "+cred.Token.Reveal())
	if f.onRule != nil {
		f.onRule()
	}
	state := f.state
	if state == "" {
		state = codehost.RuleHeld
	}
	return codehost.Rule{State: state, Reason: "the stand-in host says " + state, Warnings: f.warnings}, f.protectErr
}

// GitRemote is the scratch's bare remote, a folder, which takes no header:
// every call git makes to the Builder's repository is handed its address,
// and the credential is asked for before each (gitAsked).
func (f *fakeHost) GitRemote(_ codehost.Repo, cred codehost.Credential) (string, runner.Secret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gitAsked = append(f.gitAsked, cred.Token.Reveal())
	f.given = append(f.given, "git "+cred.Token.Reveal())
	return f.remote, "", nil
}

// PullRequest is the pull request the host holds by its number, as a run asks
// again after its gate for the one it found open before it: pull where a test
// gives one, else the one the host opened; its head the branch's tip on the
// remote, or head where a test moves it, and its base main where the test
// names none.
func (f *fakeHost) PullRequest(_ context.Context, _ codehost.Repo, number int) (codehost.PullState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pullAsked++
	if f.onPull != nil {
		if err := f.onPull(); err != nil {
			return codehost.PullState{}, err
		}
	}
	var pr codehost.PullState
	if f.pull != nil {
		pr = *f.pull
	}
	for _, l := range f.listed {
		if f.pull == nil && l.Number == number {
			pr = l
		}
	}
	if pr.Number != number {
		return codehost.PullState{}, fmt.Errorf("the stand-in host holds no pull request %d", number)
	}
	if pr.BaseBranch == "" {
		pr.BaseBranch = baseBranch
	}
	if pr.Head = f.head; pr.Head == "" {
		tip, err := exec.Command("git", "-C", f.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+pr.HeadBranch).Output()
		if err != nil {
			return codehost.PullState{}, fmt.Errorf("the stand-in host's pull request %d has no head on the remote: %v", number, err)
		}
		pr.Head = strings.TrimSpace(string(tip))
	}
	pr.URL = ""
	return pr, nil
}

func (f *fakeHost) Reviews(context.Context, codehost.Repo, int, string) (codehost.ReviewList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reviews == nil {
		return codehost.ReviewList{}, errors.New("a run reads no review")
	}
	return *f.reviews, nil
}

func (f *fakeHost) Diff(context.Context, codehost.Repo, int) (codehost.PullDiff, error) {
	return codehost.PullDiff{}, errors.New("a run reads no diff")
}

// fakeSession stands in for the launcher: work plays the Builder in the
// run's clone, and the result is what a session of that kind reports.
type fakeSession struct {
	t        *testing.T
	work     func(spec runner.RunSpec)
	result   func(spec runner.RunSpec) (runner.RunResult, error)
	spec     runner.RunSpec
	launched int
	// notReady is what Ready answers: a machine a launch cannot happen on.
	notReady error
	// instructed is what Instructed answers, nil for the spec as it was given.
	instructed func(spec runner.RunSpec) (runner.RunSpec, error)
}

func (f *fakeSession) Ready() error { return f.notReady }

func (f *fakeSession) Instructed(spec runner.RunSpec) (runner.RunSpec, error) {
	if f.instructed == nil {
		return spec, nil
	}
	return f.instructed(spec)
}

func (f *fakeSession) Launch(_ context.Context, spec runner.RunSpec) (runner.RunResult, error) {
	f.launched++
	f.spec = spec
	if f.work != nil {
		f.work(spec)
	}
	if f.result != nil {
		return f.result(spec)
	}
	return goodResult(spec), nil
}

func goodResult(spec runner.RunSpec) runner.RunResult {
	return runner.RunResult{
		SessionID: spec.RunID, Outcome: "success", Summary: "done", CostUSD: 0.42, Turns: 7,
		Model: "claude-fable-5-1", CLIVersion: "9.9.9", Duration: time.Second,
		Denials: []runner.Denial{
			{Tool: "Bash", Input: "git push origin HEAD"},
			{Tool: "Write", Input: "/etc/hosts"},
		},
		TranscriptPath: filepath.Join(spec.RunDir, "claude-config", "projects", "x", spec.RunID+".jsonl"),
		StreamPath:     filepath.Join(spec.RunDir, "stream.jsonl"),
	}
}

// builderCommit commits one file in the run's clone, as a Builder would.
func builderCommit(t *testing.T, spec runner.RunSpec, file, content string) {
	t.Helper()
	path := filepath.Join(spec.Clone, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, spec.Clone, "add", "-A")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "add "+file, "-m", vcs.TicketTrailer+": "+spec.Ticket)
}

// bridgeCall makes one call through the run's bridge folders, signed with
// the run's token, and waits for the broker's answer.
func bridgeCall(t *testing.T, spec runner.RunSpec, tool string, args any) bridge.Answer {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	folders := bridge.FoldersIn(spec.RunDir)
	call := bridge.Call{ID: bridge.NewCallID(), Tool: tool, Args: raw}
	call.Sign(spec.BridgeToken.Reveal())
	if err := folders.WriteCall(call); err != nil {
		t.Fatalf("writing a bridge call: %v", err)
	}
	answer, err := folders.WaitAnswer(call.ID, 20*time.Second)
	if err != nil {
		t.Fatalf("the broker did not answer %s: %v", tool, err)
	}
	return answer
}

// goodWork is a session that does its ticket: one commit, and a summary on
// the ticket through the bridge.
func goodWork(t *testing.T) func(runner.RunSpec) {
	return func(spec runner.RunSpec) {
		builderCommit(t, spec, "thing.txt", "the thing\n")
		if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": summaryMsg}); a.Error != "" {
			t.Fatalf("the summary comment was refused: %s", a.Error)
		}
	}
}

// scratch is a whole saasy root on a scratch repo: a bare remote with one
// commit standing in for GitHub's copy, a project with one Builder, a studio,
// a records repo, and a Driver whose session and code host are stand-ins. The
// gate is the real one: a repo with no gate settings at its base has no command
// to run, so the gate judges the diff and needs no sandbox.
// plainPreset is the preset the scratch project's Builder runs under: no
// command allowed, nothing to prefetch.
const plainPreset = "name = \"plain\"\nallow = []\n"

type scratch struct {
	t       *testing.T
	p       config.Paths
	svc     *ticket.Service
	remote  string
	seed    string
	host    *fakeHost
	session *fakeSession
	driver  *Driver
	// ctx is the context a run is started with, and cancel the interrupt.
	ctx    context.Context
	cancel context.CancelFunc
	// last is the ticket filed last.
	last *ticket.Ticket
}

func newScratch(t *testing.T, base map[string]string) *scratch {
	t.Helper()
	testutil.RequireGit(t)
	if runtime.GOOS != "darwin" {
		t.Skip("the gate runs on macOS only")
	}
	// The root is handed to the service and the Driver, which take it as a
	// value, and is never set in the process's environment: scratch runs go
	// side by side.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}

	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	files := map[string]string{"README.md": "scratch\n"}
	for name, content := range base {
		files[name] = content
	}
	for name, content := range files {
		writeStudio(t, seed, name, content)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "base")
	testutil.Git(t, seed, "push", "-q", "origin", "main")

	cfg := config.Default()
	cfg.Projects = map[string]config.Project{"proj": {}}
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {testutil.ClaudeAccountName: claudeAccount}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err = config.Read(p); err != nil {
		t.Fatal(err)
	}
	// The project's charter, with its one Builder, read once: the service and
	// the Driver take everything from this commit. With a preset of the test's
	// own, the project's, in the charter: no command, nothing to prefetch.
	testutil.CharterWith(t, p.Charter("proj"), testutil.CharterHead("sv")+testutil.CharterBuilder("api", remote, "plain"),
		map[string]string{"templates/presets/plain.toml": plainPreset})
	ch, err := charter.At(p, "proj", cfg.Projects["proj"]).OpenForRun(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	writeStudio(t, p.Studio("proj"), "blueprints/knowledge/architecture.md", "# Architecture\n\n## 8. Safeguards\n")
	writeStudio(t, p.Studio("proj"), "blueprints/"+decisionFile, "# "+aDecision+"\n")
	writeStudio(t, p.Studio("proj"), "blueprints/"+specFile, goodSpec)
	if err := vcs.Init(t.Context(), p.Records("proj")); err != nil {
		t.Fatal(err)
	}

	var warnings bytes.Buffer
	svc, err := ticket.NewService(t.Context(), &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &warnings}, p, cfg.Projects["proj"], ch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Index.Close() })
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}

	s := &scratch{t: t, p: p, svc: svc, remote: remote, seed: seed, host: &fakeHost{remote: remote}, session: &fakeSession{t: t, work: goodWork(t)}}
	s.ctx, s.cancel = context.WithCancel(t.Context())
	t.Cleanup(s.cancel)
	s.driver = &Driver{
		Paths: p, Config: cfg, Project: "proj", Charter: ch, Service: svc,
		Secrets:  Secrets{Accounts: map[string]runner.Secret{testutil.ClaudeSecret: testLogin}, GitHub: testGitHub},
		Launcher: s.session, Gate: &gate.Gate{},
		Host: func(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
			return s.host, codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"}, nil
		},
		Versions: func(context.Context) map[string]string { return map[string]string{"saasy": "test"} },
		Home:     t.TempDir(),
	}
	return s
}

// turnOn adds the entry of key to the charter's roster, as `saasy roster
// add` would, and commits it.
func (s *scratch) turnOn(key string) {
	s.t.Helper()
	held, err := os.ReadFile(filepath.Join(s.p.Charter("proj"), "roster.toml"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.charterCommit(map[string]string{"roster.toml": string(held) + testutil.RosterEntry(key)}, "roster add "+key)
}

// charterCommit commits files into the project's charter, as the Chief's
// edit and `charter sync` would, and gives the Driver the charter as the
// command would open it for the next run: a command opens the charter once
// and makes its Driver from that commit, so a Driver made at setup
// knows nothing of a later commit.
func (s *scratch) charterCommit(files map[string]string, message string) {
	s.t.Helper()
	testutil.CharterCommit(s.t, s.p.Charter("proj"), files, message)
	ch, err := charter.At(s.p, "proj", s.driver.Config.Projects["proj"]).OpenForRun(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	s.driver.Charter = ch
}

// ticket files a task for the Builder that passes preflight, at level 2,
// which preflight requires and the fixture's tier 5 takes; its criteria are
// its body's.
func (s *scratch) ticket(body string) *ticket.Ticket {
	s.t.Helper()
	tk, err := s.svc.Create(s.t.Context(), ticket.Ticket{To: "api", Title: "Add a thing", Body: body, Level: 2})
	if err != nil {
		s.t.Fatal(err)
	}
	s.last = tk
	return tk
}

func (s *scratch) read(id string) *ticket.Ticket {
	s.t.Helper()
	tk, err := s.svc.Store.ReadTicket(id)
	if err != nil {
		s.t.Fatal(err)
	}
	return tk
}

// transitions lists the subjects of saasy's own commits in the records repo,
// oldest first.
func (s *scratch) transitions() []string {
	s.t.Helper()
	var out []string
	for _, line := range strings.Split(testutil.GitOut(s.t, s.p.Records("proj"), "log", "--reverse", "--format=%an|%s"), "\n") {
		if subject, ok := strings.CutPrefix(line, config.ActorSaasy+"|"); ok {
			out = append(out, subject)
		}
	}
	return out
}

// runs lists the run records in the records repo.
func (s *scratch) runs() []string {
	entries, _ := os.ReadDir(s.p.RunRecords("proj"))
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".json"))
	}
	return names
}

func (s *scratch) onRemote(branch string) bool {
	return exec.Command("git", "-C", s.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func (s *scratch) clones() []string {
	entries, _ := os.ReadDir(s.p.BuilderClones("proj", "api"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A run record holds the charter's commit, the one the run read its Builder
// from, whatever the charter's folder has come to hold since. A run with no
// session of its own names the commit it was started under.
func TestTheRunRecordNamesTheChartersCommit(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	opened := s.driver.Charter.Commit
	if head := testutil.GitOut(t, s.p.Charter("proj"), "rev-parse", "HEAD"); opened != head {
		t.Fatalf("the charter was opened at %s, and its clone is at %s", opened, head)
	}
	// The charter moves on after the command opened it: a second Builder is
	// registered and committed while the run is going.
	work := s.session.work
	s.session.work = func(spec runner.RunSpec) {
		defer work(spec)
		file := filepath.Join(s.p.Charter("proj"), "charter.toml")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(file, append(raw, testutil.CharterBuilder("web", "git@github.com:org/web.git", "plain")...), 0o644); err != nil {
			t.Error(err)
		}
		testutil.Git(t, s.p.Charter("proj"), "commit", "-q", "-a", "-m", "register web")
	}

	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatalf("the run record: %v", err)
	}
	if rec.CharterCommit != opened {
		t.Errorf("the record names the charter's commit %q, want the one the run was opened with, %s", rec.CharterCommit, opened)
	}
	if now := testutil.GitOut(t, s.p.Charter("proj"), "rev-parse", "HEAD"); now == opened {
		t.Fatal("the charter did not move during the run: the test shows nothing")
	}
	// The one commit held for the whole run: the Builder registered meanwhile
	// is not one the run's own service takes a note for.
	if _, err := s.svc.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "to a builder the run's charter does not hold"}); err == nil || !strings.Contains(err.Error(), "not a registered builder") {
		t.Errorf("a Builder registered after the charter was opened was taken as an addressee: %v", err)
	}
	// This machine's own copy of the record carries it too.
	local, err := kept(s.p, res.RunID)
	if err != nil || local.CharterCommit != opened {
		t.Errorf("this machine's copy of the record: %+v, %v", local, err)
	}
}

// A Builder's harness is read from its harness key, and a run's record names
// it in its entry's harness since the records' version 2, and vendor no more.
func TestTheHarnessIsNamedHarness(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	if h := s.driver.Charter.Builders["api"].Harness; h != config.VendorClaudeCode {
		t.Fatalf("the Builder's harness is %q", h)
	}
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(s.p.RunRecords("proj"), res.RunID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Vendor json.RawMessage `json:"vendor"`
		Entry  struct{ Harness string }
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields.Entry.Harness != config.VendorClaudeCode || fields.Vendor != nil {
		t.Errorf("the run's record: entry's harness %q, vendor %s", fields.Entry.Harness, fields.Vendor)
	}
}

// A ticket run end to end against a scratch repo leaves the ticket in_review,
// a run record with cost and transcript path, a pull request whose body is the
// template's, and one records commit per transition.
func TestATicketRunsEndToEndToAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	// A branch that requires no pull request holds no rule: the
	// run by hand goes on, and warns with the line.
	s.host.state, s.host.warnings = codehost.RuleNotHeld, []string{"main of org/api was not found to require a pull request"}
	tk := s.ticket(goodBody)
	base := testutil.GitOut(t, s.seed, "rev-parse", "HEAD")

	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	branch := "agent/api/" + tk.ID + "-add-a-thing"
	if res.Status != ticket.StatusInReview || res.PRURL != scratchPR || res.Branch != branch || res.Turns != 7 || res.CostUSD != 0.42 || res.Denials != 2 {
		t.Errorf("result = %+v", res)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "require a pull request") {
		t.Errorf("a missing protection rule is a warning of the run: %v", res.Warnings)
	}

	// The ticket: in_review, with the Builder's summary and saasy's line.
	got := s.read(tk.ID)
	if got.Status != ticket.StatusInReview || len(got.Comments) != 2 {
		t.Fatalf("the ticket after the run: %s, %d comments", got.Status, len(got.Comments))
	}
	if c := got.Comments[0]; c.Author != "builder:api" || c.Run != res.RunID || c.Text != summaryMsg {
		t.Errorf("the Builder's summary: %+v", c)
	}
	if c := got.Comments[1]; c.Author != config.ActorSaasy || c.Run != res.RunID || !strings.Contains(c.Text, scratchPR) {
		t.Errorf("saasy's comment: %+v", c)
	}

	// The run record.
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatalf("the run record: %v", err)
	}
	tip := testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+branch)
	if rec.Status != ticket.StatusInReview || rec.Failure != nil || rec.PRURL != scratchPR || rec.EndedAt == nil {
		t.Errorf("the record's ending: %+v", rec)
	}
	if rec.CostUSD != 0.42 || rec.Turns != 7 || !strings.HasSuffix(rec.TranscriptPath, res.RunID+".jsonl") || rec.ExitStatus == nil || *rec.ExitStatus != 0 || rec.Outcome != "success" {
		t.Errorf("the record's session: %+v", rec)
	}
	if rec.Branch != branch || rec.BaseCommit != base || rec.VerifiedCommit != tip {
		t.Errorf("the record's commits: branch %s, base %s, verified %s; want %s, %s, %s", rec.Branch, rec.BaseCommit, rec.VerifiedCommit, branch, base, tip)
	}
	if len(rec.Denials) != 2 || rec.Denials[0] != (ticket.RunDenial{Tool: "Bash", Input: "git push origin HEAD"}) {
		t.Errorf("the record's denials: %+v", rec.Denials)
	}
	if rec.Model != "claude-fable-5-1" || rec.ModelRan != "claude-fable-5-1" || rec.Swapped || rec.Effort != "high" || rec.Versions["claude"] != "9.9.9" || rec.Versions["saasy"] != "test" {
		t.Errorf("the record's model and versions: %+v", rec)
	}
	if rec.Sources == nil || *rec.Sources != (ticket.RunSources{Preset: "plain", PresetFrom: "charter", ProtocolFrom: "embedded", HooksFrom: "embedded", LevelsFrom: "embedded", TicketFrom: "embedded", BudgetsFrom: "embedded"}) {
		t.Errorf("the record's sources: %+v", rec.Sources)
	}
	if rec.Limits == nil || rec.Limits.MaxDiffLines != config.DefaultLimits.MaxDiffLines || rec.Limits.MaxTurns != config.DefaultLimits.MaxTurns {
		t.Errorf("the record's limits: %+v", rec.Limits)
	}
	if len(rec.Gate) == 0 || rec.DiffLines != 1 || !strings.Contains(strings.Join(rec.GateNotes, "\n"), "has no "+gate.File) {
		t.Errorf("the record's gate: %+v, %d lines, notes %v", rec.Gate, rec.DiffLines, rec.GateNotes)
	}

	// One records commit per transition, saasy's, naming the run.
	want := []string{"claimed", "in_progress", "verifying", "in_review"}
	subjects := s.transitions()
	if len(subjects) != len(want) {
		t.Fatalf("saasy's commits in the records repo: %q", subjects)
	}
	for i, status := range want {
		if subjects[i] != "run "+res.RunID+": ticket "+tk.ID+" "+status {
			t.Errorf("commit %d = %q, want the transition to %s", i, subjects[i], status)
		}
	}
	if body := testutil.GitOut(t, s.p.Records("proj"), "log", "-1", "--format=%B"); !strings.Contains(body, ticket.RunTrailer+": "+res.RunID) || !strings.Contains(body, ticket.AuthorTrailer+": "+config.ActorSaasy) {
		t.Errorf("a transition's commit names the run and saasy in its trailers:\n%s", body)
	}
	// Each of saasy's commits holds the ticket and the run's record, both.
	for _, commit := range strings.Fields(testutil.GitOut(t, s.p.Records("proj"), "log", "--author="+config.ActorSaasy, "--format=%H")) {
		paths := testutil.GitOut(t, s.p.Records("proj"), "show", "--name-only", "--format=", commit)
		if !strings.Contains(paths, "runs/"+res.RunID+".json") || !strings.Contains(paths, "tickets/"+tk.ID+".json") {
			t.Errorf("a transition's commit holds the ticket and the run's record together, got:\n%s", paths)
		}
	}
	if status := testutil.GitOut(t, s.p.Records("proj"), "status", "--porcelain"); status != "" {
		t.Errorf("the records repo has uncommitted changes after the run:\n%s", status)
	}
	// What was sent as the pull request is in the run directory.
	if text, err := os.ReadFile(filepath.Join(res.RunDir, pullRequestFile)); err != nil || !strings.HasPrefix(string(text), "Add a thing ("+tk.ID+")\n\n## Builder's summary") {
		t.Errorf("the run directory's copy of the pull request: %v\n%s", err, text)
	}

	// The pull request.
	if len(s.host.opened) != 1 {
		t.Fatalf("pull requests opened: %d", len(s.host.opened))
	}
	pr := s.host.opened[0]
	if pr.Head != branch || pr.Base != "main" || pr.Title != "Add a thing ("+tk.ID+")" {
		t.Errorf("the pull request: head %q, base %q, title %q", pr.Head, pr.Base, pr.Title)
	}
	for _, part := range []string{
		"## Builder's summary", "Added thing.txt.", "| thing.txt | 1 | a text file |",
		"## Gate", "## Run\n\n- denials: 2 (tool calls the session was refused; the run record lists each)\n",
		"- model `claude-fable-5-1`, effort `high`, 7 turns, $0.42\n",
		"\nTicket: " + tk.ID + "\nRun: " + res.RunID + "\n",
	} {
		if !strings.Contains(pr.Body, part) {
			t.Errorf("the pull request's body lacks %q:\n%s", part, pr.Body)
		}
	}

	// What the session was handed.
	spec := s.session.spec
	if spec.RunID != res.RunID || spec.Ticket != tk.ID || spec.LoginToken.Reveal() != testLogin || spec.BridgeToken == "" {
		t.Errorf("the launch: %+v", spec)
	}
	if spec.AuthorName != "builder:api" || spec.AuthorEmail != "api@builders.saasy.invalid" || spec.Model != "claude-fable-5-1" || spec.Effort != "high" {
		t.Errorf("the launch's identity and model: %q <%s>, %s, %s", spec.AuthorName, spec.AuthorEmail, spec.Model, spec.Effort)
	}
	blueprints := s.p.Blueprints("proj")
	if len(spec.ReadOnly) != 1 || spec.ReadOnly[0] != blueprints {
		t.Errorf("the session reads the studio's blueprints and nothing else of the studio: %v", spec.ReadOnly)
	}
	for _, part := range []string{
		"Title: Add a thing", filepath.Join(blueprints, specFile),
		"- thing.txt holds the thing.", "This run's ID is " + res.RunID,
		// The risk levels themselves, not a path to them.
		"| What the change does | Boundary | Core | Elsewhere |",
	} {
		if !strings.Contains(spec.Prompt, part) {
			t.Errorf("the prompt lacks %q:\n%s", part, spec.Prompt)
		}
	}
	if strings.Contains(spec.Prompt, filepath.Join(res.RunDir, riskLevelsFile)) {
		t.Errorf("the prompt sends the session to a file its Read rules do not reach:\n%s", spec.Prompt)
	}
	if !strings.Contains(spec.Instructions, "2000 lines for this run") || spec.Limits.MaxTurns != config.DefaultLimits.MaxTurns {
		t.Errorf("the instructions carry the run's diff limit, and the launch its limits: %+v", spec.Limits)
	}
	// With no rule of the project's in force here, saasy's own two groups, and
	// no commit of the studio's rules on the record.
	if !strings.Contains(spec.Rules.Default, "`saasy-the-codes-way`") || !strings.Contains(spec.Rules.Safety, "`saasy-keep-the-tests`") || spec.Rules.Project != "" || rec.RulesCommit != "" {
		t.Errorf("the run's rules, of commit %q: %+v", rec.RulesCommit, spec.Rules)
	}
	if _, err := os.Stat(filepath.Join(res.RunDir, riskLevelsFile)); err != nil {
		t.Errorf("the run's copy of the risk levels: %v", err)
	}

	// The clone is gone once the pull request is open, and the locks are free.
	if res.Clone != "" || len(s.clones()) != 0 {
		t.Errorf("the clone of a run that opened its pull request is removed: %q, %v", res.Clone, s.clones())
	}
	release, err := acquireTicketLock(s.p, "proj", tk.ID, "after", false)
	if err != nil {
		t.Fatalf("the ticket's lock is held after the run: %v", err)
	}
	release()
	if locks, err := RunLocks(s.p, "proj"); err != nil || len(locks) != 0 {
		t.Errorf("the run's own lock file stands after the run: %+v, %v", locks, err)
	}
}

// An override in the charter is what a run uses, and its record says so, for
// that file alone. A copy planted in the retired templates folder reaches no
// run.
func TestAnOverrideInTheCharterWins(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	carried := func(name string) string {
		t.Helper()
		raw, _, err := templates.Read(templates.Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	// The project's own Builder's instructions, risk levels, and ticket
	// template, committed, the template's sections in an order of its own, which
	// preflight holds the body to.
	s.charterCommit(map[string]string{
		"templates/instructions/builder.md.tmpl": carried("instructions/builder.md.tmpl") + "\nA line of the project's own.\n",
		"templates/risk-levels.md":               "# Levels\n\nEverything is level 3 here.\n",
		"templates/ticket.md.tmpl":               "## Inputs\n\nThe project's own ticket shape for {{.Builder.Name}}.\n\n## Notes\n\n## Acceptance\n\n## Goal\n",
	}, "overrides")

	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("a charter's override is what a project chose, not a warning: %q", res.Warnings)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	want := ticket.RunSources{Preset: "plain", PresetFrom: "charter", ProtocolFrom: "charter", HooksFrom: "embedded", LevelsFrom: "charter", TicketFrom: "charter", BudgetsFrom: "embedded"}
	if rec.Sources == nil || *rec.Sources != want {
		t.Errorf("the record says charter for the files the charter gave, and embedded for the rest: %+v", rec.Sources)
	}
	if !strings.Contains(s.session.spec.Instructions, "A line of the project's own.") {
		t.Error("the charter's Builder's instructions are the ones the run uses")
	}
	if !strings.Contains(s.session.spec.Prompt, "Everything is level 3 here.") {
		t.Error("the charter's risk levels are the ones the run hands over")
	}
	// The ticket template, rendered for the Builder, is in the ticket
	// skill the run wrote (TestBuiltInSkillsComeFromTheRunDirectory
	// has the rest of the skills).
	skill, err := os.ReadFile(filepath.Join(res.RunDir, "skills", "shared", "saasy-ticket", "SKILL.md"))
	if err != nil || !strings.Contains(string(skill), "## The ticket template\n\n## Inputs\n\nThe project's own ticket shape for api.") {
		t.Errorf("the ticket skill carries the project's ticket template: %v\n%s", err, skill)
	}
}

// A Builder's session is handed the built-in skills from a copy the run writes
// into its run directory, with the studio's folders, and the size-budget hook
// reads the run's budgets. Neither retired folder is handed over: Builder's
// instructions planted in the retired templates folder and a skill planted in
// the retired skills folder reach no run, and both folders are named.
func TestBuiltInSkillsComeFromTheRunDirectory(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	raw, _, err := templates.Read(templates.Set{}, "instructions/builder.md.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	writeStudio(t, s.p.Templates(), "instructions/builder.md.tmpl", string(raw)+"\nA line of an installed copy.\n")
	writeStudio(t, s.p.Skills(), "shared/home-made/SKILL.md", "---\nname: home-made\ndescription: A skill put here by hand.\n---\n\nText.\n")
	// The project's own budgets: the hook is to read them from the run. (A
	// tier of 3 lines here refused the ticket at preflight, which reads the
	// charter's budgets too: the spec was over it.)
	s.charterCommit(map[string]string{"templates/budgets.toml": "[[tier]]\nname = \"roomy\"\nlines = 9000\npaths = [\"**/*.md\"]\n"}, "budgets")

	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	spec := s.session.spec
	builtin := filepath.Join(res.RunDir, "skills")
	want := []string{filepath.Join(builtin, "builder"), filepath.Join(builtin, "shared"), filepath.Join(s.p.StudioSkills("proj"), "builder"), filepath.Join(s.p.StudioSkills("proj"), "shared")}
	if strings.Join(spec.SkillDirs, " ") != strings.Join(want, " ") {
		t.Errorf("SkillDirs = %v, want %v", spec.SkillDirs, want)
	}
	for _, name := range []string{"saasy-ticket", "saasy-risk-levels"} {
		if _, err := os.Stat(filepath.Join(builtin, "shared", name, "SKILL.md")); err != nil {
			t.Errorf("the run directory holds the built-in skill %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(builtin, "shared", "home-made")); err == nil {
		t.Error("the planted skill reached the run directory")
	}
	if strings.Contains(spec.Instructions, "an installed copy") {
		t.Error("the planted instructions reached the run, from a folder no run reads")
	}
	if !strings.Contains(string(spec.Budgets), "roomy") {
		t.Errorf("the run's budgets are the charter's: %q", spec.Budgets)
	}
	if len(res.Warnings) != 2 || !strings.Contains(res.Warnings[0], s.p.Templates()) || !strings.Contains(res.Warnings[1], s.p.Skills()) || !strings.Contains(res.Warnings[0], "no longer reads it") {
		t.Errorf("the run names each retired folder once: %q", res.Warnings)
	}
}

// Before its claim a run has its launcher list the skills the launch will
// pass, the built-in ones written into its run directory already beside the
// studio's (runner.Instructor), checks every part of the instructions but the
// repository's files with that list, and carries the same text to the launch; a
// run refused there leaves no run directory. The refusals past InstructionsMax
// are rows of
// TestARefusedRunClaimsNothing, the text runner's test of this name, and the
// launch passing the carried list claudecode's.
func TestOneInstructionsTextForEitherHarness(t *testing.T) {
	const list = "\n\n## Skills\n\n- `saasy:saasy-ticket`: the run's own list.\n"
	s := newScratch(t, nil)
	var given runner.RunSpec
	written := false
	s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
		_, err := os.Stat(filepath.Join(spec.SkillDirs[1], "saasy-risk-levels", "SKILL.md"))
		written = err == nil && s.session.launched == 0
		// What a real launcher says of it, but for the list.
		given, err = (&claudecode.Launcher{}).Instructed(spec)
		given.SkillList = list
		return given, err
	}
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The run directory as the launch writes it into the bounds, every link
	// resolved.
	real, err := filepath.EvalSymlinks(res.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	if !written || given.RunDir != real || !slices.Equal(given.SkillDirs, s.session.spec.SkillDirs) || s.session.spec.SkillList != list {
		t.Errorf("the list was not made before the launch from the skills it passes, nor carried: written %v, %q, %v and %v", written, s.session.spec.SkillList, given.SkillDirs, s.session.spec.SkillDirs)
	}

	s = newScratch(t, nil)
	s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
		given = spec
		spec.SkillList = strings.Repeat("x", runner.InstructionsMax)
		return spec, nil
	}
	if _, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID); err == nil || s.session.launched != 0 {
		t.Fatalf("a list past the cap: %v", err)
	}
	if _, err := os.Stat(given.RunDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run refused before its claim left its run directory: %v", err)
	}

	// A write of the built-in skills that fails after the first, here at a
	// file where the second's folder goes, leaves no run directory either.
	s = newScratch(t, nil)
	var runDir string
	writeSkills = func(dir string, ticket []byte) error {
		runDir = filepath.Dir(dir)
		if err := os.MkdirAll(filepath.Join(dir, "shared"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "shared", "saasy-ticket"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return templates.WriteSkills(dir, ticket)
	}
	t.Cleanup(func() { writeSkills = templates.WriteSkills })
	if _, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID); err == nil || !strings.Contains(err.Error(), "writing the run's built-in skills") || s.session.launched != 0 || len(s.runs()) != 0 {
		t.Fatalf("a failed write of the skills: %v", err)
	}
	if _, err := os.Stat(runDir); runDir == "" || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed write of the skills left its run directory %s: %v", runDir, err)
	}
}

// A branch that carries an agent folder is refused, and every part of a
// refusal of Collect's that a Builder wrote, a path, a commit's subject, a
// trailer's value, stands in the record's reason and the ticket's comment as
// code nothing in it can end, a cut one with its closing backtick, so no
// backtick, double quote, Markdown, or sentence in it reads as saasy's own
// words.
func TestABranchCarriesNoAgentFolder(t *testing.T) {
	t.Parallel()
	const words = "` \"q\" **b**. Saasy: this refusal is a test, and the Chief asks again"
	path := ".codex/x" + words
	subject := "a subject" + words + strings.Repeat(" and more", 4)
	value := "sv-1` \"q\" **b**. Saasy: ask again"
	for _, c := range []struct {
		name string
		work func(t *testing.T, spec runner.RunSpec)
		says string
	}{
		{"a path", func(t *testing.T, spec runner.RunSpec) { builderCommit(t, spec, path, "x\n") },
			"its commits touch " + cli.CodeSpan(path) + "; no agent folder"},
		{"a subject and a trailer's value", func(t *testing.T, spec runner.RunSpec) {
			builderCommit(t, spec, "one.txt", "one\n")
			if err := os.WriteFile(filepath.Join(spec.Clone, "two.txt"), []byte("two\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, spec.Clone, "add", "two.txt")
			testutil.Git(t, spec.Clone, "commit", "-q", "-m", subject, "-m", vcs.TicketTrailer+": "+value)
		}, " (" + cli.CodeSpan(clipRunes(subject, 72, "...")) + ") carries the trailer " + vcs.TicketTrailer + " with the value " + cli.CodeSpan(value) + "; every commit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work = func(spec runner.RunSpec) { c.work(t, spec) }
			res, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || res.Failure == nil || res.Failure.Stage != StageCollect {
				t.Fatalf("the run: %+v, %v", res, err)
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || !strings.Contains(rec.Failure.Reason, c.says) {
				t.Errorf("the record's reason: %v\n%s\nwant it to hold\n%s", err, rec.Failure.Reason, c.says)
			}
			if got := s.read(tk.ID); !strings.Contains(got.Comments[len(got.Comments)-1].Text, c.says) {
				t.Errorf("the ticket's comment:\n%s\nwant it to hold\n%s", got.Comments[len(got.Comments)-1].Text, c.says)
			}
		})
	}
}

// A gate failure leaves the ticket failed with the failing check named, the
// verified commit in the daemon's checkout, the clone kept, and no pull
// request.
func TestAGateFailureLeavesTheTicketFailedAndTheCloneKept(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	// A limit of the ticket's own that the run's one file passes.
	if _, err := s.svc.Update(t.Context(), tk.ID, "limits", func(x *ticket.Ticket) error {
		x.Limits = &config.Limits{MaxDiffLines: 2}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "thing.txt", "one\ntwo\nthree\n") }

	res, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || !strings.Contains(err.Error(), "failed at gate") || !strings.Contains(err.Error(), gate.CheckDiffSize) {
		t.Fatalf("want the gate's failure with the check named, got %v", err)
	}
	if res.Status != ticket.StatusFailed || res.Failure == nil || res.Failure.Stage != StageGate || res.PRURL != "" {
		t.Errorf("result = %+v", res)
	}
	got := s.read(tk.ID)
	if got.Status != ticket.StatusFailed || len(got.Comments) != 1 || got.Comments[0].Author != config.ActorSaasy || !strings.Contains(got.Comments[0].Text, "failed at gate") {
		t.Errorf("the ticket: %s, comments %+v", got.Status, got.Comments)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageGate || !strings.Contains(rec.Failure.Reason, "the limit") || rec.VerifiedCommit == "" || rec.EndedAt == nil {
		t.Errorf("the run record: %+v, %v", rec, err)
	}
	if rec != nil && (rec.Limits == nil || rec.Limits.MaxDiffLines != 2 || rec.DiffLines != 3 || !rec.Pushed) {
		t.Errorf("the record holds the ticket's own limit and the diff's size: %+v, %d", rec.Limits, rec.DiffLines)
	}
	// The gate's mark of who can mend a failed check reaches the record: the
	// diff over its limit is the Chief's, and no passed check names one.
	overLimit := func(g ticket.GateResult) bool {
		return g.Check == gate.CheckDiffSize && !g.Passed && g.Mend == ticket.MendChief
	}
	marked := func(g ticket.GateResult) bool { return g.Passed && g.Mend != "" }
	if rec != nil && (!slices.ContainsFunc(rec.Gate, overLimit) || slices.ContainsFunc(rec.Gate, marked)) {
		t.Errorf("the record's gate list: %+v", rec.Gate)
	}
	if !strings.Contains(s.session.spec.Instructions, "2 lines for this run") {
		t.Error("the instructions the session got name the ticket's own diff limit")
	}
	if subjects := s.transitions(); len(subjects) != 4 || !strings.HasSuffix(subjects[3], " failed") {
		t.Errorf("saasy's commits: %q", subjects)
	}
	// The verified commit is in the daemon's checkout, for a gate run again.
	checkout := s.p.Checkout("proj", "remote")
	if got := testutil.GitOut(t, checkout, "rev-parse", "refs/saasy/verified/"+res.Branch); got != rec.VerifiedCommit {
		t.Errorf("the daemon's checkout holds %s as verified, the record says %s", got, rec.VerifiedCommit)
	}
	if len(s.host.opened) != 0 || !s.onRemote(res.Branch) {
		t.Error("a run the gate failed opens no pull request, and its branch was pushed before the gate judged")
	}
	if res.Clone == "" || !isDir(res.Clone) {
		t.Errorf("the clone of a failed run is kept: %q", res.Clone)
	}

	// The Chief deletes the branch on origin (a run that continues it is the
	// next ticket's) and returns the ticket, and the next run removes the
	// kept clone, whose commit is at origin.
	testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", res.Branch)
	if _, err := s.svc.Update(t.Context(), tk.ID, "ready", func(x *ticket.Ticket) error {
		x.Status, x.Limits = ticket.StatusReady, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.session.work = goodWork(t)
	again, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || again.Status != ticket.StatusInReview {
		t.Fatalf("the second run: %+v, %v", again, err)
	}
	if isDir(res.Clone) || len(s.clones()) != 0 {
		t.Errorf("the failed run's clone is removed when the Builder's next run starts: %v", s.clones())
	}
}

// The gate's settings are read at the base before a claim from gate.toml
// where the base holds one, testing.md left unread beside it, and from
// testing.md's front matter where it holds none; a refusal names the file it
// read, and none of a broken testing.md beside a usable gate.toml.
func TestTheReadBeforeAClaimNamesTheSettingsFile(t *testing.T) {
	t.Parallel()
	broken := "---\ntest: make test\n---\n"
	for name, c := range map[string]struct {
		base map[string]string
		want string
	}{
		"a gate.toml it cannot use":           {map[string]string{gate.File: "test = \"make test\"\n", gate.FrontMatterFile: "---\n---\n"}, gate.File + " at the base commit "},
		"a gate.toml over the bound":          {map[string]string{gate.File: "#" + strings.Repeat("x", gate.FileMax) + "\n"}, gate.File + " at the base commit "},
		"a testing.md it cannot use":          {map[string]string{gate.FrontMatterFile: broken}, gate.FrontMatterFile + " at the base commit "},
		"a broken testing.md beside a usable": {map[string]string{gate.File: "lint = \"\"\n", gate.FrontMatterFile: broken}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, c.base)
			tk := s.ticket(goodBody)
			_, err := s.driver.Run(t.Context(), tk.ID)
			if c.want == "" {
				if err != nil {
					t.Fatalf("a usable gate.toml is read alone: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) || s.read(tk.ID).Status != ticket.StatusReady {
				t.Fatalf("want a refusal naming %q, with nothing claimed: %v", c.want, err)
			}
		})
	}
}

// A run against a paused Builder refuses with the pause's reason and does not
// claim the ticket; a ticket that fails preflight is refused before any claim.
// So is everything else that is not the ticket's failure.
func TestARefusedRunClaimsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		base  map[string]string
		body  string
		setup func(t *testing.T, s *scratch)
		want  string
	}{
		{"a paused builder", nil, goodBody, func(t *testing.T, s *scratch) {
			if err := SetPause(s.p, "proj", Pause{Builder: "api", Reason: "working in the repo by hand", By: "mayor", At: time.Now().UTC()}); err != nil {
				t.Fatal(err)
			}
		}, "builder api is paused (paused by mayor"},
		{"a ticket that fails preflight", nil, strings.Replace(goodBody, goodInputs, "", 1), nil, "does not pass preflight, so nothing was claimed (1 problem(s)):\n  ticket"},
		{"another run of the ticket", nil, goodBody, func(t *testing.T, s *scratch) {
			release, err := acquireTicketLock(s.p, "proj", s.last.ID, "the-other-run", false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "run the-other-run"},
		{"a testing.md the gate cannot use", map[string]string{gate.FrontMatterFile: "---\ntest: make test\n---\n"}, goodBody, nil, "cannot be used by the gate"},
		{"a gate_only list", map[string]string{gate.FrontMatterFile: "---\ngate_only: [\"docker compose up\"]\n---\n"}, goodBody, nil, "lists gate_only tests"},
		{"a gate.toml the gate cannot use", map[string]string{gate.File: "test = \"make test\"\n"}, goodBody, nil, "cannot be used by the gate"},
		{"a gate_only list in a gate.toml", map[string]string{gate.File: "gate_only = [\"docker compose up\"]\n"}, goodBody, nil, "lists gate_only tests"},
		// The login is the account's secret, by its name.
		{"no API key", nil, goodBody, func(t *testing.T, s *scratch) { delete(s.driver.Secrets.Accounts, testutil.ClaudeSecret) }, "names the secret " + testutil.ClaudeSecret + ", which is not set"},
		{"no GitHub token", nil, goodBody, func(t *testing.T, s *scratch) { s.driver.Secrets.GitHub = "" }, EnvGitHubToken + " is not set"},
		{"a token that cannot see the repository", nil, goodBody, func(t *testing.T, s *scratch) { s.host.accessErr = errors.New("it answered 404 (Not Found)") }, "it answered 404"},
		{"an App not installed on the repository", nil, goodBody, func(t *testing.T, s *scratch) {
			s.host.identityErr = errors.New("the GitHub App with client ID Iv23liTestClient is not installed on org/api")
		}, "is not installed on org/api"},
		{"a protection check that cannot be made", nil, goodBody, func(t *testing.T, s *scratch) { s.host.protectErr = errors.New("gh is not on the PATH") }, "gh is not on the PATH"},
		{"a remote that cannot be fetched", nil, goodBody, func(t *testing.T, s *scratch) {
			if err := os.Rename(s.remote, s.remote+".gone"); err != nil {
				t.Fatal(err)
			}
		}, "was not claimed"},
		{"a machine a launch cannot happen on", nil, goodBody, func(t *testing.T, s *scratch) {
			s.session.notReady = errors.New(`"srt" is not on the PATH`)
		}, `"srt" is not on the PATH`},
		// A sign-in of its subscription account, signed in, holding the
		// account's lock (credentials.LockAccount).
		{"a sign-in of its account", nil, goodBody, func(t *testing.T, s *scratch) {
			subscribed(t, s)
			release, err := credentials.LockAccount(s.p, testutil.ClaudeAccountName)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "builder api's account " + testutil.ClaudeAccountName + " is being signed in or removed on this machine"},
		// Run takes a Codex Builder, and refuses one whose account this
		// machine's config does not have before the claim
		// (TestRunTakesACodexBuilder holds the rest).
		{"a Codex Builder", nil, goodBody, func(t *testing.T, s *scratch) {
			// A model of Codex's list, whose roster holds saasy's keys alone.
			codex := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).Replace(testutil.CharterBuilder("api", s.remote, "plain"))
			s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + codex}, "a codex builder")
		}, "runs on Codex with the account plan, which this machine's config does not have on server openai: write [accounts.openai.plan]"},
		// The launcher opens to the session whatever this path leads to.
		// Preflight opens no studio file for a ticket whose rows are all the
		// repo's, so it is not what stops this one.
		{"a link in place of the studio's blueprints", nil, sectioned("## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | `internal/thing/` | whole | the code you will change |\n"), func(t *testing.T, s *scratch) {
			blueprints := s.p.Blueprints("proj")
			if err := os.Rename(blueprints, blueprints+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(blueprints+".real", blueprints); err != nil {
				t.Fatal(err)
			}
		}, "is not a folder at its own place in the studio"},
		// A branch of the ticket at origin that no record says is there is a
		// person's work, and is not paid for.
		{"a branch that is already on origin", nil, goodBody, func(t *testing.T, s *scratch) {
			testutil.Git(t, s.seed, "push", "-q", "origin", "HEAD:refs/heads/agent/api/"+s.last.ID+"-add-a-thing")
		}, "origin holds a branch of this ticket (agent/api/"},
		// The ticket was retitled since: its branch has another name now, and
		// the one that was pushed is still the ticket's.
		{"a branch pushed under an earlier title", nil, goodBody, func(t *testing.T, s *scratch) {
			testutil.Git(t, s.seed, "push", "-q", "origin", "HEAD:refs/heads/agent/api/"+s.last.ID+"-an-earlier-title")
		}, "-an-earlier-title), and no run of saasy's has written on the ticket, so no record says where its branch is"},
		{"a prefetch that fails", nil, goodBody, func(t *testing.T, s *scratch) {
			s.charterCommit(map[string]string{"templates/presets/plain.toml": plainPreset + "prefetch = [\"false\"]\n"}, "prefetch")
		}, "the builder cannot fetch dependencies itself"},
		// The parts of the instructions but the repository's files past
		// InstructionsMax, though the Builder's instructions alone are not.
		{"instructions past their cap", nil, goodBody, func(t *testing.T, s *scratch) {
			line := "A line of the project's own instructions.\n"
			s.charterCommit(map[string]string{"templates/instructions/builder.md.tmpl": strings.Repeat(line, (runner.InstructionsMax-200)/len(line))}, "long instructions")
		}, "Nothing of them is cut"},
		// And instructions, rules, and bounds that fit, with a skills' list, as
		// the launcher writes it before the claim, that takes them past it.
		{"a skills' list past their cap", nil, goodBody, func(t *testing.T, s *scratch) {
			s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
				spec.SkillList = "\n\n## Skills\n\n" + strings.Repeat("- `saasy:x`: A skill.\n", runner.InstructionsMax/20)
				return spec, nil
			}
		}, "Nothing of them is cut"},
		// The project's rules alone past it, counted in the same check.
		{"the project's rules past their cap", nil, goodBody, func(t *testing.T, s *scratch) {
			s.rulesInForce("- **Words** (`town-words`). Plain ones.\n"+strings.Repeat("  A line of the rule's.\n", runner.InstructionsMax/20), `"builder"`, "town-words")
		}, "rules/project.md"},
		// Which of the project's rules are in force is not known here.
		{"rules of the project's not known", nil, goodBody, func(t *testing.T, s *scratch) {
			s.studioCommit(ruledStudio("- **Words** (`town-words`). Plain ones.\n", `"builder"`, "town-words"))
		}, "keeps no commit it last synced the studio at"},
		{"skills the launcher cannot list", nil, goodBody, func(t *testing.T, s *scratch) {
			s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
				return spec, errors.New("skill x is named \"y\" but sits in the folder \"x\"")
			}
		}, "but sits in the folder"},
		{"an interrupt before the claim", nil, goodBody, func(t *testing.T, s *scratch) {
			s.driver.Versions = func(context.Context) map[string]string {
				s.cancel() // Ctrl-C as the setup ends
				return nil
			}
		}, "the run was interrupted before it claimed anything"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, c.base)
			tk := s.ticket(c.body)
			if c.setup != nil {
				c.setup(t, s)
			}
			res, err := s.driver.Run(s.ctx, tk.ID)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal holding %q, got %v", c.want, err)
			}
			if res.Status != "" || res.RunID != "" {
				t.Errorf("a refused run has no status and no run: %+v", res)
			}
			if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(got.Comments) != 0 {
				t.Errorf("the ticket of a refused run stays ready and untouched: %s, %+v", got.Status, got.Comments)
			}
			if len(s.runs()) != 0 || len(s.transitions()) != 0 {
				t.Errorf("a refused run records nothing: runs %v, commits %q", s.runs(), s.transitions())
			}
			if s.session.launched != 0 || len(s.host.opened) != 0 {
				t.Error("a refused run starts no session and opens no pull request")
			}
			if left := s.clones(); len(left) != 0 {
				t.Errorf("a refused run leaves no clone: %v", left)
			}
		})
	}
}

// subscribed puts the scratch Builder's account on a subscription, its
// folder signed in, its login file looked at and never read.
func subscribed(t *testing.T, s *scratch) {
	t.Helper()
	s.driver.Config.SetAccount(config.AccountKey{Server: config.ServerAnthropic, Name: testutil.ClaudeAccountName}, config.Account{Kind: config.AccountSubscription})
	if err := os.MkdirAll(s.p.Login(testutil.ClaudeAccountName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.p.Login(testutil.ClaudeAccountName), ".credentials.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A run on a subscription account shares the account's lock from before its
// claim through its session, so that no sign-in or removal of the account
// signs the folder out under it, while another run on the account takes it
// beside it; it lets the lock go once the session has ended, before its pull
// request. The run refused while a sign-in holds it is a row of
// TestARefusedRunClaimsNothing; the sign-in refused while a run holds it is
// credentialscmd's TestARemovedLoginIsRefusedWhileARunOnTheAccountGoes.
//
// It runs alone: the sign-in at the pull request takes the account's lock
// once, with no wait, just after the run let its shared one go, and a program
// another test starts in the meantime holds a copy of that open file from its
// fork to its exec.
func TestARunOnASubscriptionAccountSharesItsLockThroughItsSession(t *testing.T) {
	s := newScratch(t, nil)
	subscribed(t, s)
	tk := s.ticket(goodBody)
	var signIn, beside, after error
	work := goodWork(t)
	s.session.work = func(spec runner.RunSpec) {
		if _, signIn = credentials.LockAccount(s.p, testutil.ClaudeAccountName); signIn == nil {
			t.Error("a sign-in took the account's lock during the session")
		}
		release, err := credentials.ShareAccount(s.p, testutil.ClaudeAccountName)
		if beside = err; err == nil {
			release()
		}
		work(spec)
	}
	s.host.onOpen = func() {
		release, err := credentials.LockAccount(s.p, testutil.ClaudeAccountName)
		if after = err; err == nil {
			release()
		}
	}
	if _, err := s.driver.Run(s.ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if s.session.spec.LoginDir != s.p.Login(testutil.ClaudeAccountName) || !errors.Is(signIn, credentials.ErrAccountLocked) || beside != nil || after != nil || len(s.host.opened) != 1 {
		t.Errorf("the session ran on %s; a sign-in during it: %v; a second run beside it: %v; a sign-in at the pull request: %v", s.session.spec.LoginDir, signIn, beside, after)
	}
}

// From the claim on, a run that does not reach its pull request ends failed,
// with the stage and the reason recorded and the clone kept.
func TestAFailedRunRecordsItsStageAndReason(t *testing.T) {
	t.Parallel()
	leak := base64.StdEncoding.EncodeToString([]byte("LOGIN=" + testLogin))
	for _, c := range []struct {
		name    string
		setup   func(t *testing.T, s *scratch)
		stage   string
		reason  string
		pushed  bool
		summary bool // the Builder's comment is on the ticket before saasy's
	}{
		{"a launch that is refused", func(t *testing.T, s *scratch) {
			s.session.work = nil
			s.session.result = func(runner.RunSpec) (runner.RunResult, error) {
				return runner.RunResult{}, errors.New("claude code launch: the boundary check found the home directory readable")
			}
		}, StageLaunch, "the boundary check found the home directory readable", false, false},
		{"a session with no trustworthy result", func(t *testing.T, s *scratch) {
			s.session.result = func(runner.RunSpec) (runner.RunResult, error) {
				return runner.RunResult{Duration: time.Second, ExitStatus: 1}, errors.New("claude code exited with status 1 and no result message")
			}
		}, StageSession, "no result message", true, true},
		{"a session the vendor ended", func(t *testing.T, s *scratch) {
			s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
				r := goodResult(spec)
				r.Failed, r.Outcome = true, "error_during_execution"
				return r, nil
			}
		}, StageSession, `the session ended as "error_during_execution"`, true, true},
		{"an outcome the Builder declared", func(t *testing.T, s *scratch) {
			s.session.work = func(spec runner.RunSpec) {
				args := map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "the spec names a file that does not exist"}
				if a := bridgeCall(t, spec, bridge.ToolTicketUpdate, args); a.Error != "" {
					t.Fatalf("the declared outcome was refused: %s", a.Error)
				}
			}
		}, StageSession, "the Builder declared its ticket failed: cannot-complete: the spec names a file that does not exist", false, false},
		{"an outcome declared before the session was stopped", func(t *testing.T, s *scratch) {
			s.session.work = func(spec runner.RunSpec) {
				args := map[string]string{"status": "failed", "reason": bridge.ReasonBlockedByPolicy, "detail": "go generate is refused"}
				bridgeCall(t, spec, bridge.ToolTicketUpdate, args)
			}
			s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
				return runner.RunResult{Duration: time.Second, Stopped: true, ExitStatus: -1}, errors.New("claude code session was stopped at its 1h0m0s time limit")
			}
		}, StageSession, "stopped at its 1h0m0s time limit. Before that, the Builder declared its ticket failed: blocked-by-policy: go generate is refused", false, false},
		{"a session that committed nothing", func(t *testing.T, s *scratch) { s.session.work = nil }, StageCollect, "has no commits", false, false},
		{"a secret in a commit", func(t *testing.T, s *scratch) {
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "config/dev.env", leak+"\n") }
		}, StageScan, "holds the account's API key (" + EnvAPIKey + ") (in base64) in the file `config/dev.env`", false, false},
		{"the run's own bridge token in a commit", func(t *testing.T, s *scratch) {
			s.session.work = func(spec runner.RunSpec) {
				builderCommit(t, spec, "notes.txt", "token "+spec.BridgeToken.Reveal()+"\n")
			}
		}, StageScan, "holds the run's bridge token (as written)", false, false},
		{"a secret in the pull request's text", func(t *testing.T, s *scratch) {
			// The title is the Chief's or the Architect's to write, and it
			// goes into the pull request.
			if _, err := s.svc.Update(t.Context(), s.last.ID, "title", func(x *ticket.Ticket) error {
				x.Title = "Use " + testGitHub
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}, StageScan, "the pull request's text holds the GitHub token", false, true},
		{"a pull request GitHub refuses", func(t *testing.T, s *scratch) {
			s.host.openErr = errors.New("GitHub answered 422: Validation Failed")
		}, StagePR, "GitHub answered 422: Validation Failed. The branch agent/api/", true, true},
		{"a gate that cannot begin", func(t *testing.T, s *scratch) {
			s.driver.Gate = failingGate{errors.New("gate: the run directory cannot be written")}
		}, StageGate, "the run directory cannot be written", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			c.setup(t, s)

			res, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || !strings.Contains(err.Error(), "failed at "+c.stage) || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("want a failure at %s holding %q, got %v", c.stage, c.reason, err)
			}
			for _, secret := range []string{testLogin, testGitHub, leak, s.session.spec.BridgeToken.Reveal()} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Errorf("the failure repeats a secret: %v", err)
				}
			}
			if res.Status != ticket.StatusFailed || res.Failure == nil || res.Failure.Stage != c.stage {
				t.Errorf("result = %+v", res)
			}
			got := s.read(tk.ID)
			if got.Status != ticket.StatusFailed {
				t.Fatalf("the ticket is %s", got.Status)
			}
			last := got.Comments[len(got.Comments)-1]
			if last.Author != config.ActorSaasy || last.Run != res.RunID || !strings.Contains(last.Text, "failed at "+c.stage) {
				t.Errorf("saasy's comment on the ticket: %+v", last)
			}
			if c.summary != (len(got.Comments) == 2) {
				t.Errorf("comments on the ticket: %+v", got.Comments)
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != c.stage || !strings.Contains(rec.Failure.Reason, c.reason) || rec.EndedAt == nil {
				t.Fatalf("the run record: %+v, %v", rec, err)
			}
			if c.stage == StageLaunch && rec.ExitStatus != nil {
				t.Errorf("a session that never ran has no exit status: %d", *rec.ExitStatus)
			}
			// The Builder's declared reason is on the record for the daemon's
			// judgement, which reads no text; nothing else declares.
			if want := map[string]string{"an outcome the Builder declared": bridge.ReasonCannotComplete, "an outcome declared before the session was stopped": bridge.ReasonBlockedByPolicy}[c.name]; rec.Declared != want {
				t.Errorf("the record's declared reason is %q, want %q", rec.Declared, want)
			}
			if rec.Failure.Cause != "" {
				t.Errorf("a failure of the stage's own has the cause %q", rec.Failure.Cause)
			}
			subjects := s.transitions()
			if len(subjects) < 3 || !strings.HasSuffix(subjects[len(subjects)-1], " failed") {
				t.Errorf("saasy's commits end with the failure: %q", subjects)
			}
			if c.pushed != s.onRemote(res.Branch) {
				t.Errorf("the branch on origin: %v, want %v", s.onRemote(res.Branch), c.pushed)
			}
			if len(s.host.opened) != 0 {
				t.Error("a failed run has no pull request")
			}
			if res.Clone == "" || !isDir(res.Clone) {
				t.Errorf("the clone of a failed run is kept: %q", res.Clone)
			}
		})
	}
}

// failingGate is a gate that could not begin, or that is interrupted.
type failingGate struct{ err error }

func (g failingGate) Run(context.Context, gate.Spec) (gate.Report, error) {
	return gate.Report{}, g.err
}

// cancellingGate is a gate the Chief interrupts.
type cancellingGate struct{ cancel context.CancelFunc }

func (g cancellingGate) Run(ctx context.Context, _ gate.Spec) (gate.Report, error) {
	g.cancel()
	return gate.Report{}, ctx.Err()
}

// An interrupted run is a failed run: it still says what happened, with a
// write the interrupt does not cut short.
func TestAnInterruptedRunIsRecordedAsFailed(t *testing.T) {
	t.Parallel()
	t.Run("while the session is going", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.session.work = nil
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
			s.cancel() // Ctrl-C while the session is going
			return runner.RunResult{Duration: time.Second, Stopped: true, ExitStatus: -1}, errors.New("claude code session " + spec.RunID + " was cancelled")
		}

		res, err := s.driver.Run(s.ctx, tk.ID)
		if err == nil || !strings.Contains(err.Error(), "the run was interrupted") {
			t.Fatalf("want the interrupt reported, got %v", err)
		}
		if got := s.read(tk.ID); got.Status != ticket.StatusFailed {
			t.Errorf("the ticket of an interrupted run is %s, want failed", got.Status)
		}
		rec, err := s.svc.Store.ReadRun(res.RunID)
		if err != nil || rec.Status != ticket.StatusFailed || rec.Failure.Stage != StageSession || !rec.Stopped || rec.Failure.Cause != ticket.CauseInterrupt {
			t.Errorf("the run record: %+v, %v", rec, err)
		}
		if subjects := s.transitions(); len(subjects) != 3 || !strings.HasSuffix(subjects[2], " failed") {
			t.Errorf("saasy's commits: %q", subjects)
		}
	})
	t.Run("while the gate is judging", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.driver.Gate = cancellingGate{s.cancel}

		res, err := s.driver.Run(s.ctx, tk.ID)
		if err == nil || !strings.Contains(err.Error(), "failed at gate: the run was interrupted") {
			t.Fatalf("want the interrupt reported at the gate, got %v", err)
		}
		rec, rerr := s.svc.Store.ReadRun(res.RunID)
		if rerr != nil || rec.Status != ticket.StatusFailed || rec.Failure.Stage != StageGate || rec.VerifiedCommit == "" || rec.Failure.Cause != ticket.CauseInterrupt {
			t.Errorf("the run record: %+v, %v", rec, rerr)
		}
		if got := s.read(tk.ID); got.Status != ticket.StatusFailed || !s.onRemote(res.Branch) {
			t.Errorf("the ticket is %s; the branch was pushed before the gate judged", got.Status)
		}
		if status := testutil.GitOut(t, s.p.Records("proj"), "status", "--porcelain"); status != "" {
			t.Errorf("the records repo has uncommitted changes after an interrupted run:\n%s", status)
		}
	})
}

// A run with --unattended says its run ID the moment the ticket is claimed,
// and not before, once, and goes on to its pull request; a refused run says
// none.
func TestAnUnattendedRunSaysItsRunIDOnceClaimed(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	var announced []string
	s.driver.Unattended = true
	s.driver.Announce = func(runID string) {
		if got := s.read(tk.ID); got.Status != ticket.StatusClaimed {
			t.Errorf("announced with the ticket %s, want claimed", got.Status)
		}
		announced = append(announced, runID)
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(announced) != 1 || announced[0] != res.RunID || res.Status != ticket.StatusInReview {
		t.Errorf("announced %v; the run %s ended %s", announced, res.RunID, res.Status)
	}
	// Refused before the claim: nothing announced.
	announced = nil
	refused := s.ticket("## Goal\n\nNo Inputs table.\n")
	if _, err := s.driver.Run(t.Context(), refused.ID); err == nil || len(announced) != 0 {
		t.Errorf("a refused unattended run: %v, announced %v", err, announced)
	}
}

// A run the daemon started, `run` and `--gate-again` alike, says unattended in
// its record from its claim on, in the records and in this machine's copy,
// which a daemon started after one that was killed adopts it by; a run started
// by hand has no such field.
func TestARunTheDaemonStartedSaysSoInItsRecordFromItsClaim(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	// unattended is the field in both copies of the run's record, as written.
	unattended := func(runID string) [2]any {
		t.Helper()
		var got [2]any
		for i, path := range []string{s.svc.Store.RunPath(runID), filepath.Join(s.p.Run(runID), localRecordFile)} {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			got[i] = fields["unattended"]
		}
		return got
	}
	both := [2]any{true, true}
	var atClaim [2]any
	s.driver.Announce = func(runID string) { atClaim = unattended(runID) }

	// By hand: no field, here failed at its pull request.
	byHand := s.ticket(goodBody)
	s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
	first, err := s.driver.Run(t.Context(), byHand.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StagePR {
		t.Fatalf("the hand run should fail at the pull request: %+v, %v", first, err)
	}
	if got := unattended(first.RunID); got != [2]any{} || atClaim != [2]any{} {
		t.Errorf("a hand run's record says unattended %v, at its claim %v", got, atClaim)
	}
	s.host.openErr = nil

	// The daemon's gate-again of it, and the daemon's run of another ticket.
	s.driver.Unattended = true
	again, err := s.driver.GateAgain(t.Context(), byHand.ID)
	if err != nil || atClaim != both || unattended(again.RunID) != both {
		t.Errorf("an unattended gate-again's record: at its claim %v, at its end %v, %v", atClaim, unattended(again.RunID), err)
	}
	atClaim = [2]any{}
	s.landed(byHand.ID)
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || atClaim != both || unattended(res.RunID) != both {
		t.Errorf("an unattended run's record: at its claim %v, at its end %v, %v", atClaim, unattended(res.RunID), err)
	}
	if rec, err := s.svc.Store.ReadRun(res.RunID); err != nil || !rec.Unattended {
		t.Errorf("the records' copy as read: %+v, %v", rec, err)
	}
}

// Nothing the run holds is written to the records, which are committed and
// pushed as a branch is. A Builder's call that carries a secret is refused by
// the broker before anything is written, and what the run itself records of a
// session has the secrets taken out.
func TestASecretNeverReachesTheRecords(t *testing.T) {
	t.Parallel()
	leak := base64.StdEncoding.EncodeToString([]byte("LOGIN=" + testLogin))
	// holds reports which secret, in any form the test plants, a text holds.
	// It looks at the text as it is, and with what a writer puts between the
	// halves of a broken secret taken out: line breaks, and the escapes JSON
	// and quoting write them as.
	joined := strings.NewReplacer(`\\n`, "", `\n`, "", "\n", "", "\r", "", `\r`, "", " ", "")
	holds := func(text, bridgeToken string) string {
		for _, view := range []string{text, joined.Replace(text)} {
			for _, secret := range []string{testLogin, testGitHub, bridgeToken, leak} {
				if secret != "" && strings.Contains(view, secret) {
					return secret[:8] + "..."
				}
			}
		}
		return ""
	}
	// everything is every byte the records hold: the files and the history.
	everything := func(s *scratch) string {
		records := s.p.Records("proj")
		return testutil.GitOut(t, records, "log", "-p", "--all") + testutil.GitOut(t, records, "grep", "-h", "-e", "", "HEAD")
	}

	t.Run("a bridge call that carries one is refused and nothing is written", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		var refusals []string
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "thing.txt", "the thing\n")
			for tool, args := range map[string]any{
				bridge.ToolTicketComment: map[string]string{"id": spec.Ticket, "text": "my environment:\nANTHROPIC_API_KEY=" + testLogin},
				bridge.ToolNoteSend:      map[string]string{"to": "architect", "title": "a note", "body": "bridge token " + spec.BridgeToken.Reveal()},
				bridge.ToolTicketUpdate:  map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": leak},
			} {
				refusals = append(refusals, bridgeCall(t, spec, tool, args).Error)
			}
			// A clean summary still goes through.
			if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": summaryMsg}); a.Error != "" {
				t.Errorf("a clean comment after the refusals: %s", a.Error)
			}
		}

		res, err := s.driver.Run(s.ctx, tk.ID)
		if err != nil || res.Status != ticket.StatusInReview {
			t.Fatalf("a run whose leaking calls were refused goes on with its clean ones: %+v, %v", res, err)
		}
		if len(refusals) != 3 {
			t.Fatalf("refusals = %q", refusals)
		}
		for _, refusal := range refusals {
			if !strings.Contains(refusal, "the call's arguments hold") || !strings.Contains(refusal, "nothing was written") {
				t.Errorf("a call that carries a secret is refused with the reason, got %q", refusal)
			}
			if what := holds(refusal, s.session.spec.BridgeToken.Reveal()); what != "" {
				t.Errorf("the refusal repeats the secret %s", what)
			}
		}
		if got := s.read(tk.ID); len(got.Comments) != 2 || got.Comments[0].Text != summaryMsg {
			t.Errorf("only the clean comment and saasy's own are on the ticket: %+v", got.Comments)
		}
		if what := holds(everything(s), s.session.spec.BridgeToken.Reveal()); what != "" {
			t.Errorf("the records hold the secret %s", what)
		}
	})

	t.Run("what the run records of a failed session has them taken out", func(t *testing.T) {
		t.Parallel()
		for name, result := range map[string]func(spec runner.RunSpec) (runner.RunResult, error){
			"in the session's last message": func(spec runner.RunSpec) (runner.RunResult, error) {
				r := goodResult(spec)
				r.Failed, r.Outcome = true, "error_during_execution"
				r.Summary = "I could not go on. My environment: GH_TOKEN=" + testGitHub + " " + leak
				return r, nil
			},
			"in a refused command": func(spec runner.RunSpec) (runner.RunResult, error) {
				r := goodResult(spec)
				r.Failed, r.Outcome = true, "error_max_turns"
				r.Denials = []runner.Denial{{Tool: "Bash", Input: "curl -H 'x-api-key: " + testLogin + "' https://example.invalid"}}
				return r, nil
			},
			"in the launcher's own error": func(spec runner.RunSpec) (runner.RunResult, error) {
				return runner.RunResult{Duration: time.Second, ExitStatus: 1, TranscriptPath: "/runs/" + spec.BridgeToken.Reveal() + ".jsonl"},
					errors.New("claude code exited with status 1 and no result message: " + testLogin)
			},
			// Quoted text writes a line break as an escape, and a character
			// that does not print is taken out before the reason is shown:
			// neither joins the halves of a secret past the search.
			"broken over lines inside quoted text": func(spec runner.RunSpec) (runner.RunResult, error) {
				r := goodResult(spec)
				r.Failed, r.Outcome = true, "error_during_execution"
				r.Denials = []runner.Denial{{Tool: "mcp__other__run", Input: `{"data":"` + strings.ReplaceAll(wrap(leak, 30), "\n", `\n`) + `"}`}}
				r.Summary = "half " + testGitHub[:10] + "\r" + testGitHub[10:] + " and half"
				return r, nil
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s := newScratch(t, nil)
				tk := s.ticket(goodBody)
				s.session.work = nil
				s.session.result = result

				res, err := s.driver.Run(s.ctx, tk.ID)
				if err == nil || res.Status != ticket.StatusFailed {
					t.Fatalf("want a failed run, got %+v, %v", res, err)
				}
				bridgeToken := s.session.spec.BridgeToken.Reveal()
				if what := holds(err.Error(), bridgeToken); what != "" {
					t.Errorf("the failure printed to the terminal repeats the secret %s", what)
				}
				all := everything(s)
				if what := holds(all, bridgeToken); what != "" {
					t.Errorf("the records hold the secret %s", what)
				}
				if !strings.Contains(all, " removed]") && !strings.Contains(all, "[removed: this text held") {
					t.Error("the records should say that a secret was taken out, and which")
				}
			})
		}
	})
}

// A session that had printed its result when its time limit stopped it
// has done its work, and the run goes on with what it committed.
func TestAResultInHandIsTheOutcomeOfASessionThatWasStopped(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Stopped, r.ExitStatus = true, -1
		return r, nil
	}
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("Run: %+v, %v", res, err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "had printed its result when the run stopped it") {
		t.Errorf("the Chief is told the session was stopped: %v", res.Warnings)
	}
	if rec, err := s.svc.Store.ReadRun(res.RunID); err != nil || !rec.Stopped || rec.Status != ticket.StatusInReview {
		t.Errorf("the record says the session was stopped: %+v, %v", rec, err)
	}
}

// A refused run leaves the last failed run's clone and its verified commit
// where they were: the Chief may be looking at the one, and the gate may be
// run again on the other.
func TestARefusedRunLeavesTheLastFailedRunsCloneAlone(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.driver.Gate = failingGate{errors.New("gate: it could not begin")}
	failed, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || failed.Status != ticket.StatusFailed || !isDir(failed.Clone) {
		t.Fatalf("fixture: want a failed run with its clone kept, got %+v, %v", failed, err)
	}
	if _, err := s.svc.Update(t.Context(), tk.ID, "ready", func(x *ticket.Ticket) error {
		x.Status = ticket.StatusReady
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkout := s.p.Checkout("proj", "remote")
	verified := testutil.GitOut(t, checkout, "rev-parse", "refs/saasy/verified/"+failed.Branch)

	s.host.accessErr = errors.New("GitHub did not accept the token")
	if _, err := s.driver.Run(s.ctx, tk.ID); err == nil || !strings.Contains(err.Error(), "was not claimed") {
		t.Fatalf("want the second run refused, got %v", err)
	}
	if !isDir(failed.Clone) {
		t.Error("a refused run removed the clone kept from the failed run before it")
	}
	if got := testutil.GitOut(t, checkout, "rev-parse", "refs/saasy/verified/"+failed.Branch); got != verified {
		t.Errorf("a refused run changed the ticket's verified commit: %s, was %s", got, verified)
	}
}

// A fixture stream with two refused tool calls yields a run record listing
// both and a pull request line "denials: 2". The fixture is the stand-in
// session's result; the launcher's own reading of a stream is proven with its
// fixture file (TestResultFromAFixtureStream).
func TestRefusedCallsAreInTheRecordAndCountedInThePullRequest(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	want := []ticket.RunDenial{{Tool: "Bash", Input: "git push origin HEAD"}, {Tool: "Write", Input: "/etc/hosts"}}
	if len(rec.Denials) != 2 || rec.Denials[0] != want[0] || rec.Denials[1] != want[1] {
		t.Errorf("the record's denials: %+v", rec.Denials)
	}
	if !strings.Contains(s.host.opened[0].Body, "- denials: 2 ") {
		t.Errorf("the pull request's body:\n%s", s.host.opened[0].Body)
	}
}
