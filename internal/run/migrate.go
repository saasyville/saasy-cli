package run

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// newRecordsCmd is `saasy records`: migrate, and the rows' export and
// one-time import.
func newRecordsCmd(out *cli.Output) *cobra.Command {
	var projectName string
	records := &cobra.Command{Use: "records", Short: "Work on the project's records as a whole"}
	// The version it writes is the binary's own, said from SchemaVersion, so
	// that the help never names a version the binary does not write.
	v := ticket.SchemaVersion
	migrate := &cobra.Command{
		Use:   "migrate",
		Short: fmt.Sprintf("Rewrite every version 1 file of the project's records as version %d, in one commit", v),
		Long: fmt.Sprintf(`Rewrite every ticket, run record, and pause of the project's records that is
at schema version 1 as version %[1]d, in one commit, pushed, under the records
lock, and say how many of each kind were rewritten.
A file at version 2 to %[2]d is left as it is, and read as version %[1]d where
it is read. Run again, it finds nothing to rewrite and does nothing.

It is run by a person, from a terminal, once every machine runs a saasy that
reads version %[1]d: it is refused from a session, while the project is not
paused (saasy pause), while a run goes on this machine, and where any file is
of a version it does not know or cannot be read, naming each. A version 1 file
that arrives later is still read as version %[1]d.`, v, v-1),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if v := os.Getenv(config.EnvSession); v != "" {
				return fmt.Errorf("saasy records migrate is not run from a session (%s is set): it rewrites every file of the project's records, which is a person's to do under the project's pause; run it in your own terminal", config.EnvSession)
			}
			p, svc, err := projectRecords(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			m, err := svc.Migrate(cmd.Context(), func() error { return runsGoing(p, svc.Project) })
			if err != nil {
				return err
			}
			return out.Emit(m, func(w io.Writer) {
				if m.Total() == 0 {
					fmt.Fprintf(w, "%s no file of project %s's records is at version 1, and a later one is read as version %d as it is; nothing was rewritten\n", out.Color.Green("migrated"), out.Color.Bold(svc.Project), ticket.SchemaVersion)
					return
				}
				fmt.Fprintf(w, "%s project %s's records to version %d in one commit: %d tickets, %d run records, %d pauses rewritten\n", out.Color.Green("migrated"), out.Color.Bold(svc.Project), ticket.SchemaVersion, m.Tickets, m.Runs, m.Pauses)
			})
		},
	}
	migrate.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	records.AddCommand(migrate, newExportRowsCmd(out), newImportRowsCmd(out))
	return records
}

// newExportRowsCmd is `saasy records export`.
func newExportRowsCmd(out *cli.Output) *cobra.Command {
	var projectName string
	var jsonl bool
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Print the Builder's rows from the records, as CSV or JSONL",
		Long: `Print the project's Builder's rows, one per run record, oldest first, from
the index after the records are pulled, to standard output alone: as CSV with
a header, or with --jsonl (or --json) as JSONL, one line a run. A row's columns
are the hand-kept runs.csv's (run, ticket, pr, risk_level, run_kind, model,
effort, tier, status, failed_stage, gate_passed, turns, cost_usd, minutes,
diff_lines, denials, merged, saasy, date, behaviour_lines), gate_passed and
merged as yes and no, then records_commit, fixes, earlier_head, and
no_result, then cost_equivalent, yes where cost_usd is an API-rate
equivalent of a run on a person's plan and never money, on an account of
kind subscription or of the plan kinds since removed, claude and chatgpt,
which a sum keeps apart from money, and no for any other run, one whose
record names no account, its kind unknown, among them, its cost counted as
money, then gate_return, yes for an unattended run, one the daemon started,
that the daemon's retry table judges again from its branch, and no for any
other run, then every field of the record, the Builder's own as
builder.<name> and one a leading column names as record.<name>, a structure as
its JSON; a line of JSONL holds records_commit, the row's columns, and the
record whole. The table judges a run again from its branch where its gate
failed it on checks the work can mend and on nothing else, after it had
pushed its branch to origin, and neither an interrupt nor the time limit cut
the gate short; a run is yes too where a gate judged again of it fails that
way. gate_return is that judgement of the record alone, whatever followed
it: the daemon most often hands the ticket back then, with no retry counted,
for the next run to carry on from the branch; but a shadow's end hands back
no ticket; a ticket moved since the run failed, or taken up by another run,
is left where it is; and once the ticket's round has had all the runs its
limit allows, the next claim writes the ticket blocked in place of a next
run. A run of a merged pull request shows the merged run's behaviour
lines, earlier_head yes where they are a head's before the one merged, unknown
where that cannot be told; no_result is yes where the daemon's retry table
says the run's end is not the work's, so that it is no result and no first
try: a run it sends again, the vendor's failure or the machine's, and a run
the vendor ended on a refused login or account; a shadow is of no pull
request and shows its own; a gate judged again is no row, its verdict on the
row of the run it continues and its minutes counted in that run's; minutes
leave out the time a run waited for a CI lane; a fix is told from its ticket's
fixes. It writes no file: an export is never committed to the studio.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, svc, err := projectRecords(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			return svc.ExportRows(out.Stdout, jsonl || out.JSON)
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().BoolVar(&jsonl, "jsonl", false, "print JSONL, every field of each record kept, in place of CSV")
	return cmd
}

// newImportRowsCmd is `saasy records import-rows`.
func newImportRowsCmd(out *cli.Output) *cobra.Command {
	var projectName string
	cmd := &cobra.Command{
		Use:   "import-rows <runs.csv>",
		Short: "Write the hand-kept rows' fields into the run records they name, once, in one commit",
		Long: `Read the hand-kept ` + config.StudioRunsFile + ` and write each row's hand-kept
fields into the run record the row's run names by the start of its ID, in one
commit to the records, pushed: risk_level as the record's level, tier,
run_kind as its attempt (rerun as again; a fix's first, the record marked a
fix with no ticket named, "fix" in its imported), pr as its pull request's
URL on its Builder's repository, and behaviour_lines. Where the header has a
merged_commit column (written from main's history), a row's merge commit is
written on its pull request's latest record, as the poll would have, where
no record of that pull request holds one, its status and failure untouched.
Each field written is named in the record's imported. A row that matches no
record or more than one, or that cannot be read, refuses the import whole,
and nothing is written. A field a record holds is kept as it is, and each
one whose value differs from the row's is named: risk_level is written as
level only on a record with none, and is compared with its pr_level where it
has one; a pull request's merge commit, with the one its records hold. Run
again, it changes nothing. It is the Chief's, from a terminal, and refused
from a session.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if v := os.Getenv(config.EnvSession); v != "" {
				return fmt.Errorf("saasy records import-rows is not run from a session (%s is set): it writes the hand-kept rows into the project's run records, which is the Chief's to do once; run it in your own terminal", config.EnvSession)
			}
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			p, proj, ch, err := project(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			svc, err := ticket.NewService(cmd.Context(), out, p, proj, ch)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			if err := svc.Refresh(cmd.Context()); err != nil {
				return err
			}
			rep, err := svc.ImportRows(cmd.Context(), f, func(builder string, n int) (string, error) {
				b, ok := ch.Builders[builder]
				if !ok {
					return "", fmt.Errorf("its Builder %s is not in the charter of project %s, so its pull request's URL is not known", builder, ch.Project)
				}
				repo, err := codehost.ParseRemote(b.Remote)
				if err != nil {
					return "", fmt.Errorf("its Builder %s's remote: %w", builder, err)
				}
				return fmt.Sprintf("https://%s/%s/pull/%d", repo.Host, repo, n), nil
			})
			if err != nil {
				return err
			}
			return out.Emit(rep, func(w io.Writer) {
				c := out.Color
				if rep.Written == 0 {
					fmt.Fprintf(w, "%s %d rows read; every field they hold is in project %s's records already, and nothing was written\n", c.Green("imported"), rep.Rows, c.Bold(svc.Project))
				} else {
					fields := make([]string, 0, len(rep.Set))
					for field, n := range rep.Set {
						fields = append(fields, fmt.Sprintf("%s %d", field, n))
					}
					slices.Sort(fields)
					fmt.Fprintf(w, "%s %d rows read into %d run records of project %s in one commit: %s\n", c.Green("imported"), rep.Rows, rep.Written, c.Bold(svc.Project), strings.Join(fields, ", "))
				}
				for _, k := range rep.Kept {
					fmt.Fprintf(w, "  %s %s\n", c.Yellow("kept:"), k)
				}
			})
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	return cmd
}

// runsGoing refuses where a run of the project goes on this machine, any run's
// own lock held, or may go, a lock not known.
func runsGoing(p config.Paths, project string) error {
	listed, err := RunLocks(p, project)
	if err != nil {
		return cli.WithHint(CodeRunLocksUnlistable, fmt.Errorf("the run locks of project %s could not be listed, so whether a run of it goes on this machine is not known, and its records are not rewritten: %w", project, err),
			"; ", "mend what keeps saasy from listing them, then run saasy records migrate again")
	}
	var going []string
	for _, lock := range listed {
		switch look := LookAtLock(lock.Path); look.State {
		case locks.Free:
		case locks.NotKnown:
			going = append(going, fmt.Sprintf("%s could not be looked at, and a run may hold it (%v)", filepath.Base(lock.Path), look.Err))
		case locks.Held:
			going = append(going, fmt.Sprintf("builder %s: %s", lock.Builder, look.Holder()))
		}
	}
	if len(going) > 0 {
		return fmt.Errorf("a run of project %s goes on this machine, or may go, so its records are not rewritten under it: %s. Wait for it to end, then run saasy records migrate again", project, strings.Join(going, "; "))
	}
	return nil
}
