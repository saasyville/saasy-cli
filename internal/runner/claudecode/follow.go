package claudecode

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

// The follower's bounds. What a session prints is the session's to choose,
// so nothing here grows with it: a line past followLineMax is passed over
// (a message can hold a whole file), one look takes in at most followLook
// bytes and skips what came before them, and at most followSeen calls are
// remembered by ID, none by an ID longer than followIDMax.
const (
	followLineMax = 4 << 20
	followLook    = 8 << 20
	followSeen    = 10000
	followIDMax   = 128
)

// followEvery is how often the follower looks at the stream.
const followEvery = 300 * time.Millisecond

// said is a line of the stream as the follower reads it: a message of the
// model's and the tool calls in it.
type said struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Message   struct {
		Content []struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
}

// Follow reports the tool calls of a session while it runs
// (runner.Follower). It reads the stream file the launch writes in runDir,
// from outside the session's boundary, and nothing else; what it reports
// decides nothing about the run. Only messages of this session count, as in
// the launcher's own reading of the stream. A stream that grows faster than
// it is read is not caught up with: the calls in the part skipped are not
// reported, and the stream file holds them.
func (l *Launcher) Follow(ctx context.Context, runDir, session string, emit func(runner.Action)) {
	f := &follower{path: filepath.Join(runDir, streamFile), session: session, emit: emit, seen: map[string]bool{}}
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			// Once more, and no more than one look's worth: the session's last
			// calls were written just before it ended, and whoever stops the
			// follower waits for this.
			f.read()
			return
		case <-tick.C:
			f.read()
		}
	}
}

// follower holds how far a stream has been read.
type follower struct {
	path, session string
	emit          func(runner.Action)
	offset        int64
	// line is the part of the line under way that has been read; over is
	// true when that line is past the bound, or began in a part of the stream
	// that was skipped, and is being passed over.
	line []byte
	over bool
	// seen holds the calls already reported, by the vendor's ID for each: a
	// message that is written again does not report its calls again.
	seen map[string]bool
}

// read takes in what the stream has gained since the last look, up to
// followLook bytes of it. A stream that is not there yet, or cannot be read,
// is looked at again next time.
func (f *follower) read() {
	file, err := os.Open(f.path)
	if err != nil {
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return
	}
	size := info.Size()
	if size < f.offset {
		// The stream was started anew.
		f.offset, f.line, f.over = 0, nil, false
	}
	if size-f.offset > followLook {
		// More than one look takes in: go on from the last followLook bytes.
		// They begin in the middle of a line, which is passed over.
		f.offset, f.line, f.over = size-followLook, nil, true
	}
	if _, err := file.Seek(f.offset, io.SeekStart); err != nil {
		return
	}
	// What the stream gains while this look reads is the next look's.
	left := size - f.offset
	buf := make([]byte, 64<<10)
	for left > 0 {
		n, err := file.Read(buf[:min(int64(len(buf)), left)])
		f.offset += int64(n)
		left -= int64(n)
		f.take(buf[:n])
		if err != nil {
			return
		}
	}
}

// take splits what was read into lines. A line is acted on when its end has
// been read; the rest is kept for the next look.
func (f *follower) take(chunk []byte) {
	for len(chunk) > 0 {
		end := bytes.IndexByte(chunk, '\n')
		part := chunk
		if end >= 0 {
			part = chunk[:end]
		}
		if !f.over {
			if len(f.line)+len(part) > followLineMax {
				f.over, f.line = true, nil
			} else {
				f.line = append(f.line, part...)
			}
		}
		if end < 0 {
			return
		}
		if !f.over {
			f.act(f.line)
		}
		f.line, f.over = f.line[:0], false
		chunk = chunk[end+1:]
	}
}

// act reports the tool calls of one line, if it is a message of the model's
// in this session.
func (f *follower) act(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var m said
	if json.Unmarshal(line, &m) != nil || m.Type != "assistant" || m.SessionID != f.session {
		return
	}
	for _, c := range m.Message.Content {
		if c.Type != "tool_use" || c.Name == "" {
			continue
		}
		// A call with no ID, or one too long to be the vendor's, is reported
		// each time it is written; so is every call once the list is full.
		if c.ID != "" && len(c.ID) <= followIDMax {
			if f.seen[c.ID] {
				continue
			}
			if len(f.seen) < followSeen {
				f.seen[c.ID] = true
			}
		}
		f.emit(runner.Action{Tool: c.Name, What: actionInput(c.Input)})
	}
}

// actionInput is the part of a tool call's input that says what the call is
// for: the command of a shell call, the file of a file tool, the pattern of
// a search, the skill, the ticket of a bridge call. A call with none of
// them is reported by its tool alone.
func actionInput(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	for _, key := range []string{"command", "file_path", "pattern", "skill", "id"} {
		var s string
		if v, ok := fields[key]; ok && json.Unmarshal(v, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}
