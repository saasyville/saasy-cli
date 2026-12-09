package bridge

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// runBridge runs `saasy bridge <args>` with stdin, as a Codex session runs
// it, and returns what it printed and the status saasy exits with.
func runBridge(t *testing.T, stdin string, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	var out, errOut bytes.Buffer
	o := &cli.Output{Stdout: &out, Stderr: &errOut}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&o.JSON, "json", false, "")
	RegisterCommands(root, o)
	root.SetArgs(append([]string{CallCommand}, args...))
	root.SetIn(strings.NewReader(stdin))
	if err := root.Execute(); err != nil {
		status = cli.Fail(o, err)
	}
	return out.String(), errOut.String(), status
}

// answerNext stands in for the broker outside the session: it answers the
// next call written to folders, verified with token, by answer, and hands
// the call over; a call that does not verify is refused as the broker
// refuses one.
func answerNext(t *testing.T, folders Folders, token string, answer func(Call) Answer) <-chan Call {
	got := make(chan Call, 1)
	go func() {
		defer close(got)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			entries, _ := os.ReadDir(folders.Calls)
			for _, e := range entries {
				id := idOf(e.Name())
				if id == "" || fileExists(filepath.Join(folders.Answers, e.Name())) {
					continue
				}
				c, err := readCall(filepath.Join(folders.Calls, e.Name()), id)
				if err != nil {
					t.Errorf("the command's call file: %v", err)
					return
				}
				a := Answer{ID: id, Error: "the call's signature does not verify with the run's token"}
				if c.Verify(token) {
					a = answer(c)
				}
				_ = folders.WriteAnswer(a)
				got <- c
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return got
}

// `saasy bridge <call>` takes the arguments as one JSON object on stdin,
// signs the call as the proxy does with the run token it reads from
// bridge-token beside the bridge folder on every call, never from the
// environment, writes it to calls/, and prints the answer's JSON: exit 0 on
// an answer, 1 on the tool's refusal, 2 on a call it could not make, saasy's
// reason on stderr. --list prints the table. A branch holding the run's
// bridge token failing the scan is run's
// TestAFailedRunRecordsItsStageAndReason, its row "the run's own bridge token
// in a commit".
func TestTheBridgeIsACommand(t *testing.T) {
	runDir := t.TempDir()
	folders, err := Prepare(runDir)
	if err != nil {
		t.Fatal(err)
	}
	// Written where the one function of the token file's place says, as the
	// launcher writes it; the command reads it there.
	tokenFile := policy.BridgeTokenPath(runDir)
	if tokenFile != runDir+"/bridge-token" {
		t.Errorf("the token file's place is %s", tokenFile)
	}
	writeToken := func(token string) {
		t.Helper()
		_ = os.Remove(tokenFile)
		// As the launcher writes it: readable, and closed to the session's
		// writes by the boundary.
		if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	writeToken(testToken)
	t.Setenv(policy.BridgeDirEnv, folders.Dir)
	// The token in the environment is never taken.
	t.Setenv(policy.BridgeTokenEnv, "a-token-in-the-environment-0123456789")
	was := AnswerTimeout
	AnswerTimeout = time.Second
	t.Cleanup(func() { AnswerTimeout = was })

	// An answer: exit 0, its JSON on stdout.
	calls := answerNext(t, folders, testToken, func(c Call) Answer {
		return Answer{ID: c.ID, Result: json.RawMessage(`{"id":"ex-3f9a1c2","title":"t"}`)}
	})
	stdout, stderr, status := runBridge(t, `{"id": "ex-3f9a1c2"}`+"\n", ToolTicketGet)
	c := <-calls
	if status != 0 || stderr != "" || stdout != "{\n  \"id\": \"ex-3f9a1c2\",\n  \"title\": \"t\"\n}\n" {
		t.Errorf("an answered call: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if c.Tool != ToolTicketGet || string(c.Args) != `{"id": "ex-3f9a1c2"}` || !c.Verify(testToken) {
		t.Errorf("the call written: %+v", c)
	}
	// No input is {}.
	calls = answerNext(t, folders, testToken, func(c Call) Answer { return Answer{ID: c.ID, Result: json.RawMessage(`[]`)} })
	if stdout, _, status := runBridge(t, "", ToolNoteListUnacked); status != 0 || stdout != "[]\n" {
		t.Errorf("a call with no input: status %d, %q", status, stdout)
	}
	if c := <-calls; string(c.Args) != "{}" {
		t.Errorf("no input is not {}: %q", c.Args)
	}
	// The tool's refusal: exit 1, its text on stderr.
	calls = answerNext(t, folders, testToken, func(c Call) Answer {
		return Answer{ID: c.ID, Error: "web's ticket; a Builder may comment on only tickets addressed to it"}
	})
	stdout, stderr, status = runBridge(t, `{"id":"sv-1","text":"x"}`, ToolTicketComment)
	<-calls
	if status != 1 || stdout != "" || strings.TrimSpace(stderr) != "web's ticket; a Builder may comment on only tickets addressed to it" {
		t.Errorf("a refused call: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	// The token is read on every call: a new one in the file signs the next.
	writeToken("a-second-token-for-the-same-run-0123456789")
	calls = answerNext(t, folders, "a-second-token-for-the-same-run-0123456789", func(c Call) Answer { return Answer{ID: c.ID, Result: json.RawMessage(`{}`)} })
	if _, stderr, status := runBridge(t, `{"id":"sv-1"}`, ToolTicketGet); status != 0 {
		t.Errorf("the token read again: status %d, %q", status, stderr)
	}
	<-calls

	// What the call could not be made with: exit 2, saasy's reason.
	notMade := func(name, stdin, want string, args ...string) {
		t.Helper()
		if len(args) == 0 {
			args = []string{ToolTicketGet}
		}
		stdout, stderr, status := runBridge(t, stdin, args...)
		if status != 2 || stdout != "" || !strings.HasPrefix(stderr, "saasy bridge: ") || !strings.Contains(stderr, want) {
			t.Errorf("%s: status %d, stdout %q, stderr %q; want 2 and %q", name, status, stdout, stderr, want)
		}
	}
	if err := os.Remove(tokenFile); err != nil {
		t.Fatal(err)
	}
	notMade("no token file, a token in the environment", `{"id":"sv-1"}`, "the run's token cannot be read from "+tokenFile)
	other := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(other, []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, tokenFile); err != nil {
		t.Fatal(err)
	}
	notMade("a token file that is a link", `{"id":"sv-1"}`, "never a link")
	writeToken("")
	notMade("an empty token file", `{"id":"sv-1"}`, "does not hold one token")
	writeToken(testToken)
	notMade("no answer in time", `{"id":"sv-1"}`, "no answer to call")
	notMade("arguments that are not an object", `["sv-1"]`, "not one JSON object")
	notMade("two objects", `{"id":"a"} {"id":"b"}`, "more than one JSON object")
	notMade("a call the bridge has not", `{}`, `"ticket_delete" is no call of the bridge`, "ticket_delete")
	if _, stderr, status := runBridge(t, ``); status != 2 || !strings.Contains(stderr, "give one call") {
		t.Errorf("no call: status %d, %q", status, stderr)
	}
	if err := os.Chmod(folders.Calls, 0o500); err != nil {
		t.Fatal(err)
	}
	notMade("a write that failed", `{"id":"sv-1"}`, "writing the call")
	if err := os.Chmod(folders.Calls, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(policy.BridgeDirEnv, "")
	notMade("no bridge folder named", `{"id":"sv-1"}`, policy.BridgeDirEnv+" is not set")
	t.Setenv(policy.BridgeDirEnv, runDir)
	notMade("a folder that is not the bridge's", `{"id":"sv-1"}`, "must name the run's bridge folder")
	t.Setenv(policy.BridgeDirEnv, filepath.Join(t.TempDir(), Dir))
	notMade("a bridge folder with no calls folder", `{"id":"sv-1"}`, "holds no calls folder")

	// --list prints the table for the model to read, and as JSON with --json.
	stdout, _, status = runBridge(t, "", "--list")
	if status != 0 {
		t.Fatalf("--list: status %d", status)
	}
	for _, tool := range Tools {
		if !strings.Contains(stdout, tool.Name+"\n  "+tool.Description+"\n") {
			t.Errorf("--list does not print %s", tool.Name)
		}
	}
	for _, want := range []string{"  id (string, required) the ticket ID or a unique prefix of it\n", "  reason (string: blocked-by-policy, needs-dependency, cannot-complete, spec-question, required)\n", "  statement (string)\n", "  items (array, required) ", "  urgent (boolean)\n", "  no arguments\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("--list does not say %q:\n%s", want, stdout)
		}
	}
	stdout, _, _ = runBridge(t, "", "--list", "--json")
	var listed []Tool
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil || len(listed) != len(Tools) || listed[0].Name != Tools[0].Name {
		t.Errorf("--list --json: %v\n%s", err, stdout)
	}
}

// The command's own refusals: `saasy bridge` exits 2 at once, its reason on
// standard error and no call written, on a closed bridge, on arguments over
// the call's 262,144 bytes, and on arguments that are not UTF-8.
func TestTheBridgeCommandRefusesAtOnce(t *testing.T) {
	runDir := t.TempDir()
	folders, err := Prepare(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy.BridgeTokenPath(runDir), []byte(testToken+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Setenv(policy.BridgeDirEnv, folders.Dir)
	was := AnswerTimeout
	AnswerTimeout = 20 * time.Second
	t.Cleanup(func() { AnswerTimeout = was })
	refused := func(name, stdin, want string) {
		t.Helper()
		began := time.Now()
		stdout, stderr, status := runBridge(t, stdin, ToolTicketComment)
		if took := time.Since(began); status != 2 || stdout != "" || !strings.HasPrefix(stderr, "saasy bridge: ") || !strings.Contains(stderr, want) || took > 10*time.Second {
			t.Errorf("%s: status %d after %s, stdout %q, stderr %q; want 2 at once and %q", name, status, took, stdout, clip(stderr, 200), want)
		}
		if entries, _ := os.ReadDir(folders.Calls); len(entries) != 0 {
			t.Errorf("%s: a call was written", name)
		}
	}
	refused("arguments over the bound", `{"id":"sv-1","text":"`+strings.Repeat("a", 262144)+`"}`, "the call's arguments are over the 262144 bytes a call may be")
	refused("arguments that are not UTF-8", "{\"id\":\"sv-1\",\"text\":\"\xff\xfe\"}", "not valid UTF-8")
	if err := os.WriteFile(filepath.Join(folders.Dir, TrippedFile), []byte(trippedText), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a closed bridge", `{"id":"sv-1","text":"x"}`, "the bridge is closed for this run")
}

// The call table as written: the calls in their order, and each call's
// arguments, the required ones marked, in `saasy bridge --list`'s text, in
// its JSON, and in the MCP server's tools/list.
func TestTheCallTableIsAsWritten(t *testing.T) {
	// Each call and its arguments as --list prints them: the required, marked
	// with *, first, then the rest by name.
	want := []string{
		"ticket_get id*",
		"ticket_search text*",
		"ticket_list_ready",
		"note_list_unacked",
		"ticket_create type* to* title* body depends_on priority urgent",
		"note_send to* title* body urgent",
		"ticket_comment id* text*",
		"note_ack id*",
		"ticket_update status* reason* detail diff_estimate diff_limit_needed statement",
		"ticket_level level*",
		"ticket_statements items*",
		"request_access command* denial* purpose* rule*",
	}
	stdout, _, status := runBridge(t, "", "--list")
	if status != 0 {
		t.Fatalf("--list: status %d", status)
	}
	var printed []string
	for _, block := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n\n") {
		lines := strings.Split(block, "\n")
		row := lines[0]
		for _, line := range lines[2:] {
			if line == "  no arguments" {
				continue
			}
			name, kind, _ := strings.Cut(strings.TrimPrefix(line, "  "), " (")
			kind, _, _ = strings.Cut(kind, ")")
			if strings.HasSuffix(kind, ", required") {
				name += "*"
			}
			row += " " + name
		}
		printed = append(printed, row)
	}
	if !slices.Equal(printed, want) {
		t.Errorf("--list prints\n%s\nwant\n%s", strings.Join(printed, "\n"), strings.Join(want, "\n"))
	}

	// The schemas: the arguments as a set, the required ones in the order
	// above.
	schemas := func(from string, tools []Tool) {
		t.Helper()
		if len(tools) != len(want) {
			t.Fatalf("%s lists %d calls", from, len(tools))
		}
		for i, tool := range tools {
			var s struct {
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			}
			if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
				t.Fatalf("%s: %s's schema: %v", from, tool.Name, err)
			}
			fields := strings.Fields(want[i])
			var all, required []string
			for _, f := range fields[1:] {
				all = append(all, strings.TrimSuffix(f, "*"))
				if strings.HasSuffix(f, "*") {
					required = append(required, strings.TrimSuffix(f, "*"))
				}
			}
			names := slices.Sorted(maps.Keys(s.Properties))
			slices.Sort(all)
			if tool.Name != fields[0] || !slices.Equal(names, all) || !slices.Equal(s.Required, required) {
				t.Errorf("%s: call %d is %s taking %v, %v required; want %q", from, i+1, tool.Name, names, s.Required, want[i])
			}
		}
	}
	stdout, _, _ = runBridge(t, "", "--list", "--json")
	var listed []Tool
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		t.Fatalf("--list --json: %v", err)
	}
	schemas("--list --json", listed)
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := startProxy(t, &Proxy{Folders: folders, Token: testToken})
	raw, _ := json.Marshal(resultOf(t, c.call("tools/list", ""))["tools"])
	var served []Tool
	if err := json.Unmarshal(raw, &served); err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	schemas("tools/list", served)
}
