package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// A run is a child `saasy run <ticket> --unattended` process, or `--gate-again
// --unattended` for a retry with no session, in a process group of its own,
// started from the program file the daemon read at start (program.go). What
// the child does with the ticket is run's; the daemon starts it, reads what it
// says, and stops it by its group when the daemon stops, or when the backstop
// finds it going past its bound (backstop.go). A run a daemon before this one
// started, and left going when it was killed, is adopted, at this one's start
// or at a later tick once its claim is recorded, and held as a child with no
// pipes (reconcile.go).

// childStopBound is how long a stopping daemon gives its children to end after
// the stop signal, their ends' records writes included: the session's stop
// grace (twenty seconds), the bridge call under way, which is finished
// whatever happens (five minutes, the broker's callTimeout in
// internal/bridge), the salvage, which collects what the session committed,
// moves the ticket to verifying (the end's first records write), searches it,
// and pushes it under one bound whatever the stop (five minutes,
// run.salvageTimeout: in the case this sum counts, a stop, they run from the
// salvage's start, after the stop's grace and the bridge's call, whatever
// ended the session; run's attempt.salvage says the rule), the ask that tells
// the open pull request of a push no gate verdict follows (a minute,
// run.unjudgedTimeout), the end's second records write, which records its
// failure or its block (five minutes, run.recordTimeout), and the daemon's own
// write at the child's end, the retry (retryTimeout; a killed child's failure,
// failKilled, takes the place of the run's own write), with forty seconds'
// slack: twenty-two minutes. A stop that lands on a write of the run's wait for
// a CI lane (backstopGrace) takes less. What is left after the bound is killed, and a
// kill lands on whatever the child is in, git included. The backstop kills a
// child this long after its stop signal too, twenty-seven minutes past its
// bound, within the thirty past it after which a run is dead on any machine
// (deadPast).
var childStopBound = 20*time.Second + 5*time.Minute + 5*time.Minute + time.Minute + 5*time.Minute + retryTimeout + 40*time.Second

// maxChildLine bounds one line a child says; a longer one is dropped, and
// what follows it is read (lines). It is the bound a run's error is written
// to, so that the daemon reads the longest whole.
const maxChildLine = cli.MaxErrorLine

// runIDLine is the one line a child prints on its standard output once its
// ticket is claimed: "run " and the run's ID (run --unattended).
var runIDLine = regexp.MustCompile(`^run ([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// child is one run the daemon started, or one it adopted (reconcile).
type child struct {
	Ticket  string
	Builder string
	// Version is the ticket's version when the child was started: a change since
	// ends the wait after its refusal (endChanged).
	Version int
	PID     int
	// Started is when the daemon started it, by the daemon's clock; Bound is
	// its run_timeout, the ticket's limits over the Builder's as they were at
	// the pick, which the backstop holds it to. An adopted child's are its
	// record's started_at and limits.
	Started time.Time
	Bound   time.Duration
	// GateAgain marks a child started as `run --gate-again`, the retry of a
	// run whose verified commit did not reach its pull request; with Shadow,
	// a shadow's gate-again, a verified commit of the shadow's judged again.
	GateAgain bool
	// Judges is the run that a real gate-again this daemon started judges, as
	// the ticket named it (GateAgainOwed), "" for any other child.
	Judges string
	// Shadow marks a child started as `run --shadow <Builder>`, a shadow run
	// of the ticket by Builder, kept apart from the ticket's real run by its
	// key, never holding the ticket, and holding one of the machine's places
	// as any run does.
	Shadow bool
	// place is the file of the machine's place that the child inherits as
	// placeFD, for its start alone (start).
	place *os.File
	// adopted is set on a run a daemon before this one started, which this
	// one took up (reconcile): no pipes, no exec.Cmd, and no exit status of
	// its own; its end is its run lock freeing, or its process gone (adopt).
	adopted *adoption
	redact  func(string) string

	mu sync.Mutex
	// runID is set once the child said its run ID; result once it printed
	// its result; lastErr is the last line it said on standard error, or the
	// last of its error's message, which is its error when it ends refused, or
	// why it could not be started; errCode is that error's code, "" where it has
	// none or said none; wholeErr is that error whole, its message and then its
	// hint on one line, "" where the child ended with none.
	runID    string
	result   *run.Result
	lastErr  string
	errCode  cli.ErrorCode
	wholeErr string
	// stopped is when the backstop sent the child the stop signal, and
	// killed is set once it killed it (backstop).
	stopped time.Time
	killed  bool
	// ended is closed when the child has ended, been waited for, and its end
	// handled.
	ended chan struct{}
	// wait is how the child ended, set under the set's lock once it is
	// reaped: from then on its process group's ID may be another's, and the
	// group is never signalled (Children.signalGroup). An adopted child has
	// none; gone is set in its place, under the set's lock, once its run lock
	// has freed.
	wait *os.ProcessState
	err  error
	gone bool
}

// adoption is what the daemon holds of a run it adopted: same reports
// whether the process the reconcile confirmed is still the one under its
// number, alive and leading its group. The daemon is not its parent, so
// nothing keeps its number from passing to another process once it ends,
// and nothing is signalled on the number alone. gone reports whether that
// process is shown to have ended, and its error that this could not be told:
// same answers no there too, so no end is read out of same. session reports
// whether a process group its run directory's session.pgid names is the run's
// session now (sessionWhy), which its kill is judged by, and says it when it is
// not.
type adoption struct {
	same    func() bool
	gone    func() (bool, error)
	session func(pgid int) bool
}

// ours reports whether the child's process group is still the child's to
// signal: always for a child this daemon started and has not reaped; for an
// adopted one, while its process is the one confirmed. The caller holds the
// set's lock and has found the child live.
func (c *child) ours() bool { return c.adopted == nil || c.adopted.same() }

// sessionOurs reports whether process group pgid, the child's session's by
// its run directory, is the child's to kill with it: for a child this daemon
// started, whose launcher wrote the file and removes it when its session
// ends; for an adopted one, once the group is found the run's session at
// the kill, since its number may have passed to another group once it
// emptied.
func (c *child) sessionOurs(pgid int) bool {
	return c.adopted == nil || (c.adopted.session != nil && c.adopted.session(pgid))
}

// key is the child's key in the daemon's books, its children and its waits:
// its ticket for a real run, and the ticket's shadowKey for a shadow, so that
// neither ever replaces the other.
func (c *child) key() string { return keyOf(c.Ticket, c.Shadow) }

// keyOf is the key of a run of ticket id, a shadow's where shadow is set.
func keyOf(id string, shadow bool) string {
	if shadow {
		return id + shadowKey
	}
	return id
}

// shadowKey follows a ticket's ID in its shadow's key: no ticket ID holds it.
const shadowKey = "#shadow"

// hasEnded reports whether the child has ended and its end been handled; one
// never started has not. On the tick's goroutine, which starts children.
func (c *child) hasEnded() bool {
	select {
	case <-c.ended:
		return true
	default:
		return false
	}
}

// RunID is the run's ID, "" until the child has said it.
func (c *child) RunID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runID
}

// Children are the runs a daemon has going, by key (child.key): a ticket's
// real run and its shadow apart. A child is in the set from its start until
// its end has been handled (launch): a run whose failure the daemon is still
// writing is still going, for its ticket, and for a daemon that waits for its
// children before it lets go of its lease.
type Children struct {
	mu       sync.Mutex
	byTicket map[string]*child
	// runDir names a run's directory, where the launcher keeps the
	// session's process group while the session runs (runner.GroupFile);
	// set by Serve, nil before it.
	runDir func(runID string) string
	// redact takes the secrets the daemon holds out of a child's error once it
	// is decoded; set by Serve, nil before it, when nothing is taken out.
	redact func(string) string
	// afterHours is the piece of after-hours work this daemon started
	// (piece.go), nil where it has none: it is no run, and no count or wait of
	// the runs knows of it.
	afterHours *piece
}

// NewChildren is an empty set.
func NewChildren() *Children { return &Children{byTicket: map[string]*child{}} }

// Count is how many runs are going.
func (cs *Children) Count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.byTicket)
}

// goingReal are the real runs going here, one that has not claimed yet among
// them, which no record shows.
func (cs *Children) goingReal() (runs []lanes.Going) {
	for _, c := range cs.all() {
		if !c.Shadow {
			runs = append(runs, lanes.Going{Ticket: c.Ticket, Builder: c.Builder})
		}
	}
	return runs
}

// Running reports whether a real run of the ticket is going here, and
// RunningShadow whether its shadow is.
func (cs *Children) Running(id string) bool { return cs.running(keyOf(id, false)) }

func (cs *Children) RunningShadow(id string) bool { return cs.running(keyOf(id, true)) }

func (cs *Children) running(key string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	_, ok := cs.byTicket[key]
	return ok
}

// all is a copy of the set.
func (cs *Children) all() []*child {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := make([]*child, 0, len(cs.byTicket))
	for _, c := range cs.byTicket {
		out = append(out, c)
	}
	return out
}

func (cs *Children) add(c *child) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.byTicket[c.key()] = c
}

func (cs *Children) remove(c *child) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.byTicket[c.key()] == c {
		delete(cs.byTicket, c.key())
	}
}

// signal sends sig to each child's process group (signalGroup).
func (cs *Children) signal(sig syscall.Signal) {
	for _, c := range cs.all() {
		cs.signalGroup(c, sig, nil)
	}
}

// live reports whether c is in the set and not yet reaped, or for an adopted
// child not yet gone; the caller holds the set's lock. Once the child is
// reaped its process group's ID may have been given up and taken by a group
// of somebody else's.
func (cs *Children) live(c *child) bool {
	return cs.byTicket[c.key()] == c && c.wait == nil && !c.gone
}

// signalGroup sends sig to the child's process group while the child is in
// the set and not yet reaped, judged and sent under the set's lock, and
// reports whether it was sent; before, when set, is called under the lock
// just before the signal. What is left open is the moment between the reap
// inside Wait and the end's taking of the lock (launch); for an adopted
// child, the moment between the check of its process (ours) and the signal.
func (cs *Children) signalGroup(c *child, sig syscall.Signal, before func()) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.live(c) || !c.ours() {
		return false
	}
	if before != nil {
		before()
	}
	_ = sendToGroup(c.PID, sig)
	return true
}

// KillAll kills every child's process group at once, and the process group
// of each child's session, which the launcher puts in a group of its own
// and would otherwise go on after its parent died: the second stop signal's
// way out, and the last resort after the bound. The session's group is read
// from the run directory, where the launcher keeps it only while the session
// runs. A piece of after-hours work gets the stop signal instead, which it ends
// at by itself: killed, it would leave the test it runs going, in a process
// group that nothing here knows.
func (cs *Children) KillAll() {
	if p := cs.piece(); p != nil {
		cs.signalPiece(p, syscall.SIGTERM)
	}
	for _, c := range cs.all() {
		cs.kill(c, nil)
	}
}

// kill kills the child's process group and its session's, while the child
// is in the set and not yet reaped, as signalGroup signals it; an adopted
// child's session group only once it is found the run's (sessionOurs).
func (cs *Children) kill(c *child, before func()) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.live(c) || !c.ours() {
		return false
	}
	if before != nil {
		before()
	}
	if pgid := cs.sessionGroup(c); pgid > 1 && c.sessionOurs(pgid) {
		_ = sendToGroup(pgid, syscall.SIGKILL)
	}
	_ = sendToGroup(c.PID, syscall.SIGKILL)
	return true
}

// sessionGroup is the process group of the child's session, 0 when the
// child has no run ID yet, the file is not there, or it holds no number.
func (cs *Children) sessionGroup(c *child) int {
	runID := c.RunID()
	if runID == "" || cs.runDir == nil {
		return 0
	}
	raw, err := os.ReadFile(filepath.Join(cs.runDir(runID), runner.GroupFile))
	if err != nil {
		return 0
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0
	}
	return pgid
}

// wait waits until every child has ended, those that join the set while it
// waits among them (a run adopted at a tick after a lost lease, wind), or
// ctx ends; it reports whether all ended.
func (cs *Children) wait(ctx context.Context) bool {
	for {
		going := cs.all()
		if len(going) == 0 {
			return true
		}
		for _, c := range going {
			select {
			case <-c.ended:
			case <-ctx.Done():
				return false
			}
		}
	}
}

// adoptedPoll is how often an adopted child's run lock is probed for its
// end. Not at the tick: a stopping daemon waits for its children with no
// tick going (stopChildren), and a child's end is looked for on the child's
// own goroutine, as a started child's reap is.
var adoptedPoll = time.Second

// adopt takes c, a run this daemon did not start (reconcile), into the set,
// and probes its run lock until freed reports it free: the child is then
// gone, onEnd is called, and it leaves the set and its ended channel is
// closed, as a started child is once it is reaped (launch). It has no pipes
// and no process of the daemon's to wait for, so no exit status.
func (cs *Children) adopt(c *child, freed func() bool, onEnd func(*child)) {
	c.ended = make(chan struct{})
	cs.add(c)
	go func() {
		for !freed() {
			time.Sleep(adoptedPoll)
		}
		cs.mu.Lock()
		c.gone = true
		cs.mu.Unlock()
		onEnd(c)
		cs.remove(c)
		close(c.ended)
	}()
}

// secretsFD is the descriptor a child inherits its secrets' pipe as: the
// first of exec.Cmd's ExtraFiles.
const secretsFD = 3

// pipeWrite bounds the write of a child's secrets: the pipe's buffer takes
// them whole before the child starts, or the child is not started.
var pipeWrite = 5 * time.Second

// secretsPipe is a pipe holding secrets whole, its write end closed: the end
// a child inherits, which the caller closes once the child has started.
func secretsPipe(secrets []byte) (*os.File, error) {
	if len(secrets) > run.MaxSecretsPipe {
		return nil, fmt.Errorf("the run's secrets are %d bytes, over the %d its pipe takes", len(secrets), run.MaxSecretsPipe)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("making the run's secrets pipe: %w", err)
	}
	_ = w.SetWriteDeadline(time.Now().Add(pipeWrite))
	_, err = w.Write(secrets)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		r.Close()
		return nil, fmt.Errorf("writing the run's secrets on its pipe: %w", err)
	}
	return r, nil
}

// launch starts c, a child for its ticket, and reads what it says until it
// ends; onEnd is called once, after the child has ended and been reaped, and
// before it leaves the set and its ended channel is closed, so that a daemon
// waiting for its children waits for what their ends write (a killed child's
// failure, failKilled). The child is in a process group of its own, started
// from program with env, and its standard error goes to the daemon's log
// line by line, tagged with the ticket. secrets, where given, are written
// whole on a pipe before the child starts, which it inherits as secretsFD:
// a pipe that cannot be written starts no child. It inherits its place, where
// c has one, as placeFD, and the daemon's own copy stays the caller's.
func (cs *Children) launch(program string, c *child, args, env []string, secrets []byte, dir string, log *slog.Logger, onEnd func(*child)) error {
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = nil
	// By descriptor, secretsFD and then placeFD: one left nil is closed in the
	// child, and moves no other.
	extra := []*os.File{nil, c.place}
	if secrets != nil {
		r, err := secretsPipe(secrets)
		if err != nil {
			return err
		}
		// The daemon's copy of the child's end is closed once the child holds
		// its own, so the pipe is the child's alone.
		defer r.Close()
		extra[0] = r
	}
	cmd.ExtraFiles = extra
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", program, err)
	}
	c.PID, c.ended, c.redact = cmd.Process.Pid, make(chan struct{}), cs.redact
	cs.add(c)
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		c.readStdout(stdout, log)
	}()
	go func() {
		defer readers.Done()
		c.readStderr(stderr, log)
	}()
	go func() {
		readers.Wait()
		err := cmd.Wait()
		cs.mu.Lock()
		c.err, c.wait = err, cmd.ProcessState
		cs.mu.Unlock()
		onEnd(c)
		cs.remove(c)
		close(c.ended)
	}()
	return nil
}

// lines reads r line by line, a line at a time to fn, until r ends. A line
// over the bound is not handed over: fn is called with long set and no text
// in its place, the rest of the line is read and dropped, and reading goes on
// at the next line, so that what the child says after it (its run ID, its
// result) is still read and the child is never blocked on a pipe nobody
// reads.
func lines(r io.Reader, fn func(line string, long bool)) {
	br := bufio.NewReaderSize(r, maxChildLine)
	long := false
	for {
		chunk, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = true
			continue
		}
		switch {
		case long:
			fn("", true)
			long = false
		case len(chunk) > 0:
			line := strings.TrimSuffix(string(chunk), "\n")
			fn(strings.TrimSuffix(line, "\r"), false)
		}
		if err != nil {
			return
		}
	}
}

// maxResult bounds what is kept of a child's standard output for its result.
const maxResult = 1 << 20

// readStdout takes the child's run ID line and its result (run --unattended
// --json): the first, the moment the ticket is claimed, or a shadow's record
// first written; the second, when the run ends, as the JSON the command prints
// over the lines after it. A line over the bound is dropped with whatever was
// gathered before it: a result is read from the lines after it, and one that
// held the line is no result.
func (c *child) readStdout(r io.Reader, log *slog.Logger) {
	var rest strings.Builder
	lines(r, func(line string, long bool) {
		if long {
			rest.Reset()
			log.Warn("the run said a line longer than the daemon reads on its standard output; it is dropped", "ticket", c.Ticket, "run", c.RunID(), "bound", maxChildLine)
			return
		}
		if m := runIDLine.FindStringSubmatch(line); m != nil {
			c.mu.Lock()
			if c.runID == "" {
				c.runID = m[1]
			}
			c.mu.Unlock()
			if c.Shadow {
				// A shadow claims nothing: its line is its record's first write.
				log.Info("shadow run under way, its record in_progress; the ticket is untouched", "ticket", c.Ticket, "run", m[1], "shadow", true)
				return
			}
			log.Info("ticket claimed", "ticket", c.Ticket, "run", m[1])
			return
		}
		if rest.Len()+len(line) < maxResult {
			rest.WriteString(line)
			rest.WriteByte('\n')
		}
	})
	var res run.Result
	if err := json.Unmarshal([]byte(rest.String()), &res); err == nil && res.Ticket == c.Ticket {
		c.mu.Lock()
		c.result = &res
		c.mu.Unlock()
	}
}

// readStderr sends each line the child says to the log, tagged with the
// ticket and the run, and keeps the last for the child's end. A line over
// the bound is said to be there, and not kept. A line that is an error in
// cli's form is held back until the next line or the child's end: at the end
// it is the child's error, and is logged by its parts (sayError); before
// another line, which only something said after the error can be, as a panic
// is, it is a line like any.
func (c *child) readStderr(r io.Reader, log *slog.Logger) {
	says := func(text string) {
		c.mu.Lock()
		c.lastErr = text
		runID := c.runID
		c.mu.Unlock()
		log.Info("run says", "ticket", c.Ticket, "run", runID, "text", text)
	}
	held, line := (*cli.ErrorValues)(nil), ""
	letGo := func() {
		if held != nil {
			says(c.redactedLine(line, *held))
			held = nil
		}
	}
	lines(r, func(text string, long bool) {
		if long {
			letGo()
			log.Warn("the run said a line longer than the daemon reads on its standard error; it is dropped", "ticket", c.Ticket, "run", c.RunID(), "bound", maxChildLine)
			return
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		letGo()
		if v, is := cli.ParseErrorLine([]byte(text)); is {
			held, line = &v, text
			return
		}
		says(text)
	})
	if held != nil {
		c.sayError(*held, says)
	}
}

// sayError says the error a child ended with, its message line by line and
// then its hint, and leaves the message's last line as the child's last word,
// the reason of its end in the log, and the whole for its ticket. The secrets
// are taken out of the whole first: a secret may be broken over the message's
// lines, which the log reads apart.
func (c *child) sayError(v cli.ErrorValues, says func(string)) {
	message, hint := c.redacted(v.Message), c.redacted(v.Hint)
	if whole := message + "\n" + hint; c.redacted(whole) != whole {
		message, hint = c.redacted(whole), ""
	}
	reason, whole := "", ""
	for text := range strings.Lines(message) {
		if text = strings.TrimSpace(text); text != "" {
			says(text)
			reason, whole = text, sameLine(whole, text)
		}
	}
	if hint = strings.TrimSpace(hint); hint != "" {
		says(hint)
		whole = sameLine(whole, hint)
	}
	c.mu.Lock()
	c.lastErr, c.errCode, c.wholeErr = reason, v.Code, whole
	c.mu.Unlock()
}

// sameLine is said with next after it on one line, told apart from it: a message
// may have each of its problems on a line of its own.
func sameLine(said, next string) string {
	switch {
	case said == "":
		return next
	case strings.HasSuffix(said, ":"):
		return said + " " + next
	}
	return strings.TrimSuffix(said, ".") + "; " + next
}

// redactedLine is line, whose values are v, as it is; but where they hold a
// secret, which the log cannot find in a line that escapes one of its
// characters, the line of the values with it taken out.
func (c *child) redactedLine(line string, v cli.ErrorValues) string {
	clean := cli.ErrorValues{Code: v.Code, Message: c.redacted(v.Message), Hint: c.redacted(v.Hint)}
	if clean == v {
		return line
	}
	return strings.TrimSuffix(string(clean.Line()), "\n")
}

func (c *child) redacted(text string) string {
	if c.redact == nil {
		return text
	}
	return c.redact(text)
}

// busy reports whether the child was refused for what ends by itself.
func (c *child) busy() bool { return c.wait != nil && c.wait.ExitCode() == run.BusyExit }

// exitCode is how the child ended, for the log: its status, or the signal
// that ended it.
func (c *child) exitCode() string {
	if c.wait == nil {
		return "unknown"
	}
	if by := c.endSignal(); by != "" {
		return "signal " + by
	}
	return fmt.Sprint(c.wait.ExitCode())
}

// endSignal is the signal that ended a child that has ended, "" where none did.
func (c *child) endSignal() string {
	if ws, ok := c.wait.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal().String()
	}
	return ""
}
