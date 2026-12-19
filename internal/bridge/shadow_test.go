package bridge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A shadow's broker, web shadowing api's ticket, checks and caps each filing,
// comment, and acknowledgement as a real run's, answers it with what it would
// have given, a fresh ID for a filing, and keeps it, the tool and its
// arguments cut to their bound, in the run's filings file, at most
// ticket.MaxFilings; nothing reaches the board. A refused call is not kept,
// and a filing that names a shadow is refused, as the bridge never sets one.
func TestTheBridgeInShadowMode(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"]
	b.Run.Builder, b.Shadow, b.Caps.Tasks, b.Caps.Notes = "web", true, 1, 100
	webs, err := b.Service.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "a note to web"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", ticket.MaxFilingArgs+10)
	var filed Filed
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"api","title":"a task","body":"`+long+`"}`)), &filed)
	if !ticket.ValidID(filed.ID) || filed.Status != ticket.StatusBacklog || filed.Run != testRunID {
		t.Errorf("the filing's answer: %+v", filed.Ticket)
	}
	var commented, acked ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own.ID+`","text":"the shadow's summary"}`)), &commented)
	result(t, b.Handle(t.Context(), call(ToolNoteAck, `{"id":"`+webs.ID+`"}`)), &acked)
	if commented.Comments[len(commented.Comments)-1].Text != "the shadow's summary" || acked.Status != ticket.StatusAcked {
		t.Errorf("the comment's answer %+v, the acknowledgement's %+v", commented.Comments, acked.Status)
	}
	var sent Filed
	result(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"chief","title":"a note"}`)), &sent)
	result(t, b.Handle(t.Context(), call(ToolRequestAccess, `{"command":"make x","denial":"refused","purpose":"build","rule":"Bash(make x)"}`)), &sent)
	for name, c := range map[string]Call{
		"a second task, past the cap":   call(ToolTicketCreate, `{"type":"task","to":"api","title":"another"}`),
		"an unregistered addressee":     call(ToolNoteSend, `{"to":"nobody","title":"a note"}`),
		"a note of api's":               call(ToolNoteAck, `{"id":"`+tk["note"].ID+`"}`),
		"a filing that names a shadow":  call(ToolTicketCreate, `{"type":"task","to":"api","title":"t","shadow":"web"}`),
		"a comment on another's ticket": call(ToolTicketComment, `{"id":"`+tk["note"].ID+`","text":"x"}`),
	} {
		if a := b.Handle(t.Context(), c); a.Error == "" {
			t.Errorf("%s was answered: %s", name, a.Result)
		}
	}
	kept, err := ReadFilings(filepath.Dir(b.Folders.Dir))
	tools := []string{}
	for _, f := range kept {
		tools = append(tools, f.Tool)
	}
	if err != nil || strings.Join(tools, " ") != "ticket_create ticket_comment note_ack note_send request_access" || len([]rune(kept[0].Args)) != ticket.MaxFilingArgs+3 {
		t.Errorf("the filings kept: %q, %v", tools, err)
	}
	after, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if got, _ := b.Service.Store.ReadTicket(own.ID); err != nil || len(after) != len(before) || len(got.Comments) != len(own.Comments) {
		t.Errorf("the board moved: %d tickets, was %d; the ticket's comments %d", len(after), len(before), len(got.Comments))
	}
	for len(kept) < ticket.MaxFilings {
		if err := b.Folders.keepFiling(ticket.RunFiling{Tool: ToolNoteSend, Args: "{}"}); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, ticket.RunFiling{})
	}
	refusal(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"chief","title":"one too many"}`)), "as many as its record holds")
}

// A shadow keeps 50 calls, the 51st refused, each one's arguments whole up to
// 4,000 characters and cut there past it.
func TestAShadowKeepsFiftyCallsTheirArgumentsCutAtFourThousand(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"].ID
	b.Run.Builder, b.Shadow = "web", true
	args := func(n int) string { return `{"id":"` + own + `","text":"` + strings.Repeat("é", n) + `"}` }
	frame := utf8.RuneCountInString(args(0))
	whole, cut := args(4000-frame), args(4001-frame)
	if utf8.RuneCountInString(whole) != 4000 || utf8.RuneCountInString(cut) != 4001 {
		t.Fatalf("fixture: the arguments are %d and %d characters", utf8.RuneCountInString(whole), utf8.RuneCountInString(cut))
	}
	result(t, b.Handle(t.Context(), call(ToolTicketComment, whole)), new(ticket.Ticket))
	result(t, b.Handle(t.Context(), call(ToolTicketComment, cut)), new(ticket.Ticket))
	for i := 3; i <= 50; i++ {
		result(t, b.Handle(t.Context(), call(ToolTicketComment, args(1))), new(ticket.Ticket))
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketComment, args(1))), "has kept 50 filings")
	kept, err := ReadFilings(filepath.Dir(b.Folders.Dir))
	if err != nil || len(kept) != 50 {
		t.Fatalf("%d calls kept (%v)", len(kept), err)
	}
	if kept[0].Args != whole {
		t.Errorf("arguments of 4,000 characters were cut: %d characters kept", utf8.RuneCountInString(kept[0].Args))
	}
	if want := string([]rune(cut)[:4000]) + "..."; kept[1].Args != want {
		t.Errorf("arguments of 4,001 characters are kept as %d characters", utf8.RuneCountInString(kept[1].Args))
	}
}

// A shadow's comment on a ticket in conflict is taken, as the code gives it:
// its answer keeps the ticket's version as it was, and the board, the ticket's
// file and its conflict's, is untouched.
func TestAShadowsCommentOnATicketInConflictIsTaken(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"]
	b.Run.Builder, b.Shadow = "web", true
	file, conflict := b.Service.Store.TicketPath(own.ID), b.Service.Store.ConflictPath(own.ID)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Service.Store.KeepConflict(own.ID, raw); err != nil {
		t.Fatal(err)
	}
	var got ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own.ID+`","text":"a shadow's word on a ticket in conflict"}`)), &got)
	if e, err := b.Service.Index.Get("town", own.ID); err != nil || !e.Conflict {
		t.Fatalf("the ticket was not in conflict as the call was answered: %v", err)
	}
	if got.Version != own.Version || len(got.Comments) != 1 || got.Comments[0].Text != "a shadow's word on a ticket in conflict" {
		t.Errorf("the comment's answer: version %d, was %d; comments %+v", got.Version, own.Version, got.Comments)
	}
	after, _ := os.ReadFile(file)
	kept, _ := os.ReadFile(conflict)
	if string(after) != string(raw) || string(kept) != string(raw) {
		t.Errorf("the board moved: the ticket's file\n%s\nits conflict's\n%s", after, kept)
	}
	if filings, err := ReadFilings(filepath.Dir(b.Folders.Dir)); err != nil || len(filings) != 1 || filings[0].Tool != ToolTicketComment {
		t.Errorf("the shadow's record of the comment: %+v, %v", filings, err)
	}
}

// In shadow mode the run's own ticket, in ticket_get's answer, in a search's,
// and in a comment's, holds the comments written before the shadowed real run
// started and none after; a real run's broker shows it whole.
func TestAShadowReadsItsTicketAsItsRealRunFirstDid(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"]
	for _, text := range []string{"a person's word before the real run", "the real run's summary"} {
		if _, err := b.Service.Comment(t.Context(), own.ID, text); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := b.Service.Store.ReadTicket(own.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := len(whole.Comments)
	shown := func() []int {
		var read, commented ticket.Ticket
		var found []ticket.Entry
		result(t, b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+own.ID+`"}`)), &read)
		result(t, b.Handle(t.Context(), call(ToolTicketSearch, `{"text":"api's ticket"}`)), &found)
		result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own.ID+`","text":"another"}`)), &commented)
		if len(found) != 1 {
			t.Fatalf("the search found %d", len(found))
		}
		return []int{len(read.Comments), len(found[0].Ticket.Comments), len(commented.Comments)}
	}
	if got := shown(); got[0] != n || got[1] != n || got[2] != n+1 {
		t.Errorf("a real run's broker shows %v comments, want the %d written", got, n)
	}
	b.Run.Builder, b.Shadow, b.SeenBefore = "web", true, whole.Comments[n-1].At
	if got := shown(); got[0] != n-1 || got[1] != n-1 || got[2] != n {
		t.Errorf("a shadow's broker shows %v comments, want the %d before its real run's start", got, n-1)
	}
}

// A shadow's broker shows its own answers after the comments from before its
// real run's start, in every answer that holds the run's ticket, and nowhere
// else: a real run's broker given the same answers shows none, and neither
// reaches the ticket.
func TestAShadowIsShownItsAnswersBesideItsTicketsComments(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"]
	if _, err := b.Service.Comment(t.Context(), own.ID, "a person's word before the real run"); err != nil {
		t.Fatal(err)
	}
	whole, err := b.Service.Store.ReadTicket(own.ID)
	if err != nil {
		t.Fatal(err)
	}
	answer := ticket.Comment{Author: "architect", At: whole.Comments[len(whole.Comments)-1].At.Add(time.Hour), Text: "the shadow's answer"}
	texts := func(tool, args string) []string {
		var read ticket.Ticket
		result(t, b.Handle(t.Context(), call(tool, args)), &read)
		var said []string
		for _, c := range read.Comments {
			said = append(said, c.Text)
		}
		return said
	}
	b.Answers = []ticket.Comment{answer}
	if got := texts(ToolTicketGet, `{"id":"`+own.ID+`"}`); slices.Contains(got, answer.Text) {
		t.Errorf("a real run's broker shows a shadow's answer: %q", got)
	}
	b.Run.Builder, b.Shadow, b.SeenBefore = "web", true, answer.At
	got := texts(ToolTicketGet, `{"id":"`+own.ID+`"}`)
	if len(got) != len(whole.Comments)+1 || got[len(got)-1] != answer.Text {
		t.Errorf("a shadow's broker shows %q", got)
	}
	if commented := texts(ToolTicketComment, `{"id":"`+own.ID+`","text":"another"}`); len(commented) != len(got)+1 || commented[len(got)-1] != answer.Text {
		t.Errorf("a shadow's comment's answer shows %q", commented)
	}
	if after, err := b.Service.Store.ReadTicket(own.ID); err != nil || len(after.Comments) != len(whole.Comments) {
		t.Errorf("the answer reached the ticket: %+v, %v", after, err)
	}
}

// A call whose arguments name one key twice, in any object of them, is
// refused before anything is checked or written, for a real run and a shadow
// alike: a secret in the first copy, written with escapes, is what the search
// and the decode, which read the last, would miss, and what a shadow's record
// would keep.
func TestACallNamingAKeyTwiceIsRefused(t *testing.T) {
	// The secret with its first letter a JSON escape, which the arguments as
	// sent do not hold as written.
	bs := string(rune(92))
	escaped := bs + "u00733cret"
	for _, shadow := range []bool{false, true} {
		b, tk := fixture(t)
		own := tk["own"]
		b.Shadow, b.Withheld = shadow, func(args []byte) string {
			if strings.Contains(string(args), "s3cret") {
				return "the login token"
			}
			return ""
		}
		for name, args := range map[string]string{
			"the text twice, its secret in escapes": `{"id":"` + own.ID + `","text":"` + escaped + `","text":"clean"}`,
			"a key in its escapes":                  `{"id":"` + own.ID + `","t` + bs + `u0065xt":"` + escaped + `","text":"clean"}`,
			"in an object inside":                   `{"id":"` + own.ID + `","text":"clean","x":[{"a":1,"a":2}]}`, "the empty key, twice": `{"":1,"":2}`,
		} {
			refusal(t, b.Handle(t.Context(), call(ToolTicketComment, args)), "twice in one object, and nothing was written")
			t.Log(shadow, name)
		}
		got, err := b.Service.Store.ReadTicket(own.ID)
		kept, kerr := ReadFilings(filepath.Dir(b.Folders.Dir))
		if err != nil || kerr != nil || len(got.Comments) != len(own.Comments) || len(kept) != 0 {
			t.Errorf("shadow %v: %d comments, was %d; %d kept (%v, %v)", shadow, len(got.Comments), len(own.Comments), len(kept), err, kerr)
		}
	}
}

// A shadow's comment on its own ticket is kept whole in the run's summary
// file, by its place among the filings and the filing kept there, the last
// one replacing an earlier; a comment on another ticket leaves it as it was,
// and one refused at the filings' count replaces it with the refusal.
func TestAShadowKeepsItsLastCommentOnItsTicketWhole(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"].ID
	b.Run.Builder, b.Shadow = "web", true
	webs, err := b.Service.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "a note to web"})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a word ", 1500)
	for _, args := range []string{`{"id":"` + own + `","text":"first"}`, `{"id":"` + own + `","text":"` + long + `"}`, `{"id":"` + webs.ID + `","text":"another's"}`} {
		result(t, b.Handle(t.Context(), call(ToolTicketComment, args)), new(ticket.Ticket))
	}
	kept, _ := ReadFilings(filepath.Dir(b.Folders.Dir))
	if got, err := ReadSummary(filepath.Dir(b.Folders.Dir)); err != nil || got == nil || got.Text != long || got.Filing != 1 || !got.Of(kept) {
		t.Errorf("the summary kept: %+v, %v; want the second comment whole, at its place", got, err)
	}
	for ; len(kept) < ticket.MaxFilings; kept = append(kept, ticket.RunFiling{}) {
		if err := b.Folders.keepFiling(ticket.RunFiling{Tool: ToolNoteSend, Args: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own+`","text":"one too many"}`)), "as many as its record holds")
	if got, err := ReadSummary(filepath.Dir(b.Folders.Dir)); err != nil || got == nil || !got.Refused || got.Text != "" {
		t.Errorf("the summary after a comment refused at the count: refused %v, %v; want the refusal", got != nil && got.Refused, err)
	}
}

// A shadow's comment on its own ticket whose summary cannot be written, the
// bridge's folder closed to writes, is refused, and neither the summary file
// nor the filings file changes.
func TestAShadowsCommentWhoseSummaryCannotBeWrittenIsRefused(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"].ID
	b.Run.Builder, b.Shadow = "web", true
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own+`","text":"first"}`)), new(ticket.Ticket))
	read := func() (got []string) {
		for _, name := range []string{SummaryFile, FilingsFile} {
			raw, _ := os.ReadFile(filepath.Join(b.Folders.Dir, name))
			got = append(got, string(raw))
		}
		return got
	}
	before := read()
	if err := os.Chmod(b.Folders.Dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(b.Folders.Dir, 0o700) })
	refusal(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own+`","text":"second"}`)), "the comment could not be kept on the shadow run's record, so nothing was done")
	if after := read(); before[0] == "" || before[1] == "" || after[0] != before[0] || after[1] != before[1] {
		t.Errorf("the files before the refusal %q, after it %q", before, after)
	}
}
