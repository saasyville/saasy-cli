package pin

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
)

// status is what `saasy pin` reports.
type status struct {
	// Pinned is the pin in the config, nil when there is none; Problem is why
	// a run would be refused with it, "" when every pinned file is what it
	// was.
	Pinned  *config.Pin `json:"pinned"`
	Problem string      `json:"problem,omitempty"`
	// Untested is true when the pin names a vendor CLI other than the version
	// this saasy was tested with (TestedClaude), which is TestedClaude.
	Untested     bool   `json:"untested,omitempty"`
	TestedClaude string `json:"tested_claude"`
	// CodexUntested is the same for a Codex newer than TestedCodex;
	// CodexRefused why no Codex Builder's run starts on one older, and its
	// mend (OlderCodexNotice), "" for any other.
	CodexUntested bool   `json:"codex_untested,omitempty"`
	CodexRefused  string `json:"codex_refused,omitempty"`
	TestedCodex   string `json:"tested_codex"`
	// Installed is what is on this machine now, and NotFound why it could not
	// be told; CodexLeftOut why the codex on the PATH is left out of it (Look).
	Installed    *config.Pin `json:"installed,omitempty"`
	NotFound     string      `json:"not_found,omitempty"`
	CodexLeftOut string      `json:"codex_left_out,omitempty"`
}

// setResult is what `saasy pin set --json` says: the pin written, and why
// Codex was left out of it.
type setResult struct {
	config.Pin
	CodexLeftOut string `json:"codex_left_out,omitempty"`
}

// RegisterCommands adds `pin` and `pin set`.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	cmd := &cobra.Command{
		Use:   "pin",
		Short: "Show the tools a Builder run is pinned to, and what is installed now",
		Long: `Show the pin: the vendor CLI, the sandbox runtime, and the interpreter the
runtime runs under, each as one file with its version and the hash of what it
held when the pin was set. A Builder run starts these files and no others, and
is refused before it claims a ticket when one of them is gone or has changed.

Beside the pin it shows what is installed on this machine now, which is what
` + "`saasy pin set`" + ` would pin. It changes nothing. A vendor CLI other than the
version this saasy was tested with is "untested by saasy", and so is a newer
Codex; a pinned Codex older than that version is shown as refused, with how
to move the pin.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, cfg, err := load()
			if err != nil {
				return err
			}
			st := status{Pinned: cfg.Pin, TestedClaude: TestedClaude, TestedCodex: TestedCodex}
			if cfg.Pin != nil {
				if err := Verify(paths, *cfg.Pin); err != nil {
					st.Problem = err.Error()
				}
				st.Untested, st.CodexUntested = Untested(*cfg.Pin), UntestedCodex(*cfg.Pin)
				if OlderCodex(*cfg.Pin) {
					st.CodexRefused = OlderCodexNotice(*cfg.Pin)
				}
			}
			if installed, leftOut, err := finder.Look(cmd.Context()); err != nil {
				st.NotFound = err.Error()
			} else {
				st.Installed, st.CodexLeftOut = &installed, leftOut
			}
			return out.Emit(st, func(w io.Writer) { printStatus(w, out.Color, st) })
		},
	}
	var untested bool
	var project string
	set := &cobra.Command{
		Use:   "set",
		Short: "Pin Builder runs to the tools installed on this machine now",
		Long: `Pin what is installed now: the vendor CLI that ` + "`claude`" + ` on the PATH leads to,
the sandbox runtime that ` + "`srt`" + ` leads to, and the ` + "`node`" + ` on the PATH. The vendor
CLI is copied into saasy's own tools folder and pinned there, because the
vendor's updater deletes old versions from its own folder; the other two are
pinned where they are. The pin is written to the config.

The vendor CLI must be the version this saasy was tested with, the one its
release passed the real-CLI set on (` + TestedClaude + `), and is refused
otherwise. With --untested another version is pinned, once the Architect's
settings, as the project's charter renders them on this machine (--project
where more than one is registered), are proven to load whole under it: from
then ` + "`saasy pin`" + ` says "untested by saasy", and ` + "`saasy architect`" + ` warns it at
each start, until the tested version is pinned again.

Where ` + "`codex`" + ` is on the PATH, Codex is pinned too: resolved to its real file,
the bin/codex of the cask's package, asked its version, and its whole package
(the folder above bin/, holding codex-package.json and code mode's host)
copied into saasy's tools folder, tools/codex/<version>/package/, with one
digest over every file in it. A codex that is not the bin/codex of a package
holding its manifest and bin/codex-code-mode-host (npm's, a binary copied
alone) is left out, the rest pinned, and said: no Codex Builder's run starts
until the cask's Codex is pinned. A run starts the copy's bin/codex.
It must be the version this saasy was tested with (` + TestedCodex + `), or a
newer one with --untested, which makes no proof for Codex; ` + "`saasy pin`" + ` then
says "untested by saasy" for it. An older Codex, or one whose version is not
three dotted numbers or cannot be read (it prints another line, fails, or
does not answer within 10 seconds), is left out with or without --untested,
the rest pinned, and said: this saasy is tested on Codex ` + TestedCodex + `, and a run's config
names keys an older one may not know, which its app server refuses under
--strict-config. A machine without Codex pins the rest.

The launcher rests on vendor behaviour that a release can change, and the
real-CLI tests (SAASY_RUNNER_TEST=1 make test-integration, in saasy's source)
are what find out before a Builder does: a release of saasy names the version
they passed on. --untested skips them, and checks only that the Architect's
settings load; run them on what is installed before moving the pin with it.
Run them once more with SAASY_RUNNER_PINNED=1 after setting the pin, which
runs them on the pinned files themselves.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, cfg, err := load()
			if err != nil {
				return err
			}
			if err := config.Writable(paths); err != nil {
				return err
			}
			installed, leftOut, err := finder.Look(cmd.Context())
			if err != nil {
				return err
			}
			if Untested(installed) && !untested {
				return fmt.Errorf("the vendor CLI installed is version %s, and this saasy was tested with %s, the version its release passed the real-CLI set on: install %s and pin it, or pin %s with `saasy pin set --untested`, which first proves the Architect's settings load under it. Nothing was pinned", installed.Claude.Version, TestedClaude, TestedClaude, installed.Claude.Version)
			}
			if UntestedCodex(installed) && !untested {
				return fmt.Errorf("Codex installed is version %s, and this saasy was tested with %s: install %s and pin it, or pin %s with `saasy pin set --untested`. Nothing was pinned", installed.Codex.Version, TestedCodex, TestedCodex, installed.Codex.Version)
			}
			// A copy that is there and holds what was hashed is kept, never
			// replaced: a session may be running it (Set).
			pinned, err := Set(paths, installed)
			if err != nil {
				return err
			}
			// Checked the way a run checks it, before it is written down.
			if err := verify(paths, pinned); err != nil {
				return err
			}
			// The proof is the vendor CLI's: an untested Codex alone makes none.
			if untested && (Untested(pinned) || !UntestedCodex(pinned)) {
				if err := proveUnder(cmd.Context(), paths, cfg, project, pinned); err != nil {
					return fmt.Errorf("version %s is not pinned: %w. The config is as it was; the copy at %s stays, unused", pinned.Claude.Version, err, pinned.Claude.Path)
				}
			}
			newCodex := codexMoved(cfg.Pin, pinned)
			cfg.Pin = &pinned
			if err := config.Save(paths, cfg); err != nil {
				return err
			}
			return out.Emit(setResult{Pin: pinned, CodexLeftOut: leftOut}, func(w io.Writer) {
				fmt.Fprintf(w, "%s Builder runs to:\n", out.Color.Green("pinned"))
				printPin(w, out.Color, pinned)
				if Untested(pinned) {
					fmt.Fprintf(w, "%s\n", out.Color.Yellow(UntestedNotice(pinned)))
				}
				if UntestedCodex(pinned) {
					fmt.Fprintf(w, "%s\n", out.Color.Yellow(UntestedCodexNotice(pinned)))
				}
				if newCodex {
					fmt.Fprintf(w, "Codex %s was not pinned before: a running `saasy serve` takes the tickets it held for want of it once it is restarted.\n", pinned.Codex.Version)
				}
				switch {
				case leftOut != "":
					fmt.Fprintf(w, "%s Codex is left out of the pin, and no Codex Builder's run starts on this machine until it is pinned: %s\n", out.Color.Yellow("not pinned:"), leftOut)
				case pinned.Codex == nil:
					fmt.Fprintf(w, "Codex is not on the PATH, so it is not pinned: a machine with no Codex Builder needs none, and one with one installs Codex %s, then runs `saasy pin set` again.\n", TestedCodex)
				}
				fmt.Fprintf(w, "Copies of earlier vendor CLI and Codex versions stay in %s until you remove them.\n", paths.Tools())
			})
		},
	}
	set.Flags().BoolVar(&untested, "untested", false, "pin a vendor CLI version this saasy was not tested with, once the Architect's settings are proven to load under it")
	set.Flags().StringVar(&project, "project", "", "the project whose charter's settings --untested proves (optional when only one project is registered)")
	cmd.AddCommand(set)
	root.AddCommand(cmd)
}

// finder looks the tools up for both commands; a test replaces it.
var finder = Finder{}

// verify is `pin set`'s check of the pin it is about to write (Verify); a test
// stands in for it with a check that fails.
var verify = Verify

// proveUnder makes the Architect's proof against the vendor CLI just copied
// into saasy's tools folder, the file the pin would name, with the project's
// charter rendered for this machine: the charter opened as every command that
// needs it opens it, and its workspace settings rendered.
func proveUnder(ctx context.Context, paths config.Paths, cfg *config.Config, project string, pinned config.Pin) error {
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return fmt.Errorf("the proof takes a project's charter: %w", err)
	}
	ch, err := charter.At(paths, name, proj).Open(ctx)
	if err != nil {
		return err
	}
	settings, err := ch.Settings(ctx)
	if err != nil {
		return err
	}
	return claudecode.ProveLoad(ctx, pinned.Claude.Path, "", settings)
}

func load() (config.Paths, *config.Config, error) {
	root, err := config.Root()
	if err != nil {
		return config.Paths{}, nil, err
	}
	paths := config.Paths{Root: root}
	cfg, err := config.Read(paths)
	return paths, cfg, err
}

func printPin(w io.Writer, c cli.Palette, p config.Pin) {
	rows := []struct {
		name string
		tool config.PinnedTool
	}{{"vendor CLI", p.Claude}, {"sandbox runtime", p.Runtime}, {"node", p.Node}}
	if p.Codex != nil {
		rows = append(rows, struct {
			name string
			tool config.PinnedTool
		}{"codex", *p.Codex})
	}
	for _, row := range rows {
		fmt.Fprintf(w, "  %s %s  %s\n", c.Dim(fmt.Sprintf("%-16s", row.name)), c.Bold(row.tool.Version), row.tool.Path)
	}
}

// codexMoved reports whether pinned holds a Codex that before, the pin it
// replaces (nil for none), did not hold at that version: the daemon, which
// holds a Codex Builder's ticket that its pin refused, takes it only once it
// starts again on the new one.
func codexMoved(before *config.Pin, pinned config.Pin) bool {
	return pinned.Codex != nil && (before == nil || before.Codex == nil || before.Codex.Version != pinned.Codex.Version)
}

// codexSum is a pin's Codex hash, "" for none.
func codexSum(p config.Pin) string {
	if p.Codex == nil {
		return ""
	}
	return p.Codex.SHA256
}

func printStatus(w io.Writer, c cli.Palette, st status) {
	if st.Pinned == nil {
		fmt.Fprintf(w, "%s: no Builder run starts on this machine until `saasy pin set` has pinned its tools\n", c.Yellow("no pin"))
	} else {
		fmt.Fprintln(w, "pinned")
		printPin(w, c, *st.Pinned)
		if st.Problem != "" {
			fmt.Fprintf(w, "%s %s\n", c.Red("problem"), st.Problem)
		} else {
			fmt.Fprintf(w, "%s every pinned file is what it was when it was pinned\n", c.Green("ok"))
		}
		if st.Untested {
			fmt.Fprintf(w, "%s\n", c.Yellow(UntestedNotice(*st.Pinned)))
		}
		if st.CodexUntested {
			fmt.Fprintf(w, "%s\n", c.Yellow(UntestedCodexNotice(*st.Pinned)))
		}
		if st.CodexRefused != "" {
			fmt.Fprintf(w, "%s %s\n", c.Red("refused:"), st.CodexRefused)
		}
	}
	if st.Installed == nil {
		fmt.Fprintf(w, "installed: %s\n", st.NotFound)
		return
	}
	fmt.Fprintln(w, "installed now")
	printPin(w, c, *st.Installed)
	if st.CodexLeftOut != "" {
		fmt.Fprintf(w, "%s Codex is left out of what `saasy pin set` would pin: %s\n", c.Yellow("not pinned:"), st.CodexLeftOut)
	}
	if st.Pinned != nil {
		same := st.Pinned.Claude.SHA256 == st.Installed.Claude.SHA256 && st.Pinned.Runtime.SHA256 == st.Installed.Runtime.SHA256 && st.Pinned.Node.SHA256 == st.Installed.Node.SHA256 &&
			codexSum(*st.Pinned) == codexSum(*st.Installed)
		if same {
			fmt.Fprintln(w, "the pin is what is installed")
		} else {
			fmt.Fprintln(w, "what is installed differs from the pin; run the real-CLI tests on it before `saasy pin set` moves the pin to it")
		}
	}
}
