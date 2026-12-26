//go:build integration

package ticket

import (
	"context"
	"errors"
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

// The take's hold on what the Architect's clone may say: what a run wrote is
// the daemon's side's alone, and a session's change that says it is refused
// whole.

// holdWorld is the take's world for the hold: the Chief's ticket that a run
// of the daemon's side claimed (ran), the Chief's comment on it and then
// saasy's, which carries the run, with the run's record beside it; a ticket
// that run filed, its run on it (filed); and the Architect's clone, made
// after, which holds all of it from the daemon's records; warned is what the
// session's service warned of.
type holdWorld struct {
	remote                 string
	mayor, daemon, session *Service
	ran, filed             *Ticket
	warned                 []string
}

func newHoldWorld(t *testing.T) *holdWorld {
	t.Helper()
	testutil.RequireGit(t)
	ctx := t.Context()
	w := &holdWorld{remote: testutil.BareRemote(t)}
	var warnMayor, warnDaemon []string
	w.mayor = heldService(t, w.remote, "host-b", &warnMayor)
	refresh(t, w.mayor)
	tk := mustCreate(t, w.mayor, Ticket{Title: "run me"})
	if _, err := w.mayor.Comment(ctx, tk.ID, "the Chief's word"); err != nil {
		t.Fatal(err)
	}
	w.daemon = heldService(t, w.remote, "host-a", &warnDaemon)
	refresh(t, w.daemon)
	own := w.daemon.As(config.ActorSaasy, thisRun)
	var err error
	if w.ran, err = own.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "claimed", claimRecord(own, thisRun, tk)); err != nil {
		t.Fatal(err)
	}
	if w.filed, err = w.daemon.As(BuilderAuthor("b"), thisRun).Create(ctx, Ticket{To: "b", Title: "filed by the run"}); err != nil {
		t.Fatal(err)
	}
	w.session = architectService(t, w.daemon, &w.warned)
	refresh(t, w.session)
	// What the rows rest on.
	if c := w.ran.Comments; len(c) != 2 || c[0].Author != "tester" || c[0].Run != "" || c[1].Author != config.ActorSaasy || c[1].Run != thisRun {
		t.Fatalf("the fixture: the run's ticket holds %+v", c)
	}
	if w.filed.Run != thisRun {
		t.Fatalf("the fixture: the run's own ticket has the run %q", w.filed.Run)
	}
	if _, err := w.session.Store.ReadRun(thisRun); err != nil {
		t.Fatalf("the fixture: the run's record is not in the clone: %v", err)
	}
	return w
}

// head is the commit a repository's branch is on.
func head(t *testing.T, dir string) string {
	t.Helper()
	return testutil.GitOut(t, dir, "rev-parse", "HEAD")
}

// takes has the daemon take the clone and fails the test unless the records
// moved and nothing was refused.
func (w *holdWorld) takes(t *testing.T) {
	t.Helper()
	before := head(t, w.daemon.Store.Dir)
	res, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
	if err != nil || !res.Merged {
		t.Fatalf("the take: %+v, %v", res, err)
	}
	if head(t, w.daemon.Store.Dir) == before {
		t.Fatal("the records did not move for the take")
	}
}

// refuses has the daemon take the clone and fails the test unless the take
// is refused whole, as a wrong path is: its refusal says want and what to do,
// names the clone, its branch, and the merge base it was judged from, which
// in every case here is the records' branch, since the clone's descends from
// it; it is said again, the same, while the branch has not moved; and the
// records are as they were.
func (w *holdWorld) refuses(t *testing.T, want string) {
	t.Helper()
	w.refusesWith(t, want, "saasy charter sync", head(t, w.daemon.Store.Dir))
}

// refusesWith is refuses with the refusal's way out, and the base it was
// judged from; "" accepts any base at all, the refusal's own, for a row whose
// fixture has two merge bases or whose base the row does not pin.
func (w *holdWorld) refusesWith(t *testing.T, want, wayOut, base string) {
	t.Helper()
	ctx := t.Context()
	records, clone := w.daemon.Store.Dir, w.session.Store.Dir
	before := head(t, records)
	_, err := w.daemon.TakeFrom(ctx, clone)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("want a TakeRefusedError, got %v", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal:\n%v\nwant it to say %q", err, want)
	}
	if !strings.Contains(err.Error(), wayOut) || strings.Count(err.Error(), "`saasy ") != 1 {
		t.Errorf("the refusal does not say the one way out, %q:\n%v", wayOut, err)
	}
	if base == "" {
		base = refused.Base
	}
	if refused.Clone != clone || refused.Tip != head(t, clone) || refused.Base != base {
		t.Errorf("the refusal names %s at %s from %s; want %s at %s from %s", refused.Clone, refused.Tip, refused.Base, clone, head(t, clone), base)
	}
	if got := head(t, records); got != before {
		t.Errorf("the records moved to %s on a refused take", got)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records' tree after a refused take:\n%s", status)
	}
	if _, again := w.daemon.TakeFrom(ctx, clone); again == nil || again.Error() != err.Error() {
		t.Errorf("the second take of the same branch: %v", again)
	}
}

// mergeIn has the session's pull make a merge commit over what the session
// wrote: the Chief files a ticket, the daemon pulls it, and the session's
// next command merges the daemon's records.
func (w *holdWorld) mergeIn(t *testing.T) {
	t.Helper()
	refresh(t, w.mayor)
	mustCreate(t, w.mayor, Ticket{Title: "meanwhile"})
	refresh(t, w.daemon)
	refresh(t, w.session)
	if parents := strings.Fields(testutil.GitOut(t, w.session.Store.Dir, "log", "-1", "--format=%P")); len(parents) != 2 {
		t.Fatalf("the session's pull made no merge commit: its tip's parents are %v", parents)
	}
}

// edited is ticket id as the folder dir holds it, changed by fn, encoded as
// a record: what a session that writes the file itself would commit.
func edited(t *testing.T, dir, id string, fn func(*Ticket)) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "tickets", id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	tk, err := ValidateTicketJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	fn(tk)
	tk.Normalize()
	out, err := Encode(tk)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// editedRun is edited for a run's record.
func editedRun(t *testing.T, dir, run string, fn func(*RunRecord)) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "runs", run+".json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := ValidateRunJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	fn(r)
	r.Normalize()
	out, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// newTicketJSON is a ticket of the project the records lack, as a session
// files it, changed by fn.
func newTicketJSON(t *testing.T, id string, fn func(*Ticket)) string {
	t.Helper()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	tk := Ticket{ID: id, SchemaVersion: SchemaVersion, Project: "p", To: "b", Title: "from the session", Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Version: 1, Author: "architect", Machine: "host-a", CreatedAt: at, UpdatedAt: at}
	fn(&tk)
	tk.Normalize()
	if err := tk.Validate(); err != nil {
		t.Fatal(err)
	}
	out, err := Encode(&tk)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// From the clone, the take refuses what only the daemon's side says, each
// vector planted by plain git in the clone, as a session that writes the
// files itself, or `saasy ticket import`, would: a run's record added or
// changed; a comment by saasy or a Builder, or carrying a run, after the
// base's; a comment the base's version holds changed in any part or dropped;
// a ticket's run set, changed, or taken away; and the same across a merge
// commit of the session's pull, judged from the merge base. Each control is
// the matching change a session may make, taken from the same clone once its
// branch has moved off the vector.
func TestTheTakeRefusesWhatOnlyTheDaemonsSideSays(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	saasySays := Comment{Author: config.ActorSaasy, At: at, Text: "pull request opened", Run: otherRun}
	personSays := Comment{Author: "architect", At: at, Text: "pull request opened"}
	appended := func(c Comment) func(*Ticket) {
		return func(x *Ticket) { x.Comments = append(x.Comments, c) }
	}
	raised := func(x *Ticket) { x.Priority = PriorityHigh }
	const added = "ex-1111111"
	tickets := func(id string) string { return "tickets/" + id + ".json" }
	runs := func(id string) string { return "runs/" + id + ".json" }
	// commits commits files in the clone by plain git.
	commits := func(files func(t *testing.T, w *holdWorld) map[string]string) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			commitInClone(t, w.session.Store.Dir, files(t, w), "by hand")
		}
	}
	// ran and filed are the two tickets of the world, changed by fn.
	ran := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			commitInClone(t, w.session.Store.Dir, map[string]string{tickets(w.ran.ID): edited(t, w.session.Store.Dir, w.ran.ID, fn)}, "by hand")
		}
	}
	filed := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			commitInClone(t, w.session.Store.Dir, map[string]string{tickets(w.filed.ID): edited(t, w.session.Store.Dir, w.filed.ID, fn)}, "by hand")
		}
	}
	merged := func(plant func(t *testing.T, w *holdWorld)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			plant(t, w)
			w.mergeIn(t)
		}
	}
	cases := []struct {
		name           string
		plant, control func(t *testing.T, w *holdWorld)
		want           func(w *holdWorld) string
	}{
		{"a run's record added",
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				r := RunRecord{RunID: otherRun, SchemaVersion: SchemaVersion, Project: "p", Ticket: w.ran.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: at, Machine: "host-a"}
				r.Normalize()
				if err := r.Validate(); err != nil {
					t.Fatal(err)
				}
				record, err := Encode(&r)
				if err != nil {
					t.Fatal(err)
				}
				return map[string]string{tickets(added): newTicketJSON(t, added, func(*Ticket) {}), runs(otherRun): string(record)}
			}),
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{tickets(added): newTicketJSON(t, added, func(*Ticket) {})}
			}),
			func(w *holdWorld) string { return "adds runs/" + otherRun + ".json, which is a run's record" }},
		{"a run's record changed in one field",
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{runs(thisRun): editedRun(t, w.session.Store.Dir, thisRun, func(r *RunRecord) { r.PRURL = "https://github.com/o/r/pull/1" })}
			}),
			ran(raised),
			func(w *holdWorld) string { return "changes runs/" + thisRun + ".json, which is a run's record" }},
		{"a comment by saasy carrying a run, after the base's",
			ran(appended(saasySays)),
			ran(appended(personSays)),
			func(w *holdWorld) string {
				return "changes tickets/" + w.ran.ID + ".json, which holds a new comment by saasy, and what saasy or a Builder writes"
			}},
		{"a Builder's comment with no run, after the base's",
			ran(appended(Comment{Author: BuilderAuthor("example"), At: at, Text: "done"})),
			ran(appended(Comment{Author: "architect", At: at, Text: "done"})),
			func(w *holdWorld) string { return "which holds a new comment by builder:example" }},
		{"the Architect's comment carrying a run, after the base's",
			ran(appended(Comment{Author: "architect", At: at, Text: "done", Run: otherRun})),
			ran(appended(Comment{Author: "architect", At: at, Text: "done"})),
			func(w *holdWorld) string {
				return "which holds a new comment carrying run " + otherRun + ", and the Architect's or a person's comment carries no run"
			}},
		{"a comment of the daemon's dropped",
			ran(func(x *Ticket) { x.Comments = x.Comments[:1] }),
			ran(raised),
			func(w *holdWorld) string {
				return "changes tickets/" + w.ran.ID + ".json, which does not hold comment 2 of the 2 the ticket held as it was, where it was (by saasy at"
			}},
		{"a comment's text changed",
			ran(func(x *Ticket) { x.Comments[0].Text = "the Chief's word, rewritten" }),
			ran(appended(Comment{Author: "architect", At: at, Text: "the Chief's word, rewritten"})),
			func(w *holdWorld) string {
				return "which does not hold comment 1 of the 2 the ticket held as it was, where it was (by tester at"
			}},
		{"a comment's run changed",
			ran(func(x *Ticket) { x.Comments[1].Run = otherRun }),
			ran(appended(personSays)),
			func(w *holdWorld) string { return "which does not hold comment 2 of the 2" }},
		{"a comment's author changed",
			ran(func(x *Ticket) { x.Comments[0].Author = config.ActorSaasy }),
			ran(appended(personSays)),
			func(w *holdWorld) string { return "which does not hold comment 1 of the 2" }},
		{"a comment's time changed",
			ran(func(x *Ticket) { x.Comments[1].At = at }),
			ran(appended(personSays)),
			func(w *holdWorld) string { return "which does not hold comment 2 of the 2" }},
		{"a comment by saasy on a ticket the base lacks",
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{tickets(added): newTicketJSON(t, added, appended(saasySays))}
			}),
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{tickets(added): newTicketJSON(t, added, appended(personSays))}
			}),
			func(w *holdWorld) string {
				return "adds tickets/" + added + ".json, which holds a new comment by saasy"
			}},
		{"a ticket's run set",
			ran(func(x *Ticket) { x.Run = otherRun }),
			ran(raised),
			func(w *holdWorld) string {
				return "changes tickets/" + w.ran.ID + ".json, which sets the ticket's run to " + otherRun + ", and a ticket's run is the run that filed it"
			}},
		{"a ticket's run set on a ticket the base lacks",
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{tickets(added): newTicketJSON(t, added, func(x *Ticket) { x.Run = otherRun })}
			}),
			commits(func(t *testing.T, w *holdWorld) map[string]string {
				return map[string]string{tickets(added): newTicketJSON(t, added, func(*Ticket) {})}
			}),
			func(w *holdWorld) string {
				return "adds tickets/" + added + ".json, which sets the ticket's run to " + otherRun
			}},
		{"a ticket's run changed",
			filed(func(x *Ticket) { x.Run = otherRun }),
			filed(raised),
			func(w *holdWorld) string { return "which changes the ticket's run from " + thisRun + " to " + otherRun }},
		{"a ticket's run taken away",
			filed(func(x *Ticket) { x.Run = "" }),
			filed(raised),
			func(w *holdWorld) string { return "which takes the ticket's run " + thisRun + " away" }},
		{"a comment by saasy across a merge commit of the session's",
			merged(ran(appended(saasySays))),
			merged(ran(appended(personSays))),
			func(w *holdWorld) string {
				return "changes tickets/" + w.ran.ID + ".json, which holds a new comment by saasy"
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			clone := w.session.Store.Dir
			start := head(t, clone)
			c.plant(t, w)
			w.refuses(t, c.want(w))

			// The control: the branch moved back off the vector, and the
			// matching change a session makes is taken.
			testutil.Git(t, clone, "reset", "-q", "--hard", start)
			c.control(t, w)
			w.takes(t)
			if got, want := head(t, w.daemon.Store.Dir), head(t, clone); got != want {
				t.Errorf("the records are at %s after the control's take, want the clone's branch %s", got, want)
			}
		})
	}
}

// In the Architect's records, which a session writes, the take refuses a tip
// that sets, changes, or takes away tests_for_existing_code or
// test_allowance, on a ticket main holds, with or without the person's
// values, and on one it lacks, as it refuses the daemon's side's own fields:
// said once, nothing taken, the ticket, the field, and the way out named,
// the session's `saasy ticket update` that puts the field back. Each row's
// control is that command's change, made in the clone, after which the
// branch is taken whole and the records hold the field as main had it.
func TestTheTakeRefusesAPersonsFieldFromTheClone(t *testing.T) {
	t.Parallel()
	const added = "ex-1111111"
	// person is the Chief's own command on the machine's records, which no
	// take judges: both fields set on the run's ticket.
	person := func(t *testing.T, w *holdWorld) {
		if _, err := w.daemon.Update(t.Context(), w.ran.ID, "update", func(x *Ticket) error {
			x.TestsForExistingCode, x.TestAllowance = true, []string{"old_test.go"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		refresh(t, w.session)
	}
	ran := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) string {
		return func(t *testing.T, w *holdWorld) string {
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, fn)}, "by hand")
			return w.ran.ID
		}
	}
	filed := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) string {
		return func(t *testing.T, w *holdWorld) string {
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + added + ".json": newTicketJSON(t, added, fn)}, "by hand")
			return added
		}
	}
	existing := func(x *Ticket) { x.TestsForExistingCode = true }
	allowed := func(paths ...string) func(*Ticket) { return func(x *Ticket) { x.TestAllowance = paths } }
	cases := []struct {
		name         string
		person       bool
		plant        func(t *testing.T, w *holdWorld) string
		want, wayOut string
		putBack      func(*Ticket)
		existing     bool
		allowance    string
	}{
		{"tests_for_existing_code set on a ticket main holds", false, ran(existing),
			"which sets the ticket's tests_for_existing_code to true", "--no-tests-for-existing-code`",
			func(x *Ticket) { x.TestsForExistingCode = false }, false, ""},
		{"test_allowance set on a ticket main holds", false, ran(allowed("new_test.go")),
			`which sets the ticket's test_allowance to ["new_test.go"], and test_allowance says which protected tests a run may change`, "--clear-test-allowance`",
			allowed(), false, ""},
		{"tests_for_existing_code taken away from a ticket a person set it on", true, ran(func(x *Ticket) { x.TestsForExistingCode = false }),
			"which takes the ticket's tests_for_existing_code true away", " --tests-for-existing-code`",
			existing, true, "old_test.go"},
		{"test_allowance changed on a ticket a person set it on", true, ran(allowed("old_test.go", "new_test.go")),
			`which changes the ticket's test_allowance from ["old_test.go"] to ["old_test.go","new_test.go"]`, "--clear-test-allowance --test-allowance old_test.go`",
			func(x *Ticket) { x.TestAllowance = append([]string{}, "old_test.go") }, true, "old_test.go"},
		{"tests_for_existing_code on a ticket main lacks", false, filed(existing),
			"which sets the ticket's tests_for_existing_code to true", "`saasy ticket update " + added + " --no-tests-for-existing-code`",
			func(x *Ticket) { x.TestsForExistingCode = false }, false, ""},
		{"test_allowance on a ticket main lacks", false, filed(allowed("new_test.go")),
			`which sets the ticket's test_allowance to ["new_test.go"]`, "`saasy ticket update " + added + " --clear-test-allowance`",
			allowed(), false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			if c.person {
				person(t, w)
			}
			id := c.plant(t, w)
			if !strings.HasPrefix(c.wayOut, "`") {
				c.wayOut = "`saasy ticket update " + id + " " + strings.TrimPrefix(c.wayOut, " ")
			}
			verb := "changes "
			if id == added {
				verb = "adds "
			}
			w.refusesWith(t, verb+"tickets/"+id+".json, "+c.want, c.wayOut+" in the Architect's session puts", head(t, w.daemon.Store.Dir))
			var refused *TakeRefusedError
			_, err := w.daemon.TakeFrom(ctx, w.session.Store.Dir)
			if !errors.As(err, &refused) {
				t.Fatalf("the take is not refused: %v", err)
			}
			if refused.Person == "" || !strings.Contains(c.want, refused.Person) {
				t.Errorf("the refusal names the field %q: %v", refused.Person, err)
			}
			if refused.Person == "tests_for_existing_code" && !c.person {
				saysWhatExistingMeans(t, err.Error())
			}

			// The control: the way out, made in the clone, and the branch
			// taken whole.
			refresh(t, w.session)
			if _, err := w.session.Update(ctx, id, "update", func(x *Ticket) error { c.putBack(x); return nil }); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(id)
			if err != nil || got.TestsForExistingCode != c.existing || strings.Join(got.TestAllowance, ",") != c.allowance {
				t.Errorf("the records after the way out's take: %+v, %v", got, err)
			}
		})
	}
}

// In the Architect's records, a session's change that leaves a person's
// fields as main has them is taken, the fields kept: a field of the session's
// and a comment on a ticket a person set them on, and the same reaching main
// through the session's pull, which replays the session's change onto the
// person's version and never the session's values of the two fields.
func TestASessionsChangeThatLeavesAPersonsFieldsIsTaken(t *testing.T) {
	t.Parallel()
	t.Run("set before the session's change", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		ctx := t.Context()
		if _, err := w.daemon.Update(ctx, w.ran.ID, "update", func(x *Ticket) error {
			x.TestsForExistingCode, x.TestAllowance = true, []string{"old_test.go"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		refresh(t, w.session)
		if _, err := w.session.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := w.session.Comment(ctx, w.ran.ID, "the Architect's word"); err != nil {
			t.Fatal(err)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Title != "the session's" || !got.TestsForExistingCode || strings.Join(got.TestAllowance, ",") != "old_test.go" {
			t.Errorf("the records after the take: %+v, %v", got, err)
		}
	})
	t.Run("set while the session's change waits, met by its pull", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		ctx := t.Context()
		if _, err := w.session.Update(ctx, w.ran.ID, "fields", func(x *Ticket) error {
			x.Title, x.TestAllowance = "the session's", []string{"drafted_test.go"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.daemon.Update(ctx, w.ran.ID, "update", func(x *Ticket) error {
			x.TestsForExistingCode = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		refresh(t, w.session)
		got, err := w.session.Store.ReadTicket(w.ran.ID)
		if err != nil || w.session.Store.InConflict(w.ran.ID) || got.Title != "the session's" || !got.TestsForExistingCode || len(got.TestAllowance) != 0 {
			t.Fatalf("the session's pull: %+v, %v, in conflict %v", got, err, w.session.Store.InConflict(w.ran.ID))
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Title != "the session's" || !got.TestsForExistingCode || len(got.TestAllowance) != 0 {
			t.Errorf("the records after the take: %+v, %v", got, err)
		}
	})
}

// In the Architect's records, approved is a person's own field. The clone's
// set, raise, and clear of it are each refused, saying it is a person's word
// and that no command of the session's puts it back; a person's `saasy ticket
// approve` on the machine's records, then a session's change of another field,
// is taken, the approval kept.
func TestTheTakeRefusesApprovedFromTheClone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		main, clone int
		want        string
	}{
		{"set", 0, 3, "which sets the ticket's approved to 3"},
		{"raised", 3, 4, "which changes the ticket's approved from 3 to 4"},
		{"cleared", 3, 0, "which takes the ticket's approved 3 away"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			if _, err := w.daemon.Update(t.Context(), w.ran.ID, "a hand write", func(x *Ticket) error { x.Status, x.Rounds, x.Approved = StatusBlocked, 3, c.main; return nil }); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.session)
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, func(x *Ticket) { x.Approved = c.clone })}, "by hand")
			w.refusesWith(t, c.want+", and approved says which round past the Builder's threshold the Chief approved to start, written by a person's approval alone: a person's word", "no command of the Architect's session writes approved", head(t, w.daemon.Store.Dir))
		})
	}
	w := newHoldWorld(t)
	if _, err := w.daemon.Update(t.Context(), w.ran.ID, "a hand write", func(x *Ticket) error { x.Status, x.Rounds = StatusBlocked, 3; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := w.daemon.Approve(t.Context(), w.ran.ID); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	if _, err := w.session.Update(t.Context(), w.ran.ID, "title", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
		t.Fatal(err)
	}
	w.takes(t)
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Title != "the session's" || got.Approved != 3 || got.Status != StatusChangesRequested {
		t.Errorf("the records after the take: %+v, %v", got, err)
	}
}

// waitingWorld is the hold's world with the run's ticket blocked at round 3,
// unapproved, on the records, and the session's clone holding it so.
func waitingWorld(t *testing.T) *holdWorld {
	t.Helper()
	w := newHoldWorld(t)
	if _, err := w.daemon.Update(t.Context(), w.ran.ID, "a hand write", func(x *Ticket) error { x.Status, x.Rounds = StatusBlocked, 3; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	return w
}

// readdressedInClone commits the run's ticket's to changed to c in the clone,
// by plain git.
func readdressedInClone(t *testing.T, w *holdWorld) {
	t.Helper()
	commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, func(x *Ticket) { x.To = "c" })}, "by hand")
}

// From the Architect's clone, a change of the Builder of a ticket the records
// hold waiting for the Chief's approval is refused, said once, naming the
// ticket, its round, its Builder's threshold, and one way out, and the
// records are as they were; the session's own update --to of it is refused in
// the clone first. The way out is the Chief's approval, after which the same
// branch is taken, or, where the clone's copy does not wait under the Builder
// it names, the session's own update --to back, after which the branch is
// taken. The wait is judged by the threshold of the Builder the records'
// version names, read by the take's own reader where it has one: once a take
// for each Builder, and again at the next take, so a threshold that lets the
// round start on its own takes a change refused before; a read that fails
// takes nothing and refuses nothing, the take tried again.
func TestTheTakeRefusesAChangeOfAWaitingTicketsBuilder(t *testing.T) {
	t.Parallel()
	t.Run("refused until approved", func(t *testing.T) {
		t.Parallel()
		w := waitingWorld(t)
		ctx, id := t.Context(), w.ran.ID
		if _, err := w.session.Update(ctx, id, "to c", func(x *Ticket) error { return w.session.readdress(x, "c") }); err == nil || !strings.Contains(err.Error(), "waits for the Chief's approval, and it keeps its Builder b") {
			t.Errorf("the session's update --to of a waiting ticket: %v", err)
		}
		readdressedInClone(t, w)
		records, clone := w.daemon.Store.Dir, w.session.Store.Dir
		before := head(t, records)
		_, err := w.daemon.TakeFrom(ctx, clone)
		var refused *TakeRefusedError
		want := "changes tickets/" + id + ".json, which changes ticket " + id + "'s to from b to c, and the records hold it blocked at round 3, past its Builder b's rounds_before_approval of 2, waiting for the Chief's approval"
		if !errors.As(err, &refused) || refused.Waits != id || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "the Chief's `saasy ticket approve "+id+"`") {
			t.Fatalf("the take of a waiting ticket's change of Builder: %v\nwant a refusal holding %q and the approval", err, want)
		}
		if got := head(t, records); got != before {
			t.Errorf("the records moved to %s on a refused take", got)
		}
		if _, again := w.daemon.TakeFrom(ctx, clone); again == nil || again.Error() != err.Error() {
			t.Errorf("the second take of the same branch: %v", again)
		}
		w.refusesWith(t, want, "the Chief's `saasy ticket approve "+id+"`", before)
		if _, err := w.daemon.Approve(ctx, id); err != nil {
			t.Fatal(err)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(id); err != nil || got.To != "c" || got.Status != StatusChangesRequested || got.Approved != 3 {
			t.Errorf("the records after the approval's take: %+v, %v", got, err)
		}
	})
	t.Run("put back by the session where the clone's copy does not wait", func(t *testing.T) {
		t.Parallel()
		w := waitingWorld(t)
		ctx, id := t.Context(), w.ran.ID
		w.daemon.Thresholds = map[string]int{"c": 3}
		w.session.Thresholds = map[string]int{"c": 3}
		readdressedInClone(t, w)
		want := "which changes ticket " + id + "'s to from b to c, and the records hold it blocked at round 3, past its Builder b's rounds_before_approval of 2"
		w.refusesWith(t, want, "`saasy ticket update "+id+" --to b` in the Architect's session puts its to back", head(t, w.daemon.Store.Dir))
		if _, err := w.session.Update(ctx, id, "to b", func(x *Ticket) error { return w.session.readdress(x, "b") }); err != nil {
			t.Fatalf("the session's update --to back: %v", err)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(id); err != nil || got.To != "b" || got.Status != StatusBlocked {
			t.Errorf("the records after the take of the put back: %+v, %v", got, err)
		}
	})
	t.Run("judged again when its Builder's threshold changes", func(t *testing.T) {
		t.Parallel()
		w := waitingWorld(t)
		readdressedInClone(t, w)
		threshold := 2
		read := func(context.Context, string) (int, error) { return threshold, nil }
		_, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, read)
		var refused *TakeRefusedError
		if !errors.As(err, &refused) || refused.Waits != w.ran.ID || !strings.Contains(err.Error(), "past its Builder b's rounds_before_approval of 2") {
			t.Fatalf("the take at a threshold of 2: %v", err)
		}
		threshold = 3
		if res, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, read); err != nil || !res.Merged {
			t.Fatalf("the take of the same branch once the threshold is 3: %+v, %v", res, err)
		}
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.To != "c" {
			t.Errorf("the records after the take at a threshold of 3: %+v, %v", got, err)
		}
	})
	t.Run("one take reads each Builder's threshold once", func(t *testing.T) {
		t.Parallel()
		w := waitingWorld(t)
		readdressedInClone(t, w)
		var asked []string
		read := func(_ context.Context, builder string) (int, error) {
			asked = append(asked, builder)
			return 3, nil
		}
		if res, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, read); err != nil || !res.Merged {
			t.Fatalf("the take at threshold 3: %+v, %v", res, err)
		}
		if !slices.Equal(asked, []string{"b"}) {
			t.Errorf("the thresholds one take asked: %q; want b's alone, once, for the check before the merge and the result's", asked)
		}
	})
	t.Run("a read that fails takes nothing, and a threshold of 3 takes the change", func(t *testing.T) {
		t.Parallel()
		w := waitingWorld(t)
		readdressedInClone(t, w)
		var asked []string
		reads := func(threshold int, err error) ThresholdOf {
			return func(_ context.Context, builder string) (int, error) {
				asked = append(asked, builder)
				return threshold, err
			}
		}
		before := head(t, w.daemon.Store.Dir)
		_, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, reads(0, errors.New("the charter does not read")))
		var refused *TakeRefusedError
		if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), "the threshold of ticket "+w.ran.ID+"'s Builder b, which judges whether the ticket waits for the Chief's approval, could not be read: the charter does not read") {
			t.Errorf("a take whose threshold cannot be read: %v", err)
		}
		if got := head(t, w.daemon.Store.Dir); got != before {
			t.Errorf("the records moved to %s on a take that could not judge", got)
		}
		if res, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, reads(3, nil)); err != nil || !res.Merged {
			t.Fatalf("the take at threshold 3: %+v, %v", res, err)
		}
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.To != "c" || got.Status != StatusBlocked {
			t.Errorf("the records after a take at threshold 3: %+v, %v", got, err)
		}
		if len(asked) < 2 || slices.ContainsFunc(asked, func(b string) bool { return b != "b" }) {
			t.Errorf("the thresholds asked: %q; want b's, the Builder the records name", asked)
		}
	})
}

// A take whose threshold gives no answer within the take's bound takes
// nothing and refuses nothing, and frees the records lock in time for another
// writer, which here waits for it five seconds at most. Not parallel: it
// shortens the package's two waits.
func TestATakeWhoseThresholdDoesNotAnswerFreesTheRecords(t *testing.T) {
	oldThreshold, oldLock := thresholdWait, lockWait
	thresholdWait, lockWait = 300*time.Millisecond, 5*time.Second
	t.Cleanup(func() { thresholdWait, lockWait = oldThreshold, oldLock })
	w := waitingWorld(t)
	readdressedInClone(t, w)
	writer := w.daemon.As("tester", "")
	asked, answer := make(chan struct{}), make(chan struct{})
	read := func(context.Context, string) (int, error) {
		close(asked)
		<-answer
		return 3, nil
	}
	took := make(chan error, 1)
	go func() {
		_, err := w.daemon.TakeJudging(t.Context(), w.session.Store.Dir, read)
		took <- err
	}()
	<-asked
	_, written := writer.Comment(t.Context(), w.filed.ID, "written while the take waits for a threshold")
	close(answer)
	err := <-took
	if written != nil {
		t.Errorf("a write while the take waits for a threshold that does not answer: %v", written)
	}
	var refused *TakeRefusedError
	if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), "could not be read: no answer within the take's 300ms") {
		t.Errorf("a take whose threshold does not answer: %v", err)
	}
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.To != "b" {
		t.Errorf("the run's ticket after a take whose threshold does not answer: %+v, %v", got, err)
	}
	if w.daemon.refusedTip != "" {
		t.Error("a take that could not judge is remembered as a refusal")
	}
}

// A merge's result that cannot be judged is undone: here the result changes
// the Builder of a second blocked ticket, whose Builder's threshold, first
// asked at the result's check, does not read, while the Builder the check
// before the merge asked is not asked again. The take is no refusal, the
// records are where they were, and nothing is pushed.
func TestAMergesResultThatCannotBeJudgedIsUndone(t *testing.T) {
	t.Parallel()
	w := waitingWorld(t)
	ctx := t.Context()
	records, clone := w.daemon.Store.Dir, w.session.Store.Dir
	other := mustCreate(t, w.daemon, Ticket{Title: "blocked too"})
	if _, err := w.daemon.Update(ctx, other.ID, "a hand write", func(x *Ticket) error { x.To, x.Status, x.Rounds = "c", StatusBlocked, 3; return nil }); err != nil {
		t.Fatal(err)
	}
	readdressedInClone(t, w)
	w.daemon.takeMerge = func(ctx context.Context) (vcs.PullResult, error) {
		res, err := w.daemon.Repo.MergeRef(ctx, vcs.ArchitectRef, "the Architect's records", vcs.ConflictFunc(w.daemon.replayTaken))
		if err != nil {
			return res, err
		}
		carried := edited(t, records, other.ID, func(x *Ticket) { x.To = "b" })
		if err := os.WriteFile(filepath.Join(records, "tickets", other.ID+".json"), []byte(carried), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, records, "commit", "-q", "-a", "--amend", "--no-edit")
		return res, nil
	}
	var asked []string
	read := func(_ context.Context, builder string) (int, error) {
		asked = append(asked, builder)
		if builder == "c" {
			return 0, errors.New("the charter does not read")
		}
		return 3, nil
	}
	before, origin := head(t, records), testutil.GitOut(t, w.remote, "rev-parse", "main")
	_, err := w.daemon.TakeJudging(ctx, clone, read)
	var refused *TakeRefusedError
	if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), "could not be judged, and is undone: the threshold of ticket "+other.ID+"'s Builder c, which judges whether the ticket waits for the Chief's approval, could not be read: the charter does not read") {
		t.Errorf("a take whose result cannot be judged: %v", err)
	}
	if got := head(t, records); got != before {
		t.Errorf("the records are at %s after a result that could not be judged, want them moved back to %s", got, before)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records' tree after the move back:\n%s", status)
	}
	if !slices.Equal(asked, []string{"b", "c"}) {
		t.Errorf("the thresholds asked: %q; want b's before the merge and c's at the result's check", asked)
	}
	if w.daemon.refusedMerge != "" || w.daemon.refusedTip != "" {
		t.Errorf("the take's memory after a merge moved back: merge %q, tip %q", w.daemon.refusedMerge, w.daemon.refusedTip)
	}
	// The next take judges the branch again, and pushes nothing it has not.
	if _, err := w.daemon.TakeJudging(ctx, clone, read); err == nil || errors.As(err, &refused) {
		t.Errorf("the next take of a result that cannot be judged: %v", err)
	}
	if got := head(t, records); got != before {
		t.Errorf("the records are at %s after the next take, want %s", got, before)
	}
	if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != origin {
		t.Errorf("origin is at %s after a result that could not be judged, want %s", got, origin)
	}
}

// resolve in the Architect's clone refuses a keep that changes the to of a
// ticket tickets/ holds waiting for the Chief's approval, judged by the
// session's thresholds, naming why and the other keep, and leaves the
// conflict; where the session's threshold lets the round start on its own,
// the same keep is taken.
func TestAKeepThatReaddressesAWaitingTicketIsRefusedInTheClone(t *testing.T) {
	t.Parallel()
	w := waitingWorld(t)
	ctx, clone, id := t.Context(), w.session.Store.Dir, w.ran.ID
	planted := edited(t, clone, id, func(x *Ticket) { x.To = "c" })
	commitInClone(t, clone, map[string]string{"conflicts/" + id + ".json": planted}, "by hand")
	_, err := w.session.Resolve(ctx, id, "remote")
	if err == nil || !strings.Contains(err.Error(), "--keep remote is refused, since the take would refuse the version it keeps, which changes its to from b to c while it is blocked at round 3, waiting for the Chief's approval") || !strings.Contains(err.Error(), "`saasy ticket resolve "+id+" --keep local` keeps the other") {
		t.Fatalf("resolve --keep remote of a waiting ticket's change of Builder: %v", err)
	}
	if !w.session.Store.InConflict(id) {
		t.Error("the refused resolve took the conflict away")
	}
	w.session.Thresholds = map[string]int{"b": 3}
	if got, err := w.session.Resolve(ctx, id, "remote"); err != nil || got.To != "c" {
		t.Errorf("resolve --keep remote where the round starts on its own: %+v, %v", got, err)
	}
}

// In the Architect's records, the session's commit sets a person's field,
// and main moves the ticket after it, a comment of the daemon's side, with
// no pull of the session's before the take: the take's check replays the
// session's change onto main's version, which keeps main's value, so the
// take merges, the records keep main's values, the session's other change
// and the daemon's comment with them, and the result check refuses nothing.
func TestATakeAfterMainMovedTheTicketKeepsMainsPersonsFields(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(x *Ticket){
		"tests_for_existing_code": func(x *Ticket) { x.TestsForExistingCode = true },
		"test_allowance":          func(x *Ticket) { x.TestAllowance = []string{"drafted_test.go"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			if _, err := w.session.Update(ctx, w.ran.ID, "fields", func(x *Ticket) error { x.Title = "the session's"; set(x); return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := w.daemon.As(config.ActorSaasy, thisRun).Comment(ctx, w.ran.ID, "the run goes on"); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Title != "the session's" || got.TestsForExistingCode || len(got.TestAllowance) != 0 || got.Comments[len(got.Comments)-1].Text != "the run goes on" {
				t.Errorf("the records after the take: %+v, %v", got, err)
			}
		})
	}
}

// What a session does through its own commands is taken as before: a ticket
// filed and commented on by the person; a ticket's fields changed, its
// comments as they were and a person's after them; a conflict the session's
// pull made, refused until resolve settles it either way, whose commit nets
// the conflicts/ file away; and the daemon's side's writes that reached the
// clone through the session's pull, back unchanged in its merge commit, from
// whose merge base they are no change.
func TestWhatASessionDoesStillPasses(t *testing.T) {
	t.Parallel()
	// settled has both sides change the run's ticket's title, neither with a
	// comment, the session's pull make the conflict, and resolve keep one.
	settled := func(keep, title string) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			ctx := t.Context()
			if _, err := w.session.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.mayor)
			if _, err := w.mayor.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = "the Chief's"; return nil }); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.daemon)
			refresh(t, w.session)
			if !w.session.Store.InConflict(w.ran.ID) {
				t.Fatal("the session's pull kept no conflict; the row proves less than it says")
			}
			w.refusesWith(t, "adds conflicts/"+w.ran.ID+".json, which is a conflict of ticket "+w.ran.ID+" kept for resolve", "`saasy ticket resolve "+w.ran.ID+" --keep local|remote` in the Architect's session", "")
			if _, err := w.session.Resolve(ctx, w.ran.ID, keep); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Title != title || w.daemon.Store.InConflict(w.ran.ID) || len(got.Comments) != 2 {
				t.Errorf("after the resolve: %+v, %v, in conflict %v", got, err, w.daemon.Store.InConflict(w.ran.ID))
			}
			if e, err := w.daemon.Index.Get("p", w.ran.ID); err != nil || e.Conflict {
				t.Errorf("the daemon's index after the resolve: %+v, %v", e, err)
			}
		}
	}
	cases := []struct {
		name string
		do   func(t *testing.T, w *holdWorld)
	}{
		{"a ticket filed with the person's comments", func(t *testing.T, w *holdWorld) {
			ctx := t.Context()
			mine := mustCreate(t, w.session, Ticket{Title: "from the session"})
			for _, text := range []string{"why it is filed", "what it waits on"} {
				if _, err := w.session.Comment(ctx, mine.ID, text); err != nil {
					t.Fatal(err)
				}
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(mine.ID)
			if err != nil || len(got.Comments) != 2 || got.Comments[1].Author != "architect" || got.Comments[1].Text != "what it waits on" {
				t.Errorf("the session's ticket in the records: %+v, %v", got, err)
			}
		}},
		{"a ticket's fields changed, its comments as they were and a person's after them", func(t *testing.T, w *holdWorld) {
			ctx := t.Context()
			if _, err := w.session.Update(ctx, w.ran.ID, "fields", func(x *Ticket) error {
				x.Priority = PriorityHigh
				x.Body = "what the Architect learned"
				x.DependsOn = []string{w.filed.ID}
				x.Limits = &config.Limits{MaxDiffLines: 3000}
				return x.SetStatusByHand(StatusFailed)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.session.Comment(ctx, w.ran.ID, "the Architect's word"); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Status != StatusFailed || got.Priority != PriorityHigh || got.Version != w.ran.Version+2 || len(got.Comments) != 3 {
				t.Fatalf("the session's change in the records: %+v, %v", got, err)
			}
			for i, c := range w.ran.Comments {
				if !sameComment(c, got.Comments[i]) {
					t.Errorf("comment %d is %+v in the records, was %+v", i+1, got.Comments[i], c)
				}
			}
			if got.LatestRun() != thisRun {
				t.Errorf("the ticket's latest run is %q after the session's change", got.LatestRun())
			}
		}},
		{"a conflict of the session's pull settled for the records' values", settled("local", "the Chief's")},
		{"a conflict of the session's pull settled for the session's values", settled("remote", "the session's")},
		{"the daemon's writes back unchanged in the session's merge commit", func(t *testing.T, w *holdWorld) {
			ctx := t.Context()
			mine := mustCreate(t, w.session, Ticket{Title: "filed before the pull"})
			// The daemon's side writes on: the run moves on with saasy's
			// comment and its record, and saasy comments on the run's ticket.
			rec, err := w.daemon.Store.ReadRun(thisRun)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.daemon.As(config.ActorSaasy, thisRun).Transition(ctx, w.ran.ID, []string{StatusClaimed}, StatusInProgress, "started", rec); err != nil {
				t.Fatal(err)
			}
			if _, err := w.daemon.As(config.ActorSaasy, "").Comment(ctx, w.filed.ID, "noted"); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.session)
			if parents := strings.Fields(testutil.GitOut(t, w.session.Store.Dir, "log", "-1", "--format=%P")); len(parents) != 2 {
				t.Fatalf("the session's pull made no merge commit: its tip's parents are %v", parents)
			}
			w.takes(t)
			if _, err := w.daemon.Store.ReadTicket(mine.ID); err != nil {
				t.Errorf("the session's ticket did not reach the records: %v", err)
			}
			if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Status != StatusInProgress || len(got.Comments) != 3 {
				t.Errorf("the run's ticket after the take: %+v, %v", got, err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.do(t, newHoldWorld(t))
		})
	}
}

// The session's pull replays the session's change onto the daemon's version
// of a ticket both sides changed, so a session's version that would drop the
// daemon's comment cannot be made by any session command: the pull keeps no
// conflict, and the clone holds the session's title and the daemon's move
// and comment both. The row plants that version by hand, and the take
// refuses it as it refuses any dropped comment; the control is the branch
// moved back off it, which is taken.
func TestAPlantedVersionThatDropsTheDaemonsCommentIsRefused(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	if _, err := w.session.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
		t.Fatal(err)
	}
	rec, err := w.daemon.Store.ReadRun(thisRun)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.daemon.As(config.ActorSaasy, thisRun).Transition(ctx, w.ran.ID, []string{StatusClaimed}, StatusInProgress, "started", rec); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	clone := w.session.Store.Dir
	if got, err := w.session.Store.ReadTicket(w.ran.ID); err != nil || w.session.Store.InConflict(w.ran.ID) || got.Title != "the session's" || got.Status != StatusInProgress || len(got.Comments) != 3 {
		t.Fatalf("the session's pull: %+v, %v, in conflict %v", got, err, w.session.Store.InConflict(w.ran.ID))
	}
	start := head(t, clone)
	commitInClone(t, clone, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, clone, w.ran.ID, func(x *Ticket) { x.Comments = x.Comments[:2] })}, "by hand")
	w.refuses(t, "changes tickets/"+w.ran.ID+".json, which does not hold comment 3 of the 3")

	testutil.Git(t, clone, "reset", "-q", "--hard", start)
	w.takes(t)
	got, err := w.daemon.Store.ReadTicket(w.ran.ID)
	if err != nil || got.Title != "the session's" || got.Status != StatusInProgress || len(got.Comments) != 3 || w.daemon.Store.InConflict(w.ran.ID) {
		t.Errorf("after the control's take: %+v, %v", got, err)
	}
}

// The take's merge: the merge's result is held as the branch is, against the
// records as they were, under its own budget: a result that says what only
// the daemon's side says is refused once merged, and the branch is moved
// back, with nothing pushed. No merge git makes of a branch that passes has
// been found to carry such a thing in (TestAMergesResultIsJudgedAndUndone),
// so the merge here is git's own with saasy's comment written into its
// result. The control: the take of a branch that has moved, with git's merge
// alone, is taken.
func TestTheMergesResultIsHeldAsTheBranchIs(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	records, clone := w.daemon.Store.Dir, w.session.Store.Dir
	before := head(t, records)
	mine := mustCreate(t, w.session, Ticket{Title: "clean"})
	w.daemon.takeMerge = func(ctx context.Context) (vcs.PullResult, error) {
		res, err := w.daemon.Repo.MergeRef(ctx, vcs.ArchitectRef, "the Architect's records", vcs.SidesFunc(w.daemon.keepRemoteOnConflict))
		if err != nil {
			return res, err
		}
		carried := edited(t, records, w.ran.ID, func(x *Ticket) {
			x.Comments = append(x.Comments, Comment{Author: config.ActorSaasy, At: time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC), Text: "pull request opened", Run: otherRun})
		})
		if err := os.WriteFile(filepath.Join(records, "tickets", w.ran.ID+".json"), []byte(carried), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, records, "commit", "-q", "-a", "--amend", "--no-edit")
		return res, nil
	}
	_, err := w.daemon.TakeFrom(ctx, clone)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("want a TakeRefusedError, got %v", err)
	}
	if want := "once merged, changes tickets/" + w.ran.ID + ".json, which holds a new comment by saasy"; !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal:\n%v\nwant it to say %q", err, want)
	}
	if refused.Base != before {
		t.Errorf("the result was judged from %s, want the records as they were, %s", refused.Base, before)
	}
	if got := head(t, records); got != before {
		t.Errorf("the records are at %s after the refused result, want them moved back to %s", got, before)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records' tree after the move back:\n%s", status)
	}
	if _, err := w.daemon.Store.ReadTicket(mine.ID); err == nil {
		t.Error("the session's ticket is in the records after the move back")
	}
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || len(got.Comments) != 2 {
		t.Errorf("the run's ticket after the move back: %+v, %v", got, err)
	}
	if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != before {
		t.Errorf("origin is at %s after the refused result, want %s", got, before)
	}

	w.daemon.takeMerge = nil
	another := mustCreate(t, w.session, Ticket{Title: "and another"})
	w.takes(t)
	for _, id := range []string{mine.ID, another.ID} {
		if _, err := w.daemon.Store.ReadTicket(id); err != nil {
			t.Errorf("ticket %s did not reach the records: %v", id, err)
		}
	}
	if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != head(t, records) {
		t.Errorf("origin is at %s after the control's take, want the records' %s", got, head(t, records))
	}
}

// unjudgedWorld is the hold's world with a ticket the session filed and a
// comment the records gained after the clone's pull, so that the take's merge
// is a merge commit over before, the records' commit, of tip, the clone's;
// origin is at before.
func unjudgedWorld(t *testing.T) (w *holdWorld, mine *Ticket, before, tip string) {
	t.Helper()
	w = newHoldWorld(t)
	mine = mustCreate(t, w.session, Ticket{Title: "clean"})
	if _, err := w.daemon.As("tester", "").Comment(t.Context(), w.filed.ID, "meanwhile on the records"); err != nil {
		t.Fatal(err)
	}
	before, tip = head(t, w.daemon.Store.Dir), head(t, w.session.Store.Dir)
	if origin := testutil.GitOut(t, w.remote, "rev-parse", "main"); origin != before {
		t.Fatalf("the fixture: origin is at %s, the records at %s", origin, before)
	}
	return w, mine, before, tip
}

// mergeWithSaasysComment is the take's merge, git's own, with saasy's comment
// on the run's ticket written into its result: one the result check refuses,
// which git's merge has not been found to make.
func mergeWithSaasysComment(t *testing.T, w *holdWorld) func(context.Context) (vcs.PullResult, error) {
	records := w.daemon.Store.Dir
	return func(ctx context.Context) (vcs.PullResult, error) {
		res, err := w.daemon.Repo.MergeRef(ctx, vcs.ArchitectRef, "the Architect's records", vcs.ConflictFunc(w.daemon.replayTaken))
		if err != nil {
			return res, err
		}
		carried := edited(t, records, w.ran.ID, func(x *Ticket) {
			x.Comments = append(x.Comments, Comment{Author: config.ActorSaasy, At: time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC), Text: "pull request opened", Run: otherRun})
		})
		if err := os.WriteFile(filepath.Join(records, "tickets", w.ran.ID+".json"), []byte(carried), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, records, "commit", "-q", "-a", "--amend", "--no-edit")
		return res, nil
	}
}

// heldUnjudged has the daemon take the clone n times and fails the test unless
// each take is held, no refusal, saying the hold and the command that removes
// the merge, with what the records hold (said), in the same words each time,
// and origin is still at before.
func heldUnjudged(t *testing.T, w *holdWorld, n int, before, said string) {
	t.Helper()
	hold := "The take pushes nothing from them while their branch descends from "
	command := "`git -C " + w.daemon.Store.Dir + " reset --keep " + before[:10] + "` removes it"
	first := ""
	for i := 1; i <= n; i++ {
		_, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
		var refused *TakeRefusedError
		if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), said) || !strings.Contains(err.Error(), hold) || !strings.Contains(err.Error(), command) {
			t.Fatalf("take %d of a held merge: %v\nwant the hold, saying %q and naming %s", i, err, said, command)
		}
		if first == "" {
			first = err.Error()
		} else if err.Error() != first {
			t.Errorf("take %d says the hold in other words:\n%v\nthe first said:\n%s", i, err, first)
		}
		if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != before {
			t.Fatalf("origin is at %s after take %d, want %s: the take pushed a merge it holds", got, i, before)
		}
	}
}

// A merge whose commit cannot be read after it is made is held, and the take
// pushes nothing while it is: the take that made it and the next say the hold
// and the command that removes the merge, and push nothing. The stand-in is
// for the read of the records' commit (takeHead). Once the commit reads, the
// take judges the merge against the records as they were: a refused one is
// moved back and its refusal said, the clone's next commit then taken and
// pushed; one that passes is kept, indexed, and pushed; and one refused with a
// commit written after it, which a move back would take with it, is held
// still, until it is removed by the command the hold names, after which the
// take goes on.
func TestAMergeWhoseCommitCannotBeReadIsHeldUntilJudged(t *testing.T) {
	t.Parallel()
	unread := func(context.Context) (string, bool) { return "", false }
	t.Run("refused once read, and moved back", func(t *testing.T) {
		t.Parallel()
		w, mine, before, tip := unjudgedWorld(t)
		ctx, records, clone := t.Context(), w.daemon.Store.Dir, w.session.Store.Dir
		w.daemon.takeMerge, w.daemon.takeHead = mergeWithSaasysComment(t, w), unread
		heldUnjudged(t, w, 2, before, "the records' commit after it could not be read")
		if parents := strings.Fields(testutil.GitOut(t, records, "log", "-1", "--format=%P")); !slices.Equal(parents, []string{before, tip}) {
			t.Fatalf("the fixture: the records' commit has the parents %v, want the merge of %s over %s", parents, tip, before)
		}
		w.daemon.takeMerge, w.daemon.takeHead = nil, nil
		_, err := w.daemon.TakeFrom(ctx, clone)
		var refused *TakeRefusedError
		if want := "once merged, changes tickets/" + w.ran.ID + ".json, which holds a new comment by saasy"; !errors.As(err, &refused) || !strings.Contains(err.Error(), want) || refused.Tip != tip || refused.Base != before {
			t.Fatalf("the take once the commit reads: %v\nwant a refusal of %s from %s, saying %q", err, tip, before, want)
		}
		if got := head(t, records); got != before {
			t.Errorf("the records are at %s after the refused merge, want them moved back to %s", got, before)
		}
		if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
			t.Errorf("the records' tree after the move back:\n%s", status)
		}
		if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != before {
			t.Errorf("origin is at %s after the refused merge, want %s", got, before)
		}
		if w.daemon.unjudgedTip != "" {
			t.Error("the merge is remembered after it was moved back")
		}
		another := mustCreate(t, w.session, Ticket{Title: "and another"})
		w.takes(t)
		for _, id := range []string{mine.ID, another.ID} {
			if _, err := w.daemon.Store.ReadTicket(id); err != nil {
				t.Errorf("ticket %s did not reach the records: %v", id, err)
			}
		}
		if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != head(t, records) {
			t.Errorf("origin is at %s after the next take, want the records' %s", got, head(t, records))
		}
	})
	t.Run("passed once read, and pushed", func(t *testing.T) {
		t.Parallel()
		w, mine, before, tip := unjudgedWorld(t)
		ctx, records, clone := t.Context(), w.daemon.Store.Dir, w.session.Store.Dir
		w.daemon.takeHead = unread
		heldUnjudged(t, w, 1, before, "the records' commit after it could not be read")
		merged := head(t, records)
		w.daemon.takeHead = nil
		if _, err := w.daemon.TakeFrom(ctx, clone); err != nil {
			t.Fatalf("the take once the commit reads: %v", err)
		}
		if parents := strings.Fields(testutil.GitOut(t, records, "log", "-1", "--format=%P")); head(t, records) != merged || !slices.Equal(parents, []string{before, tip}) {
			t.Errorf("the records are at %s, whose parents are %v; want the merge %s of %s over %s kept", head(t, records), parents, merged, tip, before)
		}
		if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != merged {
			t.Errorf("origin is at %s after the merge passed, want %s", got, merged)
		}
		if _, err := w.daemon.Get(mine.ID); err != nil {
			t.Errorf("the session's ticket is not in the index after the merge passed: %v", err)
		}
		if w.daemon.unjudgedTip != "" {
			t.Error("the merge is remembered after it passed")
		}
	})
	t.Run("refused once read with a commit after it, and held", func(t *testing.T) {
		t.Parallel()
		w, _, before, _ := unjudgedWorld(t)
		records := w.daemon.Store.Dir
		w.daemon.takeMerge, w.daemon.takeHead = mergeWithSaasysComment(t, w), unread
		heldUnjudged(t, w, 1, before, "the records' commit after it could not be read")
		w.daemon.takeMerge, w.daemon.takeHead = nil, nil
		merged := head(t, records)
		commitInClone(t, records, map[string]string{"tickets/" + w.filed.ID + ".json": edited(t, records, w.filed.ID, func(x *Ticket) { x.Title = "written after the merge" })}, "after the merge")
		after := head(t, records)
		heldUnjudged(t, w, 2, before, "it is the records' commit "+merged[:10]+", which was refused (changes tickets/"+w.ran.ID+".json, which holds a new comment by saasy")
		if got := head(t, records); got != after {
			t.Errorf("the records are at %s, want them held at %s, the commit after the merge", got, after)
		}
		testutil.Git(t, records, "reset", "-q", "--keep", before)
		w.takes(t)
		if w.daemon.unjudgedTip != "" {
			t.Error("the merge is remembered after it was removed")
		}
		if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != head(t, records) {
			t.Errorf("origin is at %s after the take that followed the removal, want the records' %s", got, head(t, records))
		}
	})
}
