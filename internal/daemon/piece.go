package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
)

// A piece of after-hours work is a child process as a run is, and no run: it is
// kept beside the runs in the set (Children), so that no count of them holds
// it, and it is given no secret.

// piece is one such process.
type piece struct {
	pid int
	// night is the night it is of, by the date the night starts on.
	night string
	// merges is how many merges the records named before it began, started when
	// it did, and request the person's request that stood then, or nil.
	merges  int
	started time.Time
	request *run.AfterHoursRequest
	// holding is the last look that found it holding the machine's lock of the
	// check, stopped when it got the stop signal for going on without it, and
	// killed whether it was killed after that. The tick's goroutine's alone.
	holding, stopped time.Time
	killed           bool
	// reaped is set under the set's lock once the process was waited for: its
	// number may be another's from then on.
	reaped bool
	// ended is closed once the process has ended and what it said is read. What
	// follows is set before it is: when it ended, its answer, and where it gave
	// none why.
	ended   chan struct{}
	endedAt time.Time
	worked  *run.FailToPassWorked
	why     string
}

func (p *piece) hasEnded() bool {
	select {
	case <-p.ended:
		return true
	default:
		return false
	}
}

func (p *piece) endsWithin(d time.Duration) bool {
	select {
	case <-p.ended:
		return true
	case <-time.After(d):
		return false
	}
}

// pieceDrain is how long the pipes of a piece that has ended are read on. A
// test's command that outlives a killed piece may hold them open for good. A
// test shortens it.
var pieceDrain = 10 * time.Second

// piece is the set's piece of after-hours work, one that has ended and was not
// dropped yet among them, or nil.
func (cs *Children) piece() *piece {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.afterHours
}

func (cs *Children) dropPiece(p *piece) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.afterHours == p {
		cs.afterHours = nil
	}
}

// signalPiece sends sig to the piece's process group, unless its process was
// reaped, as signalGroup does for a run.
func (cs *Children) signalPiece(p *piece, sig syscall.Signal) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !p.reaped {
		_ = syscall.Kill(-p.pid, sig)
	}
}

// startPiece starts p from program, in a process group of its own, with
// nothing on its standard input. Its standard output is kept for its answer,
// and says is given each line of its standard error, on another goroutine.
func (cs *Children) startPiece(program string, p *piece, args, env []string, dir string, now func() time.Time, says func(line string)) error {
	cmd := exec.Command(program, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	answer, said := &boundedText{}, &saidLines{says: says}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = answer, said, pieceDrain
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", program, err)
	}
	p.pid, p.ended = cmd.Process.Pid, make(chan struct{})
	cs.mu.Lock()
	cs.afterHours = p
	cs.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		cs.mu.Lock()
		p.reaped = true
		cs.mu.Unlock()
		said.end()
		p.worked = answer.worked()
		if p.worked == nil {
			p.why = cmd.ProcessState.String()
			if said.last != "" {
				p.why += ": " + said.last
			}
		}
		p.endedAt = now()
		close(p.ended)
	}()
	return nil
}

// boundedText keeps what is written to it up to maxResult, and takes the rest,
// so that whoever writes is never held up.
type boundedText struct {
	text bytes.Buffer
	over bool
}

func (b *boundedText) Write(p []byte) (int, error) {
	if b.over = b.over || b.text.Len()+len(p) > maxResult; !b.over {
		b.text.Write(p)
	}
	return len(p), nil
}

// worked is the answer the text is, or nil where it is none: more or other than
// the one object, or an answer this saasy does not know.
func (b *boundedText) worked() *run.FailToPassWorked {
	var w run.FailToPassWorked
	if b.over || json.Unmarshal(b.text.Bytes(), &w) != nil || !slices.Contains(run.FailToPassDids, w.Did) {
		return nil
	}
	return &w
}

// saidLines gives says each line written to it, without the white space around
// it, and keeps the last. What is over maxChildLine of a line is dropped.
type saidLines struct {
	says func(line string)
	line []byte
	last string
}

func (l *saidLines) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, ended := bytes.Cut(p, []byte("\n"))
		l.line = append(l.line, part[:min(len(part), maxChildLine-len(l.line))]...)
		if ended {
			l.end()
		}
		p = rest
	}
	return n, nil
}

// end is the end of the line under way.
func (l *saidLines) end() {
	line := strings.TrimSpace(string(l.line))
	l.line = l.line[:0]
	if line != "" {
		l.last = line
		l.says(line)
	}
}
