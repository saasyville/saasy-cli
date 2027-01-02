//go:build integration

package ticket

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy ticket ready-to-merge` from the Architect's session writes the word
// into the session's records clone alone, and --take-back takes it away there.
// Under --json each prints one object.
func TestReadyToMergeFromTheSessionWritesItsClone(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	const id = "ex-e200001"
	sessionRecords(t, p, map[string]func(*Ticket){id: func(x *Ticket) {
		x.Status, x.Rounds = StatusInReview, 2
		x.Comments = []Comment{{Author: config.ActorSaasy, At: askedAt, Text: "Run opened its pull request.", Run: thisRun}}
	}})
	records, verified := p.Records("p"), strings.Repeat("c", 40)
	rec := &RunRecord{RunID: thisRun, SchemaVersion: SchemaVersion, Project: "p", Ticket: id, RunEntry: claude, Attempt: AttemptFirst, StartedAt: askedAt, Machine: "host-a",
		BuilderPart: BuilderPart{Builder: "api", Gate: []GateResult{{Check: "test", Passed: true}}, VerifiedCommit: verified, PRURL: "https://github.com/org/api/pull/7"}}
	if err := (Store{Dir: records}).WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "the run")
	before := head(t, records)
	clone := Store{Dir: p.ArchitectRecords("p")}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	// printed is the one object a command prints under --json.
	printed := func(args ...string) map[string]any {
		t.Helper()
		out, _, err := command(t, true, append([]string{"ticket", "ready-to-merge", id}, args...)...)
		var object map[string]any
		if err != nil || json.Unmarshal([]byte(out), &object) != nil {
			t.Fatalf("ready-to-merge %q from the session: %v\n%s", args, err, out)
		}
		return object
	}

	said := printed()
	held, err := clone.ReadTicket(id)
	if err != nil || held.MergeReady == nil || *held.MergeReady != (MergeReady{ID: held.MergeReady.ID, Commit: verified, Round: 2}) {
		t.Fatalf("the clone's ticket: %+v, %v", held, err)
	}
	word := held.MergeReady.ID
	if want := (map[string]any{"ticket": id, "ready": word, "commit": verified, "round": 2.0}); !reflect.DeepEqual(said, want) {
		t.Errorf("printed %v, want %v", said, want)
	}
	if back, want := printed("--take-back"), (map[string]any{"ticket": id, "ready": word}); !reflect.DeepEqual(back, want) {
		t.Errorf("--take-back printed %v, want %v", back, want)
	}
	if held, err := clone.ReadTicket(id); err != nil || held.MergeReady != nil {
		t.Errorf("the clone's ticket after --take-back: %+v, %v", held, err)
	}
	for _, c := range []struct{ args, facts []string }{
		{nil, []string{id, wordIDLead, "cccccccccc", "round 2", "approver", "on the ticket", "in its log alone", "saasy ticket get"}},
		{[]string{"--take-back"}, []string{id, wordIDLead, "taken back"}},
	} {
		out, _, err := command(t, false, append([]string{"ticket", "ready-to-merge", id}, c.args...)...)
		if lacks := without(out, c.facts...); err != nil || len(lacks) != 0 {
			t.Errorf("ready-to-merge %q printed %v\n%s\nit lacks %q", c.args, err, out, lacks)
		}
	}
	if head(t, records) != before {
		t.Error("the machine's records moved")
	}
}

// The take passes the session's word, a new one in its place, and one taken
// back, beside the daemon's ask of the word before, which the session's change
// leaves as it is. It refuses the session's own change of merge_ask and of
// merge, set, changed, or taken away, and says whose it is. A word that
// crosses with a request for changes filed on the machine is taken beside it,
// and is told from one that has seen the request.
func TestTheTakePassesTheWordAndRefusesAChangeOfTheAsk(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx, id, clone := t.Context(), w.ran.ID, w.session.Store.Dir
	path := "tickets/" + id + ".json"
	own := w.daemon.As(config.ActorSaasy, thisRun)
	rec := claimRecord(own, thisRun, w.ran)
	rec.BaseCommit, rec.VerifiedCommit, rec.PRURL, rec.Gate = strings.Repeat("d", 40), strings.Repeat("c", 40), "https://github.com/o/api/pull/7", []GateResult{{Check: "test", Passed: true}}
	if _, err := own.Transition(ctx, id, []string{StatusClaimed}, StatusInReview, "Run opened its pull request.", rec); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	taken := func(word string, ask *MergeAsk) {
		t.Helper()
		w.takes(t)
		got, err := w.daemon.Store.ReadTicket(id)
		if err != nil || (got.MergeReady == nil) != (word == "") || word != "" && got.MergeReady.ID != word || !sameAsk(got.MergeAsk, ask) {
			t.Fatalf("the records after the take: %+v asked by %+v, %v; want the word %q asked by %+v", got.MergeReady, got.MergeAsk, err, word, ask)
		}
	}
	say := func() MergeReady {
		t.Helper()
		said, err := w.session.SayReadyToMerge(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return *said.MergeReady
	}
	refused := func(name, want string, change func(*Ticket)) {
		t.Helper()
		refresh(t, w.session)
		commitInClone(t, clone, map[string]string{path: edited(t, clone, id, change)}, name)
		w.refuses(t, want)
		_, field, _ := strings.Cut(want, "the ticket's ")
		field, _, _ = strings.Cut(field, " ")
		if _, err := w.daemon.TakeFrom(ctx, clone); err == nil || !strings.Contains(err.Error(), field+" is the daemon's record") {
			t.Errorf("%s: the refusal does not say whose %s is: %v", name, field, err)
		}
		testutil.Git(t, clone, "reset", "-q", "--hard", "HEAD~1")
	}

	first := say()
	taken(first.ID, nil)
	ask := &MergeAsk{ID: first.ID, Commit: first.Commit, Login: "mayor", AskedAt: askedAt}
	refused("set by hand", "which sets the ticket's merge_ask to ", func(x *Ticket) { x.MergeAsk = ask })

	// The daemon asks by the first word while the session says another.
	second := say()
	if _, err := own.WriteMergeAsk(ctx, id, first, nil, *ask, "asked"); err != nil {
		t.Fatal(err)
	}
	taken(second.ID, ask)
	refused("changed by hand", "which changes the ticket's merge_ask from ", func(x *Ticket) { x.MergeAsk.ID = second.ID })
	refused("taken away by hand", "which takes the ticket's merge_ask ", func(x *Ticket) { x.MergeAsk = nil })

	merge := Merge{Word: second.ID, Head: second.Commit, Base: strings.Repeat("d", 40), Approval: "3001", Login: "mayor"}
	refused("a merge set by hand", "which sets the ticket's merge to ", func(x *Ticket) { x.Merge = &merge })
	if _, err := own.WriteMerge(ctx, id, MergeTry{Word: second, Ask: *ask, Merge: merge, Clone: clone, Said: "merges"}); err != nil {
		t.Fatal(err)
	}
	refused("a merge changed by hand", "which changes the ticket's merge from ", func(x *Ticket) { x.Merge.Base = strings.Repeat("e", 40) })
	refused("a merge taken away by hand", "which takes the ticket's merge ", func(x *Ticket) { x.Merge = nil })

	refresh(t, w.session)
	if _, word, err := w.session.TakeBackReadyToMerge(ctx, id); err != nil || word != second.ID {
		t.Fatalf("took back %q, %v", word, err)
	}
	taken("", ask)

	filed, err := w.daemon.FileRequest(ctx, id, "Rename it.")
	if err != nil {
		t.Fatal(err)
	}
	crossed := say()
	taken(crossed.ID, ask)
	if got, err := w.daemon.Store.ReadTicket(id); err != nil || got.UnseenRequest() == "" || got.UnseenRequest() != filed.ReviewRequest.ID {
		t.Errorf("a word that crossed with the request %s: %+v beside %+v, %v", filed.ReviewRequest.ID, got.MergeReady, got.ReviewRequest, err)
	}
}
