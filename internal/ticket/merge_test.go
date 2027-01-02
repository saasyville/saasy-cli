package ticket

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// mergeA is a merge by the word wordA.
var mergeA = Merge{Word: wordA, Head: strings.Repeat("c", 40), Base: strings.Repeat("a", 40), Approval: "2001", Login: "mayor"}

// aboutToMerge is a ticket that stands for mergeA, and the daemon's try of it.
func aboutToMerge(t *testing.T, svc *Service) (string, MergeTry) {
	t.Helper()
	try := MergeTry{Word: MergeReady{ID: wordA, Commit: requestCommit, Round: 1}, Ask: MergeAsk{ID: wordA, Commit: requestCommit, Login: "mayor", AskedAt: askedAt}, Merge: mergeA, Said: "about to merge"}
	id := gatedPull(t, svc, requestRun, 1, func(r *RunRecord) { r.BaseCommit = mergeA.Base }).ID
	word, ask := try.Word, try.Ask
	changed(t, svc, id, func(x *Ticket) { x.MergeReady, x.MergeAsk = &word, &ask })
	return id, try
}

// The daemon's write of the merge is its last look at the records: it is made,
// with its comment, only while everything that the daemon went by stands and
// nothing pauses the project. The same merge again is held to as much and
// writes nothing.
func TestTheMergeIsWrittenOnceAndOnlyWhereTheTicketStands(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	ctx := t.Context()
	id, try := aboutToMerge(t, svc)
	own := svc.As(config.ActorSaasy, requestRun)
	got, err := own.WriteMerge(ctx, id, try)
	if err != nil || *got.Merge != mergeA {
		t.Fatalf("the write: %+v, %v", got, err)
	}
	if last := got.Comments[len(got.Comments)-1]; last.Author != config.ActorSaasy || last.Run != requestRun || len(without(last.Text, wordA, "about to merge")) != 0 {
		t.Errorf("the comment: %+v", last)
	}
	version, comments := got.Version, len(got.Comments)
	if got, err = own.WriteMerge(ctx, id, try); err != nil || got.Version != version || len(got.Comments) != comments {
		t.Errorf("the same merge again: %+v, %v", got, err)
	}

	another := mergeA
	another.Approval = "2002"
	ticketIs := func(fn func(*Ticket)) func(*testing.T, *MergeTry) {
		return func(row *testing.T, _ *MergeTry) {
			was, err := svc.Store.ReadTicket(id)
			if err != nil {
				row.Fatal(err)
			}
			changed(t, svc, id, fn)
			row.Cleanup(func() { changed(t, svc, id, func(x *Ticket) { was.Version, *x = x.Version, *was }) })
		}
	}
	recordIs := func(fn func(*RunRecord)) func(*testing.T, *MergeTry) {
		return func(t *testing.T, _ *MergeTry) {
			rec, err := svc.Store.ReadRun(requestRun)
			if err != nil {
				t.Fatal(err)
			}
			was := *rec
			rec.Gate = slices.Clone(rec.Gate)
			fn(rec)
			if err := svc.Store.WriteRun(rec); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := svc.Store.WriteRun(&was); err != nil {
					t.Error(err)
				}
			})
		}
	}
	for name, c := range map[string]struct {
		set func(*testing.T, *MergeTry)
		run string
		why string
	}{
		"another word":               {set: func(_ *testing.T, x *MergeTry) { x.Word.ID = wordB }, why: wordB},
		"another ask":                {set: func(_ *testing.T, x *MergeTry) { x.Ask.Login = "octocat" }, why: "merge_ask"},
		"another run":                {run: approvalRun(1), why: approvalRun(1)},
		"another status":             {set: ticketIs(func(x *Ticket) { x.Status = StatusBlocked }), why: StatusBlocked},
		"another round":              {set: ticketIs(func(x *Ticket) { x.Rounds = 2 }), why: "round 2"},
		"a request it does not name": {set: ticketIs(func(x *Ticket) { x.ReviewRequest = requestOn(requestCommit, 1) }), why: "does not name the request for changes rq-"},
		"a request not posted": {set: func(t *testing.T, x *MergeTry) {
			x.Word.Request = "rq-0123456789abcdef"
			word := x.Word
			ticketIs(func(x *Ticket) { x.MergeReady, x.ReviewRequest = &word, requestOn(requestCommit, 1) })(t, x)
		}, why: "is not posted"},
		"a gate that did not pass": {set: recordIs(func(r *RunRecord) { r.Gate[0].Passed = false }), why: requestRun},
		"another verified commit":  {set: recordIs(func(r *RunRecord) { r.VerifiedCommit = otherCommit }), why: requestRun},
		"another base":             {set: recordIs(func(r *RunRecord) { r.BaseCommit = otherCommit }), why: requestRun},
		"a paused project": {set: func(t *testing.T, _ *MergeTry) {
			if err := os.WriteFile(svc.Store.PausePath(), []byte("no pause that reads"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Remove(svc.Store.PausePath()); err != nil {
					t.Error(err)
				}
			})
		}, why: "paused"},
	} {
		t.Run(name, func(t *testing.T) {
			x, run := try, requestRun
			if c.set != nil {
				c.set(t, &x)
			}
			if c.run != "" {
				run = c.run
			}
			for _, m := range []Merge{mergeA, another} {
				x.Merge = m
				var moved *MovedOnError
				if _, err := svc.As(config.ActorSaasy, run).WriteMerge(ctx, id, x); !errors.As(err, &moved) || !strings.Contains(moved.Why, c.why) {
					t.Errorf("%v, want it to say %q", err, c.why)
				}
			}
			if got, err := svc.Store.ReadTicket(id); err != nil || *got.Merge != mergeA || len(got.Comments) != comments {
				t.Errorf("a write refused wrote the ticket: %+v, %v", got, err)
			}
		})
	}
	try.Merge = another
	if got, err = own.WriteMerge(ctx, id, try); err != nil || *got.Merge != another || len(got.Comments) != comments+1 {
		t.Errorf("another merge: %+v, %v", got, err)
	}
}

// The merge is read back as it was written, and each part of another form is
// refused by the schema and by Validate.
func TestTheMergeIsHeldToItsForm(t *testing.T) {
	t.Parallel()
	whole := validTicket()
	whole.Merge = &mergeA
	if back, err := ValidateTicketJSON(encoded(t, whole)); err != nil || *back.Merge != mergeA {
		t.Fatalf("read back as %+v, %v", back, err)
	}
	for name, fn := range map[string]func(*Merge){
		"no word's ID":         func(m *Merge) { m.Word = "rq-0123456789abcdef" },
		"a head of no commit":  func(m *Merge) { m.Head = "main" },
		"a base of no commit":  func(m *Merge) { m.Base = "" },
		"no approval":          func(m *Merge) { m.Approval = "" },
		"an approval of a bot": func(m *Merge) { m.Login = "saasy[bot]" },
	} {
		m := mergeA
		fn(&m)
		x := validTicket()
		x.Merge = &m
		if err := x.Validate(); err == nil {
			t.Errorf("%s: valid", name)
		}
		if _, err := ValidateTicketJSON(encoded(t, x)); err == nil || !strings.HasPrefix(err.Error(), "schema: ") {
			t.Errorf("%s: read with %v; want the schema to refuse it", name, err)
		}
	}
}

// `saasy ticket get` shows the merge as one that saasy was about to ask for,
// at any status, and why the word waits at in_review alone.
func TestTicketGetShowsTheMergeAndAWaitAtInReviewAlone(t *testing.T) {
	t.Parallel()
	for _, status := range StatusesFor(TypeTask) {
		var shown strings.Builder
		printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: status, Merge: &mergeA,
			MergeReady: &MergeReady{ID: wordA, Commit: requestCommit, Round: 1, Request: "rq-0123456789abcdef"}, MergeAsk: &MergeAsk{ID: wordA, Commit: requestCommit, Title: "Add the page", Waits: WaitMainMoved}}, nil, nil)
		if lacks := without(shown.String(), "  merge     saasy was about to ask for a squash of "+mergeA.Head, "main at "+mergeA.Base, wordA, "mayor's approval, review 2001", "rq-0123456789abcdef", "Add the page"); len(lacks) != 0 {
			t.Errorf("at %s: %q is not shown\n%s", status, lacks, shown.String())
		}
		if waits, yet := strings.Contains(shown.String(), string(WaitMainMoved)), strings.Contains(shown.String(), "review yet"); waits != (status == StatusInReview) || yet != waits {
			t.Errorf("at %s: the wait shown %v, the ask said to come yet %v", status, waits, yet)
		}
	}
	var shown strings.Builder
	printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusDone, Merge: &mergeA}, nil, nil)
	if lacks := without(shown.String(), "about to ask for a squash"); len(lacks) != 0 {
		t.Errorf("a merge with no word left:\n%s", shown.String())
	}
}
