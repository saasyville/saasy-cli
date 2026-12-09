//go:build integration

package ticket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// recordFiles is every file of the records folder outside its git folder, by
// its path, with what it holds.
func recordFiles(t *testing.T, svc *Service) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(svc.Store.Dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case !d.IsDir():
			raw, err := os.ReadFile(path)
			files[svc.Store.Rel(path)] = string(raw)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// plantIndexLock leaves git's own lock file in the records' git folder, as a
// git process killed mid-commit leaves it, until the test ends.
func plantIndexLock(t *testing.T, svc *Service) {
	t.Helper()
	lock := filepath.Join(svc.Store.Dir, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(lock) })
}

// A ticket's file written by hand with an indent of four spaces, which an
// update could not commit, is put back byte for byte.
func TestAHandWrittenTicketAnUpdateCouldNotCommitIsPutBackByteForByte(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	tk := mustCreate(t, svc, Ticket{Title: "by hand"})
	path := svc.Store.TicketPath(tk.ID)
	var compact, wide bytes.Buffer
	if err := json.Compact(&compact, mustRead(t, path)); err != nil {
		t.Fatal(err)
	}
	if err := json.Indent(&wide, compact.Bytes(), "", "    "); err != nil {
		t.Fatal(err)
	}
	wide.WriteByte('\n')
	if err := os.WriteFile(path, wide.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, svc.Store.Dir, "commit", "-q", "-a", "-m", "by hand")
	plantIndexLock(t, svc)
	_, err := svc.Comment(t.Context(), tk.ID, "not committed")
	var undone *UndoneError
	if !errors.As(err, &undone) {
		t.Fatalf("an update whose commit fails: %v", err)
	}
	if got := mustRead(t, path); !bytes.Equal(got, wide.Bytes()) {
		t.Errorf("the ticket's file after the put-back:\n%s\nwant\n%s", got, wide.Bytes())
	}
}

// refuseRows has the index refuse every row written into it, its reads
// answered as before.
func refuseRows(t *testing.T, svc *Service) {
	t.Helper()
	for _, table := range []string{"tickets", "runs"} {
		for _, op := range []string{"INSERT", "UPDATE"} {
			if _, err := svc.Index.db.Exec(fmt.Sprintf(`CREATE TRIGGER refuse_%s_%s BEFORE %s ON %s BEGIN SELECT RAISE(ABORT, 'the index refuses the row'); END`, op, table, op, table)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A create is its file, then its index row, then its commit: a create whose
// row the index refuses leaves the records' commit where it was, and one on
// records with a remote makes one commit, origin's main then at it. A run's
// move commits before it indexes: one whose rows the index refuses leaves one
// new commit, holding its run's record and its ticket both.
func TestAWritesRowComesBeforeItsCommitAndARunsMoveCommitsFirst(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnings []string
	svc := heldService(t, remote, "host-a", &warnings)
	refresh(t, svc)
	ctx, records := t.Context(), svc.Store.Dir
	mustCreate(t, svc, Ticket{Title: "seed"})
	before := head(t, records)
	filed := mustCreate(t, svc, Ticket{Title: "filed"})
	after := head(t, records)
	if n := testutil.GitOut(t, records, "rev-list", "--count", before+".."+after); n != "1" {
		t.Errorf("a create made %s commits", n)
	}
	if origin := testutil.GitOut(t, remote, "rev-parse", "main"); origin != after {
		t.Errorf("origin's main is at %s after the create, want its commit %s", origin, after)
	}

	refuseRows(t, svc)
	files := recordFiles(t, svc)
	if _, err := svc.Create(ctx, Ticket{To: "b", Title: "refused"}); err == nil || !strings.Contains(err.Error(), "the index refuses the row") {
		t.Errorf("a create whose row the index refuses: %v", err)
	}
	if got := head(t, records); got != after {
		t.Errorf("a create whose row the index refused moved the records to %s", got)
	}
	if got := recordFiles(t, svc); !maps.Equal(got, files) {
		t.Errorf("a create whose row the index refused left files: %v", got)
	}

	rec := claimRecord(svc, thisRun, filed)
	if _, err := svc.As(config.ActorSaasy, thisRun).Transition(ctx, filed.ID, []string{StatusReady}, StatusClaimed, "", rec); err != nil {
		t.Fatalf("a run's move whose rows the index refuses: %v", err)
	}
	if n := testutil.GitOut(t, records, "rev-list", "--count", after+"..HEAD"); n != "1" {
		t.Errorf("a run's move made %s commits", n)
	}
	if got := testutil.GitOut(t, records, "show", "--name-only", "--format=", "HEAD"); got != "runs/"+thisRun+".json\ntickets/"+filed.ID+".json" {
		t.Errorf("the move's commit holds:\n%s", got)
	}
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.HasPrefix(w, "the index was not updated with run "+thisRun) }) {
		t.Errorf("the index's refusal is not warned of: %q", warnings)
	}
}

// A commit's author is the actor at the machine, SAASY_ACTOR's chief at this
// machine's name; a run's write carries its run and its author as trailers
// git reads, and a person's write neither; and a subject of 120 characters
// is kept whole, one of 121 cut to 120 and "...". It sets the environment:
// it is serial.
func TestACommitNamesItsAuthorAndItsRunAndCutsItsSubjectPast120(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAASY_ACTOR", "chief")
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	ticketOut(t, "ticket", "create", "--to", "api", "--title", "by the chief", "--level", "2")
	if got := testutil.GitOut(t, p.Records("p"), "log", "-1", "--format=%an <%ae>"); got != "chief <chief@"+host+">" {
		t.Errorf("the create's author: %q", got)
	}

	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	trailers := func() string { return testutil.GitOut(t, svc.Store.Dir, "log", "-1", "--format=%(trailers:only)") }
	tk := mustCreate(t, svc, Ticket{Title: "by a person"})
	if got := trailers(); got != "" {
		t.Errorf("a person's write carries trailers: %q", got)
	}
	if _, err := svc.As(BuilderAuthor("b"), thisRun).Comment(t.Context(), tk.ID, "by a run"); err != nil {
		t.Fatal(err)
	}
	if got := trailers(); got != "Saasy-Run: "+thisRun+"\nSaasy-Author: builder:b" {
		t.Errorf("a run's write's trailers: %q", got)
	}
	for _, n := range []int{120, 121} {
		// "ticket <id>: create (" and ")" are 28 characters.
		title := strings.Repeat("t", n-28)
		created := mustCreate(t, svc, Ticket{Title: title})
		full := "ticket " + created.ID + ": create (" + title + ")"
		want := full
		if n == 121 {
			want = full[:120] + "..."
		}
		if len(full) != n {
			t.Fatalf("the fixture's subject is %d characters, want %d", len(full), n)
		}
		if got := testutil.GitOut(t, svc.Store.Dir, "log", "-1", "--format=%s"); got != want {
			t.Errorf("a subject of %d characters: %q, want %q", n, got, want)
		}
	}
}

// With git's own lock file in the way, an unpause, a publication's record,
// and an import of rows are each put back: the records' files as they were,
// byte for byte, their index rows as before, the records' commit where it
// was, and the error the put-back's.
func TestAnUnpauseAPublicationAndAnImportOfRowsAreEachPutBack(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	ctx := t.Context()
	if _, err := svc.Pause(ctx, "held"); err != nil {
		t.Fatal(err)
	}
	run := tallyRun("000000000z01", "ex-1111111", 0, 5, "passed", 1, func(r *RunRecord) { r.Level, r.Tier = 0, 0 })
	if err := svc.WriteRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	before, files, rows := head(t, svc.Store.Dir), recordFiles(t, svc), indexRows(t, svc)
	plantIndexLock(t, svc)
	_, unpaused := svc.Unpause(ctx)
	published := svc.WritePublication(ctx, &Publication{Remote: "github.com/org/api-public", Merge: headA, Public: headB, Line: "Added a thing", Kind: "added", Bot: "pub-app[bot]", At: time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)})
	pull := func(builder string, n int) (string, error) {
		return fmt.Sprintf("https://github.com/o/%s/pull/%d", builder, n), nil
	}
	_, imported := svc.ImportRows(ctx, strings.NewReader(rowsHeader+row(run.RunID, "3", "rerun", "3", "", "")), pull)
	for name, err := range map[string]error{"the unpause": unpaused, "the publication": published, "the import of rows": imported} {
		var undone *UndoneError
		if !errors.As(err, &undone) || !strings.Contains(err.Error(), "nothing was committed") {
			t.Errorf("%s whose commit fails: %v", name, err)
		}
	}
	if got := head(t, svc.Store.Dir); got != before {
		t.Errorf("the records are at %s, want %s", got, before)
	}
	if got := recordFiles(t, svc); !maps.Equal(got, files) {
		t.Errorf("the records' files after the put-backs:\n%v\nwant\n%v", got, files)
	}
	if got := indexRows(t, svc); got != rows {
		t.Errorf("the index's rows after the put-backs:\n%s\nwant\n%s", got, rows)
	}
}

// landedButSaid has Service.commit's commit and push stand in for one that
// lands and is reported failed, as when the context ends as git finishes,
// until the test ends. It replaces a package variable: its tests are serial.
func landedButSaid(t *testing.T) {
	t.Helper()
	was := commitPaths
	t.Cleanup(func() { commitPaths = was })
	commitPaths = func(r *vcs.Repo, ctx context.Context, msg string, paths ...string) (bool, error) {
		committed, err := was(r, ctx, msg, paths...)
		if err != nil {
			return committed, err
		}
		return committed, errors.New("the commit's answer was cut")
	}
}

// A write whose commit lands and reports a failure stands, warned of as
// committed though the commit reported one; and one after whose commit the
// records' commit cannot be read leaves what it wrote as written, its error
// saying whether the commit was made could not be found out. Serial: it
// replaces the commit and the read of the records' commit.
func TestAWriteWhoseCommitLandsAndFailsStandsAndOneOfUnknownOutcomeIsLeft(t *testing.T) {
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	ctx := t.Context()
	tk := mustCreate(t, svc, Ticket{Title: "landed"})
	before := head(t, svc.Store.Dir)
	landedButSaid(t)
	if got, err := svc.Comment(ctx, tk.ID, "landed anyway"); err != nil || len(got.Comments) != 1 {
		t.Errorf("a write whose commit landed and reported a failure: %+v, %v", got, err)
	}
	if head(t, svc.Store.Dir) == before {
		t.Error("the commit did not land: the test proves nothing")
	}
	if !slices.ContainsFunc(warnings, func(w string) bool {
		return strings.Contains(w, "was committed, though the commit reported: the commit's answer was cut")
	}) {
		t.Errorf("the commit that stands is not warned of: %q", warnings)
	}

	read := readHead
	t.Cleanup(func() { readHead = read })
	committed := false
	commitPaths = func(*vcs.Repo, context.Context, string, ...string) (bool, error) {
		committed = true
		return false, errors.New("git gave no answer")
	}
	readHead = func(r *vcs.Repo, ctx context.Context) (string, error) {
		if committed {
			return "", errors.New("the records' commit cannot be read")
		}
		return read(r, ctx)
	}
	_, err := svc.Comment(ctx, tk.ID, "of unknown outcome")
	var unknown *UnknownCommitError
	if !errors.As(err, &unknown) || !strings.Contains(err.Error(), "whether the commit was made could not be found out") {
		t.Errorf("a write after whose commit the records' commit cannot be read: %v", err)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || len(got.Comments) != 2 {
		t.Errorf("the ticket is not left as written: %+v, %v", got, err)
	}
}

// A run's move whose commit lands though git reports a failure stands: the
// records' commit moved, holding the run's record and the ticket as written,
// and the move is warned of as committed. Serial: it replaces the commit.
func TestARunsMoveWhoseCommitLandsThoughGitReportsAFailureStands(t *testing.T) {
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	tk := mustCreate(t, svc, Ticket{Title: "moved"})
	before := head(t, svc.Store.Dir)
	landedButSaid(t)
	moved, err := svc.As(config.ActorSaasy, thisRun).Transition(t.Context(), tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(svc, thisRun, tk))
	if err != nil || moved.Status != StatusClaimed {
		t.Fatalf("a move whose commit landed and reported a failure: %+v, %v", moved, err)
	}
	if head(t, svc.Store.Dir) == before {
		t.Error("the records' commit did not move")
	}
	if got := testutil.GitOut(t, svc.Store.Dir, "show", "--name-only", "--format=", "HEAD"); got != "runs/"+thisRun+".json\ntickets/"+tk.ID+".json" {
		t.Errorf("the move's commit holds:\n%s", got)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusClaimed {
		t.Errorf("the ticket after the move: %+v, %v", got, err)
	}
	if rec, err := svc.Store.ReadRun(thisRun); err != nil || rec.Status != StatusClaimed {
		t.Errorf("the run's record after the move: %+v, %v", rec, err)
	}
	if !slices.Contains(warnings, "the transition of ticket "+tk.ID+" to claimed was committed, though the commit reported: the commit's answer was cut") {
		t.Errorf("the move that stands is not warned of: %q", warnings)
	}
}

// An unattended claim whose push is rejected twice lands on its third try,
// and one rejected three times is refused as lost after exactly three; a
// claim that is the records' first commit, whose push does not land, stays
// committed, its error saying nothing is undone.
func TestAClaimIsTriedThreeTimesAndARecordsFirstCommitIsNeverUndone(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnOther, warnHere []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	ctx := t.Context()
	for i, rejected := range []int{2, 3} {
		refresh(t, mayor)
		tk := mustCreate(t, mayor, Ticket{Title: "claimed"})
		run := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f%02d", i)
		own := here.As(config.ActorSaasy, run)
		own.Unattended = true
		pushes := 0
		own.claimPush = func(ctx context.Context, commit, expect string) error {
			pushes++
			if pushes <= rejected {
				return &vcs.RefTakenError{Ref: "refs/heads/main", Expected: expect}
			}
			return here.Repo.PushCommitExpecting(ctx, commit, expect)
		}
		moved, err := own.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, run, tk))
		var lost *ClaimLostError
		switch {
		case rejected == 2 && (err != nil || moved.Status != StatusClaimed || pushes != 3):
			t.Errorf("a claim rejected twice: %+v, %v, after %d pushes", moved, err, pushes)
		case rejected == 3 && (!errors.As(err, &lost) || !lost.Rejected || pushes != 3):
			t.Errorf("a claim rejected three times: %v, after %d pushes", err, pushes)
		}
	}

	var warnFresh []string
	fresh := heldService(t, testutil.BareRemote(t), "host-a", &warnFresh)
	tk := validTicket()
	if err := fresh.Store.WriteTicket(&tk); err != nil {
		t.Fatal(err)
	}
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f10"
	own := fresh.As(config.ActorSaasy, run)
	own.Unattended = true
	own.claimPush = func(context.Context, string, string) error { return errors.New("no answer") }
	_, err := own.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(fresh, run, &tk))
	if err == nil || !strings.Contains(err.Error(), "is the records' first commit and its push did not land") || !strings.Contains(err.Error(), "nothing is undone") {
		t.Errorf("a first commit's claim that did not land: %v", err)
	}
	if n := testutil.GitOut(t, fresh.Store.Dir, "rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("the records hold %s commits after the claim, want its one", n)
	}
	if got, err := fresh.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusClaimed {
		t.Errorf("the ticket after the claim: %+v, %v", got, err)
	}
}

// pause.json is read up to 16 KiB: one of 16,384 bytes, a good pause padded
// with spaces, reads as its pause; one of 16,385 is a pause by an unknown hand
// at its file's time; and a link at its place to a good pause is not followed,
// a pause by an unknown hand. An unpause of a project not paused leaves the
// records' commit and its files as they were.
func TestAPauseFileIsReadTo16KiBNeverThroughALinkAndAnUnpauseOfNoneChangesNothing(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	mustCreate(t, svc, Ticket{Title: "seed"})
	before, files := head(t, svc.Store.Dir), recordFiles(t, svc)
	if was, err := svc.Unpause(t.Context()); was != nil || err != nil {
		t.Errorf("an unpause of a project not paused: %+v, %v", was, err)
	}
	if got := head(t, svc.Store.Dir); got != before || !maps.Equal(recordFiles(t, svc), files) {
		t.Errorf("an unpause of a project not paused moved the records to %s, or changed their files", got)
	}

	good := `{"schema_version": 6, "by": "chief", "machine": "host-b", "at": "2026-10-08T12:00:00Z", "reason": "the vendor is down"}`
	path, at := svc.Store.PausePath(), time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		size int
		by   string
	}{{16384, "chief"}, {16385, "unknown"}} {
		if err := os.WriteFile(path, []byte(good+strings.Repeat(" ", c.size-len(good))), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		got, err := svc.Store.ReadPause()
		if err != nil || got == nil || got.By != c.by {
			t.Errorf("a pause of %d bytes: %+v, %v", c.size, got, err)
		} else if c.by == "unknown" && !got.At.Equal(at) {
			t.Errorf("a pause of %d bytes is at %s, want its file's time %s", c.size, got.At, at)
		}
	}
	target := filepath.Join(t.TempDir(), "pause.json")
	if err := os.WriteFile(target, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Store.ReadPause(); err != nil || got == nil || got.By != "unknown" || got.Reason == "the vendor is down" {
		t.Errorf("a link at the pause's place: %+v, %v", got, err)
	}
}

// On the machine's records, a ticket origin removed and this side changed is
// kept as this side's in tickets/, and a run's record both sides changed keeps
// this side's bytes, neither with a file under conflicts/.
func TestTheMachinesPullKeepsThisSidesTicketOriginRemovedAndRunBothChanged(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a := heldService(t, remote, "m1", &warnA)
	refresh(t, a)
	ctx := t.Context()
	tk := mustCreate(t, a, Ticket{Title: "shared"})
	rec := tallyRun("000000000w01", tk.ID, 0, 5, "passed", 1, nil)
	if err := a.WriteRun(ctx, rec); err != nil {
		t.Fatal(err)
	}
	b := heldService(t, remote, "m2", &warnB)
	refresh(t, b)
	testutil.Git(t, a.Store.Dir, "rm", "-q", "tickets/"+tk.ID+".json")
	testutil.Git(t, a.Store.Dir, "commit", "-q", "-m", "gone at origin")
	theirs := *rec
	theirs.CostUSD = 2
	if err := a.WriteRun(ctx, &theirs); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Comment(ctx, tk.ID, "this side's"); err != nil {
		t.Fatal(err)
	}
	ours := *rec
	ours.CostUSD = 3
	if err := b.WriteRun(ctx, &ours); err != nil {
		t.Fatal(err)
	}
	ticket, runFile := mustRead(t, b.Store.TicketPath(tk.ID)), mustRead(t, b.Store.RunPath(rec.RunID))
	refresh(t, b)
	if testutil.GitOut(t, b.Store.Dir, "rev-list", "--count", "HEAD..origin/main") != "0" {
		t.Fatal("the pull did not merge origin's commits: the test proves nothing")
	}
	if got := mustRead(t, b.Store.TicketPath(tk.ID)); !bytes.Equal(got, ticket) {
		t.Errorf("the ticket origin removed:\n%s\nwant this side's\n%s", got, ticket)
	}
	if got := mustRead(t, b.Store.RunPath(rec.RunID)); !bytes.Equal(got, runFile) {
		t.Errorf("the run's record both changed:\n%s\nwant this side's\n%s", got, runFile)
	}
	if ids := b.Store.ConflictIDs(); len(ids) != 0 {
		t.Errorf("the pull kept conflicts: %v", ids)
	}
}

// Records that are no repository take a create's file and its index row, and
// make no git folder, and a refresh changes nothing and says nothing. Records
// with no remote: a create commits, the pull says origin answered and warns
// of nothing, and nothing is unpushed.
func TestRecordsWithNoRepositoryOrNoRemoteTakeWritesAndPullNothing(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	plain := newTestService(t, "p")
	var warned []string
	plain.Warn = func(m string) { warned = append(warned, m) }
	tk := mustCreate(t, plain, Ticket{Title: "no repository"})
	if _, err := plain.Index.Get("p", tk.ID); err != nil {
		t.Errorf("the create's index row: %v", err)
	}
	files := recordFiles(t, plain)
	if err := plain.Refresh(t.Context()); err != nil || len(warned) != 0 || !maps.Equal(recordFiles(t, plain), files) {
		t.Errorf("a refresh of records that are no repository: %v, warned %q", err, warned)
	}
	if _, err := os.Lstat(filepath.Join(plain.Store.Dir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("records that are no repository have a git folder: %v", err)
	}

	local := newTestService(t, "p")
	local.Warn = func(m string) { warned = append(warned, m) }
	if err := vcs.Init(t.Context(), local.Store.Dir); err != nil {
		t.Fatal(err)
	}
	local.Repo = &vcs.Repo{Dir: local.Store.Dir, Name: "tester", Email: "tester@m1", Held: true}
	if err := local.Repo.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, local, Ticket{Title: "local only"})
	if n := testutil.GitOut(t, local.Store.Dir, "rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("the create on records with no remote made %s commits", n)
	}
	if fetched, err := local.Pull(t.Context()); !fetched || err != nil || len(warned) != 0 {
		t.Errorf("the pull of records with no remote: fetched %v, %v, warned %q", fetched, err, warned)
	}
	if n, err := local.Repo.Unpushed(t.Context()); n != 0 || err != nil {
		t.Errorf("records with no remote hold %d unpushed, %v", n, err)
	}
}

// The index is kept while its head is the records' commit, a row edited by
// hand read as it stands, and rebuilt from the files once the records' commit
// moves.
func TestTheIndexIsKeptAtTheRecordsCommitAndRebuiltWhenItMoves(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	tk := mustCreate(t, svc, Ticket{Title: "as filed"})
	refresh(t, svc)
	if _, err := svc.Index.db.Exec(`UPDATE tickets SET json = json_set(json, '$.title', 'stale') WHERE id = ?`, tk.ID); err != nil {
		t.Fatal(err)
	}
	title := func() string {
		e, err := svc.Index.Get("p", tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		return e.Ticket.Title
	}
	refresh(t, svc)
	if got := title(); got != "stale" {
		t.Errorf("the index at the records' commit was rebuilt: %q", got)
	}
	commitInClone(t, svc.Store.Dir, map[string]string{"notes.md": "moved\n"}, "moved by hand")
	refresh(t, svc)
	if got := title(); got != "as filed" {
		t.Errorf("the index after the records moved: %q", got)
	}
}
