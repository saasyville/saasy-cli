package daemon

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
)

// `saasy serve status` in the Architect's session, to which the file of the
// daemon's holds is closed: what that file tells is said there from the status
// note, each cause in words made here from its kind.

// What serve status says of the note in its own words.
const (
	statusCommand   = "saasy serve status"
	sayStateAlone   = "the daemon's state and its time"
	sayPartsClosed  = "what tells them on this machine is closed to the Architect's session"
	sayHoldsClosed  = "the file that this machine's daemon writes them to is closed to the Architect's session"
	sayHoldsInNote  = sayHoldsClosed + "; status_note has by kind what is known of them"
	sayHoldsNotSaid = sayHoldsClosed + "; the status note gives the daemon's state alone"
	sayStartsWait   = "no run starts while after-hours work goes on this machine, since "
	sayTroubleHold  = "the server was down, overloaded, or cut its answers short: the hold lifts by itself, and each such failure after it makes the next longer"
	sayEndNotKnown  = "when it ends is not known"
)

// notePart is a part of what the note tells.
type notePart int

const (
	partHolds notePart = iota
	partPassedOver
	partProblems
	partRuns
	partStartsWait
)

var (
	allParts  = []notePart{partHolds, partPassedOver, partProblems, partRuns, partStartsWait}
	partWords = map[notePart]string{
		partHolds:      "the holds",
		partPassedOver: "the Builders passed over",
		partProblems:   "the project's problems",
		partRuns:       "the runs",
		partStartsWait: "whether starts wait for after-hours work",
	}
)

// holdKinds are the kinds of a hold whose end this saasy can tell.
var holdKinds = []string{HoldTrouble, HoldWindow, HoldRefused, HoldRefusedLogin, HoldPlanLimit}

type StatusNote struct {
	entries.Source
	// Work is null where the note says the daemon's state alone, or there is
	// none that reads.
	Work *entries.Work `json:"work"`
}

// serveStatusByNote is serveStatus for the Architect's session: what the holds'
// file tells comes from the note in s, or is not known, and that file is not
// opened.
func serveStatusByNote(ctx context.Context, st LeaseStatus, s entries.Store, p config.Paths, project, machine string, now time.Time) ServeStatus {
	read := entries.Read(ctx, s, now, func(machine string, pid int) entries.NotNow {
		if st.Unknown {
			return entries.NotNowNoLease
		}
		return entries.NotNow(st.notHeldBy(machine, pid))
	})
	note, full := &StatusNote{Source: *read.Source()}, statusBesideHolds(st, p, project, machine, now)
	full.StatusNote = note
	switch {
	case read.Note == nil:
		full.HoldsUnread = sayHoldsClosed
	case read.Note.Work == nil:
		full.HoldsUnread = sayHoldsNotSaid
	default:
		full.HoldsUnread = sayHoldsInNote
		work := *read.Note.Work
		if note.Now {
			work.Holds = slices.DeleteFunc(slices.Clone(work.Holds), func(h entries.Hold) bool {
				return slices.Contains(holdKinds, string(h.Kind)) && len((HoldsWritten{Holds: []Hold{holdOfNote(h)}}).InForce(now)) == 0
			})
		}
		note.Work = &work
	}
	return full
}

// holdOfNote is the hold h as the words of a hold are made from it.
func holdOfNote(h entries.Hold) Hold {
	account := h.Account
	if h.AccountNotNamed {
		account = noAccount(h.Server)
	}
	return Hold{Server: h.Server, Account: account, Kind: string(h.Kind), Cause: string(h.Cause), Until: h.Until, RefusedAt: h.RefusedAt, Since: h.Since, TriesEnd: h.TriesEnd}
}

func partsHad(work *entries.Work) []notePart {
	lacks := map[notePart]bool{partHolds: work.Holds == nil, partPassedOver: work.PassedOver == nil, partProblems: work.Problems == nil, partRuns: work.Runs == nil}
	return slices.DeleteFunc(slices.Clone(allParts), func(part notePart) bool { return lacks[part] })
}

func named(parts ...notePart) string {
	said := ""
	for i, part := range parts {
		switch {
		case i == 0:
		case i == len(parts)-1:
			said += ", and "
		default:
			said += ", "
		}
		said += partWords[part]
	}
	return said
}

// printNote is what the note tells, for a person: a line on the note itself, which
// names what comes from it, and then its parts, each marked as past where the note
// does not count as now, and said as not known where the note does not have it.
func printNote(w io.Writer, c cli.Palette, note *StatusNote) {
	from := sayStateAlone
	if note.Work != nil {
		from = named(partsHad(note.Work)...)
	}
	fmt.Fprintf(w, "%s %s\n", c.Dim("note"), note.Said(from, statusCommand))
	mark := func(now, past string, style func(string) string) string {
		if note.Now {
			return style(now)
		}
		return c.Dim(past)
	}
	notKnown := func(what, why string) { fmt.Fprintf(w, "%s %s: %s\n", c.Red("unknown"), what, why) }

	work := note.Work
	switch {
	case note.UnreadKind != "":
		notKnown(named(allParts...), sayPartsClosed)
		return
	case work == nil:
		notKnown(named(allParts...), entries.StateAlone.Words())
		return
	}
	if work.Holds == nil {
		notKnown(named(partHolds), work.HoldsNotKnown.Words())
	}
	if work.PassedOver == nil {
		notKnown(named(partPassedOver), work.PassedOverNotKnown.Words())
	}
	if work.Problems == nil {
		notKnown(named(partProblems), entries.WhyNot("").Words())
	}
	printHolds(w, c, holdsOfNote(note))
	if work.AfterHours.Wait {
		fmt.Fprintf(w, "%s %s%s\n", mark("waiting", "was waiting", c.Yellow), sayStartsWait, inUTC(work.AfterHours.Since))
	}
	if work.Runs == nil {
		notKnown(named(partRuns), work.RunsNotKnown.Words())
	}
	for _, r := range work.Runs {
		going := mark("running", "was running", c.Green)
		if r.Goes != entries.Yes {
			going = mark("may be running", "may have been running", c.Yellow)
		}
		fmt.Fprintf(w, "%s %s\n", going, r.Said(c))
	}
	if work.RunsMayLack != "" {
		notKnown("whether another run goes", work.RunsMayLack.Words())
	}
}

// holdsOfNote is what the holds' file would tell, from the note, to print: each
// cause in words made from its kind, and every text of the note written out.
func holdsOfNote(note *StatusNote) ServeStatus {
	st := ServeStatus{HoldsInForce: note.Now, byNote: true}
	for _, h := range note.Work.Holds {
		hold := holdOfNote(h)
		hold.Reason = holdWords(&hold)
		hold.Server, hold.Account, hold.Kind = cli.WrittenOut(hold.Server), cli.WrittenOut(hold.Account), cli.WrittenOut(hold.Kind)
		st.Holds = append(st.Holds, hold)
	}
	for _, p := range note.Work.PassedOver {
		st.PassedOver = append(st.PassedOver, passedOfNote(p, note.Work.Holds))
	}
	for _, p := range note.Work.Problems {
		st.Problems = append(st.Problems, Problem{Kind: cli.WrittenOut(string(p.Kind)), Said: cli.WrittenOut(problemWords(string(p.Kind))), Since: p.Since})
	}
	return st
}

func holdWords(h *Hold) string {
	if h.Kind == HoldTrouble {
		return sayTroubleHold
	}
	return reason{account: accountKey(h.Server, h.Account), kind: holdWait(h), hold: h}.words("", startTurn)
}

// timesOf are the times of a hold of a kind that this saasy does not know, by
// the names that the note gives them.
func timesOf(h Hold) string {
	said := ""
	for _, t := range []struct {
		name string
		at   time.Time
	}{{"since", h.Since}, {"refused_at", h.RefusedAt}, {"until", h.Until}, {"tries_end", h.TriesEnd}} {
		if !t.at.IsZero() {
			said += t.name + " " + inUTC(t.at) + ", "
		}
	}
	return said + sayEndNotKnown
}

// passedOfNote is p with what would have started and the words of its kind,
// which name the times of the hold among holds that keeps its account back.
func passedOfNote(p entries.PassedOver, holds []entries.Hold) PassedOver {
	server, name, _ := strings.Cut(p.Account, ".")
	r := reason{account: accountKey(server, name), kind: string(p.Kind)}
	for _, h := range holds {
		hold := holdOfNote(h)
		if h.Server == server && (h.Account == name || h.AccountNotNamed) && holdWait(&hold) == r.kind {
			r.hold = &hold
			break
		}
	}
	id := ""
	passed := PassedOver{Builder: textOf(p.Builder), Account: cli.WrittenOut(p.Account), Kind: cli.WrittenOut(r.kind), Since: p.Since}
	for i, t := range p.Tickets {
		if i == 0 {
			id = t
		}
		passed.Tickets = append(passed.Tickets, cli.WrittenOut(t))
	}
	passed.Reason = "for " + startSaid(p.Start) + ": " + r.words(id, string(p.Start))
	return passed
}

// startSaid is what would have started, by its name where this saasy does not
// know it.
func startSaid(start entries.StartKind) string {
	said := map[entries.StartKind]string{startTurn: "a run at its turn", startGateAgain: "the gate-again it is owed", startShadow: "its shadow"}[start]
	return cmp.Or(said, "a start of kind "+string(start))
}

// printDaemonSays is what the daemon wrote for serve status: from the note in
// the Architect's session, and from the file of its holds anywhere else.
func printDaemonSays(w io.Writer, c cli.Palette, full ServeStatus) {
	if full.StatusNote == nil {
		printHolds(w, c, full)
		return
	}
	printNote(w, c, full.StatusNote)
}
