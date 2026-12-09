package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
)

const followSession = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"

// toolUse is one line of the stream: a message of the model's with one tool
// call.
func toolUse(session, id, name, input string) string {
	return `{"type":"assistant","session_id":"` + session + `","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}` + "\n"
}

// The follower reports a session's tool calls as the stream grows, each
// once, and nothing else the stream holds.
func TestFollowReportsToolCallsAsTheStreamGrows(t *testing.T) {
	dir := t.TempDir()
	var got []string
	f := &follower{path: filepath.Join(dir, streamFile), session: followSession, seen: map[string]bool{}, emit: func(a runner.Action) {
		got = append(got, a.Tool+"|"+a.What)
	}}
	expect := func(when string, want ...string) {
		t.Helper()
		f.read()
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: reported\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	add := func(text string) {
		t.Helper()
		file, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}

	expect("no stream yet")
	add(`{"type":"system","subtype":"init","session_id":"` + followSession + `","tools":["Bash"]}` + "\n")
	add(toolUse(followSession, "t1", "Bash", `{"command":"make test","description":"Run the tests"}`))
	expect("a shell call", "Bash|make test")

	// What is not a tool call of this session: its text and thinking, a tool's
	// result, another session's call, a line that is not JSON, a message
	// whose content is not a list.
	add(`{"type":"assistant","session_id":"` + followSession + `","message":{"content":[{"type":"text","text":"Running the tests."},{"type":"thinking","thinking":"x"}]}}` + "\n")
	add(`{"type":"user","session_id":"` + followSession + `","message":{"content":[{"type":"tool_result","content":"{\"type\":\"assistant\"}"}]}}` + "\n")
	add(toolUse("another-session", "t9", "Bash", `{"command":"git push"}`))
	add("not json\n")
	add(`{"type":"assistant","session_id":"` + followSession + `","message":{"content":"plain"}}` + "\n")
	expect("lines that are no call of this session", "Bash|make test")

	// A line that arrives in two pieces is reported when its end has come.
	line := toolUse(followSession, "t2", "Read", `{"file_path":"/clone/internal/run/cmd.go"}`)
	add(line[:40])
	expect("half a line", "Bash|make test")
	add(line[40:])
	expect("the rest of it", "Bash|make test", "Read|/clone/internal/run/cmd.go")

	// The same call written again is not reported again; two calls in one
	// message are both reported; a call with none of the telling fields is
	// reported by its tool.
	add(line)
	add(`{"type":"assistant","session_id":"` + followSession + `","message":{"content":[` +
		`{"type":"tool_use","id":"t3","name":"Grep","input":{"pattern":"func main","path":"/clone"}},` +
		`{"type":"tool_use","id":"t4","name":"mcp__saasy__note_list_unacked","input":{}}]}}` + "\n")
	want := []string{"Bash|make test", "Read|/clone/internal/run/cmd.go", "Grep|func main", "mcp__saasy__note_list_unacked|"}
	expect("a repeat and a pair", want...)

	// A line past the bound is passed over, and the one after it is read.
	// Nothing of it is held, judged while it is still under way.
	long := toolUse(followSession, "t5", "Write", `{"file_path":"/clone/big","content":"`+strings.Repeat("a", followLineMax)+`"}`)
	add(long[:len(long)-100])
	expect("an over-long line under way", want...)
	if !f.over || len(f.line) != 0 {
		t.Errorf("the follower holds %d bytes of a line past its bound (passing over: %v)", len(f.line), f.over)
	}
	add(long[len(long)-100:])
	add(toolUse(followSession, "t6", "Skill", `{"skill":"saasy:saasy-ticket"}`))
	want = append(want, "Skill|saasy:saasy-ticket")
	expect("an over-long line", want...)

	// A call whose ID is too long to be the vendor's is not remembered: it
	// is reported each time it is written, and the follower keeps nothing of
	// it. So is any call once the list of remembered ones is full.
	odd := toolUse(followSession, strings.Repeat("i", followIDMax+1), "Bash", `{"command":"pwd"}`)
	add(odd + odd)
	want = append(want, "Bash|pwd", "Bash|pwd")
	expect("an over-long ID", want...)
	if f.seen[strings.Repeat("i", followIDMax+1)] {
		t.Error("an over-long ID was kept")
	}
	kept := f.seen
	f.seen = map[string]bool{}
	for i := 0; i < followSeen; i++ {
		f.seen[strconv.Itoa(i)] = true
	}
	full := toolUse(followSession, "t-full", "Bash", `{"command":"date"}`)
	add(full + full)
	want = append(want, "Bash|date", "Bash|date")
	expect("a full list", want...)
	if len(f.seen) != followSeen {
		t.Errorf("the list of calls seen holds %d, over its bound of %d", len(f.seen), followSeen)
	}
	f.seen = kept

	// A stream started anew is read from its start.
	if err := os.WriteFile(f.path, []byte(toolUse(followSession, "t7", "Bash", `{"command":"ls"}`)), 0o600); err != nil {
		t.Fatal(err)
	}
	want = append(want, "Bash|ls")
	expect("a stream started anew", want...)
}

// A stream that has gained more than one look takes in is not caught up
// with: the follower goes on from its last part, so a look, the last one
// included, is bounded whatever the session printed.
func TestFollowSkipsABacklogItCannotCatchUpWith(t *testing.T) {
	path := filepath.Join(t.TempDir(), streamFile)
	var got []string
	f := &follower{path: path, session: followSession, seen: map[string]bool{}, emit: func(a runner.Action) {
		got = append(got, a.What)
	}}
	filler := `{"type":"user","session_id":"` + followSession + `","message":{"content":"` + strings.Repeat("x", 4000) + `"}}` + "\n"
	var stream strings.Builder
	stream.WriteString(toolUse(followSession, "t1", "Bash", `{"command":"early"}`))
	for stream.Len() < followLook+(1<<20) {
		stream.WriteString(filler)
	}
	// The part that is read begins inside a line, which is passed over.
	stream.WriteString(toolUse(followSession, "t2", "Bash", `{"command":"late"}`))
	if err := os.WriteFile(path, []byte(stream.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	f.read()
	if strings.Join(got, ",") != "late" {
		t.Errorf("after a backlog the follower reported %q, want the last call alone", got)
	}
	if f.offset != int64(stream.Len()) {
		t.Errorf("the follower stands at %d of %d", f.offset, stream.Len())
	}
	// From there it reads on as before.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(toolUse(followSession, "t3", "Bash", `{"command":"next"}`)); err != nil {
		t.Fatal(err)
	}
	f.read()
	if strings.Join(got, ",") != "late,next" {
		t.Errorf("after the skip: %q", got)
	}
}

// Follow reads until it is told to stop, and then once more: the session's
// last calls are written just before it ends.
func TestFollowLooksOnceMoreWhenItIsStopped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, streamFile), []byte(toolUse(followSession, "t1", "Bash", `{"command":"git status"}`)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var got []runner.Action
	(&Launcher{}).Follow(ctx, dir, followSession, func(a runner.Action) { got = append(got, a) })
	if len(got) != 1 || got[0].Tool != "Bash" || got[0].What != "git status" {
		t.Errorf("a stopped follower reports what the stream held: %+v", got)
	}
	// A launcher is a follower.
	var _ runner.Follower = &Launcher{}
}
