package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const (
	testRunID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	testToken = "run-token-9f2c1d"
)

// newService is a project with two Builders, api and web, over a records
// folder with no git.
func newService(t *testing.T) *ticket.Service {
	t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	base := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	tick := 0
	svc := &ticket.Service{
		Project: "town", Prefix: "sv",
		Store: ticket.Store{Dir: filepath.Join(t.TempDir(), "records")},
		Index: ix,
		Actor: "mayor", Machine: "m1",
		Builders: []string{"api", "web"},
		Now:      func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) },
	}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	return svc
}

// fixture is a broker for Builder api working one ticket, with the Chief's
// own tickets around it: api's ticket, a task of web's, and a note to api.
func fixture(t *testing.T) (*Broker, map[string]*ticket.Ticket) {
	t.Helper()
	svc := newService(t)
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	tickets := map[string]*ticket.Ticket{}
	for name, tk := range map[string]ticket.Ticket{
		"own":  {To: "api", Title: "api's ticket", Body: "add the endpoint"},
		"webs": {To: "web", Title: "web's ticket", Body: "style the page"},
		"note": {To: "api", Type: ticket.TypeNote, Title: "a note to api", Body: "read me"},
	} {
		created, err := svc.Create(t.Context(), tk)
		if err != nil {
			t.Fatal(err)
		}
		tickets[name] = created
	}
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A broker writes as the Builder through a service of its own.
	run := newService(t)
	run.Store = svc.Store
	run.Index = svc.Index
	b := New(Run{Project: "town", Builder: "api", Ticket: tickets["own"].ID, RunID: testRunID, Token: testToken}, folders, run)
	return b, tickets
}

func call(tool string, args string) Call {
	c := Call{ID: NewCallID(), Tool: tool, Args: json.RawMessage(args)}
	c.Sign(testToken)
	return c
}

// result decodes an answer that must have succeeded into v.
func result(t *testing.T, a Answer, v any) {
	t.Helper()
	if a.Error != "" {
		t.Fatalf("want a result, got the refusal %q", a.Error)
	}
	if err := json.Unmarshal(a.Result, v); err != nil {
		t.Fatalf("decoding %s: %v", a.Result, err)
	}
}

func refusal(t *testing.T, a Answer, want string) {
	t.Helper()
	if a.Error == "" || !strings.Contains(a.Error, want) {
		t.Errorf("want a refusal naming %q, got error %q, result %s", want, a.Error, a.Result)
	}
}

// A run whose ticket a person addresses to another Builder while it goes still
// comments on that ticket, its summary among them, and on no other of that
// Builder's; and the ticket stays addressed as the person left it.
func TestARunCommentsOnItsTicketAfterItIsAddressedToAnotherBuilder(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"].ID
	if _, err := b.Service.Update(t.Context(), own, "to web", func(x *ticket.Ticket) error {
		x.To = "web"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var got ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own+`","text":"the run's summary"}`)), &got)
	if n := len(got.Comments); got.To != "web" || n == 0 || got.Comments[n-1].Text != "the run's summary" || got.Comments[n-1].Author != ticket.BuilderAuthor("api") {
		t.Errorf("the run's comment on its own ticket: to %s, %+v", got.To, got.Comments)
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["webs"].ID+`","text":"x"}`)), "is web's ticket; a Builder may comment on only tickets addressed to it")
}

// A call with a missing or unknown token is refused before any store access.
func TestBrokerRefusesABadTokenBeforeTheStore(t *testing.T) {
	b, tk := fixture(t)
	b.Service = nil // any store access would panic
	args := json.RawMessage(`{"id":"` + tk["own"].ID + `"}`)
	wrong := Call{ID: NewCallID(), Tool: ToolTicketGet, Args: args}
	wrong.Sign("run-token-9f2c1e")
	prefix := Call{ID: NewCallID(), Tool: ToolTicketGet, Args: args}
	prefix.Sign("run-token")
	// A call signed for one tool and rewritten to another, or with other
	// arguments, is no longer signed.
	retooled := call(ToolTicketGet, string(args))
	retooled.Tool = ToolNoteSend
	reargued := call(ToolTicketGet, string(args))
	reargued.Args = json.RawMessage(`{"id":"` + tk["webs"].ID + `"}`)
	for name, c := range map[string]Call{
		"unsigned":    {ID: NewCallID(), Tool: ToolTicketGet, Args: args},
		"wrong token": wrong,
		"a prefix":    prefix,
		"retooled":    retooled,
		"reargued":    reargued,
	} {
		refusal(t, b.Handle(t.Context(), c), "not signed with this run's token")
		t.Log(name)
	}
	// The token is in no call file: the record holds no secret.
	good := call(ToolTicketGet, string(args))
	if err := b.Folders.WriteCall(good); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(b.Folders.Calls, good.ID+".json"))
	if strings.Contains(string(raw), testToken) {
		t.Errorf("the run token must not be written into a call file: %s", raw)
	}
}

// A Builder reads its project's tickets, and its own ready tasks and unacked
// notes.
func TestBrokerReads(t *testing.T) {
	b, tk := fixture(t)
	var got ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+tk["webs"].ID+`"}`)), &got)
	if got.ID != tk["webs"].ID {
		t.Errorf("ticket_get reads any ticket of the project, got %+v", got)
	}
	result(t, b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+tk["own"].ID[:6]+`"}`)), &got)
	if got.ID != tk["own"].ID {
		t.Errorf("a unique prefix resolves, got %+v", got)
	}
	var ready []*ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolTicketListReady, `{}`)), &ready)
	if len(ready) != 1 || ready[0].Ticket.ID != tk["own"].ID {
		t.Errorf("ticket_list_ready lists api's ready tasks only, got %d", len(ready))
	}
	var notes []*ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolNoteListUnacked, ``)), &notes)
	if len(notes) != 1 || notes[0].Ticket.ID != tk["note"].ID {
		t.Errorf("note_list_unacked lists api's open notes, got %d", len(notes))
	}
	var found []*ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolTicketSearch, `{"text":"the page"}`)), &found)
	if len(found) != 1 || found[0].Ticket.ID != tk["webs"].ID {
		t.Errorf("ticket_search finds by body text, got %d", len(found))
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketGet, `{"id":"ex-0000000"}`)), "no ticket")
	refusal(t, b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+tk["own"].ID+`","extra":1}`)), "not accepted")
	refusal(t, b.Handle(t.Context(), call("ticket_delete", `{}`)), "not a bridge tool")
}

// A Builder cannot close, reassign, or change another Builder's ticket, nor
// change any field of its own but the declared outcome; each refusal names the
// rule.
func TestBrokerHoldsOwnership(t *testing.T) {
	b, tk := fixture(t)
	refusal(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["webs"].ID+`","text":"hi"}`)), "web's ticket")
	refusal(t, b.Handle(t.Context(), call(ToolNoteAck, `{"id":"`+tk["webs"].ID+`"}`)), "web's ticket")
	refusal(t, b.Handle(t.Context(), call(ToolNoteAck, `{"id":"`+tk["own"].ID+`"}`)), "only notes are acked")
	// No tool sets a status, a builder, a model, an effort, an allowance, or a
	// ticket's own limits: those are a person's.
	for _, args := range []string{
		`{"type":"task","to":"web","title":"t","status":"done"}`,
		`{"type":"task","to":"web","title":"t","model":"opus"}`,
		`{"type":"task","to":"web","title":"t","test_allowance":["x_test.go"]}`,
		`{"type":"task","to":"web","title":"t","limits":{"max_diff_lines":100000}}`,
		`{"type":"task","to":"web","title":"t","run":"other"}`,
	} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, args)), "not accepted")
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"done","reason":"cannot-complete"}`)), "declares only")
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"tired"}`)), "not one of")
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","title":"x"}`)), "not accepted")

	// What a Builder may do with its own tickets.
	var own ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"summary: done"}`)), &own)
	if len(own.Comments) != 1 || own.Comments[0].Author != "builder:api" || own.Comments[0].Run != testRunID {
		t.Errorf("a comment is the Builder's, marked with its run: %+v", own.Comments)
	}
	var note ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolNoteAck, `{"id":"`+tk["note"].ID+`"}`)), &note)
	if note.Status != ticket.StatusAcked {
		t.Errorf("note_ack acks a note addressed to the Builder: %+v", note)
	}
	var o Outcome
	result(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"needs-dependency","detail":"go.mod wants x/y"}`)), &o)
	read, err := ReadOutcome(filepath.Dir(b.Folders.Dir))
	if err != nil || read == nil || read.Reason != ReasonNeedsDependency || read.Detail != "go.mod wants x/y" {
		t.Errorf("the declared outcome is recorded for the run command: %+v, %v", read, err)
	}
	after, _ := b.Service.Store.ReadTicket(tk["own"].ID)
	if after.Status != ticket.StatusReady {
		t.Errorf("declaring an outcome changes no status; the run command does: %s", after.Status)
	}
}

// tests_for_existing_code is a person's, as test_allowance and limits are:
// neither ticket_create nor ticket_update takes it, and a task a run files
// never carries it.
func TestTheBridgeCannotSayTestsAreForExistingCode(t *testing.T) {
	b, tk := fixture(t)
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t","tests_for_existing_code":true}`)), "not accepted")
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","tests_for_existing_code":true}`)), "not accepted")
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"tests for the old parser"}`)), &task)
	if task.TestsForExistingCode {
		t.Errorf("a task a run files: %+v", task)
	}
	if own, _ := b.Service.Store.ReadTicket(tk["own"].ID); own.TestsForExistingCode {
		t.Errorf("the run's own ticket: %+v", own)
	}
}

// The broker writes through the ticket service as the Builder; what it files
// carries author builder:<name> and run; notes go to Builders of the project,
// the architect, or the chief, never the inspector or a stranger.
func TestBrokerFilesAsTheBuilder(t *testing.T) {
	b, _ := fixture(t)
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"fix the footer","body":"it overlaps\n\n## Acceptance\n\n- footer stays put","priority":1}`)), &task)
	if task.Author != "builder:api" || task.Run != testRunID || task.To != "web" || task.Status != ticket.StatusBacklog || task.Priority != 1 {
		t.Errorf("a task filed by a run: %+v", task)
	}
	var note ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"chief","title":"heads up","body":"the schema moved","urgent":true}`)), &note)
	if note.Type != ticket.TypeNote || note.To != "chief" || !note.Urgent || note.Author != "builder:api" || note.Run != testRunID {
		t.Errorf("a note to the Chief: %+v", note)
	}
	refusal(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"inspector","title":"x"}`)), "no inspector session reads notes")
	refusal(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"nobody","title":"x"}`)), "not a registered builder")
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"architect","title":"x"}`)), "not a registered builder")
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"dispute","to":"web","title":"x"}`)), "not a \"dispute\"")
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"x","depends_on":["ex-0000000"]}`)), "depends_on")
	// Read back from disk: the file says the same.
	onDisk, err := b.Service.Store.ReadTicket(task.ID)
	if err != nil || onDisk.Run != testRunID || onDisk.Author != "builder:api" {
		t.Errorf("the file carries the provenance: %+v, %v", onDisk, err)
	}
}

// ticket_create takes a task's criteria in its body alone: a call with no
// acceptance is taken and its ticket written with no acceptance key, a call
// naming acceptance is refused before anything is filed, saying where the
// criteria go, and the tool's schema names none.
func TestTicketCreateTakesTheCriteriaInTheBodyAlone(t *testing.T) {
	b, _ := fixture(t)
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"fix the footer","body":"## Acceptance\n\n- the footer stays put"}`)), &task)
	raw, err := os.ReadFile(b.Service.Store.TicketPath(task.ID))
	if err != nil || bytes.Contains(raw, []byte(`"acceptance"`)) || !bytes.Contains(raw, []byte(`- the footer stays put`)) {
		t.Errorf("the task filed with its criteria in its body: %v\n%s", err, raw)
	}
	for _, args := range []string{`{"type":"task","to":"web","title":"x","acceptance":["it works"]}`, `{"type":"task","to":"web","title":"x","acceptance":[]}`} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, args)), "ticket_create takes no acceptance: a task's acceptance criteria are list items under ## Acceptance in its body")
	}
	if b.tasks != 1 {
		t.Errorf("filed %d tasks; a refused call files none", b.tasks)
	}
	if tool, _ := ToolNamed(ToolTicketCreate); strings.Contains(string(tool.InputSchema), "acceptance") || !strings.Contains(tool.Description, "under ## Acceptance in its body") {
		t.Errorf("ticket_create: %s\n%s", tool.Description, tool.InputSchema)
	}
}

// A task a Builder files through the bridge lands in the backlog, whatever
// the call asks, its own and another's, and the answer names the status; a
// note filed through the bridge is answered and written as before. And
// ticket_create names who a ticket is for as to, a Builder for a task, the
// architect or the chief beside a Builder for a note, and a call naming
// builder is refused before anything is filed, naming to; the author stays
// builder:<name>. The command's half is the ticket package's test of this
// name.
func TestATicketIsForSomeone(t *testing.T) {
	b, _ := fixture(t)
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","builder":"web","title":"the old field"}`)), `pass "to"`)
	for _, c := range []struct{ typ, to string }{{"task", "web"}, {"note", "architect"}, {"note", "chief"}} {
		var filed ticket.Ticket
		result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"`+c.typ+`","to":"`+c.to+`","title":"for someone"}`)), &filed)
		if filed.To != c.to || filed.Type != c.typ || filed.Author != ticket.BuilderAuthor("api") || filed.Author != "builder:api" {
			t.Errorf("a %s to %s: %+v", c.typ, c.to, filed)
		}
	}
	if b.tasks != 1 || b.notes != 2 {
		t.Errorf("filed %d tasks and %d notes; the refused call counts toward neither", b.tasks, b.notes)
	}
	if tool, _ := ToolNamed(ToolTicketCreate); !strings.Contains(string(tool.InputSchema), `"to":`) || strings.Contains(string(tool.InputSchema), `"builder"`) {
		t.Errorf("ticket_create's schema: %s", tool.InputSchema)
	}
}

// ticket_create and note_send take chief for the Chief, and refuse its old
// name, mayor, naming chief, before anything is filed or counted against the
// run's caps; the tools' words name chief. The command's half is the ticket
// package's test of this name.
func TestTheChiefIsChiefAndItsOldNameIsRefused(t *testing.T) {
	b, _ := fixture(t)
	for tool, typ := range map[string]string{ToolTicketCreate: `"type":"note",`, ToolNoteSend: ""} {
		var note ticket.Ticket
		result(t, b.Handle(t.Context(), call(tool, `{`+typ+`"to":"chief","title":"for the Chief"}`)), &note)
		if note.To != "chief" || note.Type != ticket.TypeNote {
			t.Errorf("%s to chief: %+v", tool, note)
		}
		refusal(t, b.Handle(t.Context(), call(tool, `{`+typ+`"to":"mayor","title":"for the Chief by its old name"}`)), `"mayor" is the Chief's old name, and the Chief is now "chief": name chief instead`)
		if d, _ := ToolNamed(tool); strings.Contains(string(d.InputSchema)+d.Description, "mayor") || !strings.Contains(string(d.InputSchema)+d.Description, "chief") {
			t.Errorf("%s's words name the Chief's old name, or not its new: %s %s", tool, d.Description, d.InputSchema)
		}
	}
	if b.notes != 2 {
		t.Errorf("filed %d notes; the refused calls count toward none", b.notes)
	}
	if entries, err := b.Service.Index.List(ticket.Filter{Project: b.Run.Project, To: "chief", IncludeClosed: true}); err != nil || len(entries) != 2 {
		t.Errorf("the project holds %d tickets for the Chief (%v), the two to chief alone", len(entries), err)
	}
}

func TestABuildersTaskLandsInTheBacklog(t *testing.T) {
	b, tk := fixture(t)
	type answer struct {
		ticket.Ticket
		Filed string `json:"filed"`
	}
	for _, args := range []string{
		`{"type":"task","to":"api","title":"its own follow-up","urgent":true,"priority":1}`,
		`{"type":"task","to":"web","title":"for web"}`,
	} {
		var got answer
		result(t, b.Handle(t.Context(), call(ToolTicketCreate, args)), &got)
		if got.Status != ticket.StatusBacklog || !strings.Contains(got.Filed, "task "+got.ID+" is filed at backlog") || !strings.Contains(got.Filed, "until a person schedules it") {
			t.Errorf("a task filed through the bridge: status %s, answer %q", got.Status, got.Filed)
		}
		if onDisk, err := b.Service.Store.ReadTicket(got.ID); err != nil || onDisk.Status != ticket.StatusBacklog {
			t.Errorf("the task on disk: %+v, %v", onDisk, err)
		}
	}
	// Whatever the call asks: a status the arguments cannot carry is refused
	// (TestBrokerHoldsOwnership), and one handed to the filing itself
	// is not the one written.
	asked, err := b.file(t.Context(), ticket.Ticket{Type: ticket.TypeTask, To: "api", Title: "asks to be ready", Status: ticket.StatusReady})
	if err != nil || asked.Status != ticket.StatusBacklog {
		t.Errorf("a filing that asks for ready: %+v, %v", asked, err)
	}
	var ready []*ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolTicketListReady, `{}`)), &ready)
	if len(ready) != 1 || ready[0].Ticket.ID != tk["own"].ID {
		t.Errorf("ticket_list_ready lists the Builder's own backlog tasks: %d", len(ready))
	}

	// Notes, by each tool that files one: open, and the answer is the ticket
	// alone.
	for tool, args := range map[string]string{
		ToolTicketCreate:  `{"type":"note","to":"web","title":"a note through ticket_create"}`,
		ToolNoteSend:      `{"to":"chief","title":"a note through note_send"}`,
		ToolRequestAccess: `{"command":"c","denial":"d","purpose":"p","rule":"r"}`,
	} {
		a := b.Handle(t.Context(), call(tool, args))
		var keys map[string]json.RawMessage
		result(t, a, &keys)
		var note ticket.Ticket
		result(t, a, &note)
		if _, ok := keys["filed"]; ok || note.Type != ticket.TypeNote || note.Status != ticket.StatusOpen {
			t.Errorf("a note filed by %s: %s", tool, a.Result)
		}
	}
}

// request_access produces one urgent note to the architect with the four
// fields in request and the run's ticket named; a call missing a field is
// refused with the field named; it counts against the note cap.
func TestRequestAccessFilesOneUrgentNote(t *testing.T) {
	b, tk := fixture(t)
	refusal(t, b.Handle(t.Context(), call(ToolRequestAccess, `{"command":"go generate ./...","denial":"not allowed","purpose":"regenerate the client"}`)), "needs its rule")
	refusal(t, b.Handle(t.Context(), call(ToolRequestAccess, `{"command":"go generate ./...","denial":" ","purpose":"p","rule":"r"}`)), "needs its denial")
	var note ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolRequestAccess, `{"command":"go generate ./...","denial":"Permission to use Bash has been denied","purpose":"regenerate the API client","rule":"Bash(go generate:*)"}`)), &note)
	if note.Type != ticket.TypeNote || note.To != "architect" || !note.Urgent || note.Request == nil || note.Request.Rule != "Bash(go generate:*)" || !strings.Contains(note.Body, tk["own"].ID) || !strings.Contains(note.Body, testRunID) {
		t.Errorf("the access request note: %+v", note)
	}
	if b.notes != 1 {
		t.Errorf("an access request counts as a note, count %d", b.notes)
	}
	all, _ := b.Service.Index.List(ticket.Filter{Project: "town", Type: ticket.TypeNote, To: "architect"})
	if len(all) != 1 {
		t.Errorf("exactly one note was filed, got %d", len(all))
	}
}

// The caps trip at the configured numbers and stay tripped for the run; a call
// past the calls cap and an oversized call are refused and not read into
// memory.
func TestCapsAreTotalsForTheRun(t *testing.T) {
	b, _ := fixture(t)
	b.Caps = Caps{Tasks: 2, Notes: 1, Calls: 6}
	for i := 0; i < 2; i++ {
		result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), new(ticket.Ticket))
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), "filed 2 tasks, its cap")
	result(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"web","title":"n"}`)), new(ticket.Ticket))
	refusal(t, b.Handle(t.Context(), call(ToolRequestAccess, `{"command":"c","denial":"d","purpose":"p","rule":"r"}`)), "filed 1 notes, its cap")
	// A refused filing frees nothing: the tripped cap stays tripped.
	refusal(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"web","title":"n"}`)), "its cap")

	// The calls cap is judged on the file's name: with six calls made, the
	// seventh is answered without being read, and so is every one after it.
	b.calls = 6
	huge := filepath.Join(b.Folders.Calls, NewCallID()+".json")
	if err := os.WriteFile(huge, []byte(strings.Repeat("x", MaxCall+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	a := b.answerFile(t.Context(), huge, idOf(filepath.Base(huge)))
	refusal(t, a, "6 bridge calls, its cap")
	// And an oversized call under the cap is refused on its size, unread.
	b.calls = 0
	a = b.answerFile(t.Context(), huge, idOf(filepath.Base(huge)))
	refusal(t, a, "over the")
}

// A call file that is a link, has a second name, or is not a plain file is
// refused without being read; the broker writes nothing into calls/; a call is
// answered once, under its own ID.
func TestBrokerReadsCallsAsPlainFilesOnly(t *testing.T) {
	b, tk := fixture(t)
	good := call(ToolTicketGet, `{"id":"`+tk["own"].ID+`"}`)
	raw, _ := json.Marshal(good)
	write := func(name string, content []byte) string {
		t.Helper()
		path := filepath.Join(b.Folders.Calls, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(elsewhere, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	linkID, hardID, dirID, mismatchID, notJSON := NewCallID(), NewCallID(), NewCallID(), NewCallID(), NewCallID()
	if err := os.Symlink(elsewhere, filepath.Join(b.Folders.Calls, linkID+".json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(elsewhere, filepath.Join(b.Folders.Calls, hardID+".json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(b.Folders.Calls, dirID+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(mismatchID+".json", raw) // names good.ID inside, under another file
	write(notJSON+".json", []byte("not json"))
	write(good.ID+".json", raw)
	write(".tmp-abc", raw)    // the proxy's temporary name
	write("README.json", raw) // not a call ID
	write("..json", raw)      // nor this
	before, _ := os.ReadDir(b.Folders.Calls)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	b.sweep(ctx)

	answers := map[string]Answer{}
	entries, err := os.ReadDir(b.Folders.Answers)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		var a Answer
		rawA, _ := os.ReadFile(filepath.Join(b.Folders.Answers, e.Name()))
		if err := json.Unmarshal(rawA, &a); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		answers[strings.TrimSuffix(e.Name(), ".json")] = a
	}
	if len(answers) != 6 {
		t.Errorf("want one answer per call-named file, got %d: %v", len(answers), answers)
	}
	refusal(t, answers[linkID], "a link is refused")
	refusal(t, answers[hardID], "hard links")
	refusal(t, answers[dirID], "not a regular file")
	refusal(t, answers[mismatchID], "under the file of call")
	refusal(t, answers[notJSON], "not a call")
	var got ticket.Ticket
	result(t, answers[good.ID], &got)
	if got.ID != tk["own"].ID {
		t.Errorf("the good call was answered: %+v", got)
	}
	for _, a := range answers {
		if !ValidCallID(a.ID) {
			t.Errorf("an answer carries its call's ID: %+v", a)
		}
	}
	after, _ := os.ReadDir(b.Folders.Calls)
	if len(after) != len(before) {
		t.Errorf("the broker wrote into or removed from calls/: %d files before, %d after", len(before), len(after))
	}
	// A second sweep answers nothing again, and a restarted broker knows what
	// was answered.
	b.sweep(ctx)
	again, _ := os.ReadDir(b.Folders.Answers)
	if len(again) != len(entries) {
		t.Errorf("a call is answered once, got %d answers after a second sweep", len(again))
	}
	fresh := New(b.Run, b.Folders, b.Service)
	if err := fresh.resume(); err != nil || len(fresh.seen) != 6 || fresh.calls != 6 {
		t.Errorf("a restarted broker resumes from the answers: seen %d, calls %d, %v", len(fresh.seen), fresh.calls, err)
	}
	fresh.sweep(ctx)
	if final, _ := os.ReadDir(b.Folders.Answers); len(final) != len(entries) {
		t.Errorf("a restarted broker answers nothing twice, got %d", len(final))
	}
}

// A flood of call-named files costs the broker one refusal: once the calls
// cap trips, the folder is not listed again. And a broker restarted over the
// run keeps the filing counts, so a restart hands the session no fresh caps.
func TestCapsSurviveAFloodAndARestart(t *testing.T) {
	b, _ := fixture(t)
	b.Caps = Caps{Tasks: 1, Notes: 5, Calls: 3}
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), new(ticket.Ticket))
	for i := 0; i < 50; i++ {
		if err := os.WriteFile(filepath.Join(b.Folders.Calls, NewCallID()+".json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	b.sweep(ctx)
	b.sweep(ctx)
	answers, _ := os.ReadDir(b.Folders.Answers)
	if len(answers) != b.Caps.Calls+1 || !b.tripped {
		t.Errorf("want %d answers (the cap, and one refusal) and the broker tripped, got %d, tripped %v", b.Caps.Calls+1, len(answers), b.tripped)
	}
	if len(b.seen) > b.Caps.Calls+1 {
		t.Errorf("a flood must not grow the broker's memory: %d seen", len(b.seen))
	}

	fresh := New(b.Run, b.Folders, b.Service)
	fresh.Caps = b.Caps
	if err := fresh.resume(); err != nil {
		t.Fatal(err)
	}
	if fresh.tasks != 1 || !fresh.tripped {
		t.Errorf("a restarted broker resumes the filing counts and the tripped cap: tasks %d, tripped %v", fresh.tasks, fresh.tripped)
	}
	fresh.Caps.Calls = 100 // the calls cap lifted by hand, the task cap still stands
	fresh.tripped = false
	refusal(t, fresh.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), "filed 1 tasks, its cap")

	// The tripped marker is there for the proxy, and a second resume counts
	// nothing twice.
	if !b.Folders.Tripped() {
		t.Error("a tripped bridge leaves its marker for the proxy")
	}
	if err := fresh.resume(); err != nil || fresh.calls != b.Caps.Calls+1 {
		t.Errorf("resume sets the call count, got %d after a second resume, %v", fresh.calls, err)
	}

	t.Run("a flood of names that are not calls trips the bridge too", func(t *testing.T) {
		b, _ := fixture(t)
		b.Caps = Caps{Tasks: 1, Notes: 1, Calls: 2}
		for i := 0; i < b.Caps.Calls+sweepBatch+10; i++ {
			if err := os.WriteFile(filepath.Join(b.Folders.Calls, fmt.Sprintf("junk-%d", i)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		b.sweep(t.Context())
		if !b.tripped || !b.Folders.Tripped() {
			t.Error("more files than the run could ever need closes the bridge")
		}
	})
	t.Run("the counts file is read as a plain file and the index is the floor", func(t *testing.T) {
		b, _ := fixture(t)
		result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), new(ticket.Ticket))
		// The file gone: the index still knows the run filed one task.
		if err := os.Remove(filepath.Join(b.Folders.Dir, countsFile)); err != nil {
			t.Fatal(err)
		}
		fresh := New(b.Run, b.Folders, b.Service)
		if err := fresh.resume(); err != nil || fresh.tasks != 1 {
			t.Errorf("the index is the floor of the counts: tasks %d, %v", fresh.tasks, err)
		}
		// The file a link: the caps are taken as spent.
		if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(b.Folders.Dir, countsFile)); err != nil {
			t.Fatal(err)
		}
		spent := New(b.Run, b.Folders, b.Service)
		if err := spent.resume(); err != nil || spent.tasks != DefaultCaps.Tasks || spent.notes != DefaultCaps.Notes {
			t.Errorf("a counts file that is not a plain file fails closed: tasks %d, notes %d, %v", spent.tasks, spent.notes, err)
		}
	})
	t.Run("a refused filing uses no slot", func(t *testing.T) {
		b, _ := fixture(t)
		b.Caps = Caps{Tasks: 1, Notes: 1, Calls: 50}
		refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"nobody","title":"t"}`)), "not a registered builder")
		refusal(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"web","title":"bad\u0007title"}`)), "does not print")
		refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t","priority":9}`)), "priority")
		if b.tasks != 0 || b.notes != 0 {
			t.Errorf("refusals before the write cost nothing: tasks %d, notes %d", b.tasks, b.notes)
		}
		result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), new(ticket.Ticket))
	})
}

// A run's caps come from the Builder's limits table, with the default for
// each key it leaves out.
func TestBridgeCapsComeFromTheConfig(t *testing.T) {
	if got := CapsFrom(config.Limits{}); got != DefaultCaps || got != (Caps{Tasks: 5, Notes: 10, Calls: 500}) {
		t.Errorf("caps with no table = %+v, defaults %+v", got, DefaultCaps)
	}
	if got := CapsFrom(config.Limits{TasksPerRun: 1, CallsPerRun: 40}); got != (Caps{Tasks: 1, Notes: 10, Calls: 40}) {
		t.Errorf("caps = %+v", got)
	}
}

// A broker writes as the Builder through its own copy of the service: the
// caller's service and its git identity are left as they were.
func TestBrokerLeavesTheCallersServiceAlone(t *testing.T) {
	svc := newService(t)
	folders, _ := Prepare(t.TempDir())
	b := New(Run{Project: "town", Builder: "api", RunID: testRunID, Token: testToken}, folders, svc)
	if svc.Actor != "mayor" || svc.Run != "" {
		t.Errorf("the caller's service was changed: actor %q, run %q", svc.Actor, svc.Run)
	}
	if b.Service.Actor != "builder:api" || b.Service.Run != testRunID || b.Service == svc {
		t.Errorf("the broker's service is its own copy, as the Builder: %+v", b.Service)
	}
}

// Serve answers calls as they arrive and stops with its context.
func TestBrokerServesUntilStopped(t *testing.T) {
	b, tk := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- b.Serve(ctx) }()
	c := call(ToolTicketGet, `{"id":"`+tk["own"].ID+`"}`)
	if err := b.Folders.WriteCall(c); err != nil {
		t.Fatal(err)
	}
	a, err := b.Folders.WaitAnswer(c.ID, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var got ticket.Ticket
	result(t, a, &got)
	if got.ID != tk["own"].ID {
		t.Errorf("served: %+v", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Serve: %v", err)
	}
}

// Stopping the broker never cuts short the call it is answering. A call is a
// write to the records, and a write killed halfway leaves git's lock behind.
// The call under way is finished and answered; a call that arrives after the
// stop is left.
func TestStoppingTheBrokerFinishesTheCallItIsAnswering(t *testing.T) {
	b, tk := fixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	// The broker asks Withheld in the middle of handling a call: the test
	// holds it there.
	b.Withheld = func([]byte) string {
		if first {
			first = false
			close(entered)
			<-release
		}
		return ""
	}
	stop, err := b.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	c := call(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"written as the session was stopped"}`)
	if err := b.Folders.WriteCall(c); err != nil {
		t.Fatal(err)
	}
	<-entered

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a call was being answered")
	case <-time.After(300 * time.Millisecond):
	}
	// A call that arrives once the broker was told to stop.
	late := call(ToolTicketGet, `{"id":"`+tk["own"].ID+`"}`)
	if err := b.Folders.WriteCall(late); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return once the call was done")
	}

	a, err := b.Folders.WaitAnswer(c.ID, time.Second)
	if err != nil || a.Error != "" {
		t.Fatalf("the call under way must be answered, not cut short: %+v, %v", a, err)
	}
	got, err := b.Service.Store.ReadTicket(tk["own"].ID)
	if err != nil || len(got.Comments) != 1 || got.Comments[0].Text != "written as the session was stopped" {
		t.Errorf("the comment of the call under way is written: %+v, %v", got, err)
	}
	if _, err := b.Folders.WaitAnswer(late.ID, 300*time.Millisecond); err == nil {
		t.Error("a call that arrived after the stop was answered")
	}
}

// A call whose arguments hold what must not reach the records is refused
// before the store is touched, with the name of what it held.
func TestBrokerRefusesACallThatCarriesWhatIsWithheld(t *testing.T) {
	b, tk := fixture(t)
	b.Withheld = func(args []byte) string {
		if strings.Contains(string(args), "s3cr3t") {
			return "the vendor login token"
		}
		return ""
	}
	a := b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"my token is s3cr3t"}`))
	refusal(t, a, "the call's arguments hold the vendor login token, and nothing was written")
	if strings.Contains(a.Error, "s3cr3t") {
		t.Errorf("the refusal repeats what it withheld: %q", a.Error)
	}
	if got, _ := b.Service.Store.ReadTicket(tk["own"].ID); len(got.Comments) != 0 {
		t.Errorf("a refused call wrote a comment: %+v", got.Comments)
	}
	clean := b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"a summary"}`))
	if clean.Error != "" {
		t.Errorf("a clean call after it: %s", clean.Error)
	}
	// Arguments with anything after their one JSON value are refused before
	// they are searched: the search would fall back to the bytes as they
	// came, where an escape hides the secret, while the tool would read the
	// first value alone and write it. The token is the session's to sign
	// with, so such a call can be signed.
	hidden := strings.ReplaceAll("s3cr3t", "3", `\u`+`0033`)
	for _, args := range []string{
		`{"id":"` + tk["own"].ID + `","text":"my token is ` + hidden + `"} x`,
		`{"id":"` + tk["own"].ID + `","text":"my token is ` + hidden + `"}{}`,
		`{"id":"` + tk["own"].ID + `","text":"unfinished`,
	} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketComment, args)), "not one JSON value")
	}
	// (That the run's own search finds an escaped secret in arguments that
	// are one value is TestWithheldFindsASecretInABridgeCallsArguments.)
	if got, _ := b.Service.Store.ReadTicket(tk["own"].ID); len(got.Comments) != 1 {
		t.Errorf("a refused call wrote a comment: %+v", got.Comments)
	}
	// The token still comes first: an unsigned call learns nothing of what
	// is withheld.
	unsigned := Call{ID: NewCallID(), Tool: ToolTicketComment, Args: json.RawMessage(`{"text":"s3cr3t"}`)}
	refusal(t, b.Handle(t.Context(), unsigned), "not signed with this run's token")
}

// otherProject is a second project, city, in the records b reads: its
// tickets in the same index, under its own records folder, as the machine
// keeps each project's.
func otherProject(t *testing.T, b *Broker) *ticket.Service {
	t.Helper()
	other := newService(t)
	other.Project, other.Index = "city", b.Service.Index
	return other
}

// A Builder reads its run's project alone: ticket_get answers another
// project's ticket, by its ID or a prefix of it, in the same words as an ID
// no ticket has, naming no other project; ticket_search finds none of another
// project's tickets, and refuses text that is empty or blank.
func TestABuilderReadsItsRunsProjectAlone(t *testing.T) {
	b, tk := fixture(t)
	other := otherProject(t, b)
	theirs, err := other.Create(t.Context(), ticket.Ticket{To: "api", Title: "the lighthouse", Body: "add the endpoint"})
	if err != nil {
		t.Fatal(err)
	}
	none := theirs.ID[:3] + "zzzzzzz"
	// The prefix is the shortest of six characters or more that no ticket of
	// the run's project holds, since their IDs are random and may share the
	// first digits of theirs, which ticket_get would then answer.
	runs, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if err != nil || len(runs) != 3 {
		t.Fatalf("the run's project holds %d tickets, want the fixture's 3 (%v)", len(runs), err)
	}
	prefix := theirs.ID[:6]
	for _, e := range runs {
		for strings.HasPrefix(e.Ticket.ID, prefix) && len(prefix) < len(theirs.ID) {
			prefix = theirs.ID[:len(prefix)+1]
		}
		if strings.HasPrefix(e.Ticket.ID, prefix) {
			t.Fatalf("the run's project's ticket %s has the other project's ticket's ID", e.Ticket.ID)
		}
	}
	for _, ref := range []string{theirs.ID, prefix} {
		unknown := none[:len(ref)]
		got := b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+ref+`"}`))
		want := b.Handle(t.Context(), call(ToolTicketGet, `{"id":"`+unknown+`"}`))
		if got.Error == "" || want.Error == "" || got.Error != strings.ReplaceAll(want.Error, unknown, ref) || strings.Contains(got.Error, "city") {
			t.Errorf("another project's ticket by %q is answered %q (result %s), and an ID no ticket has %q", ref, got.Error, got.Result, want.Error)
		}
	}
	var found []ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolTicketSearch, `{"text":"lighthouse"}`)), &found)
	if len(found) != 0 {
		t.Errorf("a search finds another project's ticket: %+v", found)
	}
	result(t, b.Handle(t.Context(), call(ToolTicketSearch, `{"text":"the endpoint"}`)), &found)
	if len(found) != 1 || found[0].Ticket.ID != tk["own"].ID || found[0].Ticket.Project != "town" {
		t.Errorf("a search of text both projects hold finds the run's project's alone: %d", len(found))
	}
	for _, text := range []string{"", " ", " \t\n"} {
		raw, _ := json.Marshal(map[string]string{"text": text})
		refusal(t, b.Handle(t.Context(), call(ToolTicketSearch, string(raw))), "ticket_search needs text to look for")
	}
	// The other project's ticket was in the index throughout.
	if e, err := other.Get(theirs.ID); err != nil || e.Ticket.Project != "city" {
		t.Fatalf("the other project's ticket is not in the index: %v", err)
	}
}

// What a run writes is its Builder's: a comment carries builder:<name> and
// the run's ID in the ticket's file, as read back from it.
func TestARunsCommentIsItsBuildersInTheTicketsFile(t *testing.T) {
	b, tk := fixture(t)
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"summary: done"}`)), new(ticket.Ticket))
	raw, err := os.ReadFile(b.Service.Store.TicketPath(tk["own"].ID))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk struct {
		Comments []struct{ Author, Run, Text string }
	}
	if err := json.Unmarshal(raw, &onDisk); err != nil || len(onDisk.Comments) != 1 {
		t.Fatalf("the ticket's file: %v\n%s", err, raw)
	}
	if c := onDisk.Comments[0]; c.Author != "builder:api" || c.Run != testRunID || c.Text != "summary: done" {
		t.Errorf("the comment in the ticket's file: %+v", c)
	}
}

// A task takes its run's track or nothing: where the run's own ticket cannot
// be read, a task is refused, and nothing is filed or counted.
func TestATaskIsRefusedWhereItsRunsTicketCannotBeRead(t *testing.T) {
	b, _ := fixture(t)
	before, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	b.Run.Ticket = "sv-zzzzzzz"
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"a task with no track to take"}`)), "the run's own ticket sv-zzzzzzz, whose track a task it files takes, could not be read")
	after, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if err != nil || len(after) != len(before) || b.tasks != 0 {
		t.Errorf("a refused task was filed or counted: %d tickets, was %d; %d tasks (%v)", len(after), len(before), b.tasks, err)
	}
}

// A slot is never given back: a filing that passes the checks takes its task
// or note slot before it is written, and keeps it when the write then fails,
// in the broker and in its counts file, which a broker started again reads.
func TestAFilingWhoseWriteFailsKeepsItsSlot(t *testing.T) {
	b, _ := fixture(t)
	b.Caps = Caps{Tasks: 1, Notes: 1, Calls: 50}
	tickets := b.Service.Store.Tickets()
	if err := os.Chmod(tickets, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tickets, 0o700) })
	for _, c := range []Call{
		call(ToolTicketCreate, `{"type":"task","to":"web","title":"a task whose write fails"}`),
		call(ToolNoteSend, `{"to":"web","title":"a note whose write fails"}`),
	} {
		if a := b.Handle(t.Context(), c); a.Error == "" || strings.Contains(a.Error, "its cap") {
			t.Errorf("a filing whose write fails: %q, %s", a.Error, a.Result)
		}
	}
	if err := os.Chmod(tickets, 0o700); err != nil {
		t.Fatal(err)
	}
	if b.tasks != 1 || b.notes != 1 {
		t.Errorf("the failed writes took %d task and %d note slots, want one each", b.tasks, b.notes)
	}
	fresh := New(b.Run, b.Folders, b.Service)
	fresh.Caps = b.Caps
	if err := fresh.resume(); err != nil || fresh.tasks != 1 || fresh.notes != 1 {
		t.Errorf("a broker started again counts %d tasks and %d notes (%v)", fresh.tasks, fresh.notes, err)
	}
	refusal(t, fresh.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t"}`)), "filed 1 tasks, its cap")
	refusal(t, fresh.Handle(t.Context(), call(ToolNoteSend, `{"to":"web","title":"n"}`)), "filed 1 notes, its cap")
}

// A comment needs text: ticket_comment refuses text that is empty or blank,
// and writes nothing.
func TestACommentNeedsText(t *testing.T) {
	b, tk := fixture(t)
	for _, text := range []string{"", " ", "\n\t "} {
		raw, _ := json.Marshal(map[string]string{"id": tk["own"].ID, "text": text})
		refusal(t, b.Handle(t.Context(), call(ToolTicketComment, string(raw))), "ticket_comment needs text")
	}
	if got, err := b.Service.Store.ReadTicket(tk["own"].ID); err != nil || len(got.Comments) != 0 {
		t.Errorf("a comment with no text was written: %+v, %v", got, err)
	}
}

// No call takes a field it does not name: for each call, a key it does not
// take is refused and nothing is done; ticket_create and ticket_update refuse
// by name each of the fields a Builder's filing never sets, effort, approved,
// allow_below_tier, level, and shadow; and a key of a call's own in another
// letter case is taken as that key.
func TestNoCallTakesAFieldItDoesNotName(t *testing.T) {
	b, tk := fixture(t)
	own, note := tk["own"].ID, tk["note"].ID
	valid := map[string]string{
		ToolTicketGet:        `{"id":"` + own + `"`,
		ToolTicketSearch:     `{"text":"ticket"`,
		ToolTicketListReady:  `{`,
		ToolNoteListUnacked:  `{`,
		ToolTicketCreate:     `{"type":"task","to":"web","title":"t"`,
		ToolNoteSend:         `{"to":"web","title":"t"`,
		ToolTicketComment:    `{"id":"` + own + `","text":"x"`,
		ToolNoteAck:          `{"id":"` + note + `"`,
		ToolTicketUpdate:     `{"status":"failed","reason":"cannot-complete"`,
		ToolTicketLevel:      `{"level":2`,
		ToolTicketStatements: `{"items":[]`,
		ToolRequestAccess:    `{"command":"c","denial":"d","purpose":"p","rule":"r"`,
	}
	if len(valid) != 12 || len(Tools) != 12 {
		t.Fatalf("the rows cover %d calls of the table's %d", len(valid), len(Tools))
	}
	before, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range Tools {
		args, ok := valid[tool.Name]
		if !ok {
			t.Fatalf("no row for %s", tool.Name)
		}
		if args != "{" {
			args += ","
		}
		a := b.Handle(t.Context(), call(tool.Name, args+`"zzz":1}`))
		refusal(t, a, "the arguments of "+tool.Name+" were not accepted")
		refusal(t, a, `unknown field "zzz"`)
	}
	for _, field := range []string{"effort", "approved", "allow_below_tier", "level", "shadow"} {
		for _, tool := range []string{ToolTicketCreate, ToolTicketUpdate} {
			a := b.Handle(t.Context(), call(tool, valid[tool]+`,"`+field+`":1}`))
			refusal(t, a, "not accepted")
			refusal(t, a, `unknown field "`+field+`"`)
		}
	}
	runDir := filepath.Dir(b.Folders.Dir)
	after, err := b.Service.Index.List(ticket.Filter{Project: "town", IncludeClosed: true})
	outcome, _ := ReadOutcome(runDir)
	level, _ := ReadLevel(runDir)
	report, _ := ReadStatements(runDir)
	if got, _ := b.Service.Store.ReadTicket(own); err != nil || len(after) != len(before) || len(got.Comments) != 0 || got.Status != ticket.StatusReady || outcome != nil || level != nil || report != nil {
		t.Errorf("a refused call did something: %d tickets, was %d; outcome %v, level %v, report %v (%v)", len(after), len(before), outcome, level, report, err)
	}
	if got, _ := b.Service.Store.ReadTicket(note); got.Status != ticket.StatusOpen {
		t.Errorf("a refused acknowledgement acked the note: %s", got.Status)
	}

	var read ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketGet, `{"ID":"`+own+`"}`)), &read)
	var filed ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"TYPE":"note","To":"web","TITLE":"in another case"}`)), &filed)
	var commented ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketComment, `{"Id":"`+own+`","TEXT":"in another case"}`)), &commented)
	if read.ID != own || filed.Type != ticket.TypeNote || filed.To != "web" || filed.Title != "in another case" || len(commented.Comments) != 1 || commented.Comments[0].Text != "in another case" {
		t.Errorf("keys in another case: read %s, filed %+v, commented %+v", read.ID, filed, commented.Comments)
	}
}

// A call is carried out once: a ticket_comment call left in the calls folder
// writes its comment once across two sweeps, and still once after a broker is
// started again over the run.
func TestACallIsCarriedOutOnce(t *testing.T) {
	b, tk := fixture(t)
	own := tk["own"].ID
	comments := func() int {
		t.Helper()
		got, err := b.Service.Store.ReadTicket(own)
		if err != nil {
			t.Fatal(err)
		}
		return len(got.Comments)
	}
	c := call(ToolTicketComment, `{"id":"`+own+`","text":"written once"}`)
	if err := b.Folders.WriteCall(c); err != nil {
		t.Fatal(err)
	}
	b.sweep(t.Context())
	b.sweep(t.Context())
	if n := comments(); n != 1 {
		t.Errorf("two sweeps wrote %d comments", n)
	}
	fresh := New(b.Run, b.Folders, b.Service)
	stop, err := fresh.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Two calls answered in turn: the second was written after the first
	// was answered, so the sweep that listed the call left in the folder has
	// gone past it by then.
	for range 2 {
		probe := call(ToolTicketGet, `{"id":"`+own+`"}`)
		if err := b.Folders.WriteCall(probe); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Folders.WaitAnswer(probe.ID, 10*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	if n := comments(); n != 1 {
		t.Errorf("a broker started again over the run wrote the comment again: %d comments", n)
	}
}

// The answers' forms: ticket_search, ticket_list_ready, and note_list_unacked
// answer a list, [] for none, each entry a ticket with its conflict flag; and
// ticket_comment and note_ack answer the ticket as its file holds it after the
// write.
func TestTheAnswersForms(t *testing.T) {
	b, tk := fixture(t)
	raw, err := os.ReadFile(b.Service.Store.TicketPath(tk["webs"].ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Service.Store.KeepConflict(tk["webs"].ID, raw); err != nil {
		t.Fatal(err)
	}
	entries := func(tool, args string, wantID string, wantConflict bool) {
		t.Helper()
		var got []map[string]json.RawMessage
		result(t, b.Handle(t.Context(), call(tool, args)), &got)
		if len(got) != 1 || len(got[0]) != 2 || string(got[0]["conflict"]) != fmt.Sprint(wantConflict) {
			t.Fatalf("%s answers %v", tool, got)
		}
		var entry ticket.Ticket
		if err := json.Unmarshal(got[0]["ticket"], &entry); err != nil || entry.ID != wantID {
			t.Errorf("%s's entry is not ticket %s: %v", tool, wantID, err)
		}
	}
	entries(ToolTicketSearch, `{"text":"style the page"}`, tk["webs"].ID, true)
	entries(ToolTicketListReady, `{}`, tk["own"].ID, false)
	entries(ToolNoteListUnacked, `{}`, tk["note"].ID, false)

	afterWrite := func(tool, args, id string) {
		t.Helper()
		a := b.Handle(t.Context(), call(tool, args))
		if a.Error != "" {
			t.Fatalf("%s: %s", tool, a.Error)
		}
		onDisk, err := b.Service.Store.ReadTicket(id)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(onDisk)
		if !bytes.Equal(a.Result, want) {
			t.Errorf("%s answers\n%s\nand the ticket's file holds\n%s", tool, a.Result, want)
		}
	}
	afterWrite(ToolTicketComment, `{"id":"`+tk["own"].ID+`","text":"a comment"}`, tk["own"].ID)
	afterWrite(ToolNoteAck, `{"id":"`+tk["note"].ID+`"}`, tk["note"].ID)

	b.Run.Builder = "nobody"
	for tool, args := range map[string]string{ToolTicketSearch: `{"text":"matches no ticket"}`, ToolTicketListReady: `{}`, ToolNoteListUnacked: `{}`} {
		if a := b.Handle(t.Context(), call(tool, args)); a.Error != "" || string(a.Result) != "[]" {
			t.Errorf("%s with none to answer: %s %q", tool, a.Result, a.Error)
		}
	}
}

// The access request's fields: each of the four is read back from the note's
// request, in its file, as it was given.
func TestAnAccessRequestKeepsItsFieldsAsGiven(t *testing.T) {
	b, _ := fixture(t)
	given := ticket.AccessRequest{
		Command: `go generate ./... && echo "it ran"`,
		Denial:  "Permission to use Bash with command go generate ./... has been denied.",
		Purpose: "regenerate the API client: its schema moved, see <api/schema.json>",
		Rule:    "Bash(go generate:*)",
	}
	args, _ := json.Marshal(given)
	var filed ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolRequestAccess, string(args))), &filed)
	onDisk, err := b.Service.Store.ReadTicket(filed.ID)
	if err != nil || onDisk.Request == nil {
		t.Fatalf("the access request's note: %+v, %v", onDisk, err)
	}
	got := *onDisk.Request
	for name, pair := range map[string][2]string{"command": {got.Command, given.Command}, "denial": {got.Denial, given.Denial}, "purpose": {got.Purpose, given.Purpose}, "rule": {got.Rule, given.Rule}} {
		if pair[0] != pair[1] {
			t.Errorf("the request's %s is %q, given %q", name, pair[0], pair[1])
		}
	}
}

// No answer holds the run token: after a call of each tool and nine calls the
// broker refuses (one unsigned, one signed with another token, a tool that is
// not one, arguments that do not parse, an unknown key, a key given twice, a
// comment holding the token, a comment on another Builder's ticket, a level
// out of range), written to the calls folder and answered by a sweep, no file
// of the answers folder holds it. Every call is written by the bridge's own
// writer, so none of the call file's own refusals (a link, a second name, not
// a regular file, too large, not a call, another call's ID) is tried, and
// neither is the calls cap's.
func TestNoAnswerHoldsTheRunToken(t *testing.T) {
	b, tk := fixture(t)
	own, note, webs := tk["own"].ID, tk["note"].ID, tk["webs"].ID
	// As the run's own search refuses it (TestWithheldFindsASecretInABridgeCallsArguments).
	b.Withheld = func(args []byte) string {
		if bytes.Contains(args, []byte(testToken)) {
			return "the bridge token"
		}
		return ""
	}
	wrong := Call{ID: NewCallID(), Tool: ToolTicketGet, Args: json.RawMessage(`{"id":"` + own + `"}`)}
	wrong.Sign(testToken + "x")
	calls := []Call{
		call(ToolTicketGet, `{"id":"`+own+`"}`),
		call(ToolTicketSearch, `{"text":"ticket"}`),
		call(ToolTicketListReady, `{}`),
		call(ToolNoteListUnacked, `{}`),
		call(ToolTicketCreate, `{"type":"task","to":"web","title":"a task"}`),
		call(ToolNoteSend, `{"to":"chief","title":"a note"}`),
		call(ToolTicketComment, `{"id":"`+own+`","text":"a summary"}`),
		call(ToolNoteAck, `{"id":"`+note+`"}`),
		call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","detail":"too big"}`),
		call(ToolTicketLevel, `{"level":2}`),
		call(ToolTicketStatements, `{"items":[{"id":"EXA-1","tests":["internal/run TestA"]}]}`),
		call(ToolRequestAccess, `{"command":"c","denial":"d","purpose":"p","rule":"r"}`),
		// Refused.
		{ID: NewCallID(), Tool: ToolTicketGet, Args: json.RawMessage(`{"id":"` + own + `"}`)},
		wrong,
		call("ticket_delete", `{}`),
		call(ToolTicketGet, `{"id":`),
		call(ToolTicketGet, `{"id":"`+own+`","zzz":1}`),
		call(ToolTicketComment, `{"id":"`+own+`","text":"a","text":"b"}`),
		call(ToolTicketComment, `{"id":"`+own+`","text":"the token is `+testToken+`"}`),
		call(ToolTicketComment, `{"id":"`+webs+`","text":"x"}`),
		call(ToolTicketLevel, `{"level":9}`),
	}
	for _, c := range calls {
		if err := b.Folders.WriteCall(c); err != nil {
			t.Fatal(err)
		}
	}
	b.sweep(t.Context())
	answers, err := os.ReadDir(b.Folders.Answers)
	if err != nil || len(answers) != len(calls) {
		t.Fatalf("%d answers to %d calls (%v)", len(answers), len(calls), err)
	}
	refused := 0
	for _, e := range answers {
		raw, err := os.ReadFile(filepath.Join(b.Folders.Answers, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(testToken)) {
			t.Errorf("the answer %s holds the run token: %s", e.Name(), raw)
		}
		var a Answer
		if json.Unmarshal(raw, &a) == nil && a.Error != "" {
			refused++
		}
	}
	if refused != 9 {
		t.Errorf("%d calls were refused, want the 9 written to be", refused)
	}
}

// The unacknowledged notes: note_list_unacked leaves out a note already
// acknowledged and a note addressed to another Builder.
func TestTheUnackedNotesLeaveOutTheAckedAndAnothersNotes(t *testing.T) {
	b, tk := fixture(t)
	second, err := b.Service.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "api", Title: "a second note to api"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Service.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "a note to web"}); err != nil {
		t.Fatal(err)
	}
	result(t, b.Handle(t.Context(), call(ToolNoteAck, `{"id":"`+tk["note"].ID+`"}`)), new(ticket.Ticket))
	var notes []ticket.Entry
	result(t, b.Handle(t.Context(), call(ToolNoteListUnacked, `{}`)), &notes)
	if len(notes) != 1 || notes[0].Ticket.ID != second.ID {
		ids := []string{}
		for _, n := range notes {
			ids = append(ids, n.Ticket.ID+" to "+n.Ticket.To)
		}
		t.Errorf("note_list_unacked lists %v, want %s alone", ids, second.ID)
	}
}

// The session waits two minutes for an answer, the wait a proxy given none of
// its own takes when it serves; a call's work is bounded at five.
func TestTheSessionWaitsTwoMinutesAndACallIsBoundedAtFive(t *testing.T) {
	if AnswerTimeout != 2*time.Minute || callTimeout != 5*time.Minute {
		t.Errorf("the session waits %s, and a call is bounded at %s", AnswerTimeout, callTimeout)
	}
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Folders: folders, Token: testToken}
	c := startProxy(t, p)
	resultOf(t, c.call("ping", ""))
	if p.Timeout != 2*time.Minute {
		t.Errorf("a proxy given no wait waits %s", p.Timeout)
	}
}
