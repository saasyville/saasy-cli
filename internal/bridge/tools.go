package bridge

import (
	"encoding/json"
	"strings"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Tool is one entry of the bridge's tool table: what the proxy lists to the
// session, and what the broker dispatches on. The table is fixed in the
// binary; a call naming a tool outside it is refused.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// The tool names.
const (
	ToolTicketGet        = "ticket_get"
	ToolTicketSearch     = "ticket_search"
	ToolTicketListReady  = "ticket_list_ready"
	ToolNoteListUnacked  = "note_list_unacked"
	ToolTicketCreate     = "ticket_create"
	ToolNoteSend         = "note_send"
	ToolTicketComment    = "ticket_comment"
	ToolNoteAck          = "note_ack"
	ToolTicketUpdate     = "ticket_update"
	ToolTicketLevel      = "ticket_level"
	ToolTicketStatements = "ticket_statements"
	ToolRequestAccess    = "request_access"
)

// Tools is the table, in the order the session sees it.
var Tools = []Tool{
	{ToolTicketGet, "Read one ticket of the project by its ID (a unique prefix is enough).",
		schema(`{"id":{"type":"string","description":"the ticket ID or a unique prefix of it"}}`, "id")},
	{ToolTicketSearch, "Find tickets of the project whose title or body contains the text. Search before filing.",
		schema(`{"text":{"type":"string"}}`, "text")},
	{ToolTicketListReady, "List your own tasks that are ready: open, unblocked, unclaimed.", schema(`{}`)},
	{ToolNoteListUnacked, "List the notes addressed to you that you have not acked. Read them at session start.", schema(`{}`)},
	{ToolTicketCreate, "File a task for a registered Builder of the project, or a note for one, for the architect, or for the chief. The author and run are recorded as yours. A task you file lands in the backlog, where it waits until a person schedules it, on your own ticket's track. A task's body holds the sections of the project's ticket template, the charter's where it overrides the built-in, each a level-two heading in any order, ## Spec change only where a studio living spec changes (the built-in's are ## Goal, ## Spec change, ## Inputs, ## Acceptance, and ## Notes). A task's acceptance criteria are list items under ## Acceptance in its body. Status, model, effort, test allowances, the track, and the public line are not yours to set.",
		schema(`{"type":{"type":"string","enum":["task","note"]},"to":{"type":"string","description":"who the ticket is for: a Builder, or for a note also architect or chief"},"title":{"type":"string"},"body":{"type":"string"},"priority":{"type":"integer","minimum":1,"maximum":3,"description":"1 high, 2 normal, 3 low"},"urgent":{"type":"boolean"},"depends_on":{"type":"array","items":{"type":"string"}}}`, "type", "to", "title")},
	{ToolNoteSend, "Send a note to a registered Builder of the project, to the architect, or to the chief. It is read at the addressee's next session start.",
		schema(`{"to":{"type":"string"},"title":{"type":"string"},"body":{"type":"string"},"urgent":{"type":"boolean"}}`, "to", "title")},
	{ToolTicketComment, "Append a comment to one of your own tickets: your ticket, or a note or task addressed to you. Post your summary on your ticket this way.",
		schema(`{"id":{"type":"string"},"text":{"type":"string"}}`, "id", "text")},
	{ToolNoteAck, "Mark a note addressed to you as read.", schema(`{"id":{"type":"string"}}`, "id")},
	{ToolTicketUpdate, "Declare the outcome of your run when the ticket cannot be completed: status failed with a reason (" + strings.Join(Reasons, ", ") + ") and a detail; for " + ReasonSpecQuestion + ", the statement questioned in statement, a living spec statement's ID or a candidate's, or under an old spec the heading of the section questioned, and the question in detail; for work the diff limit would refuse, your estimate of its diff and the limit it needs, in lines. The run command applies it after your session; you change no other field.",
		schema(`{"status":{"type":"string","enum":["failed"]},"reason":{"type":"string","enum":`+enum(Reasons)+`},"statement":{"type":"string"},"detail":{"type":"string"},"diff_estimate":{"type":"integer","minimum":1},"diff_limit_needed":{"type":"integer","minimum":1}}`, "status", "reason")},
	{ToolTicketLevel, "Report your pull request's risk level, the highest of your changed files' levels on the risk levels' table, 1 to 5, before you stop. A later call replaces an earlier one.",
		schema(`{"level":{"type":"integer","minimum":1,"maximum":5}}`, "level")},
	{ToolTicketStatements, "Report, for a ticket whose spec row names a living spec, each statement of it your work builds or relies on, before you stop: its ID or candidate's ID with the tests that check it, each a package's path and a test's name (internal/example TestWhatItChecks) or a script test's file, or state " + strings.Join(ticket.StatementStates, " or ") + " with why. A later call replaces an earlier one.",
		schema(`{"items":{"type":"array","description":"each {\"id\": ..., \"tests\": [...]} or {\"id\": ..., \"state\": ..., \"why\": ...}","items":{"type":"object","properties":{"id":{"type":"string"},"tests":{"type":"array","items":{"type":"string"}},"state":{"type":"string","enum":`+enum(ticket.StatementStates)+`},"why":{"type":"string"}},"required":["id"],"additionalProperties":false}}}`, "items")},
	{ToolRequestAccess, "Ask for a command your policy refuses. Give the exact command, the denial you received, what the command is for, and the allow rule you propose; an urgent note goes to the architect. Then declare blocked-by-policy with ticket_update.",
		schema(`{"command":{"type":"string"},"denial":{"type":"string"},"purpose":{"type":"string"},"rule":{"type":"string"}}`, "command", "denial", "purpose", "rule")},
}

// enum is list as a JSON list, a schema's enum written from the one list its
// values are held to.
func enum(list []string) string {
	raw, _ := json.Marshal(list)
	return string(raw)
}

// schema builds a JSON Schema object with the given properties, the required
// names, and no other property allowed.
func schema(properties string, required ...string) json.RawMessage {
	req, _ := json.Marshal(required)
	if required == nil {
		req = []byte("[]")
	}
	return json.RawMessage(`{"type":"object","properties":` + properties + `,"required":` + string(req) + `,"additionalProperties":false}`)
}

// ToolNamed returns the table entry for name.
func ToolNamed(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}
