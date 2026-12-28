package hook

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// EnvTicket is set by the runner so the guard can check commit trailers.
const EnvTicket = "SAASY_TICKET"

// CodexFlag is the guard's flag for a run under Codex, which a Codex run's
// hooks.json names on the guard's command, with the run's ticket and its
// preset's file (policy.CodexGuardCommand).
const CodexFlag = policy.GuardCodexFlag

// RegisterCommands adds `hook guard`, `hook size-budget`, and `hook loaded`.
// The first two read the hook JSON from stdin and write the decision JSON
// to stdout, the guard under Codex its refusal on stderr; the third leaves
// a marker file.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	hook := &cobra.Command{
		Use:         "hook",
		Annotations: map[string]string{cli.KeepsOwnErrors: "a harness reads each hook's end"},
		Short:       "The hooks of a Builder's session; invoked by its harness, not by hand",
		Hidden:      true,
	}
	hook.AddCommand(
		guardCmd(out),
		sizeBudgetCmd(out),
		&cobra.Command{
			Use:   "loaded <marker>",
			Short: "SessionStart: leave the marker that proves the run's settings file was loaded",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return MarkLoaded(os.Stdin, args[0])
			},
		},
	)
	root.AddCommand(hook)
}

// guardCmd is `hook guard`. Under Claude Code a refusal is the JSON decision
// on stdout. Under Codex (--codex) it is exit 2 with saasy's reason on
// stderr, never empty: Codex runs the tool anyway on any other status, on an
// empty reason, on a timeout, a crash, or output it cannot read, so the
// guard's own failures are refused the same way, a flag or an argument it
// cannot read among them, and an allow is exit 0 with nothing said.
func guardCmd(out *cli.Output) *cobra.Command {
	var codex bool
	var ticket, preset, record string
	cmd := &cobra.Command{
		Use:   "guard",
		Short: "PreToolUse: refuse known-bad shapes with a reason",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return refusedAsCodex("saasy's guard takes no arguments, and was given " + strings.Join(args, " "))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if codex {
				run := CodexRun{Ticket: ticket}
				if run.Ticket == "" {
					run.Ticket = os.Getenv(EnvTicket)
				}
				if preset == "" {
					run.PresetErr = errors.New("its command line names no preset's file, " + policy.GuardPresetFlag)
				} else {
					run.Preset, run.PresetErr = policy.ReadGuardPreset(preset)
				}
				d, in := guardCodex(cmd.InOrStdin(), run)
				if d.Deny {
					if err := keepRefusal(record, in, d.Reason); err != nil {
						d.Reason += " (saasy's guard could not write this refusal in its own record: " + err.Error() + ")"
					}
					return refusedAsCodex(d.Reason)
				}
				return nil
			}
			d := guardDecision(cmd.InOrStdin(), os.Getenv(EnvTicket))
			if !d.Deny {
				return nil
			}
			return writeJSON(out.Stdout, map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            preToolUse,
					"permissionDecision":       "deny",
					"permissionDecisionReason": d.Reason,
				},
			})
		},
	}
	cmd.Flags().BoolVar(&codex, strings.TrimPrefix(CodexFlag, "--"), false, "judge a call of Codex's, refusing by exit 2 with the reason on stderr")
	cmd.Flags().StringVar(&ticket, strings.TrimPrefix(policy.GuardTicketFlag, "--"), "", "the run's ticket, for the commit trailer's check under Codex, whose hooks have no environment")
	cmd.Flags().StringVar(&preset, strings.TrimPrefix(policy.GuardPresetFlag, "--"), "", "the run's preset's file, whose allow rules are the run's commands under Codex")
	cmd.Flags().StringVar(&record, strings.TrimPrefix(policy.GuardRecordFlag, "--"), "", "the file the guard appends each refusal to under Codex, one JSON line, which the launcher reads into the run's denials")
	// Claude Code blocks on exit 2 as well, so a flag the guard cannot read
	// refuses the call under either harness.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return refusedAsCodex("saasy's guard could not read its own command line (" + err.Error() + "), so the call is refused; this is a fault in the run, not in the command")
	})
	return cmd
}

// refusedAsCodex is a refusal as Codex reads one: exit 2, the reason on
// stderr, which is never empty.
func refusedAsCodex(reason string) error {
	if strings.TrimSpace(reason) == "" {
		reason = "refused by saasy's guard"
	}
	return &cli.Exit{Code: 2, Text: reason}
}

// guardCodex is the guard under Codex from stdin to decision, refusing
// what it cannot read as guardDecision does, and a call of another event
// than the one it judges: its hooks run it on PreToolUse alone. It returns
// the call as it read it.
func guardCodex(r io.Reader, run CodexRun) (Decision, Input) {
	in, err := readInput(r)
	if err != nil {
		return Decision{Deny: true, Reason: "saasy's guard could not read this tool call (" + err.Error() + "), so it is refused; this is a fault in the run, not in the command"}, in
	}
	if in.HookEventName != preToolUse {
		return Decision{Deny: true, Reason: "saasy's guard judges a call before its tool runs (" + preToolUse + ") and was given the event " + printableName(in.HookEventName) + ", so it is refused; this is a fault in the run, not in the command"}, in
	}
	return run.Guard(in), in
}

// keepRefusal appends the refusal of the call in to the guard's own record
// under Codex at path, one JSON line (policy.GuardRefusal), opened through no
// link: a patch named by the paths its headers name, every other call by its
// command. A record the command line names none of is an error, as is any
// write that fails; the call stays refused either way.
func keepRefusal(path string, in Input, reason string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("its command line names no absolute file for it, %s", policy.GuardRecordFlag)
	}
	r := policy.GuardRefusal{Tool: cmp.Or(in.ToolName, "(no tool named)"), Reason: reason}
	command, _ := in.ToolInput["command"].(string)
	if files, err := patchFiles(command); in.ToolName == ToolApplyPatch && err == nil {
		for _, f := range files {
			r.Paths = append(r.Paths, f.path)
		}
	} else {
		r.Command = command
	}
	line, err := json.Marshal(r)
	full := r
	for cut := 2; err == nil && len(line) >= policy.GuardRefusalMax; cut *= 2 {
		r.Command, r.Reason, r.Paths = clipText(full.Command, len(full.Command)/cut), clipText(full.Reason, len(full.Reason)/cut), full.Paths[:len(full.Paths)/cut]
		line, err = json.Marshal(r)
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// clipText is s cut to at most n bytes at a rune's start, marked as cut.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// preToolUse is the hook event the guard is run on.
const preToolUse = "PreToolUse"

// maxBudgets bounds the budgets file the hook reads.
const maxBudgets = 1 << 20

// sizeBudgetCmd is `hook size-budget`: the PostToolUse hook that warns when
// a blueprint is over its tier budget. The budgets are the run's copy, named
// with --budgets by the command the launcher generates, so that a project's
// own budgets reach its Builders' sessions; with none named, the ones saasy
// carries.
func sizeBudgetCmd(out *cli.Output) *cobra.Command {
	var budgetsPath string
	cmd := &cobra.Command{
		Use:   "size-budget",
		Short: "PostToolUse: warn when a blueprint is over its tier budget",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := readInput(cmd.InOrStdin())
			if err != nil {
				return err
			}
			paths := editedPaths(in)
			if len(paths) == 0 {
				return nil
			}
			budgets, err := budgetsFor(budgetsPath)
			if err != nil {
				return err
			}
			var warnings []string
			for _, p := range paths {
				warning, err := SizeCheckFile(budgets, in.CWD, p)
				if err != nil {
					return err
				}
				if warning != "" {
					warnings = append(warnings, warning)
				}
			}
			if len(warnings) == 0 {
				return nil
			}
			warning := strings.Join(warnings, "\n")
			return writeJSON(out.Stdout, map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "PostToolUse",
					"additionalContext": warning,
				},
			})
		},
	}
	cmd.Flags().StringVar(&budgetsPath, strings.TrimPrefix(policy.SizeBudgetFlag, "--"), "", "the run's budgets.toml, written by the launcher; without it, the budgets saasy carries")
	return cmd
}

// editedPaths are the files an edit left written, which the size budget
// measures: a Claude Code edit's file_path; a Codex patch's added, updated,
// and moved-to files, never a deleted one. A patch that cannot be read names
// none: the guard refused it before it ran.
func editedPaths(in Input) []string {
	if in.ToolName == ToolApplyPatch {
		patch, _ := in.ToolInput["command"].(string)
		files, err := patchFiles(patch)
		if err != nil {
			return nil
		}
		var out []string
		for _, f := range files {
			if f.kind != patchDelete {
				out = append(out, f.path)
			}
		}
		return out
	}
	if p, _ := in.ToolInput["file_path"].(string); p != "" {
		return []string{p}
	}
	return nil
}

// budgetsFor reads the budgets the hook judges by: the file at path, a plain
// file at an absolute path, or saasy's own when path is "".
func budgetsFor(path string) (templates.Budgets, error) {
	if path == "" {
		return LoadBudgets(templates.Set{})
	}
	if !filepath.IsAbs(path) {
		return templates.Budgets{}, fmt.Errorf("hook size-budget: %s %q must be an absolute path", policy.SizeBudgetFlag, path)
	}
	raw, err := safefs.Read(path, maxBudgets)
	if err != nil {
		return templates.Budgets{}, fmt.Errorf("hook size-budget: the run's budgets: %w", err)
	}
	return templates.ParseBudgets(raw)
}

// MarkLoaded writes the marker a run's generated settings name in their
// session-start hook. The vendor skips a settings file it rejects without
// saying so, and then runs none of the file's hooks: the marker existing is
// the launcher's proof that the file, and with it the run's whole policy, was
// loaded. The marker holds the session ID the vendor handed the hook; the
// launcher takes a marker as a session's own only when it holds that
// session's ID.
func MarkLoaded(stdin io.Reader, marker string) error {
	if !filepath.IsAbs(marker) {
		return fmt.Errorf("hook loaded: marker %q must be an absolute path", marker)
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20)); err == nil {
		_ = json.Unmarshal(raw, &in)
	}
	// Never through a link: the marker is the one file in the run directory
	// a session may write, and the launcher reads it back.
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("hook loaded: %w", err)
	}
	defer f.Close()
	_, err = f.WriteString(in.SessionID + "\n")
	return err
}

// guardDecision is the guard hook from stdin to decision. The vendor
// treats a hook that exits with an ordinary error as "no objection", so a
// guard that cannot read its input refuses the call: the failure is a deny
// decision, never an error exit.
func guardDecision(r io.Reader, ticket string) Decision {
	in, err := readInput(r)
	if err != nil {
		return Decision{Deny: true, Reason: "the saasy guard could not read this tool call (" + err.Error() + "), so it is refused; this is a fault in the run, not in the command"}
	}
	return Guard(in, ticket)
}

// maxInput bounds the hook JSON a hook reads: a call's whole input, a file
// written whole or a patch among them.
const maxInput = 16 << 20

func readInput(r io.Reader) (Input, error) {
	var in Input
	raw, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return in, err
	}
	if len(raw) > maxInput {
		return in, fmt.Errorf("hook: the hook JSON on stdin is over the %d bytes a hook reads", maxInput)
	}
	if len(raw) == 0 {
		return in, fmt.Errorf("hook: no JSON on stdin")
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, fmt.Errorf("hook: stdin is not hook JSON: %w", err)
	}
	return in, nil
}

// writeJSON indents for the human who pipes a call through by hand; Claude
// Code parses either form.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
