//go:build integration

package run

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// shadowSummaryText is a shadow's summary of over 10,000 characters, more
// than its record keeps of a filing.
var shadowSummaryText = "the shadow's summary," + strings.Repeat(" and more of it", 700)

// shadowWork is a shadow's session: one commit of shadow.txt and the
// shadow's summary on its ticket, kept on its record by its bridge, its
// result naming the model it was started on.
func (s *scratch) shadowWork() {
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(s.t, spec, "shadow.txt", "the shadow's thing\n")
		if a := bridgeCall(s.t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": shadowSummaryText}); a.Error != "" {
			s.t.Errorf("the shadow's summary was refused: %s", a.Error)
		}
	}
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Model = spec.Model
		return r, nil
	}
}

// pathsIn lists what a folder holds, every path in it.
func pathsIn(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

// A shadow that ends done leaves, once its record reads done, a copy of its
// verified commit in its ticket's folder in the pulls folder's shadows
// folder: its files, the pull request it would have opened, its title and
// body as a real run opens them naming the shadow's own Builder, model, and
// summary, whole, and its history, holding its real run's base and its commit, HEAD
// the commit; the ticket's own folder, its real run's copy, gains nothing,
// and nothing of the copy is said. A shadow that ends failed at its gate, or
// blocked, leaves none.
func TestAShadowDoneLeavesACopyForItsGradeApartFromItsTicketsFolder(t *testing.T) {
	s := newScratch(t, nil)
	s.withPulls("")
	tk, real := s.shadowed()
	own := s.p.PullsOf("proj", tk.ID)
	before := pathsIn(t, own)
	dir := s.p.ShadowPullsOf("proj", tk.ID)
	// As each git call of the copy starts, the shadows of the ticket the
	// records hold that do not read done.
	copying, notDone := 0, 0
	t.Cleanup(func() { vcs.Observe = nil })
	vcs.Observe = func(cmd *exec.Cmd) {
		if slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, dir) }) {
			copying++
			for _, r := range s.svc.Store.ShadowsOf(tk.ID) {
				if r.Status != ticket.StatusDone {
					notDone++
				}
			}
		}
	}
	s.shadowWork()
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	vcs.Observe = nil
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	rec := s.record(res.RunID)
	if rec.Status != ticket.StatusDone || copying == 0 || notDone != 0 {
		t.Errorf("the shadow's record at %s; of %d git calls of its copy, %d began with a shadow's record not done", rec.Status, copying, notDone)
	}
	copied := filepath.Join(dir, rec.VerifiedCommit)
	if got, err := os.ReadFile(filepath.Join(copied, vcs.CopyTree, "shadow.txt")); err != nil || string(got) != "the shadow's thing\n" {
		t.Errorf("the shadow's copy's file: %q, %v", got, err)
	}
	text, err := os.ReadFile(filepath.Join(copied, vcs.CopyText))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{Title(s.read(tk.ID)) + "\n\n", "Written by the session of `web`", shadowSummaryText + "\n", "- model `claude-opus-5-5`", "Run: " + res.RunID} {
		if !strings.Contains(string(text), want) {
			t.Errorf("the shadow's pull request lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(string(text), "`api`") || strings.Contains(string(text), "claude-fable-5-1") {
		t.Errorf("the shadow's pull request names its real run's Builder or model:\n%s", text)
	}
	history := filepath.Join(dir, vcs.HistoryDir)
	for ref, want := range map[string]string{"HEAD": rec.VerifiedCommit, "refs/saasy/verified/" + rec.VerifiedCommit: rec.VerifiedCommit, "refs/saasy/base/" + real.BaseCommit: real.BaseCommit} {
		if got := testutil.GitOut(t, history, "rev-parse", ref); got != want {
			t.Errorf("the shadow's history holds %s at %s, want %s", ref, got, want)
		}
	}
	if after := pathsIn(t, own); !slices.Equal(after, before) {
		t.Errorf("the ticket's own folder held %q, and after its shadow %q", before, after)
	}
	for _, said := range res.Warnings {
		if strings.Contains(said, "for its grade") {
			t.Errorf("a whole copy is said: %q", said)
		}
	}

	for name, row := range map[string]struct {
		work   func(spec runner.RunSpec)
		status string
	}{
		"a gate failure": {func(spec runner.RunSpec) { builderCommit(t, spec, "big.txt", strings.Repeat("line\n", 1000)) }, ticket.StatusFailed},
		"a declaration": {func(spec runner.RunSpec) {
			bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
		}, ticket.StatusFailed},
		"a declaration with commits": {func(spec runner.RunSpec) {
			builderCommit(t, spec, "half.txt", "half of it\n")
			bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
		}, ticket.StatusBlocked},
	} {
		s := newScratch(t, nil)
		s.withPulls("")
		tk, _ := s.shadowed()
		s.session.work = row.work
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		if rec := s.record(res.RunID); rec.Status != row.status || isDir(s.p.ShadowPullsOf("proj", tk.ID)) || isDir(s.p.ShadowPulls("proj")) {
			t.Errorf("%s: the shadow at %s, its folder for the reads there %v", name, rec.Status, isDir(s.p.ShadowPulls("proj")))
		}
	}
}

// A shadow's pull request whose text holds a secret of the run's, here from
// its ticket's title, is left out of its copy, the copy still made, and the
// warning says the text was not written, what was found, and to make a new
// secret, never the secret.
func TestAShadowsCopyLeavesOutATextHoldingASecret(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.withPulls("")
	tk, _ := s.shadowed()
	s.set(tk.ID, func(x *ticket.Ticket) { x.Title = "Add a thing for " + testLogin })
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	copied := filepath.Join(s.p.ShadowPullsOf("proj", tk.ID), s.record(res.RunID).VerifiedCommit)
	if !isDir(filepath.Join(copied, vcs.CopyTree)) || fileThere(filepath.Join(copied, vcs.CopyText)) {
		t.Errorf("the shadow's copy: its tree there %v, its text there %v", isDir(filepath.Join(copied, vcs.CopyTree)), fileThere(filepath.Join(copied, vcs.CopyText)))
	}
	said := strings.Join(res.Warnings, "\n")
	if !strings.Contains(said, "holds no "+vcs.CopyText+": the pull request's text was not written: ") || !strings.Contains(said, "Make a new secret") || strings.Contains(said, testLogin) {
		t.Errorf("the warnings: %q", res.Warnings)
	}
}

// deadlineGate is a gate whose report comes once the run's context has ended
// at its deadline: the run's time limit passes as its gate ends.
type deadlineGate struct{ inner Gater }

func (g deadlineGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	report, err := g.inner.Run(ctx, spec)
	<-ctx.Done()
	return report, err
}

// gatedGate is a gate that marks done once it has judged.
type gatedGate struct {
	inner Gater
	done  *bool
}

func (g gatedGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	report, err := g.inner.Run(ctx, spec)
	*g.done = true
	return report, err
}

// A shadow whose time limit, here 12 seconds, passes as its gate ends pushes,
// ends done, and still makes its copy, which its time limit does not end;
// nothing of the copy is said.
//
// It runs alone: the shadow must reach its gate inside the bound of seconds,
// which a machine busy with the other tests may not give.
func TestAShadowPastItsTimeLimitStillMakesItsCopy(t *testing.T) {
	s := newScratch(t, nil)
	s.withPulls("")
	tk, real := s.shadowed()
	limits := config.Limits{Timeout: config.Duration(time.Second), CheckTimeout: config.Duration(time.Second), RunTimeout: config.Duration(12 * time.Second)}.WithDefaults()
	real.Limits = &limits
	if err := s.svc.As(config.ActorSaasy, real.RunID).WriteRun(t.Context(), real); err != nil {
		t.Fatal(err)
	}
	s.driver.Gate, s.driver.Started = deadlineGate{s.driver.Gate}, time.Now()
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err != nil || rec.Status != ticket.StatusDone || !rec.Pushed || time.Now().Before(s.driver.Started.Add(limits.RunTimeout.Std())) {
		t.Fatalf("the shadow: %+v, %v; its record at %s", res, err, rec.Status)
	}
	if !isDir(filepath.Join(s.p.ShadowPullsOf("proj", tk.ID), rec.VerifiedCommit, vcs.CopyTree)) || slices.ContainsFunc(res.Warnings, func(w string) bool { return strings.Contains(w, "for its grade") }) {
		t.Errorf("the copy past the shadow's time limit was not made; the warnings %q", res.Warnings)
	}
}

// A stop as a shadow pushes, before its gate as a real run's push is, ends it
// failed at its gate with its branch at origin, as a real run's stop there
// does, and makes no copy and no history; a stop as the copy is begun leaves
// no folder named for the commit and nothing staged, which is said; a stop as
// the copy's check of the commit runs, or as its history is fetched, makes no
// copy either, the history, where it was made, left unfetched, and the
// warning names the stop, never in Go's words. The shadow's record reads done
// for each stop after its gate.
func TestAStopEndsAShadowsCopy(t *testing.T) {
	// pushed is set once the shadow's gate has judged its branch, after which
	// only its copy's git calls come.
	var pushed bool
	for _, row := range []struct {
		name string
		// at is the git call the stop comes at, and left what the shadow's
		// folder holds after it.
		at   func(s *scratch, tk string, cmd *exec.Cmd) bool
		said string
		left []string
	}{
		{"at the push", func(_ *scratch, tk string, cmd *exec.Cmd) bool {
			return slices.Contains(cmd.Args, "push") && slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.Contains(arg, "shadow/web/"+tk) })
		}, "", nil},
		{"after its gate, before its copy", func(_ *scratch, _ string, _ *exec.Cmd) bool { return pushed }, " and no history were made for its grade: the run was interrupted.", nil},
		{"at the copy", func(s *scratch, tk string, cmd *exec.Cmd) bool {
			return slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, s.p.ShadowPullsOf("proj", tk)) })
		}, " was made for its grade: ", nil},
		{"at the check of its commit", func(_ *scratch, tk string, cmd *exec.Cmd) bool {
			return pushed && slices.Contains(cmd.Args, "merge-base")
		}, " was made for its grade: the run was interrupted.", nil},
		{"at the history's fetch", func(s *scratch, tk string, cmd *exec.Cmd) bool {
			return slices.Contains(cmd.Args, "fetch") && slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, s.p.ShadowPullsOf("proj", tk)) })
		}, " was made for its grade: the run was interrupted.", []string{vcs.HistoryDir}},
	} {
		s := newScratch(t, nil)
		s.withPulls("")
		tk, _ := s.shadowed()
		ctx, cancel := context.WithCancel(t.Context())
		pushed = false
		s.driver.Gate = gatedGate{inner: s.driver.Gate, done: &pushed}
		t.Cleanup(func() { vcs.Observe = nil })
		vcs.Observe = func(cmd *exec.Cmd) {
			if row.at(s, tk.ID, cmd) {
				cancel()
			}
		}
		res, err := s.driver.Shadow(ctx, tk.ID, "web")
		vcs.Observe = nil
		cancel()
		rec := s.record(res.RunID)
		dir := s.p.ShadowPullsOf("proj", tk.ID)
		if row.said == "" {
			// The stop said at the stage it ended the shadow at, its gate,
			// never as the check of its branch or in Go's words.
			if rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageGate || rec.Failure.Cause != ticket.CauseInterrupt || !rec.Pushed || isDir(dir) ||
				!strings.Contains(rec.Failure.Reason, "the run was interrupted") || strings.Contains(rec.Failure.Reason, "Collect") || strings.Contains(rec.Failure.Reason, "context canceled") {
				t.Errorf("%s: %+v, %v; the record at %s, %+v, its folder there %v", row.name, res, err, rec.Status, rec.Failure, isDir(dir))
			}
			continue
		}
		if err != nil || res.Status != ticket.StatusDone || rec.Status != ticket.StatusDone || !rec.Pushed {
			t.Fatalf("%s: %+v, %v; the record at %s", row.name, res, err, rec.Status)
		}
		entries, _ := os.ReadDir(dir)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		said := strings.Join(res.Warnings, "\n")
		if !slices.Equal(names, row.left) || !strings.Contains(said, "No copy of the shadow's commit "+shortCommit(rec.VerifiedCommit)+row.said) || strings.Contains(said, "Collect") || strings.Contains(said, "context canceled") {
			t.Errorf("%s: the shadow's folder holds %v; the warnings %q", row.name, names, res.Warnings)
		}
	}
}

// A real run stopped as its pull request opens makes no copy for the reads,
// and its warning names the stop, never the check of its branch; one stopped
// as the copy's check of its commit runs, or as its history is fetched, makes
// none either, and its warning names the stop in the same words, never in
// Go's. It runs alone: the stop at a git call is seen through vcs.Observe,
// which the package's tests share.
func TestARunStoppedBeforeItsCopyNamesTheStop(t *testing.T) {
	for _, row := range []struct {
		name string
		// at is the git call the stop comes at, opened set once the pull
		// request is open; the stop comes at the open where at is nil.
		at   func(s *scratch, tk string, opened bool, cmd *exec.Cmd) bool
		said string
	}{
		{"as its pull request opens", nil, " and no history were made for the reads: the run was interrupted."},
		{"at the check of its commit", func(_ *scratch, _ string, opened bool, cmd *exec.Cmd) bool {
			return opened && slices.Contains(cmd.Args, "merge-base")
		}, " was made for the reads: the run was interrupted."},
		{"at the history's fetch", func(s *scratch, tk string, _ bool, cmd *exec.Cmd) bool {
			return slices.Contains(cmd.Args, "fetch") && slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, s.p.PullsOf("proj", tk)) })
		}, " was made for the reads: the run was interrupted."},
	} {
		s := newScratch(t, nil)
		s.withPulls("")
		tk := s.ticket(goodBody)
		ctx, cancel := context.WithCancel(t.Context())
		opened := false
		s.host.onOpen = func() {
			if opened = true; row.at == nil {
				cancel()
			}
		}
		t.Cleanup(func() { vcs.Observe = nil })
		vcs.Observe = func(cmd *exec.Cmd) {
			if row.at != nil && row.at(s, tk.ID, opened, cmd) {
				cancel()
			}
		}
		res, _ := s.driver.Run(ctx, tk.ID)
		vcs.Observe = nil
		cancel()
		tip := s.record(res.RunID).VerifiedCommit
		if line := "No copy of commit " + shortCommit(tip) + row.said; tip == "" || !slices.Contains(res.Warnings, line) || strings.Contains(strings.Join(res.Warnings, "\n"), "context canceled") || s.copied(tk.ID, tip, false) {
			t.Errorf("%s: the run's commit %q; its warnings %q", row.name, tip, res.Warnings)
		}
	}
}
