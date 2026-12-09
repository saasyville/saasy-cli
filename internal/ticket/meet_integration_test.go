//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// How two versions of a ticket meet, in the take and in the session's
// clone.

// moves is the daemon's side's move of the run's ticket to in_progress, as a
// run makes it, with comment, "" for none.
func (w *holdWorld) moves(t *testing.T, comment string) {
	t.Helper()
	w.runMoves(t, StatusClaimed, StatusInProgress, comment)
}

// runMoves is the run's move of its ticket from one status to another, its
// record rewritten with it, as a run makes it.
func (w *holdWorld) runMoves(t *testing.T, from, to, comment string) {
	t.Helper()
	rec, err := w.daemon.Store.ReadRun(thisRun)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.daemon.As(config.ActorSaasy, thisRun).Transition(t.Context(), w.ran.ID, []string{from}, to, comment, rec); err != nil {
		t.Fatal(err)
	}
}

// The meet in the take: the take's merge of a ticket both sides changed
// replays the session's change onto the daemon's version: a session comment
// and a daemon move, or a session field and a daemon move, are both in the
// result, and nothing is kept under conflicts/; and so, once the check before
// the merge judges the replay, with a move that carries saasy's comment.
func TestTheTakeReplaysTheSessionsChangeOntoTheDaemons(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, said string
		write      func(t *testing.T, w *holdWorld) error
		check      func(got *Ticket) bool
	}{
		{"a session's comment", "", func(t *testing.T, w *holdWorld) error {
			_, err := w.session.Comment(t.Context(), w.ran.ID, "the Architect's word")
			return err
		}, func(got *Ticket) bool {
			return len(got.Comments) == 3 && got.Comments[2].Text == "the Architect's word" && got.Priority == PriorityNormal
		}},
		{"a session's field", "", func(t *testing.T, w *holdWorld) error {
			_, err := w.session.Update(t.Context(), w.ran.ID, "priority", func(x *Ticket) error { x.Priority = PriorityHigh; return nil })
			return err
		}, func(got *Ticket) bool { return len(got.Comments) == 2 && got.Priority == PriorityHigh }},
		{"a session's field, the move carrying saasy's comment", "started", func(t *testing.T, w *holdWorld) error {
			_, err := w.session.Update(t.Context(), w.ran.ID, "priority", func(x *Ticket) error { x.Priority = PriorityHigh; return nil })
			return err
		}, func(got *Ticket) bool {
			return len(got.Comments) == 3 && got.Comments[2].Text == "started" && got.Priority == PriorityHigh
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			if err := c.write(t, w); err != nil {
				t.Fatal(err)
			}
			w.moves(t, c.said)
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Status != StatusInProgress || !c.check(got) || got.Version != w.ran.Version+2 || got.LatestRun() != thisRun {
				t.Errorf("the replayed ticket in the records: %+v, %v", got, err)
			}
			if kept := w.daemon.Store.ConflictIDs(); len(kept) != 0 {
				t.Errorf("the take kept conflicts: %v", kept)
			}
		})
	}
}

// From the clone, nothing under conflicts/ crosses the take. A conflicts/ file
// planted in the clone, whatever it holds, is refused with resolve as the way
// out, or, for a ticket the clone lacks, which resolve cannot run on, with the
// clone moved away and a fresh one made by `saasy charter sync` as the way
// out. The daemon's own conflicts/ file, a two-machine conflict in the
// records, reaches the clone through the session's pull and goes back
// unchanged in its merge commit, which is taken; and resolve in the clone
// refuses it, as the records' own, settled on a machine.
func TestNothingUnderConflictsCrossesTheTake(t *testing.T) {
	t.Parallel()
	t.Run("a planted conflicts/ file", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		commitInClone(t, w.session.Store.Dir, map[string]string{"conflicts/" + w.filed.ID + ".json": "anything at all\n"}, "by hand")
		w.refusesWith(t, "adds conflicts/"+w.filed.ID+".json, which is a conflict of ticket "+w.filed.ID+" kept for resolve, and nothing under conflicts/ is taken", "`saasy ticket resolve "+w.filed.ID+" --keep local|remote` in the Architect's session", "")
	})
	t.Run("a conflicts/ file for a ticket the clone lacks", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		commitInClone(t, w.session.Store.Dir, map[string]string{"conflicts/ex-1111111.json": "anything at all\n"}, "by hand")
		w.refusesWith(t, "adds conflicts/ex-1111111.json, which names ticket ex-1111111, which the clone does not hold", "saasy charter sync", "")
	})
	t.Run("the records' own conflicts/ file", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		ctx := t.Context()
		refresh(t, w.mayor)
		for _, svc := range []*Service{w.mayor, w.daemon} {
			if _, err := svc.Update(ctx, w.filed.ID, "title", func(x *Ticket) error { x.Title = "by " + svc.Machine; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		refresh(t, w.daemon)
		if !w.daemon.Store.InConflict(w.filed.ID) {
			t.Fatal("the two machines made no conflict; the row proves less than it says")
		}
		mine := mustCreate(t, w.session, Ticket{Title: "filed before the pull"})
		refresh(t, w.session)
		if !w.session.Store.InConflict(w.filed.ID) {
			t.Fatal("the records' conflict did not reach the clone")
		}
		if _, err := w.session.Resolve(ctx, w.filed.ID, "local"); err == nil || !strings.Contains(err.Error(), "in conflict in the records themselves") || !strings.Contains(err.Error(), "settled on a machine") {
			t.Errorf("resolve in the clone of the records' own conflict: %v", err)
		}
		w.takes(t)
		if _, err := w.daemon.Store.ReadTicket(mine.ID); err != nil || !w.daemon.Store.InConflict(w.filed.ID) {
			t.Errorf("after the take: %v, the records' conflict kept %v", err, w.daemon.Store.InConflict(w.filed.ID))
		}
	})
}

// The fields only the daemon's side writes are held to main's version as the
// ticket's run is: retries, but for its clear together with a move to ready,
// and rounds and last_review with no exception; an access request; the
// author, and a new ticket's never saasy's or a Builder's, look-alikes judged
// after case folding with spaces and format characters taken out, as a new
// comment's author is. Each row's control is the session's update --status
// ready of the ticket with retries and a mark, which is taken. And a
// Builder's comment on a ticket main lacks, a person's comment put ahead of
// main's, a run's access request changed or taken away on its note, and
// retries or a mark set on a new ticket.
func TestTheDaemonsOwnFieldsAreHeldAsTheRunIs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	const added = "ex-1111111"
	ran := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, fn)}, "by hand")
		}
	}
	filed := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + added + ".json": newTicketJSON(t, added, fn)}, "by hand")
		}
	}
	by := func(author string) func(*Ticket) {
		return func(x *Ticket) { x.Comments = append(x.Comments, Comment{Author: author, At: at, Text: "done"}) }
	}
	// noted is a run's access request on main, a note, changed in the clone
	// by fn.
	noted := func(fn func(*Ticket)) func(t *testing.T, w *holdWorld) {
		return func(t *testing.T, w *holdWorld) {
			note, err := w.daemon.As(BuilderAuthor("b"), thisRun).Create(t.Context(), Ticket{Type: TypeNote, To: config.RoleArchitect, Title: "access", Request: &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: "r"}})
			if err != nil {
				t.Fatal(err)
			}
			refresh(t, w.session)
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + note.ID + ".json": edited(t, w.session.Store.Dir, note.ID, fn)}, "by hand")
		}
	}
	cases := []struct {
		name, want string
		plant      func(t *testing.T, w *holdWorld)
	}{
		{"retries raised", "which changes the ticket's retries from 1 to 2, and a ticket's retries are the daemon's count", ran(func(x *Ticket) { x.Retries = 2 })},
		{"retries and the mark cleared with no move to ready", "which takes the ticket's retries 1 away", ran(func(x *Ticket) { x.Retries, x.LastReview = 0, "" })},
		{"the mark changed", "which changes the ticket's last_review from r1 to r2, and a ticket's last_review is the daemon's poll's mark", ran(func(x *Ticket) { x.LastReview = "r2" })},
		{"the mark alone cleared with a move to ready", "which takes the ticket's last_review r1 away", ran(func(x *Ticket) { x.Status, x.LastReview = StatusReady, "" })},
		{"an access request on a new ticket", "adds tickets/" + added + ".json, which sets the ticket's request to", filed(func(x *Ticket) {
			x.Type, x.Status, x.Request = TypeNote, StatusOpen, &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: "r"}
		})},
		{"the author changed", "which changes the ticket's author from tester to architect, and a ticket's author is who filed it", ran(func(x *Ticket) { x.Author = "architect" })},
		{"a new ticket filed as saasy", "which files the ticket as saasy", filed(func(x *Ticket) { x.Author = config.ActorSaasy })},
		{"a new ticket filed as a Builder, in capitals", "which files the ticket as Builder:b", filed(func(x *Ticket) { x.Author = "Builder:b" })},
		{"a comment by Saasy", "which holds a new comment by Saasy", ran(by("Saasy"))},
		{"a comment by saasy with a space after", "which holds a new comment by saasy , and what saasy", ran(by("saasy "))},
		{"a comment by a Builder with a zero-width space", "which holds a new comment by builder​:x", ran(by("builder​:x"))},
		{"a Builder's comment on a ticket main lacks", "adds tickets/" + added + ".json, which holds a new comment by builder:b", filed(by(BuilderAuthor("b")))},
		{"a person's comment put ahead of main's", "which does not hold comment 1 of the 2", ran(func(x *Ticket) {
			x.Comments = append([]Comment{{Author: "architect", At: at, Text: "first"}}, x.Comments...)
		})},
		{"an access request changed", "which changes the ticket's request from", noted(func(x *Ticket) { x.Request.Rule = "another" })},
		{"an access request taken away", "which takes the ticket's request", noted(func(x *Ticket) { x.Request = nil })},
		{"retries set on a new ticket", "adds tickets/" + added + ".json, which sets the ticket's retries to 1", filed(func(x *Ticket) { x.Retries = 1 })},
		{"the mark set on a new ticket", "adds tickets/" + added + ".json, which sets the ticket's last_review to r1", filed(func(x *Ticket) { x.LastReview = "r1" })},
		{"rounds raised", "which changes the ticket's rounds from 2 to 3, and a ticket's rounds are its round", ran(func(x *Ticket) { x.Rounds = 3 })},
		{"the rounds cleared with a move to ready", "which takes the ticket's rounds 2 away, and a ticket's rounds are its round, 1 from its first run's claim and raised by the daemon's poll alone at each request for changes, never lowered: a person's move to ready, which clears its retries, returned_by, and round_runs, leaves them", ran(func(x *Ticket) { x.Status, x.Retries, x.Rounds = StatusReady, 0, 0 })},
		{"the retries and the mark cleared with a move to ready", "which takes the ticket's last_review r1 away, and a ticket's last_review is the daemon's poll's mark, which belongs to the pull request", ran(func(x *Ticket) { x.Status, x.Retries, x.LastReview = StatusReady, 0, "" })},
		{"rounds set on a new ticket", "adds tickets/" + added + ".json, which sets the ticket's rounds to 1", filed(func(x *Ticket) { x.Rounds = 1 })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			if _, err := w.daemon.As(config.ActorSaasy, thisRun).Update(ctx, w.ran.ID, "mark", func(x *Ticket) error { x.Retries, x.Rounds, x.LastReview = 1, 2, "r1"; return nil }); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.session)
			clone := w.session.Store.Dir
			start := head(t, clone)
			c.plant(t, w)
			w.refuses(t, c.want)

			testutil.Git(t, clone, "reset", "-q", "--hard", start)
			if _, err := w.session.SetStatus(ctx, w.ran.ID, StatusReady); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Status != StatusReady || got.Retries != 0 || got.Rounds != 2 || got.LastReview != "r1" {
				t.Errorf("the control in the records: %+v, %v", got, err)
			}
		})
	}
}

// In the Architect's records, a person's close, park, and move to in_review
// from the clone of a ticket the machine sent back are each taken, the run
// that sent it back cleared and the counts and the round's runs left, whether
// the records stand as the clone's base had them or moved the ticket since;
// and the clone's --status ready clears the retries and the round's runs with
// it, its rounds left. The records hold no run that sent the ticket back after
// any of them.
func TestAPersonsMoveFromTheCloneClearsTheRunThatSentItBack(t *testing.T) {
	t.Parallel()
	to := func(status string) func(ctx context.Context, svc *Service, id string) error {
		return func(ctx context.Context, svc *Service, id string) error {
			_, err := svc.SetStatus(ctx, id, status)
			return err
		}
	}
	closes := func(ctx context.Context, svc *Service, id string) error {
		_, err := svc.Update(ctx, id, "close", func(x *Ticket) error { x.Status = StatusDone; return nil })
		return err
	}
	for _, c := range []struct {
		name, status string
		move         func(ctx context.Context, svc *Service, id string) error
		// left is each count and the round's runs after the move, over 2.
		left int
	}{
		{"a close", StatusDone, closes, 2},
		{"a park in the backlog", StatusBacklog, to(StatusBacklog), 2},
		{"a move to in_review", StatusInReview, to(StatusInReview), 2},
		{"--status ready", StatusReady, to(StatusReady), 0},
	} {
		for _, moved := range []bool{false, true} {
			name := c.name + ", the records unmoved"
			if moved {
				name = c.name + ", the records moved since the clone's base"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				w := newHoldWorld(t)
				ctx := t.Context()
				if _, err := w.daemon.As(config.ActorSaasy, thisRun).Update(ctx, w.ran.ID, "the machine's return", func(x *Ticket) error {
					x.Status, x.ReturnedBy, x.Retries, x.Rounds, x.RoundRuns = StatusReady, thisRun, 2, 2, 2
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				refresh(t, w.session)
				if err := c.move(ctx, w.session, w.ran.ID); err != nil {
					t.Fatal(err)
				}
				comments := len(w.ran.Comments)
				if moved {
					if _, err := w.daemon.Comment(ctx, w.ran.ID, "a word on the records"); err != nil {
						t.Fatal(err)
					}
					comments++
				}
				w.takes(t)
				got, err := w.daemon.Store.ReadTicket(w.ran.ID)
				if err != nil || got.Status != c.status || got.ReturnedBy != "" || got.Retries != c.left || got.Rounds != 2 || got.RoundRuns != c.left || len(got.Comments) != comments {
					t.Errorf("the records after the take: %+v, %v", got, err)
				}
			})
		}
	}
}

// A criss-cross under the take: what the tip says is judged against main, the
// records' branch at the take, and the merge base says only what the tip
// touched. The criss-cross: the session files a ticket while the run's
// ticket moves on with saasy's comment and its record; the session's pull
// merges the pair before the take's push lands, and the take merges the
// same pair, pushed as main; a session commit on top then has two merge
// bases with main, and from the session's own base the daemon's writes read
// as the session's. Judged against main, a ticket filed on top is taken, and
// so is a session comment on the run's ticket; a run record planted on top
// is still refused. And once the run moves on before the take, its record and
// its ticket rewritten on the records by the run: the run record the tip
// holds as a merge base holds it is no change of the session's, and the
// comment is judged as the merge replays it, so it is taken; the planted
// record is still refused.
func TestACrissCrossIsJudgedAgainstMain(t *testing.T) {
	t.Parallel()
	comments := func(t *testing.T, w *holdWorld) {
		if _, err := w.session.Comment(t.Context(), w.ran.ID, "the Architect's word"); err != nil {
			t.Fatal(err)
		}
	}
	plants := func(t *testing.T, w *holdWorld) {
		record := editedRun(t, w.session.Store.Dir, thisRun, func(r *RunRecord) { r.RunID = otherRun })
		commitInClone(t, w.session.Store.Dir, map[string]string{"runs/" + otherRun + ".json": record}, "by hand")
	}
	cases := []struct {
		name, want string
		on         func(t *testing.T, w *holdWorld)
		movedOn    bool
	}{
		{"a ticket filed on top", "", func(t *testing.T, w *holdWorld) { mustCreate(t, w.session, Ticket{Title: "on top"}) }, false},
		{"a session comment on the run's ticket", "", comments, false},
		{"a run record planted on top", "adds runs/" + otherRun + ".json, which is a run's record", plants, false},
		{"a session comment on the run's ticket, the run moved on before the take", "", comments, true},
		{"a run record planted on top, the run moved on before the take", "adds runs/" + otherRun + ".json, which is a run's record", plants, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			clone := w.session.Store.Dir
			mustCreate(t, w.session, Ticket{Title: "before the race"})
			filed := head(t, clone)
			rec, err := w.daemon.Store.ReadRun(thisRun)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.daemon.As(config.ActorSaasy, thisRun).Transition(ctx, w.ran.ID, []string{StatusClaimed}, StatusInProgress, "started", rec); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.session)
			pulled := head(t, clone)
			testutil.Git(t, clone, "reset", "-q", "--hard", filed)
			w.takes(t)
			testutil.Git(t, clone, "reset", "-q", "--hard", pulled)
			c.on(t, w)
			status := StatusInProgress
			if c.movedOn {
				status = StatusVerifying
				w.runMoves(t, StatusInProgress, status, "")
			}
			if err := w.daemon.Repo.FetchBranchFrom(ctx, clone, "main", vcs.ArchitectRef); err != nil {
				t.Fatal(err)
			}
			if bases, err := w.daemon.Repo.MergeBases(ctx, head(t, clone)); err != nil || len(bases) != 2 {
				t.Fatalf("the fixture's merge bases: %v, %v; want two", bases, err)
			}
			if c.want != "" {
				w.refusesWith(t, c.want, "saasy charter sync", "")
				return
			}
			w.takes(t)
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Status != status || got.LatestRun() != thisRun {
				t.Errorf("the run's ticket after the take: %+v, %v", got, err)
			}
			if rec, err := w.daemon.Store.ReadRun(thisRun); err != nil || rec.Status != status {
				t.Errorf("the run's record after the take: %+v, %v", rec, err)
			}
		})
	}
}

// The take's rule at resolve: resolve in the clone holds the version it would
// keep to the take's rule against the version tickets/ holds, and refuses a
// keep the take would refuse, naming why and the other keep, which it then
// takes. The conflicts/ file is planted: no pull makes one that fails.
func TestAKeepTheTakeWouldRefuseIsRefusedInTheClone(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	clone := w.session.Store.Dir
	planted := edited(t, clone, w.ran.ID, func(x *Ticket) {
		x.Comments = append(x.Comments, Comment{Author: config.ActorSaasy, At: time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC), Text: "pull request opened", Run: otherRun})
	})
	commitInClone(t, clone, map[string]string{"conflicts/" + w.ran.ID + ".json": planted}, "by hand")
	_, err := w.session.Resolve(ctx, w.ran.ID, "remote")
	if err == nil || !strings.Contains(err.Error(), "--keep remote is refused, since the take would refuse the version it keeps, which holds a new comment by saasy") || !strings.Contains(err.Error(), "`saasy ticket resolve "+w.ran.ID+" --keep local` keeps the other") {
		t.Fatalf("resolve --keep remote of a version the take refuses: %v", err)
	}
	if !w.session.Store.InConflict(w.ran.ID) {
		t.Error("the refused resolve took the conflict away")
	}
	if _, err := w.session.Resolve(ctx, w.ran.ID, "local"); err != nil {
		t.Fatal(err)
	}
	w.takes(t)
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || len(got.Comments) != 2 || w.daemon.Store.InConflict(w.ran.ID) {
		t.Errorf("after the take of the other keep: %+v, %v", got, err)
	}
}

// `saasy ticket resolve` in the Architect's session prints, before it acts,
// each field the two versions hold apart, with both values: here the title,
// the records' and the session's, after the pull `get` made the conflict in,
// which `get` says is the session's pull's.
func TestResolveInTheClonePrintsTheFieldsThatDiffer(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	records := p.Records("p")
	if err := os.MkdirAll(filepath.Dir(records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	out, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "shared", "--level", "2")
	if err != nil {
		t.Fatalf("ticket create: %v", err)
	}
	id := strings.Split(strings.Split(out, `"id": "`)[1], `"`)[0]
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}
	title := func(session bool, value string) {
		t.Helper()
		if session {
			t.Setenv(config.EnvSession, config.SessionArchitect)
		} else {
			t.Setenv(config.EnvSession, "")
		}
		if _, _, err := command(t, false, "ticket", "update", id, "--title", value); err != nil {
			t.Fatal(err)
		}
	}
	title(true, "the session's")
	title(false, "the Chief's")
	t.Setenv(config.EnvSession, config.SessionArchitect)
	// `get` says whose conflict it is: the session's pull's, not two
	// machines'.
	if shown, _, err := command(t, false, "ticket", "get", id); err != nil || !strings.Contains(shown, "CONFLICT: this session and the records both changed it, run `saasy ticket resolve "+id) || strings.Contains(shown, "two machines") {
		t.Errorf("get of the conflict the session's pull made: %v\n%s", err, shown)
	}
	out, warned, err := command(t, true, "ticket", "resolve", id, "--keep", "local")
	if err != nil {
		t.Fatalf("resolve: %v\n%s", err, warned)
	}
	// The version and the time differ too: the replay that applied the
	// session's title moved them.
	if !strings.Contains(warned, "differs: title\n  local:  \"the Chief's\"\n  remote: \"the session's\"\n") || !strings.Contains(warned, "differs: version\n") || strings.Contains(warned, "differs: comments") {
		t.Errorf("what resolve printed before it acted:\n%s", warned)
	}
	if !strings.Contains(out, `"title": "the Chief's"`) {
		t.Errorf("resolve's --json, which the print stays out of:\n%s", out)
	}
}

// Beside the session's replay, the two machines' pull is unchanged: a ticket
// both changed, in two fields the replay would merge, is flagged, its own
// version kept and the other under conflicts/, and never merged.
func TestTheMachinesPullStillFlagsAndNeverMerges(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a, b := gitService(t, remote, "m1", &warnA), gitService(t, remote, "m2", &warnB)
	refresh(t, a)
	tk := mustCreate(t, a, Ticket{Title: "shared"})
	refresh(t, b)
	if _, err := a.Update(t.Context(), tk.ID, "priority", func(x *Ticket) error { x.Priority = PriorityHigh; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Update(t.Context(), tk.ID, "title", func(x *Ticket) error { x.Title = "m2's"; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, b)
	got, err := b.Store.ReadTicket(tk.ID)
	if err != nil || got.Title != "m2's" || got.Priority != PriorityNormal || !b.Store.InConflict(tk.ID) {
		t.Errorf("m2 after its pull: %+v, %v, in conflict %v", got, err, b.Store.InConflict(tk.ID))
	}
}

// Between machines, past the fold's bound: the two machines' pull of a ticket
// both changed over nine merge bases, past the eight a fold of the bases
// takes, flags it as with one: its callback uses no merge base, so none is
// found and none read.
func TestTheMachinesPullReadsNoMergeBase(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	const id = "ex-1234567"
	path := "tickets/" + id + ".json"
	commitInClone(t, seed, map[string]string{path: newTicketJSON(t, id, func(*Ticket) {})}, "filed")
	testutil.CrissCross(t, seed, 9, 0, path, newTicketJSON(t, id, func(x *Ticket) { x.Title = "this machine's" }), newTicketJSON(t, id, func(x *Ticket) { x.Title = "the other's" }))
	testutil.Git(t, seed, "push", "-q", "origin", "ours:main")
	var warned []string
	m := gitService(t, remote, "m1", &warned)
	testutil.Git(t, seed, "push", "-q", "-f", "origin", "theirs:main")
	refresh(t, m)
	got, err := m.Store.ReadTicket(id)
	raw, _ := os.ReadFile(m.Store.ConflictPath(id))
	other, oerr := ValidateTicketJSON(raw)
	if err != nil || got.Title != "this machine's" || oerr != nil || other.Title != "the other's" {
		t.Errorf("after the pull: tickets/ %+v, %v; conflicts/ %+v, %v; warned %v", got, err, other, oerr, warned)
	}
}

// The race at the take: a daemon's write in the minute before the take, on
// a ticket the session commented on, is the race the take's replay
// merges, and the check before the merge judges what the merge makes of it:
// taken. A run's move to in_review with saasy's comment: both comments, the
// session's after saasy's. The poll's mark with no move: the mark main's.
func TestADaemonsWriteJustBeforeTheTakeIsMerged(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		write func(t *testing.T, w *holdWorld)
		check func(got *Ticket) bool
	}{
		{"saasy's comment with the move to in_review", func(t *testing.T, w *holdWorld) {
			w.runMoves(t, StatusClaimed, StatusInReview, "pull request opened")
		}, func(got *Ticket) bool {
			return got.Status == StatusInReview && len(got.Comments) == 4 && got.Comments[2].Text == "pull request opened" && got.Comments[3].Text == "the Architect's word"
		}},
		{"the poll's mark with no move", func(t *testing.T, w *holdWorld) {
			if _, err := w.daemon.As(config.ActorSaasy, thisRun).MarkReviews(t.Context(), w.ran.ID, StatusClaimed, "", "r1", "", 2, "", ""); err != nil {
				t.Fatal(err)
			}
		}, func(got *Ticket) bool {
			return got.LastReview == "r1" && len(got.Comments) == 3 && got.Comments[2].Text == "the Architect's word"
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			if _, err := w.session.Comment(t.Context(), w.ran.ID, "the Architect's word"); err != nil {
				t.Fatal(err)
			}
			c.write(t, w)
			w.takes(t)
			if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || !c.check(got) || got.LatestRun() != thisRun {
				t.Errorf("the ticket after the take: %+v, %v", got, err)
			}
		})
	}
}

// The take's check: a field the session and the run both changed, each
// to its own value, in the same minute, is refused before the merge as the
// merge would refuse it, with the field kind's way out: the merge never runs,
// and the records' head and work tree are as they were (refusesWith).
func TestAFieldBothChangedIsRefusedBeforeTheMerge(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	if _, err := w.session.SetStatus(t.Context(), w.ran.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	w.moves(t, "")
	w.daemon.takeMerge = func(context.Context) (vcs.PullResult, error) {
		t.Error("the merge ran")
		return vcs.PullResult{}, errors.New("no merge here")
	}
	w.refusesWith(t, "changes tickets/"+w.ran.ID+".json, whose status the records changed too, to another value", "the session's next `saasy ticket` command", head(t, w.daemon.Store.Dir))
}

// A criss-cross whose two merge bases both changed the ticket, the session's
// comment in one and the run's move in the other, then the run's move on
// with no comment: the session's next pull makes no conflict, its status
// being one a base holds, and the take passes with main's status.
func TestACrissCrossWhoseBasesBothChangedTheTicketMakesNoConflict(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	clone := w.session.Store.Dir
	if _, err := w.session.Comment(t.Context(), w.ran.ID, "the Architect's word"); err != nil {
		t.Fatal(err)
	}
	commented := head(t, clone)
	w.moves(t, "")
	refresh(t, w.session)
	pulled := head(t, clone)
	testutil.Git(t, clone, "reset", "-q", "--hard", commented)
	w.takes(t)
	testutil.Git(t, clone, "reset", "-q", "--hard", pulled)
	w.runMoves(t, StatusInProgress, StatusVerifying, "")
	refresh(t, w.session)
	if bases := strings.Fields(testutil.GitOut(t, clone, "merge-base", "--all", "HEAD^1", "HEAD^2")); len(bases) != 2 {
		t.Fatalf("the pull's merge bases: %v; want two", bases)
	}
	got, err := w.session.Store.ReadTicket(w.ran.ID)
	if err != nil || w.session.Store.InConflict(w.ran.ID) || got.Status != StatusVerifying || len(got.Comments) != 3 {
		t.Fatalf("the session's pull: %+v, %v, in conflict %v, warned %v", got, err, w.session.Store.InConflict(w.ran.ID), w.warned)
	}
	w.takes(t)
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Status != StatusVerifying || len(got.Comments) != 3 {
		t.Errorf("the ticket after the take: %+v, %v", got, err)
	}
}

// The session's move to ready of a ticket with changes requested, its
// retries, its rounds, and the poll's mark, and the poll's mark on the
// records in the same minute: taken, the ticket ready with the retries
// cleared and its rounds kept, as the move makes it, and the mark the poll
// wrote, which is the pull request's.
func TestAMoveToReadyKeepsTheMarkThePollWroteMeanwhile(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	own := w.daemon.As(config.ActorSaasy, thisRun)
	if _, err := own.Update(ctx, w.ran.ID, "reviews", func(x *Ticket) error {
		x.Status, x.Retries, x.Rounds, x.LastReview = StatusChangesRequested, 1, 2, "r1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	if _, err := w.session.SetStatus(ctx, w.ran.ID, StatusReady); err != nil {
		t.Fatal(err)
	}
	if _, err := own.MarkReviews(ctx, w.ran.ID, StatusChangesRequested, "r1", "r2", "", 2, "", ""); err != nil {
		t.Fatal(err)
	}
	w.takes(t)
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Status != StatusReady || got.Retries != 0 || got.Rounds != 2 || got.LastReview != "r2" {
		t.Errorf("the ticket after the take: %+v, %v", got, err)
	}
}

// The records moving on under it: a conflict the session's pull kept follows
// the folder. The session changes the title and comments, the Chief changes
// the title; then, each pulled before the resolve, the run's move with no
// comment and its move with saasy's comment. Each pull replays conflicts/ onto
// the folder's new version and warns again; --keep remote is then taken with
// the run's status and comments and the session's title, and, from the same
// start, --keep local with the records' values. Beside it, the wording: the
// first warning says what --keep local drops, and a command on the ticket says
// whose conflict it is.
func TestAKeptConflictFollowsTheFolder(t *testing.T) {
	t.Parallel()
	for _, keep := range []string{"remote", "local"} {
		t.Run("keep "+keep, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			retitle := func(svc *Service, title string) {
				if _, err := svc.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = title; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			retitle(w.session, "the session's")
			if _, err := w.session.Comment(ctx, w.ran.ID, "the Architect's word"); err != nil {
				t.Fatal(err)
			}
			refresh(t, w.mayor)
			retitle(w.mayor, "the Chief's")
			refresh(t, w.daemon)
			refresh(t, w.session)
			if warned := strings.Join(w.warned, "\n"); !w.session.Store.InConflict(w.ran.ID) || !strings.Contains(warned, "--keep local keeps the records' version and drops every field this session changed, the conflicting ones and the rest") {
				t.Fatalf("the conflict's warning: %s", warned)
			}
			if _, err := w.session.Comment(ctx, w.ran.ID, "again"); err == nil || !strings.Contains(err.Error(), "this session and the records both changed it") || strings.Contains(err.Error(), "two machines") {
				t.Errorf("a command on the ticket in conflict: %v", err)
			}
			for _, move := range [][3]string{{StatusClaimed, StatusVerifying, ""}, {StatusVerifying, StatusInReview, "pull request opened"}} {
				w.warned = nil
				w.runMoves(t, move[0], move[1], move[2])
				refresh(t, w.session)
				if warned := strings.Join(w.warned, "\n"); !strings.Contains(warned, "conflict kept for tickets/"+w.ran.ID+".json still stands") || !strings.Contains(warned, "apart from it in title") {
					t.Errorf("the pull after the move to %s warned: %s", move[1], warned)
				}
			}
			if _, err := w.session.Resolve(ctx, w.ran.ID, keep); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			title := map[string]string{"remote": "the session's", "local": "the Chief's"}[keep]
			got, err := w.daemon.Store.ReadTicket(w.ran.ID)
			if err != nil || got.Title != title || got.Status != StatusInReview || len(got.Comments) != 4 || got.Comments[2].Text != "pull request opened" || got.Comments[3].Text != "the Architect's word" || got.LatestRun() != thisRun {
				t.Errorf("after the take of --keep %s: %+v, %v", keep, got, err)
			}
		})
	}
}

// A version that is no valid ticket, on either side: a replay that is no valid
// ticket is kept the same way round. The session's import makes the run's
// ticket a note while the daemon counts a retry: the take refuses it before
// the merge with the field kind's way out, the session's next pull keeps the
// folder's version in tickets/ and the session's own in conflicts/, saying
// why, and --keep local is taken. A folder version this binary cannot read:
// tickets/ keeps it as the folder has it, conflicts/ the session's own; --keep
// remote is refused, and --keep local proceeds by the full ID, saying so, and
// is taken. A conflicts/ file that cannot be read: --keep remote is refused,
// and --keep local proceeds, saying so.
func TestAReplayThatIsNoValidTicketIsKeptTheSameWayRound(t *testing.T) {
	t.Parallel()
	t.Run("the session's import changed the type", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		clone := w.session.Store.Dir
		commitInClone(t, clone, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, clone, w.ran.ID, func(x *Ticket) { x.Type, x.Status = TypeNote, StatusOpen })}, "import")
		if _, err := w.daemon.As(config.ActorSaasy, thisRun).Update(t.Context(), w.ran.ID, "retry", func(x *Ticket) error { x.Retries = 1; return nil }); err != nil {
			t.Fatal(err)
		}
		w.refusesWith(t, "changes tickets/"+w.ran.ID+".json, which replayed onto the records' version is no valid ticket", "the session's next `saasy ticket` command", head(t, w.daemon.Store.Dir))
		refresh(t, w.session)
		got, err := w.session.Store.ReadTicket(w.ran.ID)
		raw, _ := os.ReadFile(w.session.Store.ConflictPath(w.ran.ID))
		kept, kerr := ValidateTicketJSON(raw)
		if err != nil || got.Type != TypeTask || got.Retries != 1 || kerr != nil || kept.Type != TypeNote || !strings.Contains(strings.Join(w.warned, "\n"), "replayed onto the records' version are no valid ticket") {
			t.Fatalf("the pull: tickets/ %+v, %v; conflicts/ %+v, %v; warned %v", got, err, kept, kerr, w.warned)
		}
		if _, err := w.session.Resolve(t.Context(), w.ran.ID, "remote"); err == nil || !strings.Contains(err.Error(), "takes the ticket's retries 1 away") {
			t.Errorf("--keep remote of a version the take refuses: %v", err)
		}
		if _, err := w.session.Resolve(t.Context(), w.ran.ID, "local"); err != nil {
			t.Fatal(err)
		}
		w.takes(t)
	})
	t.Run("a folder version this binary cannot read", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		ctx := t.Context()
		if _, err := w.session.Update(ctx, w.ran.ID, "title", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
			t.Fatal(err)
		}
		records := w.daemon.Store.Dir
		later := strings.Replace(edited(t, records, w.ran.ID, func(x *Ticket) { x.Version++ }), `"title":`, `"assignee": "a later binary's", "title":`, 1)
		commitInClone(t, records, map[string]string{"tickets/" + w.ran.ID + ".json": later}, "a later binary's write")
		// The take before the pull refuses it as the merge would, with the
		// field kind's way out.
		w.refusesWith(t, "whose version on the records' branch is not a valid ticket", "the session's next `saasy ticket` command", head(t, records))
		refresh(t, w.session)
		raw, _ := os.ReadFile(w.session.Store.TicketPath(w.ran.ID))
		if string(raw) != later || !w.session.Store.InConflict(w.ran.ID) || !strings.Contains(strings.Join(w.warned, "\n"), "the records' version is no ticket this binary can read") {
			t.Fatalf("the pull: tickets/ %s, in conflict %v, warned %v", raw, w.session.Store.InConflict(w.ran.ID), w.warned)
		}
		if _, err := w.session.Resolve(ctx, w.ran.ID, "remote"); err == nil || !strings.Contains(err.Error(), "--keep remote is refused, since the local version of "+w.ran.ID+" cannot be read") {
			t.Errorf("--keep remote against a version that cannot be read: %v", err)
		}
		w.warned = nil
		if _, err := w.session.Resolve(ctx, w.ran.ID, "local"); err != nil || !strings.Contains(strings.Join(w.warned, "\n"), "--keep local leaves the version tickets/ holds as it is") {
			t.Fatalf("--keep local: %v, warned %v", err, w.warned)
		}
		w.takes(t)
		if w.daemon.Store.InConflict(w.ran.ID) {
			t.Error("the records hold a conflict after the take")
		}
	})
	t.Run("a conflicts/ file that cannot be read", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		commitInClone(t, w.session.Store.Dir, map[string]string{"conflicts/" + w.ran.ID + ".json": "anything at all\n"}, "by hand")
		if _, err := w.session.Resolve(t.Context(), w.ran.ID, "remote"); err == nil || !strings.Contains(err.Error(), "the remote version of "+w.ran.ID+" is not valid") {
			t.Errorf("--keep remote of a version that cannot be read: %v", err)
		}
		if _, err := w.session.Resolve(t.Context(), w.ran.ID, "local"); err != nil || !strings.Contains(strings.Join(w.warned, "\n"), "--keep local leaves the version tickets/ holds as it is") {
			t.Fatalf("--keep local: %v, warned %v", err, w.warned)
		}
		w.takes(t)
	})
}

// A ticket one side deleted: a ticket deleted on the records by hand and
// changed in the clone refuses the take with the clone moved away and a fresh
// one made by `saasy charter sync` as the way out, before the merge as in it:
// the take's merge, run as one whose check let it through, writes nothing of
// the session's into the records' folder and leaves their work tree clean,
// with no file under conflicts/.
func TestATicketOneSideDeletedRefusesTheTake(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	records, clone := w.daemon.Store.Dir, w.session.Store.Dir
	mine := mustCreate(t, w.daemon, Ticket{Title: "a person's"})
	refresh(t, w.session)
	if _, err := w.session.Comment(ctx, mine.ID, "the Architect's word"); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "rm", "-q", "tickets/"+mine.ID+".json")
	testutil.Git(t, records, "commit", "-q", "-m", "gone by hand")
	w.refusesWith(t, "changes tickets/"+mine.ID+".json, which the records' branch no longer holds", "saasy charter sync", "")

	if err := w.daemon.Repo.FetchBranchFrom(ctx, clone, "main", vcs.ArchitectRef); err != nil {
		t.Fatal(err)
	}
	before := head(t, records)
	_, err := w.daemon.Repo.MergeRef(ctx, vcs.ArchitectRef, "the Architect's records", vcs.ConflictFunc(w.daemon.replayTaken))
	var refused *TakeRefusedError
	if !errors.As(err, &refused) || refused.Ticket != "" || refused.Conflict != "" || !strings.Contains(err.Error(), "which the records deleted") {
		t.Errorf("the merge of a ticket the records deleted: %v", err)
	}
	if got := head(t, records); got != before || w.daemon.Store.InConflict(mine.ID) {
		t.Errorf("the records after the refused merge: at %s, want %s; in conflict %v", got, before, w.daemon.Store.InConflict(mine.ID))
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("the records' tree after the refused merge:\n%s", status)
	}
}
