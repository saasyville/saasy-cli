//go:build integration

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// asDriver stands in for `saasy run <ticket> [--gate-again] [--shadow
// <builder>] [--unattended] [--picked-for <builder>]` as the run command
// builds it, over the machine root the daemon serves: the real run.Driver, its
// claim, clone, gate, push, and pull request, with the fake harness in the
// vendor CLI's place (harnessStandIn) and a code host of record files
// (recordedHost); the run the flags name started, and a refusal made, by the
// command's own Start (its form and its refusal), and its error said and its
// status given as main gives them (cli.Fail), as JSON where its arguments hold
// --json, as the daemon's do. What it says and prints is what
// the daemon reads of a run (TestARealRunAndItsShadowThroughTheDaemon). While
// record/hold is there it waits, a minute at most, before it reads anything,
// so that a test may change the ticket between the daemon's pick and the
// run's read of it.
func asDriver() int {
	record, ref, root, shadow, pickedFor := os.Getenv(recordVar), os.Args[2], "", "", ""
	for i, a := range os.Args[:len(os.Args)-1] {
		switch a {
		case "--root":
			root = os.Args[i+1]
		case "--shadow":
			shadow = os.Args[i+1]
		case "--" + run.PickedForFlag:
			pickedFor = os.Args[i+1]
		}
	}
	out := &cli.Output{JSON: cli.JSONAmong(os.Args[1:]), Stdout: io.Discard, Stderr: os.Stderr}
	refused := func(err error) int { return cli.Fail(out, err) }
	place, err := placeHanded(config.Paths{Root: root})
	if err != nil {
		return refused(err)
	}
	defer runtime.KeepAlive(place)
	for range 3000 {
		if _, err := os.Stat(filepath.Join(record, "hold")); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return refused(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	ctx, p, proj := context.Background(), config.Paths{Root: root}, config.Project{RecordsRemote: os.Getenv(remoteVar)}
	cfg, err := config.Read(p)
	if err != nil {
		return refused(err)
	}
	ch, err := charter.At(p, "p", proj).OpenForRun(ctx)
	if err != nil {
		return refused(err)
	}
	svc, err := ticket.NewService(ctx, out, p, proj, ch)
	if err != nil {
		return refused(err)
	}
	defer svc.Index.Close()
	who := "real"
	if shadow != "" {
		who = "shadow"
	}
	d := &run.Driver{
		Paths: p, Config: cfg, Project: "p", Charter: ch, Service: svc,
		Secrets:  run.Secrets{Accounts: map[string]runner.Secret{testutil.ClaudeSecret: claudeLogin}, GitHub: "github-token-of-twenty-chars"},
		Launcher: harnessStandIn{record: record, wait: shadow == ""}, Gate: &gate.Gate{},
		Host: func(remote string, _ map[string]config.Host, _ run.Secrets) (codehost.Host, codehost.Repo, error) {
			if at, err := os.ReadFile(filepath.Join(record, "origin")); err == nil {
				remote = string(at) // the charter's names the host, for the poll
			}
			return recordedHost{record: record, remote: remote, who: who}, codehost.Repo{Host: codehost.GitHubHost, Owner: "o", Name: "api"}, nil
		},
		Versions:   func(context.Context) map[string]string { return map[string]string{"saasy": "t"} },
		Home:       filepath.Join(record, "home"),
		Say:        func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) },
		Quiet:      true,
		Unattended: true,
		PickedFor:  pickedFor,
		Place:      place,
		Announce:   func(runID string) { fmt.Printf("run %s\n", runID) },
	}
	res, err := d.Start(ctx, ref, slices.Contains(os.Args, "--gate-again"), shadow)
	if res.Status == "" {
		return refused(err)
	}
	raw, merr := json.Marshal(res)
	if merr == nil {
		_, merr = fmt.Println(string(raw))
	}
	if merr != nil {
		return refused(errors.Join(err, merr))
	}
	if err != nil {
		return refused(err)
	}
	return 0
}

// harnessStandIn is the fake harness of asDriver's runs: its session commits
// thing.txt in the run's clone, as a Builder would, writes
// record/session-<run>, and where wait is set, the real run's, goes on until
// record/release is there; it ends a success.
type harnessStandIn struct {
	record string
	wait   bool
}

func (h harnessStandIn) Launch(ctx context.Context, spec runner.RunSpec) (runner.RunResult, error) {
	if err := os.WriteFile(filepath.Join(spec.Clone, "thing.txt"), []byte("the thing\n"), 0o644); err != nil {
		return runner.RunResult{}, err
	}
	if out, err := exec.Command("git", "-C", spec.Clone, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "add", "-A").CombinedOutput(); err != nil {
		return runner.RunResult{}, fmt.Errorf("git add: %v: %s", err, out)
	}
	if out, err := exec.Command("git", "-C", spec.Clone, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "user.name=a builder", "-c", "user.email=builder@example.invalid", "commit", "-q", "-m", "add thing.txt", "-m", vcs.TicketTrailer+": "+spec.Ticket).CombinedOutput(); err != nil {
		return runner.RunResult{}, fmt.Errorf("git commit: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(h.record, "session-"+spec.RunID), nil, 0o644); err != nil {
		return runner.RunResult{}, err
	}
	for h.wait {
		if _, err := os.Stat(filepath.Join(h.record, "release")); err == nil {
			break
		}
		if err := ctx.Err(); err != nil {
			return runner.RunResult{}, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return runner.RunResult{SessionID: spec.RunID, Outcome: "success", Summary: "done", Turns: 1, Model: "claude-fable-5-1", CLIVersion: "9.9.9", Duration: time.Second}, nil
}

// recordedHost plays GitHub for asDriver's runs: git reaches the Builder's
// remote, a folder; the rule is held; no pull request is open before a run
// opens one, and the one opened is answered open from then on, by its head
// and base and by its number, at its branch's commit at origin (opened,
// record/pull), until record/merged is there; and each call that writes (OpenPR, Comment, RequestReview) is
// a line of record/calls (hostCalls): who made it, the real run or the
// shadow, the call, and what it names.
type recordedHost struct{ record, remote, who string }

// pullNumber is the number of the one pull request recordedHost opens.
const pullNumber = 7

// opened is the pull request a run opened through recordedHost, open at its
// branch's commit at origin, or ok false while none has been.
func (h recordedHost) opened() (pr codehost.PullState, ok bool, err error) {
	raw, err := os.ReadFile(filepath.Join(h.record, "pull"))
	if errors.Is(err, os.ErrNotExist) {
		return pr, false, nil
	}
	if err != nil {
		return pr, false, err
	}
	head, base, _ := strings.Cut(strings.TrimSpace(string(raw)), " ")
	tip, err := exec.Command("git", "-C", h.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+head).Output()
	if err != nil {
		return pr, false, fmt.Errorf("the stand-in host has no branch %s: %v", head, err)
	}
	state := codehost.PullOpen
	if _, err := os.Stat(filepath.Join(h.record, "merged")); err == nil {
		state = codehost.PullMerged
	}
	return codehost.PullState{Number: pullNumber, URL: fmt.Sprintf("https://example.invalid/o/api/pull/%d", pullNumber), State: state, Head: strings.TrimSpace(string(tip)),
		HeadBranch: head, BaseBranch: base, HeadRepo: "o/api", HeadRepoID: 1, BaseRepoID: 1}, true, nil
}

// call is a call that writes, as a line of record/calls.
func (h recordedHost) call(format string, args ...any) error {
	f, err := os.OpenFile(filepath.Join(h.record, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, h.who, fmt.Sprintf(format, args...))
	return err
}

// hostCalls are the lines of record/calls, and the head branches of the
// pull requests the real run opened.
func hostCalls(record string) (calls, opened []string) {
	raw, _ := os.ReadFile(filepath.Join(record, "calls"))
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		calls = append(calls, line)
		if head, ok := strings.CutPrefix(line, "real open "); ok {
			opened = append(opened, head)
		}
	}
	return calls, opened
}

func (h recordedHost) Identity(context.Context, codehost.Repo) (codehost.Identity, error) {
	return codehost.Identity{Mode: config.IdentityApp, Login: "saasy[bot]"}, nil
}

func (h recordedHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	return codehost.Credential{Token: "ghs_installationTokenOfTheTest"}, nil
}

func (h recordedHost) CheckAccess(context.Context, codehost.Repo, codehost.Credential) error {
	return nil
}

func (h recordedHost) CheckRule(context.Context, codehost.Repo, string) (codehost.Rule, error) {
	return codehost.Rule{State: codehost.RuleHeld, Reason: "the stand-in host holds it"}, nil
}

func (h recordedHost) GitRemote(codehost.Repo, codehost.Credential) (string, runner.Secret, error) {
	return h.remote, "", nil
}

func (h recordedHost) OpenPullFor(_ context.Context, _ codehost.Repo, head, base string) (codehost.PullState, error) {
	pr, ok, err := h.opened()
	if err != nil || !ok || pr.HeadBranch != head || pr.BaseBranch != base {
		return codehost.PullState{}, err
	}
	return pr, nil
}

func (h recordedHost) PullsFor(ctx context.Context, repo codehost.Repo, head, base string) ([]codehost.PullState, error) {
	pr, err := h.OpenPullFor(ctx, repo, head, base)
	if err != nil || pr.Number == 0 {
		return nil, err
	}
	return []codehost.PullState{pr}, nil
}

func (h recordedHost) OpenPR(_ context.Context, _ codehost.Credential, pr codehost.PullRequest) (codehost.Opened, error) {
	head, err := exec.Command("git", "-C", h.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+pr.Head).Output()
	if err != nil {
		return codehost.Opened{}, fmt.Errorf("the stand-in host has no branch %s: %v", pr.Head, err)
	}
	if err := h.call("open %s", pr.Head); err != nil {
		return codehost.Opened{}, err
	}
	if err := os.WriteFile(filepath.Join(h.record, "pull"), []byte(pr.Head+" "+pr.Base+"\n"), 0o644); err != nil {
		return codehost.Opened{}, err
	}
	return codehost.Opened{URL: fmt.Sprintf("https://example.invalid/o/api/pull/%d", pullNumber), Number: pullNumber, Head: strings.TrimSpace(string(head))}, nil
}

func (h recordedHost) Comment(_ context.Context, _ codehost.Repo, n int, _ string) error {
	return h.call("comment %d", n)
}

func (h recordedHost) RequestReview(_ context.Context, _ codehost.Repo, n int, who string) (time.Time, error) {
	return time.Time{}, h.call("review %d %s", n, who)
}

func (h recordedHost) PullRequest(_ context.Context, _ codehost.Repo, n int) (codehost.PullState, error) {
	pr, ok, err := h.opened()
	if err != nil || !ok || n != pr.Number {
		return codehost.PullState{}, errors.Join(err, fmt.Errorf("the stand-in host has no pull request %d", n))
	}
	pr.URL = ""
	return pr, nil
}

func (h recordedHost) Reviews(context.Context, codehost.Repo, int, string) (codehost.ReviewList, error) {
	return codehost.ReviewList{}, errors.New("a first run reads no review")
}

func (h recordedHost) Diff(context.Context, codehost.Repo, int) (codehost.PullDiff, error) {
	return codehost.PullDiff{}, errors.New("a first run reads no diff")
}

// shadowProof is the proof's world: a bare remote with a base commit on its
// main, b and c on it with no command, a batch of c's shadows at every level
// in the charter, the studio's files the ticket's Inputs name, the daemon's
// program the test binary as asDriver (program), and b's ticket body's
// (inputs), at level 2, marked to be shadowed by c. Where released
// is set, the real run's session ends at once (harnessStandIn). base is
// main's commit.
func shadowProof(t *testing.T, released bool) (d *dispatcher, remote, base, program string, tk *ticket.Ticket) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the gate runs on macOS only")
	}
	remote = testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "base")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	base = testutil.GitOut(t, seed, "rev-parse", "HEAD")
	d = newDispatcherOn(t, []string{"b", "c"}, map[string]string{"b": remote, "c": remote}, 2)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{
		"charter.toml":                 testutil.CharterHead("sv") + testutil.CharterBuilder("b", remote, "plain") + testutil.CharterBuilder("c", remote, "plain") + testutil.ShadowBatch("c"),
		"templates/presets/plain.toml": "name = \"plain\"\nallow = []\n",
	}, "b and c on one repository, with no command, and a batch of c's shadows")
	for rel, text := range map[string]string{"knowledge/architecture.md": "# Architecture\n\n## 8. Safeguards\n", "knowledge/decisions/" + "D-" + "001-names.md": "# " + "D-" + "001\n"} {
		path := filepath.Join(d.p.Studio("p"), "blueprints", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(d.record, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if released {
		if err := os.WriteFile(filepath.Join(d.record, "release"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(filepath.Dir(d.program), "saasy-driver")
	script := "#!/bin/sh\n" + roleVar + "=driver " + recordVar + "='" + d.record + "' " + remoteVar + "='" + d.remote + "' exec '" + self + "' \"$@\"\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if d.opts.Program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if tk, err = d.mayor.Create(ctx, ticket.Ticket{To: "b", Title: "Add a thing", Level: 2, Body: inputs}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	return d, remote, base, program, tk
}

// inputs is the proof's tickets' body, of the ticket template's sections, its
// criteria listed under Acceptance.
const inputs = "## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| blueprints | `knowledge/architecture.md` | Safeguards | what exists and why |\n\n## Goal\n\nThe thing exists.\n\n## Acceptance\n\n- thing.txt holds the thing.\n\n## Notes\n\nNothing to add.\n"

// onlyRefs reports what origin holds that is not main at base, the shadow's
// shadow/c/<ticket> at verified, its verified commit, and the real run's
// agent/b/<ticket>-<slug>, each of which it must hold; "" where it holds
// those three, the first two at their commits, and nothing else.
func onlyRefs(t *testing.T, remote string, tk *ticket.Ticket, base, verified string) string {
	t.Helper()
	main, shadow, real := "", "", false
	var other []string
	for _, line := range strings.Split(testutil.GitOut(t, remote, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		ref, commit, _ := strings.Cut(line, " ")
		switch {
		case ref == "refs/heads/main":
			main = commit
		case ref == "refs/heads/shadow/c/"+tk.ID:
			shadow = commit
		case strings.HasPrefix(ref, "refs/heads/agent/b/"+tk.ID+"-") && !real:
			real = true
		default:
			other = append(other, ref)
		}
	}
	if main != base || shadow != verified || !real || len(other) > 0 {
		return fmt.Sprintf("main at %q (base %s), the shadow's at %q (verified %s), the real run's %v, and %q besides", main, base, shadow, verified, real, other)
	}
	return ""
}

// The shadow's proof: a real run and its shadow through the daemon, end to
// end, with the fake harness, each started by the run command's own Start
// (asDriver). The daemon starts b's ticket as the real run.Driver; once its
// claim, its base, is in the records, a later tick starts c's shadow while the
// real run's session is still going, both counted by the cap; the shadow runs
// as c, through the gate, and pushes shadow/c/<ticket>, its record done and
// its start logged as a shadow's, and makes no call that writes to the host; a
// run of c's started by hand meanwhile is refused for the real run on its
// repository with the command's exit of 75; the real ticket is untouched by
// the shadow, and once the real session ends the real run pushes its own
// branch and opens the one pull request, its ticket in review, origin holding
// main at its base, the shadow's branch at its verified commit, and the real
// run's alone. TestAShadowBesideAnOpenRealPullRequest is the shadow after the
// real run's pull request is open.
func TestARealRunAndItsShadowThroughTheDaemon(t *testing.T) {
	d, remote, base, program, tk := shadowProof(t, false)
	ctx := context.Background()
	d.start()
	sessions := func() int {
		entries, _ := filepath.Glob(filepath.Join(d.record, "session-*"))
		return len(entries)
	}
	d.await("the real run's session", func() bool { return sessions() == 1 })
	for i := 0; i < 50 && !d.server.children.RunningShadow(tk.ID); i++ {
		d.tick()
	}
	d.await("the shadow's end", func() bool {
		return said(d.logged.String(), "shadow ended", "status=done") == 1
	})
	if !d.server.children.Running(tk.ID) || sessions() != 2 {
		t.Fatalf("the real run is not going while its shadow ran\n%s", d.logged.String())
	}
	real := ticket.ShadowedRun(d.server.svc.Store.RunsOf(tk.ID))
	shadows := d.server.svc.Store.ShadowsOf(tk.ID)
	mid, err := d.server.svc.Store.ReadTicket(tk.ID)
	if err != nil || real == nil || len(shadows) != 1 || mid.Status != ticket.StatusInProgress {
		t.Fatalf("mid-way: the ticket %+v, the real run %+v, %d shadows (%v)\n%s", mid, real, len(shadows), err, d.logged.String())
	}
	sh := shadows[0]
	calls, _ := hostCalls(d.record)
	if sh.Status != ticket.StatusDone || !sh.Pushed || sh.Builder != "c" || sh.ShadowOf != real.RunID || sh.BaseCommit != real.BaseCommit || len(calls) != 0 {
		t.Errorf("the shadow: %+v; the host's calls that write %q", sh, calls)
	}
	if tip := testutil.GitOut(t, remote, "rev-parse", "refs/heads/shadow/c/"+tk.ID); tip != sh.VerifiedCommit {
		t.Errorf("origin's shadow/c/%s is at %s, verified %s", tk.ID, tip, sh.VerifiedCommit)
	}
	log := d.logged.String()
	if said(log, "shadow started", "shadow=true") != 1 || said(log, "shadow run under way", sh.RunID) != 1 || said(log, "ticket claimed", sh.RunID) != 0 {
		t.Errorf("the shadow's start is not said as a shadow's\n%s", log)
	}

	// A run of c's by hand, refused for the lane that the real ticket holds by
	// the command's refusal, its exit the one the daemon picks again on.
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	tc, err := d.mayor.Create(ctx, ticket.Ticket{To: "c", Title: "c's own", Level: 2, Body: inputs})
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	hand := exec.Command(program, "run", tc.ID, "--project", "p", "--root", d.p.Root)
	hand.Stderr = &stderr
	var exit *exec.ExitError
	if err := hand.Run(); !errors.As(err, &exit) || exit.ExitCode() != run.BusyExit || !strings.Contains(stderr.String(), "error: ticket "+tc.ID+" was not claimed") || !strings.Contains(stderr.String(), "no repo Builder lane is free on ") || !strings.Contains(stderr.String(), "ticket "+tk.ID+" of builder b, which is in_progress") {
		t.Errorf("a run by hand beside the real run on its repository: %v\n%s", err, stderr.String())
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.SetStatus(ctx, tc.ID, ticket.StatusBacklog); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(d.record, "release"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d.await("the real run's end", func() bool { return d.server.children.Count() == 0 })
	end, err := d.server.svc.Store.ReadTicket(tk.ID)
	calls, opened := hostCalls(d.record)
	if err != nil || end.Status != ticket.StatusInReview || len(opened) != 1 || !strings.HasPrefix(opened[0], "agent/b/"+tk.ID+"-") {
		t.Fatalf("the real ticket: %+v (%v); the host's calls that write %q\n%s", end, err, calls, d.logged.String())
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "real ") {
			t.Errorf("a call that writes not the real run's: %q", c)
		}
	}
	if why := onlyRefs(t, remote, tk, base, sh.VerifiedCommit); why != "" {
		t.Errorf("origin's refs: %s", why)
	}
	for _, c := range end.Comments {
		if c.Run == sh.RunID {
			t.Errorf("the shadow commented on the real ticket: %+v", c)
		}
	}
	if latest := d.server.svc.Store.LatestRun(tk.ID); latest == nil || latest.RunID != real.RunID || latest.PRURL == "" {
		t.Errorf("the ticket's latest run is not its real run with its pull request: %+v", latest)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The shadow's proof, its second case: the shadow runs once the real run's
// pull request is open, its ticket in review, and the stand-in host answers
// it open by its head and by its number. It pushes shadow/c/<ticket> and
// nothing else, makes no call that writes to the host, and leaves the real
// pull request as it was: its branch at origin at the same commit, the
// ticket in review, its latest run the real run, and origin holding main at
// its base, the shadow's branch at its verified commit, and the real run's
// alone.
func TestAShadowBesideAnOpenRealPullRequest(t *testing.T) {
	d, remote, base, _, tk := shadowProof(t, true)
	d.start()
	d.await("the real run's pull request", func() bool {
		got, err := d.server.svc.Store.ReadTicket(tk.ID)
		return d.server.children.Count() == 0 && err == nil && got.Status == ticket.StatusInReview
	})
	real := ticket.ShadowedRun(d.server.svc.Store.RunsOf(tk.ID))
	before, opened := hostCalls(d.record)
	if real == nil || real.PRURL == "" || len(opened) != 1 {
		t.Fatalf("the real run before its shadow: %+v, the host's calls %q\n%s", real, before, d.logged.String())
	}
	head := testutil.GitOut(t, remote, "rev-parse", "refs/heads/"+opened[0])
	host := recordedHost{record: d.record, remote: remote}
	if pr, err := host.OpenPullFor(context.Background(), codehost.Repo{}, opened[0], "main"); err != nil || pr.Number != pullNumber || pr.Head != head || pr.URL != real.PRURL {
		t.Fatalf("the stand-in host's answer for the real pull request: %+v (%v), the real run's %s at %s", pr, err, real.PRURL, head)
	}
	for i := 0; i < 50 && !d.server.children.RunningShadow(tk.ID) && said(d.logged.String(), "shadow ended") == 0; i++ {
		d.tick()
	}
	d.await("the shadow's end", func() bool { return said(d.logged.String(), "shadow ended", "status=done") == 1 })
	shadows := d.server.svc.Store.ShadowsOf(tk.ID)
	after, _ := hostCalls(d.record)
	end, err := d.server.svc.Store.ReadTicket(tk.ID)
	if len(shadows) != 1 || shadows[0].Status != ticket.StatusDone || !shadows[0].Pushed || shadows[0].ShadowOf != real.RunID || strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("the shadow beside the open pull request: %+v; the host's calls before it %q, after %q", shadows, before, after)
	}
	if tip := testutil.GitOut(t, remote, "rev-parse", "refs/heads/"+opened[0]); err != nil || tip != head || end.Status != ticket.StatusInReview {
		t.Errorf("the real pull request moved: its branch at %s, was %s; the ticket %+v (%v)", tip, head, end, err)
	}
	if latest := d.server.svc.Store.LatestRun(tk.ID); latest == nil || latest.RunID != real.RunID {
		t.Errorf("the ticket's latest run is not its real run: %+v", latest)
	}
	if len(shadows) == 1 {
		if why := onlyRefs(t, remote, tk, base, shadows[0].VerifiedCommit); why != "" {
			t.Errorf("origin's refs: %s", why)
		}
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
