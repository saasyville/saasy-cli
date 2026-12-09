package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// The stream's bounds, as the Claude follower's: a line past lineMax is
// passed over, and at most seenMax items are remembered by ID.
const (
	lineMax     = 4 << 20
	seenMax     = 10000
	followEvery = 300 * time.Millisecond
)

// event is a line of `codex exec --json`, as far as the launcher reads it.
type event struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error"`
	Item *struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Command string `json:"command"`
		Text    string `json:"text"`
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	} `json:"item"`
}

// lines splits what is read into lines, each handed to each once its end is
// read; a line past lineMax is passed over whole.
type lines struct {
	line []byte
	over bool
	each func([]byte)
}

func (s *lines) take(chunk []byte) {
	for len(chunk) > 0 {
		end := bytes.IndexByte(chunk, '\n')
		part := chunk
		if end >= 0 {
			part = chunk[:end]
		}
		if !s.over && len(s.line)+len(part) > lineMax {
			s.over, s.line = true, nil
		}
		if !s.over {
			s.line = append(s.line, part...)
		}
		if end < 0 {
			return
		}
		if !s.over {
			s.each(bytes.TrimSpace(s.line))
		}
		s.line, s.over = s.line[:0], false
		chunk = chunk[end+1:]
	}
}

// eventOf is a line as an event, false for one that is none.
func eventOf(line []byte) (event, bool) {
	var e event
	if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
		return e, false
	}
	return e, true
}

// session is what the stream says of the session: its thread, the last turn
// event, turn.completed or turn.failed, and the failed turn's message, and its
// last message. A top-level error event ends nothing: Codex emits one for an
// error it retries too; a stream with neither turn event is an interrupted
// turn.
type session struct {
	thread, ended, failure, summary string
}

// readSession reads the session's stream at path.
func readSession(path string) (session, error) {
	var s session
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	split := &lines{each: func(line []byte) {
		e, ok := eventOf(line)
		switch {
		case !ok:
		case e.Type == "thread.started" && s.thread == "":
			s.thread = e.ThreadID
		case e.Type == "turn.completed":
			s.ended, s.failure = e.Type, ""
		case e.Type == "turn.failed":
			s.ended, s.failure = e.Type, ""
			if e.Error != nil {
				s.failure = e.Error.Message
			}
		case e.Type == "item.completed" && e.Item != nil && e.Item.Type == "agent_message":
			s.summary = e.Item.Text
		}
	}}
	buf := make([]byte, 64<<10)
	for {
		n, err := f.Read(buf)
		split.take(buf[:n])
		if err == io.EOF {
			return s, nil
		}
		if err != nil {
			return s, err
		}
	}
}

// Follow reports the session's actions while it runs (runner.Follower):
// each command_execution with its command, and each file_change's paths,
// once an item, from the stream the launch writes in runDir and nothing
// else; it decides nothing about the run. session is not read: the stream is
// the run's own.
func (l *Launcher) Follow(ctx context.Context, runDir, _ string, emit func(runner.Action)) {
	path := filepath.Join(runDir, streamFile)
	var offset int64
	seen := map[string]bool{}
	split := &lines{each: func(line []byte) {
		e, ok := eventOf(line)
		// A command is said as it starts; a file change once it is made.
		if !ok || e.Item == nil || e.Type != "item.started" && e.Type != "item.completed" || e.Item.Type == "file_change" && e.Type != "item.completed" {
			return
		}
		if e.Item.ID != "" {
			if seen[e.Item.ID] {
				return
			}
			if len(seen) < seenMax {
				seen[e.Item.ID] = true
			}
		}
		switch e.Item.Type {
		case "command_execution":
			emit(runner.Action{Tool: e.Item.Type, What: e.Item.Command})
		case "file_change":
			for _, c := range e.Item.Changes {
				emit(runner.Action{Tool: e.Item.Type, What: c.Path})
			}
		}
	}}
	look := func() {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
		buf := make([]byte, 64<<10)
		for {
			n, err := f.Read(buf)
			offset += int64(n)
			split.take(buf[:n])
			if err != nil {
				return
			}
		}
	}
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			look()
			return
		case <-tick.C:
			look()
		}
	}
}
