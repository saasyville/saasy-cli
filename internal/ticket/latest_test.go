package ticket

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
)

// latestRecord is a valid record of a run of ticket id, started at started.
func latestRecord(runID, id string, started time.Time) *RunRecord {
	return &RunRecord{RunID: runID, SchemaVersion: SchemaVersion, Project: "p", Ticket: id, BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{}}, RunEntry: claude, Attempt: AttemptFirst, Machine: "m1", StartedAt: started}
}

// A record under its own name: RunsOf, and LatestRun with it, count a record
// only under the name of its file, as ReadRun and the take do. A file in
// runs/ that names the ticket, started after its run, under a run_id that
// would put the record's writes in another ticket's file, is passed over.
func TestARecordCountsUnderItsOwnName(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "watched"})
	other := mustCreate(t, svc, Ticket{Title: "another"})
	at := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	if err := svc.Store.WriteRun(latestRecord("run-a", tk.ID, at)); err != nil {
		t.Fatal(err)
	}
	forged, err := Encode(latestRecord("../tickets/"+other.ID, tk.ID, at.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc.Store.Runs(), "run-b.json"), forged, 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range svc.Store.RunsOf(tk.ID) {
		got = append(got, r.RunID)
	}
	if !slices.Equal(got, []string{"run-a"}) {
		t.Errorf("RunsOf: %q; want the record under its own name alone", got)
	}
	if latest := svc.Store.LatestRun(tk.ID); latest == nil || latest.RunID != "run-a" {
		t.Errorf("LatestRun: %+v", latest)
	}
}

// LatestRun's tie: of two records of a ticket started at once, the latest is
// the greater run ID; an earlier one is neither.
func TestOfTwoRecordsStartedAtOnceTheGreaterRunIDIsTheLatest(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "two at once"})
	at := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	for _, r := range []*RunRecord{latestRecord("run-c", tk.ID, at), latestRecord("run-b", tk.ID, at), latestRecord("run-a", tk.ID, at.Add(-time.Minute))} {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	if latest := svc.Store.LatestRun(tk.ID); latest == nil || latest.RunID != "run-c" {
		t.Errorf("LatestRun: %+v; want run-c", latest)
	}
}

// A pull request elsewhere: Elsewhere parses the record's pr_url itself and
// holds it to the Builder's remote, owner and name in any case: a pull
// request of the Builder's own repository is held, one of another repository
// is said by both, and a URL that does not parse is said as such, none of it
// repeated.
func TestElsewhereParsesTheRecordsURL(t *testing.T) {
	t.Parallel()
	const remote = "git@github.com:o/api.git"
	for _, c := range []struct{ url, want string }{
		{"https://github.com/o/api/pull/7", ""},
		{"https://GitHub.com/O/API/pull/7", ""},
		{"https://github.com/o/other/pull/7", "the record names a pull request of github.com/o/other, and builder b's remote is github.com/o/api"},
		{"https://example.invalid/o/api/pull/7", "the record names a pull request of example.invalid/o/api, and builder b's remote is github.com/o/api"},
		{"https://github.com/o/api/pull/7/MARKER", "the record's pr_url does not parse: a pull request's URL is https://<host>/<owner>/<name>/pull/<number>, and this one, 38 characters, is not"},
	} {
		held := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{BuilderPart: BuilderPart{PRURL: c.url}}, Project: "p"}
		if got := held.Elsewhere(remote); got != c.want {
			t.Errorf("Elsewhere of %q = %q; want %q", c.url, got, c.want)
		}
	}
	if got := (LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Project: "p"}).Elsewhere(remote); got == "" {
		t.Error("Elsewhere of no record holds it")
	}
}

// The head's branch: OtherBranch holds the head the host answers to the
// ticket's own branch, with or without a slug, under the ticket's own Builder
// or another registered on its repository, and to the latest record's branch,
// comparing it exactly; each reason names the head and the record's branch
// through the take's filter. Here b, the ticket's Builder, and web share a
// repository, and c is on none of theirs.
func TestTheHeadIsHeldToTheTicketsOwnBranch(t *testing.T) {
	t.Parallel()
	const own = "agent/b/ex-3f9a1c2-the-title-it-had"
	const webs = "agent/web/ex-3f9a1c2-the-title-it-had"
	for _, c := range []struct {
		name, head, branch, want string
	}{
		{"the record's branch", own, own, ""},
		{"the record's branch, with no slug", "agent/b/ex-3f9a1c2", "agent/b/ex-3f9a1c2", ""},
		{"the record's branch, opened by another Builder of the repository", webs, webs, ""},
		{"another Builder's branch of the ticket that the record does not name", webs, own, "the head is a branch of the ticket, and not the one its latest run pushed"},
		{"the ticket's own where the record names another Builder's", own, webs, "the head is a branch of the ticket, and not the one its latest run pushed"},
		{"another Builder's branch of another ticket", "agent/web/ex-0000001", "agent/web/ex-0000001", "is no branch of ticket ex-3f9a1c2 under its builder b"},
		{"a shadow's branch", "shadow/web/ex-3f9a1c2", "shadow/web/ex-3f9a1c2", "is no branch of ticket ex-3f9a1c2 under its builder b"},
		{"another ticket's branch", "agent/b/ex-0000001-the-title-it-had", own, "is no branch of ticket ex-3f9a1c2 under its builder b"},
		{"a branch of the ticket of a Builder not on the repository", "agent/c/ex-3f9a1c2-the-title-it-had", "agent/c/ex-3f9a1c2-the-title-it-had", "is no branch of ticket ex-3f9a1c2 under its builder b"},
		{"a branch of no ticket", "main", own, "is no branch of ticket ex-3f9a1c2 under its builder b"},
		{"a slug of another title", "agent/b/ex-3f9a1c2-its-new-title", own, "the head is a branch of the ticket, and not the one its latest run pushed"},
		{"the ticket's ID alone", "agent/b/ex-3f9a1c2", own, "the head is a branch of the ticket, and not the one its latest run pushed"},
		{"a record with no branch", own, "", "the latest record's branch is none"},
		{"the same name in another case", "agent/b/ex-3f9a1c2-The-Title-It-Had", own, "is no branch of ticket ex-3f9a1c2"},
	} {
		held := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{BuilderPart: BuilderPart{Branch: c.branch}}, Project: "p", On: []string{"b", "web"}}
		got := held.OtherBranch(c.head)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q; want %q", c.name, got, c.want)
			continue
		}
		// With no Builder given on the repository, the ticket's own alone.
		held.On = nil
		if alone := held.OtherBranch(c.head); c.want == "" && (alone == "") != strings.HasPrefix(c.head, "agent/b/") {
			t.Errorf("%s, with no other Builder given: %q", c.name, alone)
		}
		if got != "" && (!strings.Contains(got, "as branch "+c.head+",") || !strings.Contains(got, "the latest record's branch is ") || !strings.Contains(got, "it is left alone until")) {
			t.Errorf("%s: the reason does not name the head, the record's branch, and the way out: %q", c.name, got)
		}
	}
	escaped := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{BuilderPart: BuilderPart{Branch: own + "\x1b[2J"}}, Project: "p"}.OtherBranch(own + "-\x1b]0;x\x07")
	if escaped == "" || strings.ContainsAny(escaped, "\x1b\x07") {
		t.Errorf("a head and a branch with escapes: %q", escaped)
	}
}

// The Builder of a ticket's latest run is the ticket's, or another registered
// on its repository; one on another repository, or no longer registered, is
// said by its name, made printable, with the way out. With no Builder given on
// the repository, the ticket's own alone is held.
func TestTheLatestRunsBuilderIsTheTicketsOrAnotherOnItsRepository(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, builder, said string
		on                  []string
	}{
		{"the ticket's own", "b", "", []string{"b", "web"}},
		{"another on its repository", "web", "", []string{"b", "web"}},
		{"one that is not", "ops", "names ops, ", []string{"b", "web"}},
		{"another, with none given on the repository", "web", "names web, ", nil},
		{"the ticket's own, with none given", "b", "", nil},
		{"the ticket's own, no longer registered", "b", "", []string{"web"}},
		{"a name with escapes", "o\x1bps", "names o", []string{"b", "web"}},
	} {
		held := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{RunID: "run-a", BuilderPart: BuilderPart{Builder: c.builder}}, Project: "p", On: c.on}
		got := held.OtherBuilder()
		if (c.said == "") != (got == "") || !strings.Contains(got, c.said) || strings.Contains(got, "\x1b") {
			t.Errorf("%s: %q; want %q in it", c.name, got, c.said)
		}
		if got != "" && (!strings.Contains(got, "run-a is recorded for another builder than the ticket's, b") || !strings.Contains(got, "it is left alone until")) {
			t.Errorf("%s: the reason does not name the run and the way out: %q", c.name, got)
		}
	}
	if got := (LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}}).OtherBuilder(); got != "" {
		t.Errorf("a ticket with no record: %q", got)
	}
}

// A renamed, transferred, or forked head's repository: OtherHead holds
// the head to the ticket's own branch, as OtherBranch does, and to the pull
// request's own repository by the host's ID of each, whatever the head's
// repository is called: one renamed or transferred since the record was
// written keeps its ID and is its own; a head whose repository the host does
// not give is held by its branch alone; and a fork's branch of the ticket's
// own name, another ID, is said as another repository than the pull request's
// own, the fork named through the take's filter.
func TestTheHeadIsHeldToThePullRequestsOwnRepository(t *testing.T) {
	t.Parallel()
	const own = "agent/b/ex-3f9a1c2-the-title-it-had"
	held := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{BuilderPart: BuilderPart{Branch: own, PRURL: "https://github.com/o/api/pull/7"}}, Project: "p"}
	for _, c := range []struct {
		name, branch, repo, want string
		id                       int64
	}{
		{"its own repository", own, "o/api", "", 1001},
		{"its own repository in another case", own, "O/API", "", 1001},
		{"its own repository, renamed since", own, "o/api-renamed", "", 1001},
		{"its own repository, transferred since", own, "elsewhere/api", "", 1001},
		{"no repository given", own, "", "", 0},
		{"a fork's", own, "someone/api", "the host answers the pull request's head as branch " + own + " of repository someone/api, another repository than the pull request's own: the head is a branch of the ticket's name in a fork", 2002},
		{"a fork's of the record's own name", own, "o/api", "of repository o/api, another repository than the pull request's own", 2002},
		{"a fork's with escapes", own, "some\x1b[2Jone/api", "of repository some[2Jone/api, another", 2002},
		{"another branch in a fork", "agent/b/ex-0000001", "someone/api", "is no branch of ticket ex-3f9a1c2 under its builder b", 2002},
	} {
		got := held.OtherHead(codehost.PullState{HeadBranch: c.branch, HeadRepo: c.repo, HeadRepoID: c.id, BaseRepoID: 1001})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) || strings.Contains(got, "\x1b") {
			t.Errorf("%s: %q; want %q", c.name, got, c.want)
		}
		if got != "" && !strings.Contains(got, "it is left alone until") {
			t.Errorf("%s: the reason does not say the way out: %q", c.name, got)
		}
	}
}

// A head the host answers in part or not at all: a head whose repository
// the host gives none of, no name and no ID, is held by its branch alone; one
// the host names in part, a name with no ID or an ID with no name, is left
// alone, the reason saying that the answer names the head's repository in
// part, with the way out, the name through the take's filter.
func TestAHeadRepositoryNamedInPartIsLeftAlone(t *testing.T) {
	t.Parallel()
	const own = "agent/b/ex-3f9a1c2-the-title-it-had"
	held := LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{BuilderPart: BuilderPart{Branch: own, PRURL: "https://github.com/o/api/pull/7"}}, Project: "p"}
	const inPart = "the host's answer names the head's repository in part"
	for _, c := range []struct {
		name, repo, want string
		id               int64
	}{
		{"neither a name nor an ID", "", "", 0},
		{"a name with no ID", "o/api", "of repository o/api with the ID 0: " + inPart, 0},
		{"a fork's name with no ID", "some\x1b[2Jone/api", "of repository some[2Jone/api with the ID 0: " + inPart, 0},
		{"an ID with no name", "", "of repository none with the ID 1001: " + inPart, 1001},
		{"another ID with no name", "", "of repository none with the ID 2002: " + inPart, 2002},
	} {
		got := held.OtherHead(codehost.PullState{HeadBranch: own, HeadRepo: c.repo, HeadRepoID: c.id, BaseRepoID: 1001})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) || strings.Contains(got, "\x1b") {
			t.Errorf("%s: %q; want %q", c.name, got, c.want)
		}
		if got != "" && (!strings.Contains(got, "it is left alone until") || !strings.Contains(got, "the host answers the head's repository by its name and its ID together")) {
			t.Errorf("%s: the reason does not say the way out: %q", c.name, got)
		}
	}
}

// The poll's guard against a move it did not read: TransitionLatest and
// MarkReviews check under the records lock that the ticket stands at the
// status the poll read and that its latest run by its comments, as Retry
// finds it, is the run whose pull request was read, and list no run file
// there; the write reads its own run's record, by name, to put it back if
// the commit fails. Here the run files cannot be listed: another run's write
// is refused by the comments, and the run's own two writes are made.
func TestThePollsGuardListsNoRunFile(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root lists a folder whatever its mode")
	}
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "in review"})
	own := svc.As(config.ActorSaasy, transitionRun)
	rec := latestRecord(transitionRun, tk.ID, svc.now())
	rec.PRURL = "https://github.com/o/api/pull/7"
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusReady}, StatusInReview, "Run "+transitionRun+" opened its pull request.", rec); err != nil {
		t.Fatal(err)
	}
	// The folder's files are read and written by name, and it is listed by
	// nobody.
	if err := os.Chmod(svc.Store.Runs(), 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(svc.Store.Runs(), 0o755) })
	if _, err := os.ReadDir(svc.Store.Runs()); err == nil {
		t.Skip("this file system lists a folder whatever its mode")
	}

	var moved *MovedOnError
	if _, err := svc.As(config.ActorSaasy, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e11").MarkReviews(t.Context(), tk.ID, StatusInReview, "", "101", "", 2, "", ""); !errors.As(err, &moved) || !strings.Contains(err.Error(), "its latest run is "+transitionRun) {
		t.Errorf("another run's mark: %v; want a MovedOnError naming the comments' run", err)
	}
	if _, err := own.MarkReviews(t.Context(), tk.ID, StatusInReview, "", "101", "", 2, "", ""); err != nil {
		t.Fatalf("the run's own mark: %v", err)
	}
	rec.MergedCommit = strings.Repeat("b", 40)
	got, err := own.TransitionLatest(t.Context(), tk.ID, StatusInReview, StatusDone, "merged", rec)
	if err != nil || got.Status != StatusDone || got.LastReview != "101" {
		t.Fatalf("the run's own move: %+v, %v", got, err)
	}
	if back, err := svc.Store.ReadRun(transitionRun); err != nil || back.Status != StatusDone || back.MergedCommit != rec.MergedCommit {
		t.Errorf("the run's record: %+v, %v", back, err)
	}
}
