package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Run is the run a broker serves: whose calls it answers and as whom it
// writes.
type Run struct {
	Project string
	Builder string
	// Ticket is the run's own ticket, the one the Builder may declare an
	// outcome on.
	Ticket string
	RunID  string
	// Token is the run token the proxy was started with; every call must
	// carry it.
	Token runner.Secret
	// Living is true where the ticket's spec row names a living spec, as
	// preflight read it: a spec-question then names its statement by an ID
	// alone, where under an old spec it may name a section's heading. The
	// broker reads no studio.
	Living bool
}

// Caps are the loop limits of one run, totals that stay tripped until the
// session ends. They come from the Builder's limits table in the config
// (CapsFrom).
type Caps struct {
	// Tasks and Notes are how many of each a run may file; an access request
	// is a note.
	Tasks, Notes int
	// Calls is how many calls the broker answers in all, refused ones
	// included.
	Calls int
}

// CapsFrom takes a run's caps from a Builder's config, with the default for
// every key the config leaves out.
func CapsFrom(l config.Limits) Caps {
	l = l.WithDefaults()
	return Caps{Tasks: l.TasksPerRun, Notes: l.NotesPerRun, Calls: l.CallsPerRun}
}

// DefaultCaps are the conservative limits a run gets when its Builder's
// config sets none.
var DefaultCaps = CapsFrom(config.Limits{})

// Broker answers a run's bridge calls from outside the boundary. It is the
// only place a rule is decided: the proxy inside forwards, and the broker
// checks the token, the ownership rules, and the caps, then writes through
// the project's ticket service as the Builder.
type Broker struct {
	Run     Run
	Folders Folders
	Caps    Caps
	// Service is the project's ticket service, with its Actor set to the
	// Builder's author and its Run to the run's ID: everything it writes is
	// the Builder's word, marked as such.
	Service *ticket.Service
	// Withheld names what a call's arguments hold that must not be written
	// to the records, or "" when they hold nothing of the kind. The run
	// command sets it to a search for the secrets the run holds: what a
	// Builder files is committed and pushed with the records, so a call that
	// carries one is refused before anything is written. The name is told to
	// the Builder; the value never is.
	Withheld func(args []byte) string
	// Shadow is set for a shadow run's broker: each filing, comment, and
	// acknowledgement is checked and capped as a real run's, answered with
	// what it would have given, and kept, the tool and its arguments, in the
	// run's filings file (FilingsFile), never written to the board. The run's
	// own ticket, another Builder's, is its own to comment on, its last
	// comment there kept whole in SummaryFile as well, or its refusal at the
	// filings' count said there. SeenBefore is
	// when the real run it shadows started: the run's own ticket, in every
	// answer, holds only the comments written before it (shown), as the real
	// run first saw it. Answers are the answers written on the shadow's own
	// records, shown after those comments in every answer that holds the run's
	// ticket, and on no other ticket and for no real run.
	Shadow     bool
	SeenBefore time.Time
	Answers    []ticket.Comment

	// stopping is closed when the broker is to stop once the call it is
	// answering is done (Start).
	stopping chan struct{}

	// counts are what the run has used of its caps; seen the calls answered,
	// so a file is answered once however long it stays in the folder. The
	// filing counts are also kept in a file of the broker's own, so a broker
	// restarted over the run does not hand the session fresh caps.
	tasks, notes, calls int
	seen                map[string]bool
	// tripped is set once the calls cap is passed: one refusal is written and
	// the folder is not listed again, so a flood of files costs the broker
	// nothing more.
	tripped bool
}

// New returns a broker for run, writing through a copy of svc with its
// Actor set to the Builder's author, its Run to the run's ID, and its commit
// identity to match: a broker never writes as anyone else, and the caller's
// own service is left as it was.
func New(run Run, folders Folders, svc *ticket.Service) *Broker {
	own := *svc
	own.Actor = ticket.BuilderAuthor(run.Builder)
	own.Run = run.RunID
	if svc.Repo != nil {
		repo := *svc.Repo
		repo.Name, repo.Email = own.Actor, own.Actor+"@"+own.Machine
		own.Repo = &repo
	}
	return &Broker{Run: run, Folders: folders, Caps: DefaultCaps, Service: &own, seen: map[string]bool{}}
}

// countsFile is where the broker keeps the run's filing counts.
const countsFile = "counts.json"

type counts struct {
	Tasks int `json:"tasks"`
	Notes int `json:"notes"`
}

// saveCounts records the filing counts before a filing, so a count never
// lags a write.
func (b *Broker) saveCounts() error {
	raw, err := json.Marshal(counts{Tasks: b.tasks, Notes: b.notes})
	if err != nil {
		return err
	}
	return replaceWhole(b.Folders.Dir, countsFile, raw)
}

// loadCounts restores the filing counts of an earlier broker over this run.
// The counts file is the broker's own and sits where the session cannot
// write; it is still read as a plain file, and a file that cannot be read as
// one is taken to mean the caps are spent: a count that cannot be trusted
// fails closed. The run's own tickets in the index, which the session cannot
// reach at all, are the floor under whatever the file says.
func (b *Broker) loadCounts() error {
	raw, err := safefs.Read(filepath.Join(b.Folders.Dir, countsFile), 1<<10)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		slog.Warn("bridge: the run's counts file could not be read; the filing caps are taken as spent", "run", b.Run.RunID, "error", err)
		b.tasks, b.notes = b.Caps.Tasks, b.Caps.Notes
	default:
		var c counts
		if jerr := json.Unmarshal(raw, &c); jerr != nil {
			slog.Warn("bridge: the run's counts file is not a count; the filing caps are taken as spent", "run", b.Run.RunID, "error", jerr)
			b.tasks, b.notes = b.Caps.Tasks, b.Caps.Notes
		} else {
			b.tasks, b.notes = c.Tasks, c.Notes
		}
	}
	if b.Service != nil && b.Service.Index != nil {
		tasks, notes, err := b.Service.Index.CountByRun(b.Run.Project, b.Run.RunID)
		if err != nil {
			return fmt.Errorf("counting the run's tickets: %w", err)
		}
		b.tasks, b.notes = max(b.tasks, tasks), max(b.notes, notes)
	}
	return nil
}

// trip closes the run's bridge: one refusal has been or will be written, the
// folder is listed no more, and the marker tells the proxy not to wait for
// answers that will not come.
func (b *Broker) trip() {
	b.tripped = true
	if err := replaceWhole(b.Folders.Dir, TrippedFile, []byte(trippedText)); err != nil {
		slog.Warn("bridge: the tripped marker could not be written", "run", b.Run.RunID, "error", err)
	}
}

// Serve answers calls as they arrive until ctx is done. Calls already
// answered when it starts (a broker restarted over the same run) are not
// answered again.
func (b *Broker) Serve(ctx context.Context) error {
	if err := b.resume(); err != nil {
		return err
	}
	b.serve(ctx)
	return nil
}

// Start is Serve in the background, for the run command: a broker that cannot
// begin is an error before any session exists. The returned stop is called
// when the session is gone: the broker finishes the call it is answering,
// takes up no other, and stop returns when it has ended.
//
// Stopping never cancels a call under way. A call is a write to the records
// repo, and a git process killed in the middle of one leaves its lock file
// behind, after which every later write fails, the run's own record of how
// it ended included. So ctx is the caller's to cancel and nobody else's, and
// each call is bounded by callTimeout instead.
func (b *Broker) Start(ctx context.Context) (stop func(), err error) {
	if err := b.resume(); err != nil {
		return nil, err
	}
	b.stopping = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.serve(ctx)
	}()
	return func() {
		close(b.stopping)
		<-done
	}, nil
}

// callTimeout bounds one call's work: a pull, a write, a commit, a push.
var callTimeout = 5 * time.Minute

// stopped reports whether the broker has been told to stop.
func (b *Broker) stopped() bool {
	select {
	case <-b.stopping:
		return true
	default:
		return false
	}
}

// serve answers calls until ctx is done or the broker is stopped.
func (b *Broker) serve(ctx context.Context) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		b.sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-b.stopping:
			return
		case <-tick.C:
		}
	}
}

// resume notes the calls that already have an answer and the filings an
// earlier broker over this run made. It sets the counts, so calling it twice
// counts nothing twice.
func (b *Broker) resume() error {
	b.seen = map[string]bool{}
	b.calls = 0
	entries, err := os.ReadDir(b.Folders.Answers)
	if err != nil {
		return fmt.Errorf("bridge: reading the answers folder: %w", err)
	}
	for _, e := range entries {
		if id := idOf(e.Name()); id != "" {
			b.seen[id] = true
			b.calls++
		}
	}
	if err := b.loadCounts(); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	if b.calls > b.Caps.Calls {
		b.trip()
	}
	return nil
}

// sweepBatch bounds how many names one listing reads: a session can fill
// its folder with any number of files, and the broker holds a batch at a
// time, never the folder.
const sweepBatch = 256

// sweep answers the unanswered calls in the folder, a batch of names at a
// time. Once the calls cap has tripped it lists nothing: every further file
// is the session's own and stays unanswered. Names that are not a call's are
// counted too: a folder with more of them than the run could ever need trips
// the bridge the same way, so a flood costs the broker one listing.
func (b *Broker) sweep(ctx context.Context) {
	if b.tripped {
		return
	}
	dir, err := os.Open(b.Folders.Calls)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("bridge: the calls folder cannot be opened", "run", b.Run.RunID, "error", err)
		}
		return
	}
	defer dir.Close()
	listed := 0
	for !b.tripped {
		entries, err := dir.ReadDir(sweepBatch)
		for _, e := range entries {
			if ctx.Err() != nil || b.tripped || b.stopped() {
				return
			}
			if listed++; listed > b.Caps.Calls+sweepBatch {
				b.trip()
				slog.Warn("bridge: the calls folder holds more files than the run's calls cap; the bridge is closed for the run", "run", b.Run.RunID, "files", listed)
				return
			}
			id := idOf(e.Name())
			if id == "" || b.seen[id] {
				// Not a call: the proxy's temporary name, or something a session
				// dropped in the folder. Nothing can be answered under it.
				continue
			}
			b.seen[id] = true
			answer := b.answerFile(ctx, filepath.Join(b.Folders.Calls, e.Name()), id)
			if werr := b.Folders.WriteAnswer(answer); werr != nil {
				slog.Warn("bridge: an answer could not be written", "run", b.Run.RunID, "call", id, "error", werr)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Warn("bridge: the calls folder cannot be listed", "run", b.Run.RunID, "error", err)
			}
			return
		}
	}
}

// answerFile handles one call file. The calls cap is judged on the name
// alone, so a call past it is refused without being read into memory, and
// it is the last call answered: the cap stays tripped for the run.
func (b *Broker) answerFile(ctx context.Context, path, id string) Answer {
	b.calls++
	if b.calls > b.Caps.Calls {
		b.trip()
		return refuse(id, "this run has made %d bridge calls, its cap; no further call is answered until the session ends. A cap is a total for the run, so make fewer, larger calls next time", b.Caps.Calls)
	}
	c, err := readCall(path, id)
	if err != nil {
		return refuse(id, "the call file was not read: %v. A call is one plain JSON file of at most %d bytes with one name, written by the bridge", err, MaxCall)
	}
	return b.Handle(ctx, c)
}

// Handle answers one call. The token comes first: the call's MAC must have
// been made with the run's token, compared in constant time, and nothing
// touches the store before it has.
func (b *Broker) Handle(ctx context.Context, c Call) Answer {
	if !c.Verify(b.Run.Token.Reveal()) {
		return refuse(c.ID, "the call was not signed with this run's token; only the bridge started for this run, with the token in its environment, is answered")
	}
	if _, ok := ToolNamed(c.Tool); !ok {
		return refuse(c.ID, "%q is not a bridge tool; the tools are %s", c.Tool, toolNames())
	}
	// The arguments are one JSON value and nothing else. What searches them
	// and what acts on them must read the same thing: a reader that stops at
	// the end of the first value and one that refuses what follows it would
	// not, and a secret could then pass the search and be written.
	if len(bytes.TrimSpace(c.Args)) > 0 && !json.Valid(c.Args) {
		return refuse(c.ID, "the call's arguments are not one JSON value; the tool takes %s", schemaOf(c.Tool))
	}
	// Nor does an object of them name one key twice: the search and the
	// decode read the last of the two, and a shadow's record keeps both as
	// sent.
	if key, ok := twice(c.Args); ok {
		return refuse(c.ID, "the call's arguments name the key %q twice in one object, and nothing was written: name each key once; the tool takes %s", clip(key, 60), schemaOf(c.Tool))
	}
	if b.Withheld != nil {
		if what := b.Withheld(c.Args); what != "" {
			return refuse(c.ID, "the call's arguments hold %s, and nothing was written: what is filed through the bridge is committed and pushed with the project's records. Make the call again without it, and never put a token, a key, or the contents of your environment into a ticket, a comment, or a note", what)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if b.Service == nil {
		return refuse(c.ID, "the broker has no ticket service; this is a fault in the launching process, not in the call")
	}
	// Every tool but the outcome and the two reports touches the store: pull
	// before reading, as the CLI does.
	if c.Tool != ToolTicketUpdate && c.Tool != ToolTicketLevel && c.Tool != ToolTicketStatements {
		if err := b.Service.Refresh(ctx); err != nil {
			return refuse(c.ID, "the records could not be read: %v", err)
		}
	}
	result, err := b.dispatch(ctx, c)
	if err != nil {
		return refuse(c.ID, "%v", err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return refuse(c.ID, "the result could not be encoded: %v", err)
	}
	return Answer{ID: c.ID, Result: raw}
}

func refuse(id, format string, args ...any) Answer {
	return Answer{ID: id, Error: fmt.Sprintf(format, args...)}
}

func toolNames() string {
	names := make([]string, 0, len(Tools))
	for _, t := range Tools {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}

// decode reads a call's arguments into args, refusing a key the tool does
// not take: a Builder that passes status or model is told so, not ignored.
func decode(c Call, args any) error {
	raw := c.Args
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(args); err != nil {
		return fmt.Errorf("the arguments of %s were not accepted: %v; the tool takes %s", c.Tool, err, schemaOf(c.Tool))
	}
	return nil
}

// twice names a key that one object of a call's arguments, raw, names twice,
// its escapes undone, and reports whether one does. raw is one JSON value or
// none (Handle), whose nesting the JSON reader has bounded already.
func twice(raw []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() (string, bool)
	walk = func() (string, bool) {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		switch tok {
		case json.Delim('{'):
			keys := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return "", false
				}
				k, _ := key.(string)
				if keys[k] {
					return k, true
				}
				keys[k] = true
				if k, ok := walk(); ok {
					return k, true
				}
			}
			_, _ = dec.Token()
		case json.Delim('['):
			for dec.More() {
				if k, ok := walk(); ok {
					return k, true
				}
			}
			_, _ = dec.Token()
		}
		return "", false
	}
	return walk()
}

func schemaOf(name string) string {
	t, _ := ToolNamed(name)
	return string(t.InputSchema)
}

// dispatch applies the tool's rule and does the work.
func (b *Broker) dispatch(ctx context.Context, c Call) (any, error) {
	switch c.Tool {
	case ToolTicketGet:
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		t, err := b.ticketOfProject(a.ID)
		if err != nil {
			return nil, err
		}
		return b.shown(t), nil
	case ToolTicketSearch:
		var a struct {
			Text string `json:"text"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.Text) == "" {
			return nil, errors.New("ticket_search needs text to look for")
		}
		found, err := b.Service.Index.Search(b.Run.Project, a.Text)
		for _, e := range found {
			e.Ticket = b.shown(e.Ticket)
		}
		return found, err
	case ToolTicketListReady:
		if err := decode(c, &struct{}{}); err != nil {
			return nil, err
		}
		return b.Service.Index.Ready(b.Run.Project, b.Run.Builder)
	case ToolNoteListUnacked:
		if err := decode(c, &struct{}{}); err != nil {
			return nil, err
		}
		return b.Service.Index.List(ticket.Filter{Project: b.Run.Project, To: b.Run.Builder, Type: ticket.TypeNote, Status: ticket.StatusOpen})
	case ToolTicketCreate:
		var a struct {
			Type      string   `json:"type"`
			To        string   `json:"to"`
			Title     string   `json:"title"`
			Body      string   `json:"body"`
			Priority  int      `json:"priority"`
			Urgent    bool     `json:"urgent"`
			DependsOn []string `json:"depends_on"`
		}
		var old struct {
			Builder    json.RawMessage `json:"builder"`
			Acceptance json.RawMessage `json:"acceptance"`
		}
		if json.Unmarshal(c.Args, &old) == nil {
			switch {
			case old.Builder != nil:
				return nil, errors.New("ticket_create names who the ticket is for as to, which was builder: pass \"to\": \"<a Builder, architect, or chief>\"")
			case old.Acceptance != nil:
				return nil, errors.New("ticket_create takes no acceptance: a task's acceptance criteria are list items under ## Acceptance in its body, where preflight reads them")
			}
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if a.Type != ticket.TypeTask && a.Type != ticket.TypeNote {
			return nil, fmt.Errorf("ticket_create files a task or a note, not a %q; a dispute is the Architect's to open", a.Type)
		}
		t := ticket.Ticket{Type: a.Type, To: a.To, Title: a.Title, Body: a.Body, Priority: a.Priority, Urgent: a.Urgent, DependsOn: a.DependsOn}
		// A task takes the track of the run's own ticket, unchecked: that
		// ticket was held to it at its filing, and a track is not judged again.
		// It writes no public line, which no Builder writes.
		if a.Type == ticket.TypeTask && b.Run.Ticket != "" {
			own, err := b.ticketOfProject(b.Run.Ticket)
			if err != nil {
				return nil, fmt.Errorf("the run's own ticket %s, whose track a task it files takes, could not be read: %v", b.Run.Ticket, err)
			}
			t.Track = own.Track
		}
		return b.fileFor(ctx, c, t)
	case ToolNoteSend:
		var a struct {
			To     string `json:"to"`
			Title  string `json:"title"`
			Body   string `json:"body"`
			Urgent bool   `json:"urgent"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		return b.fileFor(ctx, c, ticket.Ticket{Type: ticket.TypeNote, To: a.To, Title: a.Title, Body: a.Body, Urgent: a.Urgent})
	case ToolTicketComment:
		var a struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.Text) == "" {
			return nil, errors.New("ticket_comment needs text")
		}
		t, err := b.ownTicket(a.ID, "comment on")
		if err != nil {
			return nil, err
		}
		if b.Shadow {
			t = b.shown(t)
			t.Comments = append(t.Comments, ticket.Comment{Author: b.Service.Actor, At: time.Now().UTC(), Text: a.Text, Run: b.Run.RunID})
			if t.ID == b.Run.Ticket {
				if err := b.Folders.writeSummary(a.Text, ticket.RunFiling{Tool: c.Tool, Args: string(c.Args)}); err != nil {
					return nil, fmt.Errorf("the comment could not be kept on the shadow run's record, so nothing was done: %v", err)
				}
			}
			return b.kept(c, t)
		}
		return b.Service.Comment(ctx, t.ID, a.Text)
	case ToolNoteAck:
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		t, err := b.ownTicket(a.ID, "ack")
		if err != nil {
			return nil, err
		}
		if t.Type != ticket.TypeNote {
			return nil, fmt.Errorf("%s is a %s, not a note; only notes are acked", t.ID, t.Type)
		}
		if b.Shadow {
			t.Status = ticket.StatusAcked
			return b.kept(c, t)
		}
		return b.Service.Ack(ctx, t.ID)
	case ToolTicketUpdate:
		var a struct {
			Status          string `json:"status"`
			Reason          string `json:"reason"`
			Statement       string `json:"statement"`
			Detail          string `json:"detail"`
			DiffEstimate    int    `json:"diff_estimate"`
			DiffLimitNeeded int    `json:"diff_limit_needed"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if a.DiffEstimate < 0 || a.DiffLimitNeeded < 0 {
			return nil, errors.New("diff_estimate and diff_limit_needed are counts of lines, 1 or more, given where the diff limit would refuse the work")
		}
		return b.declare(Outcome{Status: a.Status, Reason: a.Reason, Statement: a.Statement, Detail: a.Detail, DiffEstimate: a.DiffEstimate, DiffLimitNeeded: a.DiffLimitNeeded})
	case ToolTicketStatements:
		var a struct {
			Items []ticket.RunStatement `json:"items"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if err := statementsHeld(a.Items); err != nil {
			return nil, err
		}
		s := Statements{Items: a.Items, At: time.Now().UTC()}
		if err := b.Folders.writeStatements(s); err != nil {
			return nil, fmt.Errorf("the statements report could not be recorded: %v", err)
		}
		return &s, nil
	case ToolTicketLevel:
		var a struct {
			Level int `json:"level"`
		}
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if a.Level < ticket.MinLevel || a.Level > ticket.MaxLevel {
			return nil, fmt.Errorf("level %d is not a risk level; it is %d to %d, your pull request's highest file's on the risk levels' table", a.Level, ticket.MinLevel, ticket.MaxLevel)
		}
		l := Level{Level: a.Level, At: time.Now().UTC()}
		if err := b.Folders.writeLevel(l); err != nil {
			return nil, fmt.Errorf("the level could not be recorded: %v", err)
		}
		return &l, nil
	case ToolRequestAccess:
		var a ticket.AccessRequest
		if err := decode(c, &a); err != nil {
			return nil, err
		}
		if missing := a.Missing(); missing != "" {
			return nil, fmt.Errorf("request_access needs its %s; all four of command, denial, purpose, and rule are required, so the Chief can act on the note without asking", missing)
		}
		return b.fileFor(ctx, c, ticket.Ticket{
			Type: ticket.TypeNote, To: config.RoleArchitect, Urgent: true,
			Title: "Access request from " + b.Run.Builder + ": " + clip(a.Command, 60),
			Body: "Builder " + b.Run.Builder + ", run " + b.Run.RunID + ", working ticket " + b.Run.Ticket + ", was refused a command it needs. " +
				"The request is in this note's request field. The run ends blocked-by-policy; after the preset or the Builder's policy is changed, set " + b.Run.Ticket + " back to ready.",
			Request: &a,
		})
	}
	return nil, fmt.Errorf("%q is not a bridge tool", c.Tool)
}

// ticketOfProject returns a ticket of the run's project by ID or prefix.
func (b *Broker) ticketOfProject(ref string) (*ticket.Ticket, error) {
	e, err := b.Service.Get(ref)
	if err != nil {
		return nil, err
	}
	if e.Ticket.Project != b.Run.Project {
		return nil, fmt.Errorf("%s belongs to project %s, not %s; a Builder reads only its own project's tickets", e.Ticket.ID, e.Ticket.Project, b.Run.Project)
	}
	return e.Ticket, nil
}

// ownTicket returns a ticket the Builder may act on: one addressed to it, or
// the run's own, whoever that is addressed to. A shadow's own is another
// Builder's; and a person may address a real run's to another Builder while
// it goes, and the run still ends as it would have, with its summary on its
// ticket.
func (b *Broker) ownTicket(ref, what string) (*ticket.Ticket, error) {
	t, err := b.ticketOfProject(ref)
	if err != nil {
		return nil, err
	}
	if t.To != b.Run.Builder && t.ID != b.Run.Ticket {
		return nil, fmt.Errorf("%s is %s's ticket; a Builder may %s only tickets addressed to it. To tell %s something, send it a note", t.ID, t.To, what, t.To)
	}
	return t, nil
}

// shown is t as the session is shown it: for a shadow's broker, the run's own
// ticket with only the comments written before its real run started
// (SeenBefore), and then the shadow's own answers (Answers), a copy; any
// other ticket, and any for a real run, as it is.
func (b *Broker) shown(t *ticket.Ticket) *ticket.Ticket {
	if !b.Shadow || t == nil || t.ID != b.Run.Ticket {
		return t
	}
	shown := *t
	shown.Comments = t.Comments[:0:0]
	for _, c := range t.Comments {
		if c.At.Before(b.SeenBefore) {
			shown.Comments = append(shown.Comments, c)
		}
	}
	shown.Comments = append(shown.Comments, b.Answers...)
	return &shown
}

// kept is a shadow's answer to call c, answer, once the call is kept in the
// run's filings file (Folders.keepFiling): a call that cannot be kept is
// refused, so that the record holds every filing the session was told was
// made.
func (b *Broker) kept(c Call, answer any) (any, error) {
	if err := b.Folders.keepFiling(ticket.RunFiling{Tool: c.Tool, Args: string(c.Args)}); err != nil {
		return nil, fmt.Errorf("the call could not be kept on the shadow run's record, so nothing was done: %v", err)
	}
	return answer, nil
}

// Filed is the answer to a filing: the ticket as it was written, and for a
// task a sentence that says where it waits. A note's answer is its ticket
// alone, as before.
type Filed struct {
	*ticket.Ticket
	Filed string `json:"filed,omitempty"`
}

// file creates a task or a note as the Builder, under the caps. A task lands
// in the backlog whatever the call asks, for a person to schedule. What can
// be refused before anything is written (the addressee, the dependencies, the
// title) is refused first and costs no slot; then the count moves before the
// write and never back, so a filing that fails halfway still used its slot.
// The service sets the author and run.
func (b *Broker) file(ctx context.Context, t ticket.Ticket) (*Filed, error) {
	return b.fileFor(ctx, Call{}, t)
}

// fileFor is file for call c: a shadow's broker answers with the ticket
// Create would have filed, a fresh ID and all, c kept in its place (kept).
func (b *Broker) fileFor(ctx context.Context, c Call, t ticket.Ticket) (*Filed, error) {
	// The status is never the call's: a task's is backlog, a note's the
	// service's own default.
	t.Status = ""
	if t.Type == ticket.TypeTask {
		t.Status = ticket.StatusBacklog
	}
	if err := b.Service.Check(t); err != nil {
		return nil, err
	}
	switch t.Type {
	case ticket.TypeTask:
		if b.tasks >= b.Caps.Tasks {
			return nil, fmt.Errorf("this run has filed %d tasks, its cap; no further task is filed until the session ends. Put what remains in your summary comment for the Chief", b.Caps.Tasks)
		}
		b.tasks++
	case ticket.TypeNote:
		if b.notes >= b.Caps.Notes {
			return nil, fmt.Errorf("this run has filed %d notes, its cap; no further note is filed until the session ends. Put what remains in your summary comment for the Chief", b.Caps.Notes)
		}
		b.notes++
	}
	if err := b.saveCounts(); err != nil {
		return nil, fmt.Errorf("the run's filing count could not be recorded, so nothing is filed: %v", err)
	}
	create := b.Service.Create
	if b.Shadow {
		create = func(_ context.Context, t ticket.Ticket) (*ticket.Ticket, error) {
			drafted, err := b.Service.Draft(t)
			if err == nil {
				_, err = b.kept(c, nil)
			}
			return drafted, err
		}
	}
	created, err := create(ctx, t)
	if err != nil {
		return nil, err
	}
	answer := &Filed{Ticket: created}
	if created.Type == ticket.TypeTask {
		answer.Filed = fmt.Sprintf("task %s is filed at %s: a task a Builder files waits there, and the daemon never picks it, until a person schedules it. Say in your summary why it should run", created.ID, created.Status)
	}
	return answer, nil
}

// declare records the run's outcome. Only failed, with a reason from the
// list, can be declared: every other transition is the run command's.
func (b *Broker) declare(o Outcome) (*Outcome, error) {
	if o.Status != ticket.StatusFailed {
		return nil, fmt.Errorf("a Builder declares only %q; %q and every other status are set by the run command from what the session and the gate did", ticket.StatusFailed, o.Status)
	}
	if !contains(Reasons, o.Reason) {
		return nil, fmt.Errorf("reason %q is not one of %s", o.Reason, strings.Join(Reasons, ", "))
	}
	switch {
	case o.Reason != ReasonSpecQuestion && o.Statement != "":
		return nil, fmt.Errorf("statement goes with the reason %s alone, naming the statement its question is on: declare %s without it", ReasonSpecQuestion, o.Reason)
	case o.Reason != ReasonSpecQuestion:
	case strings.TrimSpace(o.Detail) == "":
		return nil, fmt.Errorf("a %s holds its question in detail: say what is wrong, unclear, or cannot be built in the statement, and what you would need to know", ReasonSpecQuestion)
	default:
		if err := b.statementHeld(o.Statement); err != nil {
			return nil, err
		}
	}
	o.At = time.Now().UTC()
	if err := b.Folders.writeOutcome(o); err != nil {
		return nil, fmt.Errorf("the outcome could not be recorded: %v", err)
	}
	return &o, nil
}

// statementMax bounds, in runes, the heading a spec-question names under an
// old spec, as the run's record bounds a name.
const statementMax = 100

// statementForm is how a refusal names a statement's ID and a candidate's.
const statementForm = "a living spec statement's ID, CODE-n, or a candidate's, CODE-candidate-n, of a code a studio's spec may take (EX is kept for examples)"

// statementHeld refuses a spec-question's statement not of its form, by the
// ticket's spec row as the run read it (Run.Living): under a living spec's,
// a statement's ID or a candidate's (studioindex.StatementRef); under any
// other, or none, that or the heading of the old spec's section questioned,
// one line, not empty, of at most statementMax characters. An ID of the
// examples' code is refused under either.
func (b *Broker) statementHeld(s string) error {
	_, _, id := templates.ParseStatementID(s)
	_, _, candidate := studioindex.ParseCandidateID(s)
	switch {
	case studioindex.StatementRef(s):
		return nil
	case strings.TrimSpace(s) == "":
		return fmt.Errorf("a %s names the statement it questions in statement: %s, or, where the ticket's spec row names an old spec, the heading of the section questioned", ReasonSpecQuestion, statementForm)
	case id || candidate:
		return fmt.Errorf("statement %q is not %s", clip(s, 60), statementForm)
	case b.Run.Living:
		return fmt.Errorf("statement %q is not %s: the ticket's spec row names a living spec, whose statements are named by their IDs", clip(s, 60), statementForm)
	case strings.ContainsFunc(s, cli.Unseen) || utf8.RuneCountInString(s) > statementMax:
		return fmt.Errorf("statement is one line of at most %d characters: %s, or under an old spec the heading of the section questioned, written as the spec writes it", statementMax, statementForm)
	}
	return nil
}

// statementsHeld refuses a statements report not of its form: a list, each
// item a statement's ID or a candidate's (studioindex.StatementRef), with
// tests, each a package's path and a test's name or a script test's file
// (studioindex.IsTest), or a state with why; and the bounds the record holds
// it to (ticket.CheckStatements).
func statementsHeld(items []ticket.RunStatement) error {
	if items == nil {
		return errors.New("ticket_statements takes items, a list of the statements your work builds or relies on, empty for none")
	}
	for _, s := range items {
		if !studioindex.StatementRef(s.ID) {
			return fmt.Errorf("the item %q is not %s", clip(s.ID, 60), statementForm)
		}
		for _, test := range s.Tests {
			if !studioindex.IsTest(test) {
				return fmt.Errorf("the statement %s's test %q is no test: name a package's path and a test's name, as internal/example TestWhatItChecks, or a script test's file", s.ID, clip(test, 80))
			}
		}
		if s.Why != "" && !strings.ContainsFunc(s.Why, func(r rune) bool { return !unicode.IsSpace(r) && !cli.Unseen(r) }) {
			return fmt.Errorf("the statement %s's why holds nothing to read: say why it is %s", s.ID, s.State)
		}
	}
	return ticket.CheckStatements(items)
}

// clip is s on one line, at most n characters.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > n {
		return string(runes[:n]) + "..."
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
