// Package ticket owns the ticket and run-record model, the per-ticket JSON
// files in a project's records repo, the SQLite index, and the sync that
// keeps the records repo pushed.
package ticket

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
)

// SchemaVersion is the record format this binary writes, for tickets, run
// records, and the pause alike. Version 1 is read as version 2, version 2 as
// version 3 with the levels' and the roster's fields empty, version 3 as
// version 4 with the shadow fields empty, version 4 as version 5 with the
// tally's fields absent (schema.go), version 5 as version 6 with nothing
// changed but its number (RoundsVersion), version 6 as version 7 the same
// way, a shadow's continuation absent, and version 7 as version 8 with a
// ticket's lane read out of its status (laneUp); any other is refused, naming
// it.
const SchemaVersion = 8

// RoundsVersion is the records version from which a ticket's rounds and a run
// record's round count the ticket's rounds as a person counts them, round 1
// its opening pull request (Ticket.Rounds, RunRecord.Round). A record written
// before it is read at SchemaVersion with its counts kept as written, in the
// old meaning: a ticket's, the runs on its branch since a person's last
// ready; a record's, on a round's claim the continued run's round plus one,
// on the write in place of a round's claim at the old cap, at the limit on a
// round's runs, or on a settled pull request the continued run's own, and on
// a gate-again its session run's. No count is converted; a reader of the
// counts goes by the version a run record was written at (RunRecord.Written).
const RoundsVersion = 6

// Ticket types.
const (
	TypeTask    = "task"
	TypeNote    = "note"
	TypeDispute = "dispute"
)

// Task statuses. StatusBacklog is a task filed and waiting for a person to
// schedule it, which the daemon never picks. StatusBlocked is a task whose
// run ended on the work's own account with its branch at origin, written by a
// run alone and left by a person's ready or a close; or one whose round waits
// for the Chief's approval (WaitsForApproval), written by the poll's move on a
// request for changes or in a claim's place, and left by an approval or a
// close alone.
const (
	StatusBacklog          = "backlog"
	StatusReady            = "ready"
	StatusClaimed          = "claimed"
	StatusInProgress       = "in_progress"
	StatusVerifying        = "verifying"
	StatusInReview         = "in_review"
	StatusChangesRequested = "changes_requested"
	StatusBlocked          = "blocked"
	StatusDone             = "done"
	StatusFailed           = "failed"
)

// Note and dispute statuses.
const (
	StatusOpen  = "open"
	StatusAcked = "acked"
	StatusRuled = "ruled"
)

// Priorities, lowest number first.
const (
	PriorityHigh   = 1
	PriorityNormal = 2
	PriorityLow    = 3
)

var statusesByType = map[string][]string{
	TypeTask:    {StatusBacklog, StatusReady, StatusClaimed, StatusInProgress, StatusVerifying, StatusInReview, StatusChangesRequested, StatusBlocked, StatusDone, StatusFailed},
	TypeNote:    {StatusOpen, StatusAcked},
	TypeDispute: {StatusOpen, StatusRuled},
}

// parkedFrom are where a person's move takes a task to the backlog from, but for
// a blocked one that waits for the Chief's approval.
var parkedFrom = []string{StatusReady, StatusFailed, StatusBlocked}

// StatusesFor returns the legal statuses for a ticket type, in lifecycle order.
func StatusesFor(typ string) []string { return statusesByType[typ] }

// Types lists the ticket types.
func Types() []string { return []string{TypeTask, TypeNote, TypeDispute} }

// Ticket is one record in records/tickets/<id>.json.
type Ticket struct {
	ID            string `json:"id"`
	SchemaVersion int    `json:"schema_version"`
	Project       string `json:"project"`
	// To is who the ticket is for: a Builder for a task; a Builder, the
	// architect, or the chief for a note. Version 1 named it builder; a record
	// written before the Chief's role was named chief may name it mayor, the
	// Chief's old name, read as chief (readOld).
	To       string `json:"to"`
	Type     string `json:"type"`
	Status   string `json:"status"`
	Priority int    `json:"priority"`
	Urgent   bool   `json:"urgent"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	// Acceptance is the criteria a task held in a field of its own before its
	// body's Acceptance list took them. No command writes it now and the
	// schema no longer requires it; an old record's is kept as written, an
	// empty list among it (omitzero: omitempty would drop that list at the
	// record's next write), shown by `ticket get` and carried by the export,
	// and never counted by preflight or put in a run's prompt. A ticket
	// written now has no such key.
	Acceptance    []string `json:"acceptance,omitzero"`
	DependsOn     []string `json:"depends_on"`
	TestAllowance []string `json:"test_allowance"`
	Model         string   `json:"model,omitempty"`
	Effort        string   `json:"effort,omitempty"`
	// Level is a task's risk level, 1 to 5: the Architect's estimate at filing
	// of its pull request's level, which picks the Builder (preflight's tier
	// rule). 0 where none was set, on a task filed before records version 3 or
	// by a Builder through the bridge, which scheduling, a move to ready, an
	// update --to of a ready task, and preflight refuse. A note takes none.
	Level int `json:"level,omitempty"`
	// Tags are a task's tags, each as its word, which replace its Builder
	// table's on its runs' records. A task only.
	Tags []string `json:"tags,omitempty"`
	// Limits are limits for this ticket's runs alone, for work that is large
	// by nature and cannot be split: each key that is set wins over the
	// Builder's own (LimitsOver). Only a person sets them, as with
	// TestAllowance, and the reason goes in the body. A task only.
	Limits *config.Limits `json:"limits,omitempty"`
	// TestsForExistingCode is a person's word that the task's tests are for
	// code that exists, false when absent. Nothing before the merge goes by
	// it: no gate is handed it, and a ticket that sets it runs as one that
	// does not. Only a person sets it, as with TestAllowance, and the reason
	// goes in the body. A task only.
	TestsForExistingCode bool `json:"tests_for_existing_code,omitempty"`
	// AllowBelowTier is a person's word that the task may run on a Builder
	// whose entry's tier is below its level, false when absent: preflight
	// takes it there, its record marked below_tier. Only a person sets it, as
	// with TestAllowance, and the reason goes in the body. A task only.
	AllowBelowTier bool `json:"allow_below_tier,omitempty"`
	// ContractAllowance is a person's word that the task's run may add,
	// change, or remove the files it names under its Builder's contract
	// paths, each an exact path as TestAllowance takes one; absent for none.
	// The gate's breaking-change check runs on them all the same. Only a
	// person sets it, as with TestAllowance, and the reason goes in the body.
	// A task only.
	ContractAllowance []string `json:"contract_allowance,omitempty"`
	// Shadow is the Builder to shadow the task: another registered Builder on
	// its Builder's repository, whose entry takes work, which the daemon
	// starts a shadow run as once the real run has claimed, only inside an
	// open batch of that Builder's in the charter with room (owedNone in
	// internal/daemon/shadows.go). The Architect's at
	// create or update, with a line of reason in the body; the Chief's veto
	// clears it (--no-shadow); never a Builder's filing. A task only.
	Shadow string `json:"shadow,omitempty"`
	// Fixes is the task whose pull request's findings this one answers, a
	// task of the same project and never itself, set at create and update
	// with --fixes and cleared with --no-fixes, so a chain of fixes can be
	// followed. A task only.
	Fixes string `json:"fixes,omitempty"`
	// PublicLine is the one past-tense sentence a task's public commit
	// carries, with its kind, written at filing (`ticket create --public-line`)
	// and replaced by `ticket update`: required of a task whose Builder's
	// repository the charter's [mirror] publishes, at filing, its schedule, a
	// move to ready, and the claim, and never cleared there; optional
	// elsewhere. `saasy publish` takes it as the commit's message of the merge
	// that names the task. Left out when unset (omitzero, its zero value no
	// line). A task only.
	PublicLine PublicLine `json:"public_line,omitzero"`
	// Track is the studio track the task belongs to, by its ID, held at
	// filing to a track the studio's last synced commit holds opened, and
	// required at the claim once that commit holds tracks; never judged again
	// after, a merged or closed track's tickets keeping its ID. A task a
	// Builder files through the bridge takes its run's ticket's. A task only.
	Track string `json:"track,omitempty"`
	// Retries is how many times the daemon has returned the task for another
	// try after a run that failed through no fault of its own, two at most: 0
	// when absent, as on a ticket written before. A person's return of the
	// ticket to ready sets it back to 0.
	Retries int `json:"retries,omitempty"`
	// Rounds is the task's round, as the person who reads its pull request
	// counts it: 1, its opening pull request, from its first run's claim
	// (Service.ClaimRun), and one more at each request for changes the daemon's
	// poll moves it to changes_requested on (MarkReviews), in that write.
	// Nothing else raises it, and nothing lowers it: the runs inside a round, a
	// fresh branch, and a person's move to ready leave it. 0 when absent, as on
	// a ticket no run has claimed since records version 6 (RoundsVersion), read
	// as round 1 (Round). Written by saasy alone.
	Rounds int `json:"rounds,omitempty"`
	// Approved is the highest round of the task the Chief approved to start
	// past its Builder's threshold (config.Builder.Threshold), 0 when absent:
	// none. Written by a person's `saasy ticket approve` alone (Service.Approve),
	// one round at a time; the take refuses any change of it from the
	// Architect's clone, as it refuses a person's other fields.
	Approved int `json:"approved,omitempty"`
	// ReturnedBy is the run whose return made the task's current move to ready
	// or changes_requested: the daemon's retry, its return again from the
	// branch, or a round sent back with nothing committed, each writing its
	// run in the write of its move (Service.Retry, AgainFromBranch,
	// TransitionBack). Every other move clears it, a person's, a claim, and the
	// poll's, so a task at ready holding none was moved there by a person
	// (ReadiedByHand). "" when absent, as on a ticket written before. Written
	// by saasy alone.
	ReturnedBy string `json:"returned_by,omitempty"`
	// RoundRuns are the claims of the task's current round that would start a
	// session, a new run's claim and a round's, each counted at the claim and
	// held to the limits' runs_per_round there (Service.ClaimRun, ClaimRound):
	// a run that then fails at its launch is counted all the same, its claim
	// made. The count starts again at the poll's move to changes_requested on a
	// request for changes (MarkReviews) and at a person's move to ready, which
	// leaves Rounds. 0 when absent, as on a ticket written before. Written by
	// saasy alone.
	RoundRuns int `json:"round_runs,omitempty"`
	// HoldsLane is set while the task holds a repo Builder lane: from a run's
	// claim, whatever its status and its runs become, until it is done or in the
	// backlog (endHolds). Written by saasy alone; a claim by hand with no run
	// (`saasy ticket claim`) takes none.
	HoldsLane bool `json:"holds_lane,omitempty"`
	// GateAgainOwed is the run whose verified commit the daemon is to have
	// judged again with no new session, "" for none: written with the retry
	// that counts it (Service.RetryGate), and cleared by every move out of
	// failed (endHolds), the gate-again's own claim among them, and where the
	// daemon settles it unmade (Service.SettleGateAgain). Written by saasy
	// alone.
	GateAgainOwed string `json:"gate_again_owed,omitempty"`
	// LastReview is the mark of the daemon's poll: the host's ID of the last
	// review it read on the pull request of the task's latest run, "" when
	// absent, as on a ticket written before or one no review was read on. Only
	// the reviews after it are read again. It belongs to the pull request: the
	// run's write that opens one clears it (Service.TransitionOpened), and
	// nothing a person does.
	LastReview string `json:"last_review,omitempty"`
	// ReviewRequest is the Architect's request for changes on the pull
	// request of the task's latest run, each replacing the one before; nil
	// for none. `saasy ticket request-changes` writes it, and the take passes
	// any other write of it from the Architect's clone but those that touch
	// the request review_post names (requestTaken in take.go), so the daemon
	// holds its text to CheckRequest again before it posts it as saasy's
	// reviewer App where the charter allows (internal/daemon/post.go). A task
	// only.
	ReviewRequest *ReviewRequest `json:"review_request,omitempty"`
	// ReviewPost is the daemon's post of a request: written by the daemon's
	// poll alone, and held by the take as the run is; nil where no post has
	// begun. A task only.
	ReviewPost *ReviewPost `json:"review_post,omitempty"`
	// MergeReady is the Architect's word that the pull request is ready to
	// merge. It is stale, and never acted on, once the round, the verified
	// commit, or the pull request's head is another, or beside a request for
	// changes of its round and its commit that it does not name
	// (UnseenRequest), and is not cleared then. A task only.
	MergeReady *MergeReady `json:"merge_ready,omitempty"`
	// MergeAsk is written by the daemon alone. It stays when its word is
	// replaced or taken away, until the daemon says something of a new word
	// (AskOfWord). A task only.
	MergeAsk *MergeAsk `json:"merge_ask,omitempty"`
	// Merge is written by the daemon alone, before it asks the code host for
	// the merge, and stays for good. A task only.
	Merge *Merge `json:"merge,omitempty"`
	// Request is set on a note that asks for a policy change, filed by a
	// Builder's run through the bridge (`request_access`). Every field is
	// required when it is present.
	Request  *AccessRequest `json:"request,omitempty"`
	Comments []Comment      `json:"comments"`
	Version  int            `json:"version"`
	Author   string         `json:"author"`
	Machine  string         `json:"machine"`
	// Run is the ID of the Builder run that filed the ticket, set by the
	// bridge's broker and by no human command. Empty for a ticket a person
	// filed.
	Run       string    `json:"run,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Comment is one entry in a ticket's comment list.
type Comment struct {
	Author string    `json:"author"`
	At     time.Time `json:"at"`
	Text   string    `json:"text"`
	// Run is the Builder run that wrote the comment, as on Ticket.
	Run string `json:"run,omitempty"`
}

// AccessRequest is what a Builder asks for when a command it needs is
// refused: the exact command, the denial it received, what the command is
// for, and the allow rule it proposes. The Chief reads it and changes the
// preset or the Builder's policy, or does not.
type AccessRequest struct {
	Command string `json:"command"`
	Denial  string `json:"denial"`
	Purpose string `json:"purpose"`
	Rule    string `json:"rule"`
}

// ReviewRequest is a request for changes the Architect filed on a task's
// pull request: ID, rq- and 16 lowercase hex digits; Text, what it asks;
// Commit, the latest record's verified commit when it was filed, which it was
// written on; and Round, the ticket's round then. The daemon posts it on that
// commit, in that round, alone.
type ReviewRequest struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Commit string `json:"commit"`
	Round  int    `json:"round"`
}

// ReviewPost is the daemon's post of a request: Request, the ID of the
// request it is for; PostingAt, written before anything is sent; Review, the
// host's ID of the review that posted it, with PostedAt, when that was
// written; or, in place of them, Left, why the request was left to a person
// to post, where whether it went out could not be told.
type ReviewPost struct {
	Request   string    `json:"request"`
	PostingAt time.Time `json:"posting_at"`
	Review    string    `json:"review,omitempty"`
	PostedAt  time.Time `json:"posted_at,omitzero"`
	Left      string    `json:"left,omitempty"`
}

// Posting reports whether the post is under way: no review recorded and
// none left to a person.
func (p *ReviewPost) Posting() bool { return p != nil && p.Review == "" && p.Left == "" }

// PublicLine is a task's public line: Text, the one past-tense sentence for
// a reader with no context that its public commit carries, and Kind, one of
// PublicKinds, which the publication's record keeps beside the line it
// published (Publication.Kind). Both or neither.
type PublicLine struct {
	Text string `json:"text"`
	Kind string `json:"kind"`
}

// PublicKinds are the kinds a public line takes, which a publication's record
// keeps beside the line it published (Publication.Kind).
var PublicKinds = []string{"added", "changed", "fixed", "removed", "deprecated", "security", "internal"}

// MaxPublicLine bounds a public line, in characters.
const MaxPublicLine = 72

// CheckPublicLine holds a public line's text to its rules, the line's one
// home: one line, not empty, of at most MaxPublicLine characters, UTF-8 whose
// every character draws something (cli.Unseen) but the ASCII space, which
// neither begins nor ends it. So a line break and every control character, a
// zero-width or direction character, a soft hyphen, a byte-order mark, a
// variation selector, Unicode's other default-ignorable characters, the blank
// Braille pattern, and every space but U+0020, a no-break space among them,
// are refused, each named by its number and its place and never printed. A
// line is empty where it is "" or ASCII spaces alone; one of other spaces
// alone, a tab or a no-break space among them, is named as any line holding
// them is. The records' schema says the same of a ticket's public_line.text
// (ticket.v6.schema.json). It is held to these alone, never scanned for what
// may not go public: that is the publication's.
func CheckPublicLine(text string) error {
	if strings.Trim(text, " ") == "" {
		return errors.New("the public line is empty: it is one past-tense sentence for a reader with no context")
	}
	at := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		at++
		switch {
		case r == utf8.RuneError && size == 1:
			return fmt.Errorf("the public line holds the byte \\x%02x at character %d, which is no character: a line is UTF-8 text", text[i], at)
		case unicode.IsControl(r) || r == 0x2028 || r == 0x2029:
			return fmt.Errorf("the public line holds a line break or another control character, %U at character %d: it is one line, the public commit's whole message", r, at)
		case r != ' ' && cli.Unseen(r):
			return fmt.Errorf("the public line holds %U at character %d, a character that draws nothing or moves what is drawn: a line is text that shows, its one space the ASCII space", r, at)
		}
		i += size
	}
	switch {
	case text[0] == ' ':
		return errors.New("the public line holds a space at character 1: a line neither begins nor ends with a space")
	case text[len(text)-1] == ' ':
		return fmt.Errorf("the public line holds a space at character %d, its last: a line neither begins nor ends with a space", at)
	case at > MaxPublicLine:
		return fmt.Errorf("the public line is %d characters, and it is at most %d", at, MaxPublicLine)
	}
	return nil
}

// Check holds a public line to both its parts or neither, its text to the
// line's rules (CheckPublicLine) and its kind to one of PublicKinds.
func (l PublicLine) Check() error {
	switch {
	case l == PublicLine{}:
		return nil
	case l.Kind == "":
		return errors.New("the public line's text is given without its kind: a line has both")
	case l.Text == "":
		return fmt.Errorf("the public line's kind %q is given without its text: a line has both", l.Kind)
	}
	if err := CheckPublicLine(l.Text); err != nil {
		return err
	}
	if !slices.Contains(PublicKinds, l.Kind) {
		return fmt.Errorf("the public line's kind %q is not one of %s", l.Kind, strings.Join(PublicKinds, ", "))
	}
	return nil
}

// LimitsOver returns the limits a run of this ticket is held to: the
// ticket's own keys over the Builder's, and the defaults for what neither
// sets. The launcher, the broker, and the gate each take theirs from it
// (runner.LimitsFrom, bridge.CapsFrom, gate.LimitsFrom).
func (t *Ticket) LimitsOver(builder config.Limits) config.Limits {
	if t.Limits == nil {
		return builder.WithDefaults()
	}
	return t.Limits.Over(builder).WithDefaults()
}

// SetStatusByHand is a person's move of the ticket to status, as `saasy
// ticket update --status` makes it: status is one of the type's; a task is
// parked in the backlog from ready, failed, or blocked only, and leaves it for ready
// only, since the backlog waits for a person to schedule it; blocked is
// saasy's to write, and a task leaves it for ready or the backlog, or by a close, but
// one that waits for the Chief's approval, which the service refuses any
// move of (Service.moveByHand); a refused move out of it names those ways,
// and the gate-again a run that ended at a cap is taken up by, which is no
// move of this, its ends in the words of the run package's, which this
// package cannot import and a test there holds these to. Every
// move it makes clears the run that sent the ticket back (ReturnedBy), being
// a person's; and a return to ready starts the daemon's counts of retries and
// of the round's runs again, leaving the ticket's round (Rounds), which a
// person's word continues inside, and the poll's mark, which belongs to the
// pull request and not to the person's word. A move it refuses changes
// nothing.
func (t *Ticket) SetStatusByHand(status string) error {
	if !contains(StatusesFor(t.Type), status) {
		return fmt.Errorf("ticket %s is a %s; %q is not one of its statuses (%s)", t.ID, t.Type, status, strings.Join(StatusesFor(t.Type), ", "))
	}
	ways := ""
	if t.Status == StatusBlocked {
		ways = fmt.Sprintf("; a blocked task leaves it three ways: `saasy ticket update %s --status ready`, which continues its branch, `saasy ticket update %s --status backlog`, which parks it, or `saasy ticket close %s`; and one whose run ended at its session's budget, its turns, or its own time limit, or at the run's bound, a fourth: `saasy run %s --gate-again`, which judges that run's commit as it stands, with no new session", t.ID, t.ID, t.ID, t.ID)
	}
	switch {
	case t.Status == StatusBacklog && status == StatusBacklog:
		return fmt.Errorf("ticket %s is in the backlog already; `saasy ticket schedule %s` moves it to ready", t.ID, t.ID)
	case t.Status == StatusBacklog && status != StatusReady:
		return fmt.Errorf("ticket %s is %s, and a task leaves the backlog for ready only (`saasy ticket schedule %s`), not for %s; to drop it, close it", t.ID, StatusBacklog, t.ID, status)
	case status == StatusBacklog && !contains(parkedFrom, t.Status):
		return fmt.Errorf("ticket %s is %s, and only a ready, a failed, or a blocked task is parked in the backlog: a claimed, running, or verifying one is a run's, one in review or with changes requested has its pull request open, and a done one is closed", t.ID, t.Status)
	case status == StatusBlocked:
		return fmt.Errorf("ticket %s: blocked is written by saasy, for a run whose session ended on the work's own account with its branch at origin or a round that waits for the Chief's approval, and by no person", t.ID)
	case t.Status == StatusBlocked && status != StatusReady && status != StatusBacklog:
		return fmt.Errorf("ticket %s is blocked, and not for %s%s", t.ID, status, ways)
	}
	t.Status, t.ReturnedBy = status, ""
	if status == StatusReady {
		t.Retries, t.RoundRuns = 0, 0
	}
	t.endHolds()
	return nil
}

// Round is the task's round (Rounds), 1 where none is counted: a ticket no
// run has claimed yet, whose first claim makes it 1, or one claimed before
// records version 6, whose opening pull request is its round 1 all the same.
func (t *Ticket) Round() int {
	return max(t.Rounds, 1)
}

// Unapproved reports whether the task's round needs an approval it does not
// hold: it is past threshold, the rounds of its Builder that start on their
// own (config.Builder.Threshold), and above the highest round the Chief
// approved (Approved). Every claim that would start a session there writes
// blocked in its place, whatever moved the ticket to where it is claimed.
func (t *Ticket) Unapproved(threshold int) bool {
	return t.Round() > threshold && t.Round() > t.Approved
}

// WaitsForApproval reports whether the task is blocked at a round that needs
// an approval it does not hold (Unapproved): a person's `saasy ticket
// approve` or a close is its way on, and a person's ready is refused, and so
// is a change of its Builder, whose threshold judges the wait, from a
// person's command or the Architect's clone.
func (t *Ticket) WaitsForApproval(threshold int) bool {
	return t.Type == TypeTask && t.Status == StatusBlocked && t.Unapproved(threshold)
}

// WaitComment is the comment of a write that leaves task id waiting for the
// Chief's approval, at the poll's move on a request for changes or in a
// claim's place: its round as the write reads it (RoundsPlace), the review
// the round would answer where there is one, and the two ways on.
func WaitComment(id, review string) string {
	answer := ""
	if review != "" {
		answer = fmt.Sprintf(" to answer review `%s`", review)
	}
	return fmt.Sprintf("round `%s` waits for the Chief's approval%s: `saasy ticket approve %s`, or `saasy ticket close %s`", RoundsPlace, answer, id, id)
}

// ReadiedByHand reports whether the task stands at ready as a person's move
// left it, holding no run that sent it back (ReturnedBy), which is how the
// records keep who made its last move to ready, for a round to choose its
// pull request by: a person's move writes no comment of its own, a
// schedule's alone saying so, and every return of the machine's writes its
// run there, whatever it counted. The counts tell nothing of it: a first run's gate failure
// judged again from the branch counts nothing, and a count a person's move
// leaves is still a person's move. A hand edit of the ticket's file to ready
// that leaves the run set is told as the machine's, which costs a cycle and
// never a second pull request. The take reads the same (clearedByHand).
func (t *Ticket) ReadiedByHand() bool {
	return t.Status == StatusReady && t.ReturnedBy == ""
}

// BuilderAuthor is the author recorded on what a Builder's run writes:
// "builder:" and the Builder's name, a form no human handle takes, so
// agent-written content is told apart from the Chief's and the Architect's.
func BuilderAuthor(builder string) string { return "builder:" + builder }

// RunRecord is one record in records/runs/<run_id>.json. The run command
// writes it at each transition of its ticket, in the same commit, and it
// grows as the run goes. Its shared fields, every role's the same, sit at its
// top; the Builder's own sit in its part, "builder", whose fields read as the
// record's own (BuilderPart).
type RunRecord struct {
	RunID         string `json:"run_id"`
	SchemaVersion int    `json:"schema_version"`
	// Written is the version the record's file was written at, which the read
	// raises to SchemaVersion: set where it was read (validateRunJSON) or
	// written (Store.WriteRun), 0 on a record that was neither, held at
	// SchemaVersion (WrittenAt). The index keeps it beside the record.
	Written int    `json:"-"`
	Project string `json:"project"`
	// RunEntry is what the run ran as, written at the claim from the
	// Builder's table or the ticket's override: its fields read as the
	// record's own (rec.Model).
	RunEntry `json:"entry"`
	// ModelRan is the model the session reported; Swapped is true where the
	// model that answered is not the one asked for (a vendor's safety
	// buffering, a retired or refused model, a fallback partway through).
	ModelRan string `json:"model_ran,omitempty"`
	Swapped  bool   `json:"swapped,omitempty"`
	Ticket   string `json:"ticket"`
	// Attempt is what the run was to its ticket, copied at the claim: first;
	// again, a fresh try after a failed run; round, a run that continues the
	// ticket's branch; shadow, another Builder's quiet copy of a real run,
	// which no read of the ticket's runs takes. A gate-again's is its session
	// run's.
	Attempt string `json:"attempt"`
	// Level is the ticket's level and Tier its entry's tier; BelowTier is true
	// where the run was taken on an entry below its ticket's level, by one of
	// preflight's two exceptions; Tags are the ticket's tags where it has
	// some, else its Builder table's, each as its word. Copied at the claim
	// and never rewritten; a gate-again's are its session run's. A record
	// written before version 3 has none.
	Level     int      `json:"level,omitempty"`
	Tier      int      `json:"tier,omitempty"`
	BelowTier bool     `json:"below_tier,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	// TicketVersion, StudioCommit, and InputsDigest are what the run started
	// from: the ticket's version as its claim read it, a shadow's the version
	// of the ticket's text it was handed (Revised); the commit of the studio
	// its blueprints are read from, descriptive, absent where the studio has
	// none or cannot be read; and the fingerprint of the studio files the
	// ticket's spec and blueprints rows name, as they stood on disk
	// (run.Studio.InputsDigest), absent where one could not be read. A gate
	// judged again copies all three from the run it continues. A shadow is
	// skewed where its version or a digest of its is not its real run's. A
	// record written before version 5 has none.
	TicketVersion int    `json:"ticket_version,omitempty"`
	StudioCommit  string `json:"studio_commit,omitempty"`
	InputsDigest  string `json:"inputs_digest,omitempty"`
	// RulesCommit is the studio's commit the project's rules the session was
	// given were read at: the one the run's machine kept as last synced, and
	// for a shadow its real run's, so that a shadow started after a sync can
	// still be given what its real run was. A shadow whose real run's record
	// names none has the one its own machine kept, as a run of its own time
	// would. It may differ from StudioCommit,
	// which is where the studio stood. A gate judged again copies it from the
	// run it continues. Descriptive but for that: no view, export, or skew
	// works anything out from it, though a row of `saasy records export` shows
	// it as it shows every field. Absent where the machine kept no commit, on a
	// record that stands in place of a run that started no session, and on one
	// an older saasy wrote.
	RulesCommit string `json:"rules_commit,omitempty"`
	// ScanListDigest and ScanListCount are the studio's exact list the run
	// read for its gate's leak scan, at its claim, a shadow at its start, a
	// gate judged again at its own start and never copied: its fingerprint
	// (scan.List.Fingerprint) and how many entries it holds, the list the
	// scan matches whole. Descriptive, as the studio's commit is: no view,
	// export, or skew reads them. Absent from a record written by no run that
	// read one.
	ScanListDigest string `json:"scan_list_digest,omitempty"`
	ScanListCount  *int   `json:"scan_list_count,omitempty"`
	// Imported names the fields the one-time import of the hand-kept rows set
	// (`saasy records import-rows`), each once, among importedFields; a record
	// the import did not touch has none.
	Imported []string `json:"imported,omitempty"`
	// Status is the run's own state: where its ticket stood when the record
	// was last written. A run ends in_review, blocked, or failed; the daemon's
	// poll writes done when its pull request merged, and failed when it was
	// closed without merging.
	Status string `json:"status,omitempty"`
	// Unattended is true on a run the daemon started (`run --unattended`, a
	// gate-again among them), from its claim on, and absent on a run started
	// by hand: a daemon started after one that was killed adopts the first and
	// leaves the second alone.
	Unattended bool `json:"unattended,omitempty"`
	// Failure says where a failed run stopped and why.
	Failure   *RunFailure `json:"failure,omitempty"`
	SessionID string      `json:"session_id,omitempty"`
	// SessionEnd is what ended the session of a run whose session ran, one of
	// sessionEnds, which the daemon's judgement asks before any stage row;
	// LastMessage is the session's last message, with the run's secrets taken
	// out and then cut, which the next round's input reads.
	SessionEnd  string `json:"session_end,omitempty"`
	LastMessage string `json:"last_message,omitempty"`
	// CharterCommit is the commit of the project's charter the run read its
	// Builder from, and which of saasy's default rules are turned off; but a
	// shadow's default rules are by the charter's commit its real run's record
	// names, wherever that record names a RulesCommit. A record written before
	// the charter existed has none.
	CharterCommit string     `json:"charter_commit,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at,omitempty"`
	ExitStatus    *int       `json:"exit_status,omitempty"`
	// Outcome is the vendor's own label for how the session ended; Stopped is
	// true when the run stopped it.
	Outcome string `json:"outcome,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	// What the vendor said beside Outcome, which the daemon's judgement of a
	// failed run reads: the result's terminal reason, the HTTP status of the
	// request that ended the session (0 for none), the error the CLI put on
	// its last assistant line, and how many times it retried a request.
	TerminalReason string `json:"terminal_reason,omitempty"`
	APIErrorStatus int    `json:"api_error_status,omitempty"`
	APIError       string `json:"api_error,omitempty"`
	APIRetries     int    `json:"api_retries,omitempty"`
	// LoginFolder is saasy's own finding beside the vendor's words: the
	// launch found its subscription account's folder holding what Claude Code
	// does not write there, or could not move the run's history out of it,
	// which holds the account whatever APIError says. APIError keeps the
	// vendor's error where the vendor gave one, and is login_folder where it
	// gave none.
	LoginFolder bool `json:"login_folder,omitempty"`
	// CostUSD is what the run spent, by CostFrom's reckoning: harness, the
	// CLI's own figure; broker, at API rates; estimate, at API rates with
	// some of it estimated from a stream cut short. On an account whose kind is
	// in equivalentKinds (subscription or the removed plan kinds claude and
	// chatgpt), it is an API-rate equivalent and never money (CostEquivalent).
	// A record that names no account is counted as money.
	CostUSD  float64    `json:"cost_usd"`
	CostFrom string     `json:"cost_from,omitempty"`
	Turns    int        `json:"turns"`
	Tokens   *RunTokens `json:"tokens,omitempty"`
	// Denials are the tool calls the session was refused: the vendor's report
	// of them, or under Codex the guard's own record. DenialNotes are what that
	// record held that is no refused call (lines it does not read, a file past
	// its bound or not read), kept apart so that Denials counts refusals alone.
	Denials     []RunDenial `json:"denials,omitempty"`
	DenialNotes []string    `json:"denial_notes,omitempty"`
	// Limits are the limits the run was held to: the ticket's own keys over
	// the Builder's, and the defaults behind both.
	Limits *config.Limits `json:"limits,omitempty"`
	// UsageBefore and UsageAfter are the account's usage windows as the
	// session's first and last report of them gave them.
	UsageBefore    *RunUsage `json:"usage_before,omitempty"`
	UsageAfter     *RunUsage `json:"usage_after,omitempty"`
	TranscriptPath string    `json:"transcript_path,omitempty"`
	// Sources say which preset and templates the run used, and for each
	// whether it was the installed copy or the one built into the binary.
	Sources *RunSources `json:"sources,omitempty"`
	// Versions are the tools the run used, by name.
	Versions map[string]string `json:"versions,omitempty"`
	// Account is the named account the run spent, its name and kind and
	// never the vendor's account ID or email; Server is the account's server,
	// copied from it at the claim, which the daemon's hold reads. A record
	// written before them has neither.
	Account *RunAccount `json:"account,omitempty"`
	Server  string      `json:"server,omitempty"`
	Machine string      `json:"machine"`
	// BuilderPart is the Builder's own part of the record.
	BuilderPart `json:"builder"`
}

// RunEntry is a run's entry: its role, its kind, its harness, the exact
// model it asked for, and its effort.
type RunEntry struct {
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// BuilderEntry is the entry of a Builder's run: the Builder's kind, code
// where its table names none, its harness, and the model and effort the run
// asked for.
func BuilderEntry(kind, harness, model, effort string) RunEntry {
	if kind == "" {
		kind = config.KindCode
	}
	return RunEntry{Role: config.RoleBuilder, Kind: kind, Harness: harness, Model: model, Effort: effort}
}

// What a run is to its ticket (RunRecord.Attempt).
const (
	AttemptFirst  = "first"
	AttemptAgain  = "again"
	AttemptRound  = "round"
	AttemptShadow = "shadow"
)

var attempts = []string{AttemptFirst, AttemptAgain, AttemptRound, AttemptShadow}

// ImportedFix is the word RunRecord.Imported holds for a hand-kept row whose
// run_kind said fix, its ticket naming no ticket it fixes: the import's form
// of "a fix with no ticket named", read as a ticket's Fixes is.
const ImportedFix = "fix"

// importedFields are what RunRecord.Imported may name: the record's fields
// the import of the hand-kept rows sets, by their names, merged_commit among
// them, and ImportedFix.
var importedFields = []string{"level", "tier", "attempt", "pr_url", "behaviour_lines", ImportedFix, importedMerge}

// IsShadow reports whether the record is a shadow's.
func (r *RunRecord) IsShadow() bool { return r.Attempt == AttemptShadow }

// WrittenAt is the version the record was written at (Written), or, for one
// built in memory and never read nor written, SchemaVersion, the version it
// would be written at.
func (r *RunRecord) WrittenAt() int {
	if r.Written == 0 {
		return SchemaVersion
	}
	return r.Written
}

// FromBranch reports whether the record is a run that continues its ticket's
// branch, by its attempt alone: a round's, the write in place of a round's
// claim at the limit on its runs among them though it names no run it
// continues, and a round's gate-again, whose attempt is its session run's. A
// first run's gate-again names the run it continues and is none.
func (r *RunRecord) FromBranch() bool { return r.Attempt == AttemptRound }

// IsGateAgain reports whether the record is a gate judged again (`saasy run
// --gate-again`): a run that continues another and holds its verified commit
// from its claim, with no session of its own. It is no row of its own in the
// rows and the views, its verdict the run's it continues; the pull_requests
// view tells it by the same marks.
func (r *RunRecord) IsGateAgain() bool {
	return r.Continues != "" && r.VerifiedCommit != "" && r.SessionEnd == "" && r.SessionID == ""
}

// RunFiling is a bridge call a shadow made that would have filed, commented,
// or acknowledged, kept on its record in place of the board: the tool and its
// arguments, cut to MaxFilingArgs.
type RunFiling struct {
	Tool string `json:"tool"`
	Args string `json:"args"`
}

// MaxFilings bounds the filings a shadow's record keeps, and MaxFilingArgs
// the runes of one's arguments.
const (
	MaxFilings    = 50
	MaxFilingArgs = 4000
)

// RunAccount is the account a run spent, as its record names it: the name
// of the machine's [accounts.<server>.<name>] and its kind, the server the
// record's own.
type RunAccount struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// equivalentKinds are the accounts' kinds whose runs spend the person's plan,
// which their dollars only price, so that their cost is an API-rate
// equivalent and never money: subscription, on either server, and the two
// plan kinds since removed that past records keep as written, Claude's setup
// token ("claude") and Codex's plan login (config.AccountChatGPT). The
// index's views read the same list (plan_kind).
var equivalentKinds = []string{config.AccountSubscription, "claude", config.AccountChatGPT}

// CostEquivalent reports whether the run's cost is an API-rate equivalent
// and not money: its account's kind one of equivalentKinds. A record that
// names no account, written before records named one, is money, its kind
// unknown.
func (r *RunRecord) CostEquivalent() bool {
	return r.Account != nil && slices.Contains(equivalentKinds, r.Account.Kind)
}

// RunTokens are a run's five token counts.
type RunTokens struct {
	Input       int64 `json:"input"`
	Cached      int64 `json:"cached"`
	CacheWrites int64 `json:"cache_writes"`
	Output      int64 `json:"output"`
	Reasoning   int64 `json:"reasoning"`
}

// RunUsage is the account's usage at one report of a session: each window
// with its used share (0 to 1), its length in minutes, and its reset, a Unix
// time in seconds; and where the vendor said one, its word on the account
// (allowed, allowed_warning, rejected) and the window that word is of.
type RunUsage struct {
	Status  string        `json:"status,omitempty"`
	Window  string        `json:"window,omitempty"`
	Windows []UsageWindow `json:"windows"`
}

// UsageWindow is one of an account's usage windows.
type UsageWindow struct {
	Name     string  `json:"name"`
	Used     float64 `json:"used"`
	Minutes  int     `json:"minutes,omitempty"`
	ResetsAt int64   `json:"resets_at,omitempty"`
}

// Named is the window the usage's word is of, or nil.
func (u *RunUsage) Named() *UsageWindow {
	if u == nil {
		return nil
	}
	for i := range u.Windows {
		if u.Windows[i].Name == u.Window {
			return &u.Windows[i]
		}
	}
	return nil
}

// BuilderPart is the Builder's own part of a run record: its name, the branch
// and its commits, the push, the gate, the pull request and its merge, the
// round's fields, the host's rule, the declared outcome, and the paths left
// uncommitted.
type BuilderPart struct {
	// Builder is the Builder's name.
	Builder string `json:"name"`
	// Branch is the ticket branch, BaseCommit the commit it started from, and
	// VerifiedCommit the commit Collect verified, which the gate judged and
	// the push sent.
	Branch         string `json:"branch,omitempty"`
	BaseCommit     string `json:"base_commit,omitempty"`
	VerifiedCommit string `json:"verified_commit,omitempty"`
	// Pushed is true once the push of VerifiedCommit went through, or found
	// origin's branch at it already: the sweep of a Builder's clones reads it
	// from this machine's copy of the record, never from the clone.
	// Uncommitted are the paths the session left uncommitted in its clone, at
	// most MaxUncommitted, the last naming how many more when cut.
	Pushed      bool     `json:"pushed,omitempty"`
	Uncommitted []string `json:"uncommitted,omitempty"`
	// RefusedCommit is the branch's tip Collect fetched and refused (the
	// trailer, the branch, the descent, an empty net diff), never set with
	// VerifiedCommit: the sweep spares the clone that holds it, as it spares
	// one whose verified commit was not pushed.
	RefusedCommit string `json:"refused_commit,omitempty"`
	// CIWaits are the run's waits for a CI lane, each written as it starts and
	// as it ends, none where its gate got one at once. They are none of its
	// time limit's time (LatestEnd).
	CIWaits []CIWait `json:"ci_waits,omitempty"`
	// Continues is the run whose verified commit this run judges again, with
	// no session of its own (`saasy run --gate-again`): the session, its cost,
	// and its refused calls are in that run's record.
	Continues string `json:"continues,omitempty"`
	// Round is the ticket's round (Ticket.Round) at the run's claim, which
	// every claim of a Builder's real run writes under the records lock, and
	// so does every write in a claim's place: 1 on a ticket's first run, and on
	// a run that continues its branch the ticket's own round, never the
	// continued run's plus one. A gate-again's is its session run's. A record
	// written before records version 6 counts it otherwise (RoundsVersion).
	// Which kind of run a record is, a round among them, is its Attempt's to
	// say, never this.
	Round int `json:"round,omitempty"`
	// ContinuedCommit is the commit a run that continues a ticket's branch
	// continued it at, written in the run's first write, the claim's or the
	// cap's in its place; a gate-again's record carries its session run's, as
	// it carries Round. A record that does not say Pushed left origin's branch
	// there, and the next round continues it from there.
	ContinuedCommit string `json:"continued_commit,omitempty"`
	// ClaimedFrom is the status a round's claim took its ticket from,
	// changes_requested or ready, written by the claim's own write
	// (Service.ClaimRound), and carried by a gate-again's record from its
	// session run's as Round is, on no other record: the daemon's retry of a
	// round returns its ticket there.
	ClaimedFrom string `json:"claimed_from,omitempty"`
	// Rule is what the code host answered before the claim, whether it keeps
	// the run's identity from merging into the base branch without a person's
	// approval.
	Rule *RunRule `json:"rule,omitempty"`
	// Declared is the reason the Builder gave through the bridge's outcome
	// (cannot-complete, and the others the bridge takes), set by the run when
	// it read one, so that the daemon's judgement sees a declaration without
	// reading the failure's text.
	Declared string `json:"declared,omitempty"`
	// Question is, beside a declared spec-question, the statement the Builder
	// questioned and its question, so that a later reader takes it as data,
	// never from the failure's text; nil beside any other end.
	Question *RunQuestion `json:"question,omitempty"`
	// Statements are the Builder's statements report through the bridge's
	// ticket_statements, its last call's, none where it made none; a
	// gate-again's are its session run's.
	Statements []RunStatement `json:"statements,omitempty"`
	// AppleBuildTools are the paths under the user's temp folder that the
	// run's gate stages, and its session where it starts one, a gate-again
	// starting none, could read and write, where the Builder's charter turns
	// on Apple's build tools (policy.AppleTools.Openings), written from its
	// claim; none on any other run, so a record holding them is one of a run
	// with the opt-in on.
	AppleBuildTools []string `json:"apple_build_tools,omitempty"`
	// DiffEstimate and DiffLimitNeeded are what the Builder's ticket_update
	// said of a diff the run's limit would refuse: its estimate of the diff,
	// and the limit the work needs.
	DiffEstimate    int `json:"diff_estimate,omitempty"`
	DiffLimitNeeded int `json:"diff_limit_needed,omitempty"`
	// PRLevel is the level the Builder reported of its pull request through
	// the bridge's ticket_level, the highest of its files' on the risk levels'
	// table, 0 where it reported none; AboveLevel is true where it is above the
	// ticket's level, and the pull request is then read at its own. A
	// gate-again's are its session run's.
	PRLevel    int          `json:"pr_level,omitempty"`
	AboveLevel bool         `json:"above_level,omitempty"`
	Gate       []GateResult `json:"gate"`
	// GateNotes are what the gate wants the Chief to know that is not a
	// failure; DiffLines the size of the diff as its limit counts it.
	GateNotes []string `json:"gate_notes,omitempty"`
	DiffLines int      `json:"diff_lines,omitempty"`
	// BehaviourLines are the diff's lines in files that are neither tests
	// (the repository's test_files) nor documents (*.md), as the gate counted
	// them on every run it judged: descriptive, read by no rule, and nil on a
	// run the gate counted nothing of, 0 a count.
	BehaviourLines *int   `json:"behaviour_lines,omitempty"`
	PRURL          string `json:"pr_url,omitempty"`
	// MergedCommit is the commit the pull request merged as, and MergedHead
	// its head at the merge, written by the daemon's poll that saw the merge:
	// a head that is not VerifiedCommit was pushed after the gate, and
	// BehaviourLines are an earlier head's.
	MergedCommit string `json:"merged_commit,omitempty"`
	MergedHead   string `json:"merged_head,omitempty"`
	// StudioCommitEnd and InputsDigestEnd are, on a shadow's record, the
	// studio's commit at its end, descriptive, and its ticket's Inputs digest
	// taken again then, which an Inputs file edited during the shadow makes
	// not its real run's InputsDigest.
	StudioCommitEnd string `json:"studio_commit_end,omitempty"`
	InputsDigestEnd string `json:"inputs_digest_end,omitempty"`
	// ShadowOf is, on a shadow's record, the real run it shadows, whose base
	// and tags it took, and its first run that run's limits, a later run taking
	// the ticket's as they stand, the ticket's first real run for every run of
	// its shadow; Filings what its bridge kept in place of the board.
	ShadowOf string      `json:"shadow_of,omitempty"`
	Filings  []RunFiling `json:"filings,omitempty"`
	// ShadowContinues is, on a shadow's record after its ticket's first, the
	// shadow run it continues: its ticket's newest shadow record at its start.
	// Never Continues, which names the run a gate judged again continues.
	ShadowContinues string `json:"shadow_continues,omitempty"`
	// Continuation is, on a shadow's record whose end waited, how it was
	// continued and the answer given (`saasy ticket continue-shadow`): kept
	// on the shadow's own record, never on its ticket, so that the real run
	// never reads it. Records version 7.
	Continuation *ShadowContinuation `json:"continuation,omitempty"`
	// DeclaredWords are, on a shadow's record, the words its Builder declared
	// its outcome with, beside a reason that is not a spec-question, whose
	// words are its question's text: a real run's go to its ticket, and a
	// shadow's stay here, at most MaxQuestion characters. Records version 7.
	DeclaredWords string `json:"declared_words,omitempty"`
	// Held is, on a shadow's record written in place of a run that started
	// nothing, why: so that the record says it, and is told by it rather than
	// by its shape. Records version 7.
	Held *ShadowHeld `json:"held,omitempty"`
	// SentBack is, on a failed shadow's record, that its run continued the
	// shadow's branch, that the server or an interrupt ended its session, and
	// that its collect found nothing committed: a fact the run writes from its
	// collect's answer, never read from empty commit fields, so that the run
	// is not judged, spends no retry, and is passed over for the next run's
	// input. Records version 7.
	SentBack bool `json:"sent_back,omitempty"`
	// LeaseRefused is, on a failed shadow's record, that origin refused its
	// push under its lease, the branch deleted or moved there since, a
	// person's act: the shadow waits, and no gate-again takes its commit up.
	// Records version 7.
	LeaseRefused bool `json:"lease_refused,omitempty"`
}

// CIWait is one wait of a run for a CI lane, by the wall clock. To is nil while
// the run waits, and stays so on the record of one that ended without writing
// it.
type CIWait struct {
	From time.Time  `json:"from"`
	To   *time.Time `json:"to,omitempty"`
}

// LimitsHeld are the limits the run is held to: its record's, and the default
// for each key the record leaves out.
func (r *RunRecord) LimitsHeld() config.Limits {
	if r.Limits == nil {
		return config.DefaultLimits
	}
	return r.Limits.WithDefaults()
}

// Waited is what the run's waits for a CI lane add up to, which every clock
// that counts from the run's start leaves out. A wait with no end counts as the
// longest one the run's limits allow, ci_wait_timeout, since nothing but the
// run can say how long it has waited; once the run has ended, no further than
// that end.
func (r *RunRecord) Waited() time.Duration {
	var waited time.Duration
	for _, w := range r.CIWaits {
		if w.To != nil {
			waited += w.To.Sub(w.From)
			continue
		}
		open := r.LimitsHeld().CIWaitTimeout.Std()
		if r.EndedAt != nil {
			open = min(open, max(0, r.EndedAt.Sub(w.From)))
		}
		waited += open
	}
	return waited
}

// LatestEnd is when the run's time limit is over, by its record alone: its
// start, run_timeout, and its waits for a CI lane.
func (r *RunRecord) LatestEnd() time.Time {
	return r.StartedAt.Add(r.LimitsHeld().RunTimeout.Std() + r.Waited())
}

// Minutes is how long the run took from its start to its end, its waits for a
// CI lane left out, for the scores; false while its record has no end.
func (r *RunRecord) Minutes() (float64, bool) {
	if r.EndedAt == nil {
		return 0, false
	}
	return max(0, r.EndedAt.Sub(r.StartedAt)-r.Waited()).Minutes(), true
}

// ShadowHeld is why a shadow's record was written in place of a run that
// started nothing, blocked, with no session: Why, a HeldWhy; Said, the words
// (HeldSaid), made printable, scrubbed of the run's secrets, and cut at
// MaxQuestion characters; and for HeldAtRunsLimit, the limit (runs_per_round)
// and the runs its round had counted.
type ShadowHeld struct {
	Why   HeldWhy `json:"why"`
	Said  string  `json:"said"`
	Limit int     `json:"limit,omitempty"`
	Runs  int     `json:"runs,omitempty"`
}

// HeldWhy is why a shadow's run started nothing (ShadowHeld.Why).
type HeldWhy string

// The reasons a shadow's run starts nothing: its round's runs at their limit,
// counted on its own records; a gate-again it was owed, which could not take
// its run up or start; or a session run it was owed, refused before it
// started; each so that the shadow waits to be continued again.
const (
	HeldAtRunsLimit      HeldWhy = "runs_per_round"
	HeldGateAgainRefused HeldWhy = "gate_again_refused"
	HeldRefused          HeldWhy = "refused"
)

// HeldSaid is the words a shadow's write in place of a run that started
// nothing says for why, the one place they are built: for HeldAtRunsLimit, the
// limit and the runs counted; for the others, detail, the refusal's own words.
func HeldSaid(why HeldWhy, limit, runs int, detail string) string {
	switch why {
	case HeldAtRunsLimit:
		return fmt.Sprintf("the runs of its round are at the limit of %d (runs_per_round), %d counted on its own records", limit, runs)
	case HeldGateAgainRefused:
		return "the gate-again it was owed did not start or did not take its run up: " + detail
	case HeldRefused:
		return "the run it was owed was refused before it started: " + detail
	}
	return string(why) + ": " + detail
}

// StartedNothing reports whether rec is a shadow's write in place of a run
// that started nothing for a refusal of its own (HeldGateAgainRefused,
// HeldRefused), which says nothing of the work: the walks back from a
// shadow's newest record pass over it, and stop at the write at its round's
// runs, as a real run's walk stops at the write at the limit.
func StartedNothing(rec *RunRecord) bool {
	return rec.Held != nil && (rec.Held.Why == HeldGateAgainRefused || rec.Held.Why == HeldRefused)
}

// ShadowContinuation is a waiting shadow's continuation: As, ContinueReady,
// which starts its retries and its round's runs again with a new run, or
// ContinueGateAgain, which judges its verified commit again with no session;
// At and By, when and by whom; and Answer, what its next run is handed in
// place of the ticket's comments, "" for none, at most MaxAnswer characters.
type ShadowContinuation struct {
	As     ContinueAs `json:"as"`
	At     time.Time  `json:"at"`
	By     string     `json:"by"`
	Answer string     `json:"answer,omitempty"`
}

// ContinueAs is how a waiting shadow is continued (ShadowContinuation.As).
type ContinueAs string

// The ways a waiting shadow is continued: as a person's ready, or as a
// person's gate-again.
const (
	ContinueReady     ContinueAs = "ready"
	ContinueGateAgain ContinueAs = "gate-again"
)

// MarkedShadows are the shadow records among runs of ticket t by the Builder
// its mark names now, in t's project: every reader of a ticket's shadow reads
// these alone, the shadows' view among them (indexSchema), so that a mark
// moved after a shadow ran starts the new Builder's own history, handed
// nothing of another Builder's; none where the mark is cleared.
func MarkedShadows(t *Ticket, runs []*RunRecord) []*RunRecord {
	var marked []*RunRecord
	for _, r := range runs {
		if r.IsShadow() && t.Shadow != "" && r.Builder == t.Shadow && r.Ticket == t.ID && r.Project == t.Project {
			marked = append(marked, r)
		}
	}
	return marked
}

// GradedShadows are the shadow records among runs of ticket t, in its
// project, whose last try is its shadow's result: the Builder's its mark
// names (MarkedShadows), or, where no mark stands, the Chief's veto having
// cleared it, the Builder's whose shadow ran last, so that a shadow that ran
// before the veto is graded still while it is continued no more. The shadows'
// view (indexSchema, marked) and the keep of a ticket's folders read it.
func GradedShadows(t *Ticket, runs []*RunRecord) []*RunRecord {
	if t.Shadow != "" {
		return MarkedShadows(t, runs)
	}
	var mine []*RunRecord
	for _, r := range runs {
		if r.IsShadow() && r.Ticket == t.ID && r.Project == t.Project {
			mine = append(mine, r)
		}
	}
	newest := NewestRecord(mine)
	if newest == nil {
		return nil
	}
	return MarkedShadows(&Ticket{ID: t.ID, Project: t.Project, Shadow: newest.Builder}, mine)
}

// MaxAnswer bounds the characters of an answer a shadow is given, the most a
// round's input gives of one comment.
const MaxAnswer = 8000

// RunQuestion is a Builder's question on a statement, a spec-question: the
// statement, a living spec statement's ID or a candidate's, or under an old
// spec the heading of the section questioned; and its text, the run's
// secrets taken out, cut at MaxQuestion runes.
type RunQuestion struct {
	Statement string `json:"statement"`
	Text      string `json:"text"`
}

// RunStatement is one item of a run's statements report: a living spec
// statement's ID or a candidate's, and the tests that check it, each a
// package's path and a test's name or a script test's file; or, where none
// does, its State, StatementNotBuilt or StatementThoughtWrong, and why.
type RunStatement struct {
	ID    string   `json:"id"`
	Tests []string `json:"tests,omitempty"`
	State string   `json:"state,omitempty"`
	Why   string   `json:"why,omitempty"`
}

// The states of a statement reported with no test (RunStatement.State).
const (
	StatementNotBuilt     = "not-built"
	StatementThoughtWrong = "thought-wrong"
)

// StatementStates lists them.
var StatementStates = []string{StatementNotBuilt, StatementThoughtWrong}

// MaxQuestion bounds the runes of a question's text on a record and of a
// reported statement's why; MaxStatements the items of a statements report,
// and MaxStatementTests the tests of one.
const (
	MaxQuestion       = 2000
	MaxStatements     = 200
	MaxStatementTests = 20
)

// check refuses a statements report's item not of its form: an ID, then tests
// alone or a state of StatementStates with why, each within its bound.
func (s RunStatement) check() error {
	switch {
	case s.ID == "":
		return errors.New("a reported statement names its ID")
	case len(s.Tests) > 0 && (s.State != "" || s.Why != ""):
		return fmt.Errorf("the statement %s is reported with tests and with a state or a why, and it takes one or the other", s.ID)
	case len(s.Tests) > MaxStatementTests:
		return fmt.Errorf("the statement %s is reported with %d tests, and an item takes at most %d", s.ID, len(s.Tests), MaxStatementTests)
	case slices.Contains(s.Tests, ""):
		return fmt.Errorf("the statement %s is reported with an empty test", s.ID)
	case len(s.Tests) == 0 && (!contains(StatementStates, s.State) || s.Why == ""):
		return fmt.Errorf("the statement %s is reported with no test, and then takes a state, %s, with why", s.ID, strings.Join(StatementStates, " or "))
	case utf8.RuneCountInString(s.Why) > MaxQuestion:
		return fmt.Errorf("the statement %s is reported with a why of more than %d characters", s.ID, MaxQuestion)
	}
	return nil
}

// CheckStatements refuses a statements report holding more than
// MaxStatements items, one ID twice, or an item not of its form.
func CheckStatements(items []RunStatement) error {
	if len(items) > MaxStatements {
		return fmt.Errorf("the statements report holds %d items, and it holds at most %d", len(items), MaxStatements)
	}
	for i, s := range items {
		if slices.ContainsFunc(items[:i], func(o RunStatement) bool { return o.ID == s.ID }) {
			return fmt.Errorf("the statements report names %s twice: give each statement one item", s.ID)
		}
		if err := s.check(); err != nil {
			return err
		}
	}
	return nil
}

// RunFailure is where a failed run stopped.
type RunFailure struct {
	// Stage is the step that failed: launch, session, collect, gate,
	// secret-scan, push, pull-request.
	Stage  string `json:"stage"`
	Reason string `json:"reason"`
	// Cause is set on a failure the run's own stop caused: CauseTimeLimit
	// when its bound passed, CauseInterrupt for a signal or the daemon's
	// stop; and CauseCIWait on one whose gate got no CI lane in the time it
	// may wait for one. It is absent on a failure of the stage's own, and the
	// daemon judges by it, never by the reason's text.
	Cause string `json:"cause,omitempty"`
}

// RunRule is the code host's rule as a run read it: held, not_held, or
// not_confirmed, and the lines that say why; the last two are the weaker
// mode.
type RunRule struct {
	State string   `json:"state"`
	Lines []string `json:"lines"`
}

// The causes of a failure that is not its stage's own (RunFailure.Cause).
const (
	CauseTimeLimit = "time_limit"
	CauseInterrupt = "interrupt"
	CauseCIWait    = "ci_wait"
)

// StageReview is the failure's stage the daemon's poll writes on a run whose
// pull request was closed without merging: the one place it is named, which
// package run's stage of that name and the index's views take.
const StageReview = "review"

// What ended a session (RunRecord.SessionEnd): its own successful result; the
// work's own account, a declared outcome, a cap of its own (the budget, the
// turns, the structured output's retries), the run's time limit, the
// session's own time limit (limits.timeout), a stop for breaking the run's
// rules (the launcher's watch, or under Codex the broker's refusal), which a
// record written before session_time_limit also names the session's own time
// limit by; the launcher's proofs failing after it ran; the server's errors,
// which version 1 named vendor; the run's stop by a signal.
const (
	SessionSuccess      = "success"
	SessionDeclared     = "declared"
	SessionCap          = "cap"
	SessionTimeLimit    = "time_limit"
	SessionOwnTimeLimit = "session_time_limit"
	SessionStopped      = "stopped"
	SessionUntrusted    = "untrusted"
	SessionServer       = "server"
	SessionInterrupt    = "interrupt"
)

// sessionEnds are the ends every version from 2 takes, in the order of the
// one list of them the run schemas share (run.v2.schema.json's): an end is
// added there and here together, in place.
var sessionEnds = []string{SessionSuccess, SessionDeclared, SessionCap, SessionTimeLimit, SessionOwnTimeLimit, SessionStopped, SessionUntrusted, SessionServer, SessionInterrupt}

// RunDenial is one tool call a session was refused, with the refusal's
// reason where the refuser gave one (the guard's own record, under Codex).
type RunDenial struct {
	Tool   string `json:"tool"`
	Input  string `json:"input,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// RunSources names the files a run was shaped by. Each *From is "charter"
// for the project's own version, read from its charter's commit, or
// "embedded". A record written before the charter existed may say
// "override", for a copy then installed under the config root, and has none
// of the optional ones.
type RunSources struct {
	Preset       string `json:"preset"`
	PresetFrom   string `json:"preset_from"`
	ProtocolFrom string `json:"protocol_from"`
	HooksFrom    string `json:"hooks_from"`
	LevelsFrom   string `json:"levels_from,omitempty"`
	TicketFrom   string `json:"ticket_from,omitempty"`
	BudgetsFrom  string `json:"budgets_from,omitempty"`
}

// GateResult is one check's outcome in a run record. Mend says who can mend a
// failed check, one of mends, and is absent on a passed one and on a record
// written before the gate marked its failures.
type GateResult struct {
	Check      string `json:"check"`
	Passed     bool   `json:"passed"`
	Mend       string `json:"mend,omitempty"`
	OutputPath string `json:"output_path,omitempty"`
}

// GatePassed is false where the gate judged nothing too. A record names its
// verified commit from before its gate, so that commit alone says nothing.
func (r *RunRecord) GatePassed() bool {
	return len(r.Gate) > 0 && !slices.ContainsFunc(r.Gate, func(g GateResult) bool { return !g.Passed })
}

// Who can mend a failed gate check (GateResult.Mend): the work, by a round on
// its branch; the Chief alone, by a limit, an allowance, the charter, or the
// base branch; the machine, by the gate run again.
const (
	MendWork    = "work"
	MendChief   = config.RoleChief
	MendMachine = "machine"
)

var mends = []string{MendWork, MendChief, MendMachine}

// readOld reads the values a record written before the Chief's role was named
// chief holds as their new names, mayor, the Chief's old name, as chief, and
// changes nothing on disk: a later write writes the new.
func (t *Ticket) readOld() {
	if t.To == config.OldRoleChief {
		t.To = config.RoleChief
	}
}

// readOld is Ticket.readOld for a run record: a failed gate check's mend.
func (r *RunRecord) readOld() {
	for i := range r.Gate {
		if r.Gate[i].Mend == config.OldRoleChief {
			r.Gate[i].Mend = MendChief
		}
	}
}

// runStatuses are the states a run's record may name.
var runStatuses = []string{StatusClaimed, StatusInProgress, StatusVerifying, StatusInReview, StatusBlocked, StatusDone, StatusFailed}

// MaxUncommitted bounds the paths a run's record lists as uncommitted.
const MaxUncommitted = 50

var (
	idRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,7}-[0-9a-f]{7}$`)
	// reviewIDRe is a review's ID as a host gives it and a mark holds it.
	reviewIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	// requestIDRe is a request for changes' ID (NewRequestID).
	requestIDRe = regexp.MustCompile(`^rq-[0-9a-f]{16}$`)
	// commitRe is a commit's ID, SHA-1 or SHA-256, as the schema holds every
	// commit of a run's record.
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	// digestRe is a run's Inputs digest, a SHA-256 in lower-case hex.
	digestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// NewID returns a fresh ticket ID: the project's prefix, a dash, and the
// first 7 hex digits of 128 random bits. Random rather than sequential so
// two machines never collide before they sync.
func NewID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating ticket id: %w", err)
	}
	return prefix + "-" + hex.EncodeToString(b[:])[:7], nil
}

// ValidID reports whether s has the shape of a full ticket ID.
func ValidID(s string) bool { return idRe.MatchString(s) }

// IsCommit reports whether s is a commit's ID as a record holds one.
func IsCommit(s string) bool { return commitRe.MatchString(s) }

// Validate checks the invariants the schema cannot express, or expresses
// less readably: type and status agree, IDs are well formed, dependencies
// are IDs, and priority is in range.
func (t *Ticket) Validate() error {
	if !ValidID(t.ID) {
		return fmt.Errorf("ticket id %q is not <prefix>-<7 hex>", t.ID)
	}
	if t.SchemaVersion != SchemaVersion {
		return fmt.Errorf("ticket %s: schema_version %d, this binary writes %d", t.ID, t.SchemaVersion, SchemaVersion)
	}
	if t.Project == "" || t.To == "" {
		return fmt.Errorf("ticket %s: project and to are required", t.ID)
	}
	statuses, ok := statusesByType[t.Type]
	if !ok {
		return fmt.Errorf("ticket %s: type %q must be one of %s", t.ID, t.Type, strings.Join(Types(), ", "))
	}
	if !contains(statuses, t.Status) {
		return fmt.Errorf("ticket %s: status %q is not valid for a %s (one of %s)", t.ID, t.Status, t.Type, strings.Join(statuses, ", "))
	}
	if t.Priority < PriorityHigh || t.Priority > PriorityLow {
		return fmt.Errorf("ticket %s: priority %d must be 1 (high) to 3 (low)", t.ID, t.Priority)
	}
	if err := checkTitle(t.Title); err != nil {
		return fmt.Errorf("ticket %s: %w", t.ID, err)
	}
	for _, dep := range t.DependsOn {
		if !ValidID(dep) {
			return fmt.Errorf("ticket %s: depends_on entry %q is not a ticket id", t.ID, dep)
		}
		if dep == t.ID {
			return fmt.Errorf("ticket %s: depends on itself", t.ID)
		}
	}
	if t.Version < 1 {
		return fmt.Errorf("ticket %s: version must be at least 1", t.ID)
	}
	if t.Retries != 0 && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: retries count the daemon's returns of a run's ticket, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if (t.Rounds != 0 || t.Approved != 0) && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: rounds and approved say a task's round and the rounds the Chief approved, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if (t.ReturnedBy != "" || t.RoundRuns != 0) && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: returned_by and round_runs are said of a run's ticket, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if err := t.checkHolds(); err != nil {
		return err
	}
	if t.LastReview != "" && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: last_review marks the reviews read on a run's pull request, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if t.LastReview != "" && !reviewIDRe.MatchString(t.LastReview) {
		return fmt.Errorf("ticket %s: last_review %q is not a review's ID as a host gives one", t.ID, t.LastReview)
	}
	if err := t.checkReview(); err != nil {
		return err
	}
	if err := t.checkMergeReady(); err != nil {
		return err
	}
	if err := t.checkMerge(); err != nil {
		return err
	}
	if t.TestsForExistingCode && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: tests_for_existing_code is said of a run's tests, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if len(t.ContractAllowance) > 0 && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: contract_allowance names the contract files a run may change, and only a task is run; a %s has none", t.ID, t.Type)
	}
	for _, p := range t.ContractAllowance {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("ticket %s: contract_allowance holds an empty path; each is a file of the repository, written from its top", t.ID)
		}
	}
	if err := t.checkLevelAndTags(); err != nil {
		return err
	}
	if t.Shadow != "" && (t.Type != TypeTask || t.Shadow == t.To) {
		return fmt.Errorf("ticket %s: shadow names another Builder to shadow a task, never its own Builder; a %s for %q has none", t.ID, t.Type, t.To)
	}
	if t.Fixes != "" && (t.Type != TypeTask || !ValidID(t.Fixes) || t.Fixes == t.ID) {
		return fmt.Errorf("ticket %s: fixes names the task whose pull request's findings a task answers, by its ID, and never the task itself; a %s has none", t.ID, t.Type)
	}
	if (t.PublicLine != PublicLine{} || t.Track != "") && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: a public line and a track are a task's, which is run and published; a %s has neither", t.ID, t.Type)
	}
	if err := t.PublicLine.Check(); err != nil {
		return fmt.Errorf("ticket %s: %w", t.ID, err)
	}
	if t.Track != "" && !studioindex.IsTrackID(t.Track) {
		return fmt.Errorf("ticket %s: track %q is not a track's ID: lowercase letters and digits in words joined by single hyphens, within 64 characters, as the studio names a track's folder", t.ID, t.Track)
	}
	if t.Limits != nil {
		if t.Type != TypeTask {
			return fmt.Errorf("ticket %s: limits bound a run, and only a task is run; a %s has none", t.ID, t.Type)
		}
		if err := t.Limits.Check(); err != nil {
			return fmt.Errorf("ticket %s: %w", t.ID, err)
		}
	}
	if t.Request != nil {
		if t.Type != TypeNote {
			return fmt.Errorf("ticket %s: an access request is a note, not a %s", t.ID, t.Type)
		}
		if missing := t.Request.Missing(); missing != "" {
			return fmt.Errorf("ticket %s: an access request needs its %s; all four of command, denial, purpose, and rule are required", t.ID, missing)
		}
	}
	return nil
}

// The risk levels a ticket and a pull request are rated at.
const (
	MinLevel = 1
	MaxLevel = 5
)

// checkLevelAndTags holds a ticket's level, tags, and allow_below_tier to a
// task's, the level 1 to 5 where it is set and the tags in the tags' format,
// each once and at most config.MaxTags; whether each is a word of saasy's
// list or the project's is the filing's to judge (Service.CanonicalTags).
func (t *Ticket) checkLevelAndTags() error {
	if t.Type != TypeTask && (t.Level != 0 || len(t.Tags) > 0 || t.AllowBelowTier) {
		return fmt.Errorf("ticket %s: a level, tags, and allow_below_tier are a task's, which a run takes; a %s has none", t.ID, t.Type)
	}
	if t.Level != 0 && (t.Level < MinLevel || t.Level > MaxLevel) {
		return fmt.Errorf("ticket %s: level %d; a level is %d to %d, from the risk levels' table", t.ID, t.Level, MinLevel, MaxLevel)
	}
	if len(t.Tags) > config.MaxTags {
		return fmt.Errorf("ticket %s: %d tags, and a ticket carries at most %d", t.ID, len(t.Tags), config.MaxTags)
	}
	for i, tag := range t.Tags {
		if !config.ValidTag(tag) || slices.Contains(t.Tags[:i], tag) {
			return fmt.Errorf("ticket %s: tag %q is not a tag, or is named twice: lowercase letters, digits, and hyphens, at most 50 characters, each once", t.ID, tag)
		}
	}
	return nil
}

// checkReview holds a ticket's review_request and review_post to a task's,
// each in its form: the request's ID, a text that is not blank, a commit's
// ID, and a round of 1 or above; the post's request ID and posting_at, and
// either a review's ID with posted_at, or left, or neither while it posts.
func (t *Ticket) checkReview() error {
	if (t.ReviewRequest != nil || t.ReviewPost != nil) && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: review_request and review_post are a request for changes on a run's pull request and its post, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if r := t.ReviewRequest; r != nil && (!requestIDRe.MatchString(r.ID) || strings.TrimSpace(r.Text) == "" || !commitRe.MatchString(r.Commit) || r.Round < 1) {
		return fmt.Errorf("ticket %s: review_request holds its ID, rq- and 16 lowercase hex digits, a text that is not blank, the commit's ID it was written on, and its round, 1 or above", t.ID)
	}
	if p := t.ReviewPost; p != nil && (!requestIDRe.MatchString(p.Request) || p.PostingAt.IsZero() || p.Review != "" && !reviewIDRe.MatchString(p.Review) || (p.Review == "") != p.PostedAt.IsZero() || p.Review != "" && p.Left != "") {
		return fmt.Errorf("ticket %s: review_post names its request by ID and when its post began (posting_at), and then either the review that posted it with posted_at, or why it was left to a person (left), never both", t.ID)
	}
	return nil
}

// checkTitle holds a title to one line of text that shows (cli.Unseen): it
// is shown in every listing and goes into commit subjects, and an agent can
// write it.
func checkTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return fmt.Errorf("title is required")
	}
	for _, r := range title {
		if cli.Unseen(r) {
			return fmt.Errorf("title holds a character that does not print (%U); a title is one line of plain text", r)
		}
	}
	return nil
}

// Missing names the first empty field of an access request, or "".
func (r AccessRequest) Missing() string {
	for _, f := range []struct{ name, value string }{{"command", r.Command}, {"denial", r.Denial}, {"purpose", r.Purpose}, {"rule", r.Rule}} {
		if strings.TrimSpace(f.value) == "" {
			return f.name
		}
	}
	return ""
}

// Validate checks a run record's invariants.
func (r *RunRecord) Validate() error {
	if r.RunID == "" {
		return fmt.Errorf("run record: run_id is required")
	}
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("run %s: schema_version %d, this binary writes %d", r.RunID, r.SchemaVersion, SchemaVersion)
	}
	if !ValidID(r.Ticket) {
		return fmt.Errorf("run %s: ticket %q is not a ticket id", r.RunID, r.Ticket)
	}
	if r.Project == "" || r.Builder == "" || r.Role == "" || r.Kind == "" || r.Harness == "" {
		return fmt.Errorf("run %s: project, the entry's role, kind, and harness, and the Builder's name are required", r.RunID)
	}
	if !contains(attempts, r.Attempt) {
		return fmt.Errorf("run %s: attempt %q is not one of %s", r.RunID, r.Attempt, strings.Join(attempts, ", "))
	}
	if r.Status != "" && !contains(runStatuses, r.Status) {
		return fmt.Errorf("run %s: status %q is not one a run has (%s)", r.RunID, r.Status, strings.Join(runStatuses, ", "))
	}
	if (r.Status == StatusFailed) != (r.Failure != nil) {
		return fmt.Errorf("run %s: a failed run says where it stopped and why, and no other run does", r.RunID)
	}
	if r.Failure != nil && (r.Failure.Stage == "" || strings.TrimSpace(r.Failure.Reason) == "") {
		return fmt.Errorf("run %s: a failure has a stage and a reason", r.RunID)
	}
	for _, c := range []struct{ name, id string }{{"merged_commit", r.MergedCommit}, {"merged_head", r.MergedHead}, {"studio_commit", r.StudioCommit}, {"rules_commit", r.RulesCommit}, {"studio_commit_end", r.StudioCommitEnd}} {
		if c.id != "" && !commitRe.MatchString(c.id) {
			return fmt.Errorf("run %s: %s %q is not a commit's ID", r.RunID, c.name, c.id)
		}
	}
	if (r.StudioCommitEnd != "" || r.InputsDigestEnd != "") && !r.IsShadow() {
		return fmt.Errorf("run %s: studio_commit_end and inputs_digest_end are a shadow's, taken at its end, and this run is no shadow", r.RunID)
	}
	for _, d := range []struct{ name, sum string }{{"inputs_digest", r.InputsDigest}, {"inputs_digest_end", r.InputsDigestEnd}, {"scan_list_digest", r.ScanListDigest}} {
		if d.sum != "" && !digestRe.MatchString(d.sum) {
			return fmt.Errorf("run %s: %s %q is not a SHA-256 digest in lower-case hex", r.RunID, d.name, d.sum)
		}
	}
	if (r.ScanListDigest == "") != (r.ScanListCount == nil) || r.ScanListCount != nil && *r.ScanListCount < 0 {
		return fmt.Errorf("run %s: scan_list_digest and scan_list_count are the list a run read, written together, the count never below 0", r.RunID)
	}
	if r.TicketVersion < 0 || r.BehaviourLines != nil && *r.BehaviourLines < 0 {
		return fmt.Errorf("run %s: ticket_version and behaviour_lines are counts, never below 0", r.RunID)
	}
	for i, name := range r.Imported {
		if !contains(importedFields, name) || slices.Contains(r.Imported[:i], name) {
			return fmt.Errorf("run %s: imported names %q, and it names each of %s once at most", r.RunID, name, strings.Join(importedFields, ", "))
		}
	}
	if r.Pushed && r.VerifiedCommit == "" {
		return fmt.Errorf("run %s: pushed says its verified commit went to origin, and it has none", r.RunID)
	}
	if r.RefusedCommit != "" && (r.VerifiedCommit != "" || !commitRe.MatchString(r.RefusedCommit)) {
		return fmt.Errorf("run %s: refused_commit is a commit's ID that collect refused, and a run whose collect verified one has none", r.RunID)
	}
	if r.SessionEnd != "" && !contains(sessionEnds, r.SessionEnd) {
		return fmt.Errorf("run %s: session_end %q is not one of %s", r.RunID, r.SessionEnd, strings.Join(sessionEnds, ", "))
	}
	if r.ClaimedFrom != "" && !contains(roundFrom, r.ClaimedFrom) {
		return fmt.Errorf("run %s: claimed_from %q is not a status a round is claimed from (%s)", r.RunID, r.ClaimedFrom, strings.Join(roundFrom, ", "))
	}
	for _, n := range []struct {
		name     string
		got, top int
	}{{"level", r.Level, MaxLevel}, {"tier", r.Tier, MaxLevel}, {"pr_level", r.PRLevel, MaxLevel}} {
		if n.got < 0 || n.got > n.top {
			return fmt.Errorf("run %s: %s %d is not 0 to %d", r.RunID, n.name, n.got, n.top)
		}
	}
	if r.IsShadow() != (r.ShadowOf != "") || (len(r.Filings) > 0 && !r.IsShadow()) || r.IsShadow() && r.BelowTier {
		return fmt.Errorf("run %s: a shadow's record, and no other, names the run it shadows (shadow_of) and keeps filings, and never says below_tier", r.RunID)
	}
	if (r.ShadowContinues != "" || r.Continuation != nil || r.DeclaredWords != "" || r.Held != nil || r.SentBack || r.LeaseRefused) && !r.IsShadow() {
		return fmt.Errorf("run %s: shadow_continues, continuation, declared_words, held, sent_back, and lease_refused are a shadow's, and this run is no shadow", r.RunID)
	}
	if r.SentBack && (r.Status != StatusFailed || r.ContinuedCommit == "" || r.ShadowContinues == "" || r.VerifiedCommit != "") || r.LeaseRefused && r.Status != StatusFailed {
		return fmt.Errorf("run %s: sent_back is written on a failed shadow's record that continued a commit and verified none, and lease_refused on a failed one", r.RunID)
	}
	if c := r.Continuation; c != nil && (c.As != ContinueReady && c.As != ContinueGateAgain || c.At.IsZero() || strings.TrimSpace(c.By) == "" ||
		utf8.RuneCountInString(c.Answer) > MaxAnswer || r.Status == StatusInProgress || r.Status == StatusDone) {
		return fmt.Errorf("run %s: a continuation is written on a shadow's ended record that waits, %s or %s, with when, by whom, and an answer of at most %d characters", r.RunID, ContinueReady, ContinueGateAgain, MaxAnswer)
	}
	if r.DeclaredWords != "" && (r.Declared == "" || utf8.RuneCountInString(r.DeclaredWords) > MaxQuestion) {
		return fmt.Errorf("run %s: declared_words go beside a declared reason, at most %d characters", r.RunID, MaxQuestion)
	}
	if h := r.Held; h != nil && (h.Why != HeldAtRunsLimit && h.Why != HeldGateAgainRefused && h.Why != HeldRefused || strings.TrimSpace(h.Said) == "" || utf8.RuneCountInString(h.Said) > MaxQuestion ||
		h.Limit < 0 || h.Runs < 0 || r.Status != StatusBlocked || r.SessionEnd != "" || r.SessionID != "" || r.VerifiedCommit != "" || r.Failure != nil) {
		return fmt.Errorf("run %s: held is written on a shadow's blocked record that started nothing, %s, %s, or %s, with its words of at most %d characters", r.RunID, HeldAtRunsLimit, HeldGateAgainRefused, HeldRefused, MaxQuestion)
	}
	if len(r.Filings) > MaxFilings {
		return fmt.Errorf("run %s: %d filings, and a record keeps at most %d", r.RunID, len(r.Filings), MaxFilings)
	}
	if len(r.Uncommitted) > MaxUncommitted {
		return fmt.Errorf("run %s: %d uncommitted paths, and a record lists at most %d", r.RunID, len(r.Uncommitted), MaxUncommitted)
	}
	if q := r.Question; q != nil && (r.Declared == "" || q.Statement == "" || q.Text == "" || utf8.RuneCountInString(q.Text) > MaxQuestion) {
		return fmt.Errorf("run %s: a question stands beside a declared reason, and names its statement and its text, of at most %d characters", r.RunID, MaxQuestion)
	}
	if err := CheckStatements(r.Statements); err != nil {
		return fmt.Errorf("run %s: %w", r.RunID, err)
	}
	for _, g := range r.Gate {
		if g.Mend != "" && (g.Passed || !contains(mends, g.Mend)) {
			return fmt.Errorf("run %s: the gate check %q names mend %q, and only a failed check names who can mend it, one of %s", r.RunID, g.Check, g.Mend, strings.Join(mends, ", "))
		}
	}
	if r.Limits != nil {
		if err := r.Limits.Check(); err != nil {
			return fmt.Errorf("run %s: %w", r.RunID, err)
		}
	}
	for _, w := range r.CIWaits {
		if w.From.IsZero() || w.To != nil && w.To.Before(w.From) {
			return fmt.Errorf("run %s: a wait of ci_waits starts at a time (from), and ends no earlier (to)", r.RunID)
		}
	}
	return nil
}

// Normalize puts a ticket into canonical form so that two encodings of
// the same content are byte-equal: nil slices become empty, dependencies
// are sorted and deduplicated, times are UTC, an old value its new name, and
// what the task's status ends is cleared (endHolds). An acceptance field is
// left as it is, absent where the ticket has none.
func (t *Ticket) Normalize() {
	t.readOld()
	t.endHolds()
	if t.TestAllowance == nil {
		t.TestAllowance = []string{}
	}
	// A contract allowance with no path is none, and absent.
	if len(t.ContractAllowance) == 0 {
		t.ContractAllowance = nil
	}
	if t.Comments == nil {
		t.Comments = []Comment{}
	}
	// A limits table with nothing set is no table.
	if t.Limits != nil && *t.Limits == (config.Limits{}) {
		t.Limits = nil
	}
	t.DependsOn = dedupeSorted(t.DependsOn)
	t.CreatedAt = t.CreatedAt.UTC()
	t.UpdatedAt = t.UpdatedAt.UTC()
	for i := range t.Comments {
		t.Comments[i].At = t.Comments[i].At.UTC()
	}
	if p := t.ReviewPost; p != nil {
		p.PostingAt, p.PostedAt = p.PostingAt.UTC(), p.PostedAt.UTC()
	}
}

// Normalize puts a run record into canonical form.
func (r *RunRecord) Normalize() {
	r.readOld()
	if r.Gate == nil {
		r.Gate = []GateResult{}
	}
	r.StartedAt = r.StartedAt.UTC()
	if r.EndedAt != nil {
		u := r.EndedAt.UTC()
		r.EndedAt = &u
	}
	if r.Continuation != nil {
		r.Continuation.At = r.Continuation.At.UTC()
	}
	for i := range r.CIWaits {
		w := &r.CIWaits[i]
		w.From = w.From.UTC()
		if w.To != nil {
			u := w.To.UTC()
			w.To = &u
		}
	}
}

func dedupeSorted(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
