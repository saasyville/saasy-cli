// Package scancmd holds `saasy scan`, the leak scan the gate makes, run over
// a repository's own folder. It is a package apart from scan because it opens
// a project's charter, and the charter reads package scan to check its
// private words and its ticket prefix.
package scancmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Bounds of what is read whole: the allow-list, and a file an entry of it
// names.
const (
	allowMax = 1 << 20
	entryMax = 32 << 20
)

// exitNotMade is the status of a scan that could not be made, so that a
// program that runs the scan tells it from a scan that found a hit or a
// problem, which exits 1 as any other error does.
const exitNotMade = 2

const (
	// CodeScanNotMade is of a scan that could not be made for a cause with no
	// code of its own.
	CodeScanNotMade      cli.ErrorCode = "scan-not-made"
	CodeFolderUnreadable cli.ErrorCode = "working-folder-unreadable"
)

const usage = "give --base <ref>, the lines since it, or --all, every line of HEAD's tree"

func notMade(err error) error {
	return cli.ExitWith(exitNotMade, CodeScanNotMade, err)
}

// Report is what `saasy scan` found.
type Report struct {
	// Base is the commit the lines are counted from, where HEAD's history
	// meets the base given; "" with --all. Head is HEAD's commit.
	Base string `json:"base,omitempty"`
	Head string `json:"head"`
	// Lines is how many lines were read.
	Lines int `json:"lines"`
	// Hits are what the lines hold that the allow-list does not pass, and
	// Passed what it passes.
	Hits   []scan.Hit `json:"hits"`
	Passed []scan.Hit `json:"passed"`
	// Problems are the allow-list's: a list that does not parse, a change of
	// it since the base, an entry that matches nothing at HEAD. A list whose
	// read failed is none of them: the scan could not be made.
	Problems []string `json:"problems"`
}

// RegisterCommands adds `scan`.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var projectName, base string
	var all bool
	cmd := &cobra.Command{
		Use:   "scan (--base <ref> | --all)",
		Short: "Scan a repository's committed lines for what its public text may not hold",
		Long: `Scan the repository the folder it runs in is part of, as the gate scans a
branch, for what public text may not hold, each at word edges: a ticket ID of
the project's prefix (the prefix, a hyphen, and seven hex digits); each of
the words the project's charter lists in private_words, whole and in any
letter case; and the studio's exact list, read when the scan starts from the
project's studio folder on this machine as it stands: each of its decisions'
IDs (a date and a short name), whole and in any letter case, never inside a
longer ID, and each of its living specs' codes, the retired ones among them,
in a statement's two forms alone, CODE-3 and CODE-candidate-3, in capitals as
listed; a code alone is no hit. Where the charter sets old_id_forms = true it
looks for the old numbered forms too: a decision number (D- and three
digits), a spec or statement number (S- and three digits, with its parts),
and a test name opening with either. A letter or a digit on both sides joins
a word; a character that draws nothing is never one, though Unicode names
some of them letters, and an underscore does not join a word, nor does an
escape before a form: a backslash and a letter, as \n writes a line feed;
\x, \u, or \U and hex digits; or a percent-encoded byte, as %2F writes a
slash. A ticket ID of the reserved examples' prefix, ex, passes, as do a
decision whose short name begins with example and the code EX, which the
list leaves out.

A character that draws nothing inside a word or an ID, a zero-width space, a
joiner, a soft hyphen, or a variation selector among them, is skipped, so the
word or the ID with one inside is found; a space is not, and where a form
starts and ends is judged on the line as written, so such a character between
a letter and a word does not join them. A decision ID ends before a double
hyphen, which no ID holds. Nothing is taken out of the studio's list: a line
naming a decision of the repository's own log, the files of
` + templates.RepoDecisionsDir + `/, by an ID of the studio's is a hit like any
other.

With --base <ref>, the lines HEAD's commit adds or edits since where its
history meets the ref, the allow-list read from that commit; a change of the
allow-list since then is a problem, as the gate refuses one on a Builder's
branch. With --all, every line of HEAD's tree, the allow-list read from HEAD.
A binary file is skipped, by the attributes of the commit where the histories
meet, or with --all of HEAD's. Committed work alone is read: an edit not
committed is not.

The allow-list, .saasy/scan-allowed.toml, passes a hit whose exact text an
entry names in that entry's file. An entry whose text is no hit in its file at
HEAD is a problem, and so is a list that does not parse. An entry whose text
is a decision ID's or a statement ID's, a hit or not by the studio of the
machine that scans, is held instead to its text standing in its file at word
edges.

It prints each hit with its file and line, and --json the list. It exits 0
on a scan that found nothing, 1 on any hit or problem, a list that does not
parse among them, and 2 on a scan that could not be made: a usage error, a
read that failed, the allow-list's among them, and the studio's list's, its
folder missing or a part of it unreadable, or a charter that cannot be
opened; or on a report that could not be printed. It then prints its error on
standard error, with --json as one line of JSON, and no report on standard
output.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return notMade(cli.WithHint("", fmt.Errorf("saasy scan takes no argument, and was given %q", args), ": ", usage))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if (base == "") != all {
				one := usage + ", and not both"
				given := "saasy scan was given neither --base nor --all"
				switch {
				case all:
					given = "saasy scan was given both --base and --all"
				case cmd.Flags().Changed("base"):
					given = "saasy scan was given an empty --base, which names no ref"
				}
				return notMade(&cli.CodedError{Err: errors.New(one), Message: given, Hint: one})
			}
			ch, list, err := open(cmd.Context(), out, projectName)
			if err != nil {
				return notMade(err)
			}
			dir, err := startedIn()
			if err != nil {
				return notMade(cli.WithHint(CodeFolderUnreadable, fmt.Errorf("saasy scan could not read the folder it was started in (%w)", err), ": ", "run it from inside a repository"))
			}
			forms := scan.Forms{Prefix: ch.TicketPrefix, Words: ch.PrivateWords, OldIDForms: ch.OldIDForms, List: list}
			rep, err := Scan(cmd.Context(), vcs.Repo{Dir: dir}, forms, base)
			if err != nil {
				return notMade(err)
			}
			if err := out.Emit(rep, func(w io.Writer) { say(w, out.Color, rep) }); err != nil {
				return notMade(&cli.CodedError{Code: cli.CodeReportNotPrinted, Err: err, Hint: "run the same scan again: it shows what was found, and changes nothing"})
			}
			if len(rep.Hits) > 0 || len(rep.Problems) > 0 {
				return fmt.Errorf("the scan found %d hit(s) and %d problem(s) of the allow-list", len(rep.Hits), len(rep.Problems))
			}
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return notMade(err) })
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().StringVar(&base, "base", "", "scan the lines HEAD adds since where its history meets this ref")
	cmd.Flags().BoolVar(&all, "all", false, "scan every line of HEAD's tree")
	root.AddCommand(cmd)
}

// macOS still names a folder that was removed since, so whether it is there is
// asked too.
func startedIn() (string, error) {
	dir, err := os.Getwd()
	if err == nil {
		_, err = os.Stat(dir)
	}
	return dir, err
}

// open opens the project's charter at the commit its clone is on, as every
// command that only reads it does: nothing is fetched. Then it reads the
// studio's exact list from the project's studio folder on this machine as it
// stands (studioindex.ScanList).
func open(ctx context.Context, out *cli.Output, name string) (*charter.Charter, scan.List, error) {
	root, err := config.Root()
	if err != nil {
		return nil, scan.List{}, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return nil, scan.List{}, err
	}
	name, proj, err := config.ProjectFor(cfg, name)
	if err != nil {
		return nil, scan.List{}, err
	}
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return nil, scan.List{}, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	list, problem := studioindex.ScanList(p.Studio(name))
	if problem != nil {
		return nil, scan.List{}, fmt.Errorf("the studio's list of decision IDs and codes the scan matches, in %s, could not be read: %s", p.Studio(name), problem)
	}
	return ch, list, nil
}

// Scan scans repo's lines since base, or with base "" every line of HEAD's
// tree, for forms, their list whole: nothing is taken out of it for the
// repository's own decisions. The error is the scan's that could not be made;
// what it found is in the report.
func Scan(ctx context.Context, repo vcs.Repo, forms scan.Forms, base string) (Report, error) {
	rep := Report{Hits: []scan.Hit{}, Passed: []scan.Hit{}, Problems: []string{}}
	head, err := repo.CommitOf(ctx, "HEAD")
	if err != nil {
		return rep, fmt.Errorf("saasy scan reads the committed work of the repository it runs in: %w", err)
	}
	rep.Head = head
	from, listAt := "", head
	if base != "" {
		given, err := repo.CommitOf(ctx, base)
		if err != nil {
			return rep, err
		}
		if from, err = repo.ForkPoint(ctx, head, given); err != nil {
			return rep, err
		}
		if from == "" {
			return rep, fmt.Errorf("HEAD and %s share no history, so no line is added since it", base)
		}
		rep.Base, listAt = from, from
	}
	s, err := scan.New(forms)
	if err != nil {
		return rep, err
	}
	raw, err := repo.FileAt(ctx, listAt, scan.AllowFile, allowMax)
	if err != nil {
		return rep, fmt.Errorf("reading the allow-list %s: %w", scan.AllowFile, err)
	}
	var allowed scan.Allowed
	listed := raw != nil
	if listed {
		if allowed, err = scan.ParseAllowed(raw); err != nil {
			listed = false
			rep.Problems = append(rep.Problems, err.Error())
		}
	}
	if base != "" {
		now, err := repo.FileAt(ctx, head, scan.AllowFile, allowMax)
		if err != nil {
			return rep, fmt.Errorf("reading the allow-list %s at HEAD: %w", scan.AllowFile, err)
		}
		if (now == nil) != (raw == nil) || !bytes.Equal(now, raw) {
			rep.Problems = append(rep.Problems, fmt.Sprintf("the allow-list %s is changed since the base, which the gate refuses on a Builder's branch: only the Chief changes it, in a pull request of the Chief's own", scan.AllowFile))
		}
	}
	attr := from
	if base == "" {
		attr = head
	}
	err = repo.AddedLines(ctx, from, head, attr, func(l vcs.AddedLine) error {
		rep.Lines++
		for _, f := range s.Line(l.Text) {
			h := scan.Hit{File: l.Path, Line: l.Number, Finding: f}
			if allowed.Passes(h) {
				rep.Passed = append(rep.Passed, h)
			} else {
				rep.Hits = append(rep.Hits, h)
			}
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	if listed {
		unmatched, err := s.Unmatched(allowed, func(file string) ([]byte, bool, error) {
			content, err := repo.FileAt(ctx, head, file, entryMax)
			return content, content != nil, err
		})
		if err != nil {
			return rep, err
		}
		for _, e := range unmatched {
			rep.Problems = append(rep.Problems, fmt.Sprintf("the allow-list's entry for %q in %s matches nothing at HEAD: an exception that excuses nothing is taken out of the list", e.Text, e.File))
		}
	}
	return rep, nil
}

// say prints a report for a person: each problem and each hit, then a line
// that sums them up.
func say(w io.Writer, c cli.Palette, rep Report) {
	for _, p := range rep.Problems {
		fmt.Fprintf(w, "%s %s\n", c.Red("problem"), cli.WrittenOut(p))
	}
	for _, h := range rep.Hits {
		fmt.Fprintf(w, "%s     %s  %s  %s\n", c.Red("hit"), c.Bold(fmt.Sprintf("%s:%d", cli.WrittenOut(h.File), h.Line)), c.Dim(h.Kind), cli.WrittenOut(h.Text))
	}
	since := "in HEAD's tree"
	if rep.Base != "" {
		since = "added since " + rep.Base[:min(len(rep.Base), 10)]
	}
	if len(rep.Hits) == 0 && len(rep.Problems) == 0 {
		fmt.Fprintf(w, "%s no hit in the %d lines %s (%d passed by the allow-list)\n", c.Green("ok"), rep.Lines, since, len(rep.Passed))
		return
	}
	fmt.Fprintf(w, "%d hit(s) in the %d lines %s (%d passed by the allow-list), %d problem(s) of the allow-list\n", len(rep.Hits), rep.Lines, since, len(rep.Passed), len(rep.Problems))
}
