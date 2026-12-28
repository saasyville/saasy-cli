package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// CallCommand is the bridge as a command: `saasy bridge <tool>`, the form a
// Codex Builder calls it in, where the MCP form is the Claude runner's.
const CallCommand = "bridge"

// maxToken bounds the token file: the run token is 64 hex characters.
const maxToken = 4 << 10

// The command's ends but an answer, which is 0: the tool's own refusal, and a
// call it could not make.
const (
	exitRefused = 1
	exitNotMade = 2
)

// notMade is a call the command could not make, exit 2 with saasy's reason.
func notMade(format string, args ...any) error {
	return &cli.Exit{Code: exitNotMade, Text: "saasy bridge: " + fmt.Sprintf(format, args...)}
}

func newCallCmd(out *cli.Output) *cobra.Command {
	var list bool
	cmd := &cobra.Command{
		Use:         CallCommand + " <call>",
		Annotations: map[string]string{cli.KeepsOwnErrors: "its three ends, which a session reads"},
		Short:       "Make a call of the run's bridge from a Builder's session, or list them with --list",
		Long: `Make one call of the run's bridge, the way a Builder's session under Codex
reaches its tickets: the call's arguments are one JSON object on standard
input (no input is {}), and the answer is printed as JSON on standard output.
--list prints every call and its arguments.

It finds the bridge folder by ` + policy.BridgeDirEnv + `, which the run sets, and
the run's token in the file ` + policy.BridgeTokenFile + ` beside it in the run directory, read
on every call and never from the environment. The call is signed with the
token and written to the bridge's calls folder, and the broker outside the
session answers it.

It exits 0 with the answer, 1 when the call was refused (the reason on
standard error), and 2 when the call could not be made: no bridge folder, no
token, a write that failed, or no answer in time.`,
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case list && len(args) > 0:
				return notMade("--list takes no call")
			case !list && len(args) != 1:
				return notMade("give one call, as `saasy bridge <call>` with its arguments as JSON on standard input, or --list to see them")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if list {
				return out.Emit(Tools, func(w io.Writer) { printTools(w, out.Color) })
			}
			return callFromCommand(cmd.InOrStdin(), out, args[0], AnswerTimeout)
		},
	}
	cmd.Flags().BoolVar(&list, "list", false, "print every call of the bridge and its arguments")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return notMade("%v", err) })
	return cmd
}

// callFromCommand makes the call tool with the arguments read from in, and
// says its answer through out: what Proxy.call does for the MCP form, ended
// as a command's status.
func callFromCommand(in io.Reader, out *cli.Output, tool string, timeout time.Duration) error {
	dir := os.Getenv(policy.BridgeDirEnv)
	if !filepath.IsAbs(dir) {
		return notMade("%s is not set to the run's bridge folder, an absolute path; the call is made from a Builder's session, which the run sets it in", policy.BridgeDirEnv)
	}
	runDir := filepath.Dir(filepath.Clean(dir))
	f := FoldersIn(runDir)
	if f.Dir != filepath.Clean(dir) {
		return notMade("%s must name the run's %s folder, and names %s", policy.BridgeDirEnv, Dir, cli.WrittenOut(dir))
	}
	if info, err := os.Stat(f.Calls); err != nil || !info.IsDir() {
		return notMade("the run's bridge folder %s holds no %s folder to write the call into", cli.WrittenOut(f.Dir), Calls)
	}
	if _, ok := ToolNamed(tool); !ok {
		names := make([]string, len(Tools))
		for i, t := range Tools {
			names[i] = t.Name
		}
		return notMade("%q is no call of the bridge; its calls are %s (`saasy bridge --list` prints each with its arguments)", tool, strings.Join(names, ", "))
	}
	args, err := readArgs(in)
	if err != nil {
		return notMade("%v", err)
	}
	token, err := readToken(policy.BridgeTokenPath(runDir))
	if err != nil {
		return notMade("%v", err)
	}
	if f.Tripped() {
		return notMade("%s", trippedText)
	}
	c := Call{ID: NewCallID(), Tool: tool, Args: args}
	c.Sign(token)
	if err := f.WriteCall(c); err != nil {
		return notMade("writing the call: %v", err)
	}
	a, err := f.WaitAnswer(c.ID, timeout)
	if err != nil {
		return notMade("%v", err)
	}
	if a.Error != "" {
		return &cli.Exit{Code: exitRefused, Text: a.Error}
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, a.Result, "", "  "); err != nil {
		pretty.Reset()
		pretty.Write(a.Result)
	}
	pretty.WriteByte('\n')
	_, err = out.Stdout.Write(pretty.Bytes())
	return err
}

// readArgs reads the call's arguments from in: one JSON object, at most
// MaxCall bytes, and {} where there is none. A terminal is read as none: a
// call made by hand with nothing piped in would wait on it.
func readArgs(in io.Reader) (json.RawMessage, error) {
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			return json.RawMessage("{}"), nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(in, MaxCall+1))
	if err != nil {
		return nil, fmt.Errorf("reading the call's arguments from standard input: %w", err)
	}
	if len(raw) > MaxCall {
		return nil, fmt.Errorf("the call's arguments are over the %d bytes a call may be; shorten them", MaxCall)
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, errors.New("the call's arguments on standard input are not one JSON object, such as {\"id\": \"ex-1234abc\"}")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("the call's arguments on standard input are more than one JSON object: give the call's arguments as one")
	}
	return json.RawMessage(raw), nil
}

// readToken reads the run token from its file, on every call: a plain file at
// path, never through a link, of at most maxToken bytes, holding the token
// alone. The token is never read from the environment: every command a Codex
// session runs inherits the environment, and a token there would reach that
// command's output, its logs, and what it commits by accident. The MCP proxy's
// own process, which runs no command, is handed it in its own environment
// (cmd.go).
func readToken(path string) (string, error) {
	raw, err := safefs.Read(path, maxToken)
	if err != nil {
		return "", fmt.Errorf("the run's token cannot be read from %s, a plain file in the run directory, never a link, which the run writes: %v", cli.WrittenOut(path), err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || strings.ContainsAny(token, " \t\r\n\x00") {
		return "", fmt.Errorf("the run's token file %s does not hold one token", cli.WrittenOut(path))
	}
	return token, nil
}

// printTools prints the tool table for the model to read: each call, what
// it does, and its arguments, the required ones marked.
func printTools(w io.Writer, c cli.Palette) {
	for i, t := range Tools {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s\n  %s\n", c.Bold(t.Name), t.Description)
		var s struct {
			Properties map[string]struct {
				Type        string   `json:"type"`
				Description string   `json:"description"`
				Enum        []string `json:"enum"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		_ = json.Unmarshal(t.InputSchema, &s)
		names := make([]string, 0, len(s.Properties))
		for name := range s.Properties {
			names = append(names, name)
		}
		// The required first, in the table's order, then the rest by name.
		ordered := append([]string{}, s.Required...)
		sort.Strings(names)
		for _, name := range names {
			if !slices.Contains(s.Required, name) {
				ordered = append(ordered, name)
			}
		}
		if len(ordered) == 0 {
			fmt.Fprintf(w, "  %s\n", c.Dim("no arguments"))
		}
		for _, name := range ordered {
			p := s.Properties[name]
			kind := p.Type
			if len(p.Enum) > 0 {
				kind += ": " + strings.Join(p.Enum, ", ")
			}
			if slices.Contains(s.Required, name) {
				kind += ", required"
			}
			line := fmt.Sprintf("  %s (%s)", name, kind)
			if p.Description != "" {
				line += " " + p.Description
			}
			fmt.Fprintln(w, line)
		}
	}
}
