//go:build integration

package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// basedHost is the stand-in host whose answer to an open names the base the
// pull request is into, as GitHub's does: the one it was asked for, or base
// where a test plays the host answering another. asked, when set, runs as a
// review is requested again.
type basedHost struct {
	*fakeHost
	base  string
	asked func()
}

func (h basedHost) OpenPR(ctx context.Context, cred codehost.Credential, pr codehost.PullRequest) (codehost.Opened, error) {
	opened, err := h.fakeHost.OpenPR(ctx, cred, pr)
	opened.Base = pr.Base
	if h.base != "" {
		opened.Base = h.base
	}
	return opened, err
}

func (h basedHost) RequestReview(ctx context.Context, repo codehost.Repo, number int, login string) (time.Time, error) {
	if h.asked != nil {
		h.asked()
	}
	return h.fakeHost.RequestReview(ctx, repo, number, login)
}

// withPulls gives s's project the pulls folder project add makes, and a host
// that names the base of a pull request it opens, base where it is set,
// which it returns for a test to set what it plays.
func (s *scratch) withPulls(base string) *basedHost {
	s.t.Helper()
	if err := os.MkdirAll(s.p.Pulls("proj"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	host := &basedHost{fakeHost: s.host, base: base}
	s.driver.Host = func(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
		return *host, codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"}, nil
	}
	return host
}

// askedForChanges plays the poll's move of tk to changes_requested on a
// review of the pull request of the run whose record is was, kept open on the
// host, which starts the ticket's next round.
func (s *scratch) askedForChanges(tk *ticket.Ticket, was *ticket.RunRecord) {
	s.t.Helper()
	review := codehost.Review{ID: "2001", Author: "reviewer", Standing: true, Verdict: codehost.VerdictChangesRequested, Body: "Rename the thing.", Commit: was.VerifiedCommit}
	s.host.pull, s.host.reviews = openOn(was.Branch), &codehost.ReviewList{Reviews: []codehost.Review{review}}
	s.set(tk.ID, func(x *ticket.Ticket) {
		x.Status, x.LastReview, x.Rounds, x.RoundRuns = ticket.StatusChangesRequested, "2001", x.Round()+1, 0
	})
}

// copied reports whether the ticket's folder for the reads holds a copy of
// commit, its files and its pull request's text where text is set.
func (s *scratch) copied(id, commit string, text bool) bool {
	dir := filepath.Join(s.p.PullsOf("proj", id), commit)
	return isDir(filepath.Join(dir, vcs.CopyTree)) && isDir(dir) && (!text || fileThere(filepath.Join(dir, vcs.CopyText)))
}

func fileThere(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// The run that opens its pull request, and the round that keeps it, each leave
// a copy of the verified commit for the reads before the ticket reads
// in_review: its files, and the pull request's text, the opening run's as it
// wrote it, which the round's copy carries; the ticket's history holds both
// commits; nothing is said of it; and the record this machine keeps of each
// run names its pull request before its copy is begun, and the round's before
// its review is asked again.
func TestARunLeavesACopyForTheReadsBeforeItsTicketReadsInReview(t *testing.T) {
	s := roundScratch(t, nil, "")
	host := s.withPulls("")
	tk := s.ticket(goodBody)
	dir := s.p.PullsOf("proj", tk.ID)
	// The copies there as each move to in_review is committed; and, as each
	// git call of a copy starts and as the review is asked again, this
	// machine's records of the ticket's runs that name no pull request.
	var atReview [][]string
	copying, unnamed, asked, unnamedAtAsk := 0, 0, 0, 0
	unnamedNow := func() (n int) {
		runs, _ := os.ReadDir(s.p.Runs())
		for _, r := range runs {
			if rec, err := Kept(s.p, r.Name()); err == nil && rec.Ticket == tk.ID && rec.PRURL == "" {
				n++
			}
		}
		return n
	}
	host.asked = func() { asked, unnamedAtAsk = asked+1, unnamedAtAsk+unnamedNow() }
	t.Cleanup(func() { vcs.Observe = nil })
	vcs.Observe = func(cmd *exec.Cmd) {
		if slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, dir) }) {
			copying++
			unnamed += unnamedNow()
		}
		subject := ": ticket " + tk.ID + " " + ticket.StatusInReview + "\n"
		if slices.Contains(cmd.Args, "commit") && slices.ContainsFunc(cmd.Args, func(a string) bool { return strings.Contains(a, subject) }) {
			entries, _ := os.ReadDir(dir)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			atReview = append(atReview, names)
		}
	}

	first, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || first.Status != ticket.StatusInReview {
		t.Fatalf("the first run: %+v, %v", first, err)
	}
	was := s.record(first.RunID)
	opened, err := os.ReadFile(filepath.Join(s.p.Run(first.RunID), pullRequestFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(atReview) != 1 || !slices.Contains(atReview[0], was.VerifiedCommit) || !s.copied(tk.ID, was.VerifiedCommit, true) {
		t.Fatalf("the copies at the move to in_review: %q; want %s's", atReview, was.VerifiedCommit)
	}
	if got, err := os.ReadFile(filepath.Join(dir, was.VerifiedCommit, vcs.CopyTree, "thing.txt")); err != nil || string(got) != "the thing\n" {
		t.Errorf("the copy's file: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, was.VerifiedCommit, vcs.CopyText)); err != nil || string(got) != string(opened) {
		t.Errorf("the copy's text: %q, %v; want the run's own %q", got, err, opened)
	}

	s.askedForChanges(tk, was)
	var at string
	s.session.work = starting(t, &at, "renamed.txt")
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || len(s.host.opened) != 1 {
		t.Fatalf("the round: %+v, %v; %d opened", res, err, len(s.host.opened))
	}
	round := s.record(res.RunID).VerifiedCommit
	if len(atReview) != 2 || !slices.Contains(atReview[1], round) || !s.copied(tk.ID, round, true) {
		t.Fatalf("the copies at the round's move to in_review: %q; want %s's", atReview, round)
	}
	if got, err := os.ReadFile(filepath.Join(dir, round, vcs.CopyText)); err != nil || string(got) != string(opened) {
		t.Errorf("the round's copy's text: %q, %v; want the opening run's", got, err)
	}
	if !fileThere(filepath.Join(dir, round, vcs.CopyTree, "renamed.txt")) {
		t.Error("the round's copy lacks the round's file")
	}
	history := filepath.Join(dir, vcs.HistoryDir)
	for _, commit := range []string{was.VerifiedCommit, round} {
		if got := testutil.GitOut(t, history, "rev-parse", "refs/saasy/verified/"+commit); got != commit {
			t.Errorf("the history holds %q for %s", got, commit)
		}
	}
	for _, said := range append(slices.Clone(first.Warnings), res.Warnings...) {
		if strings.Contains(said, "for the reads") {
			t.Errorf("a whole copy is said: %q", said)
		}
	}
	if top, err := os.ReadDir(s.p.Pulls("proj")); err != nil || len(top) != 1 || top[0].Name() != tk.ID {
		t.Errorf("the pulls folder holds %v, %v; want the ticket's folder alone", top, err)
	}
	if copying == 0 || unnamed != 0 {
		t.Errorf("of %d git calls of the copies, %d began with a record this machine keeps naming no pull request", copying, unnamed)
	}
	if asked != 1 || unnamedAtAsk != 0 {
		t.Errorf("of %d asks for the review again, %d came with a record this machine keeps naming no pull request", asked, unnamedAtAsk)
	}
}

// A pull request the host answers open into another base, or at another head,
// gets no copy; nor does a round's pull request a person merges, closes, or
// retargets during its session, which the run settles: nothing of it is read.
func TestNoCopyIsMadeOfAPullRequestNotOpenIntoTheBaseAtTheCommit(t *testing.T) {
	t.Parallel()
	t.Run("opened into another base", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		s.withPulls("release")
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		tip := s.record(res.RunID).VerifiedCommit
		line := "No copy of commit " + shortCommit(tip) + " was made for the reads: the host answers the pull request's base as `release`, not main."
		if err != nil || res.Status != ticket.StatusInReview || s.copied(tk.ID, tip, false) {
			t.Fatalf("%+v, %v; copied %v", res, err, s.copied(tk.ID, tip, false))
		}
		if !slices.Contains(res.Warnings, line) || !commented(s.read(tk.ID), "\n"+line) {
			t.Errorf("the warnings %q and the ticket's comments do not say %q", res.Warnings, line)
		}
	})
	t.Run("opened at another head", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		s.withPulls("")
		s.host.head = strings.Repeat("e", 40)
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || isDir(s.p.PullsOf("proj", tk.ID)) {
			t.Errorf("%+v, %v; the ticket's folder there: %v", res, err, isDir(s.p.PullsOf("proj", tk.ID)))
		}
	})
	for name, pull := range map[string]codehost.PullState{
		"a round's merged":     {State: codehost.PullMerged},
		"a round's closed":     {State: codehost.PullClosed},
		"a round's retargeted": {State: codehost.PullOpen, BaseBranch: "release"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			s.withPulls("")
			tk := s.ticket(goodBody)
			first, err := s.driver.Run(t.Context(), tk.ID)
			if err != nil || first.Status != ticket.StatusInReview {
				t.Fatalf("the first run: %+v, %v", first, err)
			}
			was := s.record(first.RunID)
			s.askedForChanges(tk, was)
			s.session.work = func(spec runner.RunSpec) {
				builderCommit(t, spec, "round.txt", "round\n")
				settled := *openOn(was.Branch)
				settled.State, settled.BaseBranch = pull.State, pull.BaseBranch
				s.host.pull = &settled
			}
			res, err := s.driver.Run(t.Context(), tk.ID)
			round := s.record(res.RunID).VerifiedCommit
			if err != nil || res.Status != ticket.StatusInReview || round == "" || round == was.VerifiedCommit {
				t.Fatalf("the round: %+v, %v; its commit %s", res, err, round)
			}
			if s.copied(tk.ID, round, false) || !s.copied(tk.ID, was.VerifiedCommit, true) {
				t.Errorf("the round's commit copied %v, the first's %v", s.copied(tk.ID, round, false), s.copied(tk.ID, was.VerifiedCommit, true))
			}
		})
	}
}

// A copy or a history that cannot be made is a warning of the run and a line
// on the ticket's comment that moves it to in_review, naming what was not
// made and why, and the run ends in_review all the same; a round's copy where
// no earlier copy holds the pull request's text is made without it, and
// that is said.
func TestACopyNotMadeIsSaidAndTheTicketStillReadsInReview(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		plant func(dir string) error
		line  string
	}{
		"the ticket's folder no folder": {func(dir string) error { return os.WriteFile(dir, nil, 0o644) }, " and no history were made for the reads: "},
		"the history no folder": {func(dir string) error {
			if err := os.Mkdir(dir, 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, vcs.HistoryDir), nil, 0o644)
		}, "The ticket's history for the reads was not made or grown with commit "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			s.withPulls("")
			tk := s.ticket(goodBody)
			if err := c.plant(s.p.PullsOf("proj", tk.ID)); err != nil {
				t.Fatal(err)
			}
			res, err := s.driver.Run(t.Context(), tk.ID)
			got := s.read(tk.ID)
			if err != nil || res.Status != ticket.StatusInReview || got.Status != ticket.StatusInReview {
				t.Fatalf("%+v, %v; the ticket at %s", res, err, got.Status)
			}
			warned := slices.IndexFunc(res.Warnings, func(w string) bool { return strings.Contains(w, c.line) })
			if warned < 0 || !commented(got, "\n"+res.Warnings[warned]) {
				t.Errorf("the warnings %q and the ticket's last comment %q do not say %q", res.Warnings, got.Comments[len(got.Comments)-1].Text, c.line)
			}
		})
	}
	t.Run("a round's copy with no earlier text", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk := s.ticket(goodBody)
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil || first.Status != ticket.StatusInReview {
			t.Fatalf("the first run: %+v, %v", first, err)
		}
		// The pulls folder made after the opening run, which then made none.
		s.withPulls("")
		s.askedForChanges(tk, s.record(first.RunID))
		var at string
		s.session.work = starting(t, &at, "renamed.txt")
		res, err := s.driver.Run(t.Context(), tk.ID)
		round := s.record(res.RunID).VerifiedCommit
		line := "The copy of commit " + shortCommit(round) + " for the reads holds no " + vcs.CopyText + ": neither this run's text nor an earlier copy's was found."
		if err != nil || res.Status != ticket.StatusInReview || !s.copied(tk.ID, round, false) || s.copied(tk.ID, round, true) {
			t.Fatalf("the round: %+v, %v; copied %v", res, err, s.copied(tk.ID, round, false))
		}
		if !slices.Contains(res.Warnings, line) || !commented(s.read(tk.ID), "\n"+line) {
			t.Errorf("the warnings %q and the ticket's comments do not say %q", res.Warnings, line)
		}
	})
}
