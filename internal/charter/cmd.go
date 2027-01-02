package charter

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// RegisterCommands adds `charter status`, `charter sync`, `charter init`, and `charter apply`
// to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	charter := &cobra.Command{
		Use:   "charter",
		Short: "Work with the project's charter: who its Builders are and what they may do",
		Long: `A project's charter is its third repo, beside the records and the studio: who
its Builders are and what they may do, the same on every machine. Only the
Chief writes it. saasy reads it from the commit its clone is on, and from the
files in its folder only where saasy publish learns [mirror] and its Builder
from charter.toml first, refusing where the file's private_words,
ticket_prefix, old_id_forms, or [mirror] differ from the commit's, or the
commit's Builder is on another host; so an edit takes effect when it is
committed:
edit charter.toml in the charter's folder, then run "saasy charter sync". What
the Architect's session proposes goes into the workspace's charter-draft/ and
is applied with "saasy charter apply".

Each Builder is a [builders.<name>] table of charter.toml. Its
[builders.<name>.limits] are the limits its runs start from, which a ticket's
own limits may override, and its [builders.<name>.caps] the most a ticket's
limits may reach, a ticket past one refused before its run's claim; a key
left out of the caps is uncapped.`,
	}
	charter.AddCommand(newStatusCmd(out), newSyncCmd(out), newInitCmd(out), newApplyCmd(out))
	root.AddCommand(charter)
}

func newApplyCmd(out *cli.Output) *cobra.Command {
	var project string
	var opts ApplyOptions
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Lay the workspace's charter-draft/ over the charter, show the change, ask, commit, and push",
		Long: `Apply what the Architect's session proposed for the charter: the files in the
workspace's charter-draft/ folder, each at the path it would have in the
charter. The draft is laid over the charter's commit, the result is checked
as a charter, every changed line is shown, and you are asked yes or no on
the terminal. On yes the files are committed as you, pushed, written into
the charter's folder and the workspace, and removed from the draft. On no,
or when the result does not check, nothing is changed.

A draft adds and replaces files; to remove one, delete it in the charter's
folder and run "saasy charter sync". A charter with uncommitted changes, or
with commits origin does not have, is refused: sync it first. Without a
terminal the command refuses; there is no flag that answers for you.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := clone(project)
			if err != nil {
				return err
			}
			opts.In, opts.Out, opts.IsTerminal = cmd.InOrStdin(), out.Stdout, terminal
			res, err := c.Apply(cmd.Context(), opts)
			// Before the error of a later step, which does not say why the push
			// failed.
			if res.PushWarning != "" {
				out.Warnf("%s", res.PushWarning)
			}
			if err != nil {
				return err
			}
			return out.Emit(res, func(w io.Writer) {
				col := out.Color
				if res.Declined {
					return
				}
				fmt.Fprintf(w, "%s %s\n", col.Dim("charter"), col.Bold(res.Charter))
				fmt.Fprintf(w, "  %s %d file(s) from the draft as %s: %s\n", col.Green("committed"), len(res.Applied), short(res.Commit), strings.Join(res.Applied, ", "))
				if res.Pushed {
					fmt.Fprintf(w, "  %s\n", col.Green("pushed"))
				}
				printWorkspace(w, col, res.Workspace)
			})
		},
	}
	cmd.Flags().StringVar(&project, "project", "", projectUsage)
	cmd.Flags().StringVarP(&opts.Message, "message", "m", "", "commit message (default: charter apply from <machine>)")
	return cmd
}

// clone loads the config and names the charter clone a command acts on.
func clone(project string) (Clone, error) {
	root, err := config.Root()
	if err != nil {
		return Clone{}, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return Clone{}, err
	}
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return Clone{}, err
	}
	return At(p, name, proj), nil
}

const projectUsage = "project name (optional when only one project is registered)"

// newStatusCmd is `charter status`: read-only, and it exits 0 whatever it
// finds, as `studio status` does.
func newStatusCmd(out *cli.Output) *cobra.Command {
	var project string
	var instructions bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report the charter's commit, where it stands against origin, and what does not check",
		Long: `Report where the project's charter stands: the commit its clone is on, whether
that is level with origin, ahead of it, behind it, or diverged from it, the
files that differ from the commit, and every problem the check finds, in the
commit and in the files on disk. It fetches origin and changes nothing else.
A fetch that fails is a warning. The exit status is 0 whatever it finds;
--json carries the same fields.

It also names "saasy architect", which starts this machine's Architect
session with the folders it works in (--json lists them), since they come
from its launch alone, and this machine's architect_grants, folders the
session reads and writes, and architect_reads, folders it reads alone, which
its floor closes to writes. It notes each of those folders that is not
there, and warns of each grant or read whose real location holds a character
a permission rule cannot carry, which the session is not handed: move the
folder to a plainer path, or take it out of the machine's config. It warns
where ~/.claude/CLAUDE.md is a link that
leads outside those folders, which the harness then withholds, and where
~/.config/git holds a file git reads, which the floor hides from the
session, and notes each group of saasy's built-in defaults that the
settings leave out though charter.toml keeps it. It names each Builder's
account, by its harness's server and its name, and the account's kind in
this machine's config, and warns of each Builder's account that this
machine's config has no [accounts.<server>.<name>] for on the server its
harness reaches, naming the kinds it may be there, api_key on openai, and
api_key or subscription on anthropic (a config naming kind chatgpt, the
plan login's, is refused at its read, naming api_key), and of each account
of kind subscription
that needs a sign-in, one whose folder holds no login file, one with no
sign-in recorded or one whose recorded sign-in cannot be read, or one whose
last was 25 days ago or more, naming ` + "`saasy login claude <account>`" + `; and
of each Codex Builder on an openai account of kind subscription, Sign in
with ChatGPT, that may not run in the background, as saasy credentials list
says it: not signed in, plan usage not granted, no consent to background use,
or its sign-in unreadable, each naming ` + "`saasy login chatgpt <account>`" + `,
and its tokens sealed in the closed folder said so; then
of each Claude login of the layout before logins/claude/ left directly in
logins/ under saasy's root, a folder holding Claude Code's own files or a
file of an account's times or lock, with how to clear it. From the
Architect's session, whose floor closes both folders, it says it does not
look at either login. It warns where the commit's [reviewer] sets
unseen_requests = true, naming what the opt-in allows, as sync and apply do.
It names the approver of the commit's [merge_queue], the person whose approval
of a pull request counts, and says nothing of one where the charter names
nobody. It says for each Builder's repository whether saasy merges a pull
request there by that approval, by the charter, by whether saasy serves the
host, and by the host's identity in this machine's config, and else what is
missing, with the cause where the config or the remote does not read; the
host's own rule, one on main that asks for an approval, is not looked at here
but asked for at each merge, which --json says too. It warns of each Builder whose reviewers leave the approver out, since
their request for changes starts no round of that Builder's tickets.

It says which instructions the Architect's session is given: saasy's
built-in ones, at this saasy's version, or the charter's own
architect/AGENTS.md, at the version [architect] instructions_version
records, 0 where it names none; and, for a charter's own, whether an update
of saasy's waits, the built-in's version being above it, or the charter is
ahead of this saasy, its version above the built-in's.

After the instructions, whichever they are, saasy writes into the session's
AGENTS.md its own default rules, then the project's own rules for the
Architect, from the studio's commit this machine last synced, and then its
safety rules. It names each default rule that charter.toml's [rules] off
turns off, and each default rule and each of the project's that the charter's
own architect/AGENTS.md holds by its ID, which saasy does not write a second
time. saasy gives its default rules to the Architect and to each Builder's
run, each the ones written for it, so a rule that off turns off is off for
both, while a rule the charter's own architect/AGENTS.md holds is left out of
the Architect's file alone. It warns of each old ID in off, one a default
rule no longer has, which turns nothing off, and of a finished AGENTS.md
longer than Codex reads, 32,768 bytes. sync, init, and apply say the same. A studio whose last
commit holds rules, on a machine that keeps no commit it synced the studio
at, is a problem, and so are rules that do not read there:
` + "`saasy studio sync`" + ` mends both. A studio whose git folder saasy refuses is a
problem too, for a project with no rules as well: no sync goes through there
either, and the problem says what to mend by hand. Until each is mended, sync,
init, and apply write no workspace, and no Builder's run starts on this
machine: each is refused before it claims its ticket.

It compares the subagents saasy installed in the workspace's .claude/agents/
with what it recorded writing them from, never with the studio: one that is
missing, edited, or a link is a workspace file that differs, and so is the
record that does not parse. It warns of a refused install the record holds,
and notes each file there saasy did not write, which the harness loads all
the same.

With --instructions it reads the charter at its commit and prints saasy's
text for the Architect to merge into the project's own file, and nothing
else: where the charter's own follows a version of 1 or more and an update
waits, the change from that version's text to the current one, every line
of both after its mark (two spaces for a line both have, - for one only the
old has, + for one only the new has), each rendered for a project named
` + keptProject + `; where it follows version 0, or the charter has no file of its
own, saasy's current text whole, as this project is given it. The current
text holds none of saasy's rules. The change from a version whose text held
rules shows them as gone, because saasy writes its rules itself now, after
any instructions; a line above the change says so.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := clone(project)
			if err != nil {
				return err
			}
			if instructions {
				change, err := c.InstructionsChange(cmd.Context())
				if err != nil {
					return err
				}
				return out.Emit(change, func(w io.Writer) { printInstructionsChange(w, out.Color, change) })
			}
			st := c.Status(cmd.Context())
			// The folders saasy once installed its templates and skills into,
			// now retired: named while they are there.
			if root, err := config.Root(); err == nil {
				for _, dir := range (config.Paths{Root: root}).Retired() {
					out.Warnf("%s", config.RetiredNotice(dir))
				}
			}
			return out.Emit(st, func(w io.Writer) { printStatus(w, out.Color, st) })
		},
	}
	cmd.Flags().StringVar(&project, "project", "", projectUsage)
	cmd.Flags().BoolVar(&instructions, "instructions", false, "print saasy's change to its built-in Architect instructions since the version the charter's own follows, or the whole current text, and nothing else")
	return cmd
}

// instructionsSaid is the line status says of which instructions the
// Architect's session is given, and whether it is a waiting state: an update
// that waits, or a charter ahead of this saasy.
func instructionsSaid(in InstructionsStanding) (string, bool) {
	switch {
	case !in.Own:
		return fmt.Sprintf("with saasy's built-in instructions, version %d", in.Builtin), false
	case in.Waiting:
		return fmt.Sprintf("with the charter's own instructions, at version %d, and saasy's built-in are at version %d: an update waits, and the workspace's instructions say so once `saasy charter sync` has written them. `saasy charter status --instructions` prints saasy's change", in.Version, in.Builtin), true
	case in.Ahead:
		return fmt.Sprintf("with the charter's own instructions, at version %d, ahead of this saasy's built-in, at version %d: a newer saasy brought them up, and this machine runs an older one", in.Version, in.Builtin), true
	}
	return fmt.Sprintf("with the charter's own instructions, at version %d, as saasy's built-in", in.Version), false
}

// printInstructionsChange is what `charter status --instructions` prints for
// a person: the standing, then saasy's text whole or its change, as they
// are.
func printInstructionsChange(w io.Writer, c cli.Palette, ch InstructionsChange) {
	said, waiting := instructionsSaid(ch.InstructionsStanding)
	if waiting {
		said = c.Yellow(said)
	}
	fmt.Fprintf(w, "%s %s\n  %s\n", c.Dim("project"), c.Bold(ch.Project), said)
	switch {
	case ch.Whole != "":
		fmt.Fprintf(w, "  %s\n\n%s", c.Dim(fmt.Sprintf("saasy's built-in instructions at version %d, whole, as this project is given them:", ch.Builtin)), ch.Whole)
	case len(ch.Change) > 0:
		fmt.Fprintf(w, "  %s\n", c.Dim(fmt.Sprintf("the change from saasy's built-in instructions at version %d to version %d, rendered for a project named %s: two spaces for a line both have, - for one only version %d has, + for one only version %d has", ch.Version, ch.Builtin, keptProject, ch.Version, ch.Builtin)))
		if n := len(ch.RulesGone); n > 0 {
			fmt.Fprintf(w, "  %s version %d's text held %d of saasy's rules, which show as gone: saasy writes its rules itself now, after any instructions\n", c.Dim("note:"), ch.Version, n)
		}
		fmt.Fprintln(w)
		for _, line := range ch.Change {
			fmt.Fprintln(w, line)
		}
	}
}

func printStatus(w io.Writer, c cli.Palette, st Status) {
	fmt.Fprintf(w, "%s %s\n", c.Dim("charter"), c.Bold(st.Charter))
	if st.FetchWarning != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), st.FetchWarning)
	}
	if st.Commit != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Dim("commit  "), short(st.Commit))
	}
	switch st.Standing {
	case "":
	case StandingLevel:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), c.Green("level with origin"))
	case StandingNoOrigin:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), "none: a local charter, on this machine only")
	case StandingAhead:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), c.Yellow(fmt.Sprintf("ahead by %d commit(s) origin does not have; no run starts until it has. `saasy charter sync` shows what they change, and pushes nothing until it is told to", st.Ahead)))
	case StandingBehind:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), c.Yellow(fmt.Sprintf("behind by %d commit(s); a run, or `saasy charter sync`, moves the clone forward", st.Behind)))
	case StandingDiverged:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), c.Red(fmt.Sprintf("diverged: %d commit(s) here that origin lacks, %d there that are not here; settle it in the clone by hand", st.Ahead, st.Behind)))
	case StandingNotFetched:
		fmt.Fprintf(w, "  %s %s\n", c.Dim("origin  "), c.Yellow("not fetched: origin could not be asked, so the clone is not compared with it"))
	}
	for _, u := range st.Unpushed {
		fmt.Fprintf(w, "    %s %s\n", c.Yellow("not on origin:"), u.String())
	}
	if st.Ahead > len(st.Unpushed) && len(st.Unpushed) > 0 {
		fmt.Fprintf(w, "    and %d more\n", st.Ahead-len(st.Unpushed))
	}
	if st.TicketPrefix != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Dim("prefix  "), st.TicketPrefix)
		builders := "none registered"
		if len(st.Builders) > 0 {
			builders = strings.Join(st.Builders, ", ")
		}
		fmt.Fprintf(w, "  %s %s\n", c.Dim("builders"), builders)
		for _, a := range st.BuilderAccounts {
			kind := a.Kind
			if kind == "" {
				kind = "not in this machine's config"
			}
			fmt.Fprintf(w, "  %s %s: account %s, %s\n", c.Dim("account "), a.Builder, config.AccountKey{Server: a.Server, Name: a.Account}, kind)
		}
	}
	if st.Approver != "" {
		fmt.Fprintf(w, "  %s %s %s\n", c.Dim("approver"), c.Bold(st.Approver), c.Dim("(the person whose approval of a pull request counts, asked for their review once the Architect says it is ready to merge)"))
	}
	printMerges(w, c, st)
	fmt.Fprintf(w, "  %s %s\n", c.Dim("launch  "), c.Bold("saasy architect"))
	fmt.Fprintf(w, "    %s\n", c.Dim(fmt.Sprintf("starts the Architect's session in the workspace with the %d folder(s) it works in, which come from its launch alone (--json lists them), and the charter's model, effort, and mode", len(st.AddDirs))))
	if in := st.ArchitectInstructions; in != nil {
		said, waiting := instructionsSaid(*in)
		if waiting {
			said = c.Yellow(said)
		} else {
			said = c.Dim(said)
		}
		fmt.Fprintf(w, "    %s\n", said)
	}
	if len(st.Grants) > 0 {
		fmt.Fprintf(w, "  %s %s %s\n", c.Dim("grants  "), cli.WrittenOut(strings.Join(st.Grants, ", ")), c.Dim("(the session reads and writes them)"))
	}
	if len(st.Reads) > 0 {
		fmt.Fprintf(w, "  %s %s %s\n", c.Dim("reads   "), cli.WrittenOut(strings.Join(st.Reads, ", ")), c.Dim("(the session reads them alone: its floor closes them to writes)"))
	}
	for _, left := range st.LeftOut {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), left.Warning())
	}
	if st.Instructions != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), InstructionsWarning(st.Instructions, st.InstructionsTarget))
	}
	if len(st.GitConfig) > 0 {
		names := make([]string, 0, len(st.GitConfig))
		for _, path := range st.GitConfig {
			names = append(names, filepath.Base(path))
		}
		fmt.Fprintf(w, "  %s %s holds %s, which the floor's read deny of ~/.config hides from the session's commands: git there stops on a config it cannot read, and may warn on the others. Git's config at ~/.gitconfig mends it\n", c.Yellow("warning:"), printable(filepath.Dir(st.GitConfig[0])), strings.Join(names, ", "))
	}
	for _, said := range st.Accounts {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), said)
	}
	if st.UnseenRequests != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), st.UnseenRequests)
	}
	if n := len(st.Uncommitted); n > 0 {
		fmt.Fprintf(w, "  %s %d file(s) differ from the commit, and nothing goes by them until `saasy charter sync` commits them\n", c.Yellow("uncommitted:"), n)
		for _, path := range st.Uncommitted {
			fmt.Fprintf(w, "    %s\n", printable(path))
		}
	}
	if n := len(st.Workspace); n > 0 {
		fmt.Fprintf(w, "  %s %d workspace file(s) are not what the commit gives; `saasy charter sync` writes them again\n", c.Yellow("workspace:"), n)
		for _, path := range st.Workspace {
			fmt.Fprintf(w, "    %s\n", printable(path))
		}
	}
	if st.SubagentsRefused != "" {
		fmt.Fprintf(w, "  %s the last install of the studio's subagents was refused, and saasy installed none: %s\n", c.Yellow("warning:"), cli.WrittenOut(st.SubagentsRefused))
	}
	for _, dir := range st.Missing {
		fmt.Fprintf(w, "  %s %s is not there, and `saasy architect` does not hand it to the session\n", c.Dim("note:"), printable(dir))
	}
	for _, path := range st.Unreadable {
		fmt.Fprintf(w, "  %s %s could not be read from here, so it is not compared; `saasy charter status` from a terminal compares it\n", c.Dim("note:"), printable(path))
	}
	for _, path := range st.SubagentsUnlisted {
		fmt.Fprintf(w, "  %s %s is there: saasy did not write it, nor checks it, and the harness loads it as a subagent's definition\n", c.Dim("note:"), printable(path))
	}
	if n := len(st.Unexamined); n > 0 {
		fmt.Fprintf(w, "  %s %s (--json lists them); `saasy charter status` from a terminal compares where each leads\n", c.Dim("note:"), unexaminedNote(n))
	}
	if len(st.DefaultsLeftOut) > 0 {
		fmt.Fprintf(w, "  %s the charter's settings do not carry saasy's default group(s) %s whole, though charter.toml keeps them: a template renders them through .Defaults, and [architect] drop_defaults in charter.toml drops a group\n", c.Dim("note:"), strings.Join(st.DefaultsLeftOut, ", "))
	}
	if st.DefaultRules != nil && st.ProjectRules != nil {
		printRules(w, c, *st.DefaultRules, *st.ProjectRules, st.SizeWarning)
	}
	if st.GitConfigUnchecked != "" {
		fmt.Fprintf(w, "  %s %s could not be read from here, so whether it holds a file git reads is not checked; `saasy charter status` from a terminal checks it\n", c.Dim("note:"), printable(st.GitConfigUnchecked))
	}
	if st.VendorLocal != "" {
		fmt.Fprintf(w, "  %s %s is there: the vendor's own local settings, which saasy does not write; the floor's deny rules hold whatever it adds, while a single value or an excluded command there would lift the floor, and `saasy architect` refuses one\n", c.Dim("note:"), st.VendorLocal)
	}
	for _, problem := range st.Problems {
		fmt.Fprintf(w, "  %s %s\n", c.Red("problem:"), problem)
	}
	switch {
	case st.Clean && (len(st.Unreadable) > 0 || len(st.Unexamined) > 0):
		fmt.Fprintln(w, "  "+c.Green("clean")+", as far as could be read from here")
	case st.Clean:
		fmt.Fprintln(w, "  "+c.Green("clean"))
	}
}

// unexaminedNote says, in the words status and apply share, that n paths
// the check of the Architect's settings could not look at from here were
// compared as written alone (policy.CheckArchitectSettings).
func unexaminedNote(n int) string {
	return fmt.Sprintf("%d path(s) could not be looked at from here, so the folders the charter's settings name are compared with them as written, and not with where they lead", n)
}

// printWorkspace says what a command wrote into the workspace.
func printWorkspace(w io.Writer, col cli.Palette, res *WorkspaceResult) {
	if res == nil {
		return
	}
	from := "the built-in files"
	if len(res.FromCharter) > 0 {
		from = "the charter's " + strings.Join(res.FromCharter, " and ")
	}
	fmt.Fprintf(w, "  %s %d workspace file(s) from %s\n", col.Green("wrote"), len(res.Written), from)
	printRules(w, col, res.DefaultRules, res.ProjectRules, res.SizeWarning)
	if res.Skills != nil && (len(res.Skills.Installed) > 0 || len(res.Skills.Removed) > 0) {
		fmt.Fprintf(w, "  %s %d skill(s) into the workspace, %d removed\n", col.Green("installed"), len(res.Skills.Installed), len(res.Skills.Removed))
	}
	if res.SkillsWarning != "" {
		fmt.Fprintf(w, "  %s %s\n", col.Yellow("warning:"), res.SkillsWarning)
	}
	if res.Subagents != nil && (len(res.Subagents.Installed) > 0 || len(res.Subagents.Removed) > 0) {
		fmt.Fprintf(w, "  %s %d subagent(s) into the workspace, %d removed\n", col.Green("installed"), len(res.Subagents.Installed), len(res.Subagents.Removed))
	}
	if res.SubagentsWarning != "" {
		fmt.Fprintf(w, "  %s %s\n", col.Yellow("warning:"), res.SubagentsWarning)
	}
	if res.Records != "" {
		fmt.Fprintf(w, "  %s the Architect's records clone at %s\n", col.Green("made"), res.Records)
	}
	if res.RecordsWarning != "" {
		fmt.Fprintf(w, "  %s %s\n", col.Yellow("warning:"), res.RecordsWarning)
	}
}

func newSyncCmd(out *cli.Output) *cobra.Command {
	var project string
	var opts SyncOptions
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Pull the charter, check the files on disk, commit them, and push",
		Long: `Bring the project's charter up to date with its origin, check the files in its
folder as a charter, commit them as you, and push. It is how an edit of the
charter takes effect: until it is committed, nothing goes by it.

The commit holds exactly the files that were checked, with the bytes that were
read for the check: charter.toml, the project's own templates under
templates/, the Architect's files under architect/, and README.md when there
is one. Any other file in the folder is refused, and so are files that do not
check; nothing is committed then. It commits without asking, and then writes
the Architect's workspace files from the commit.

The pull only ever moves the clone forward: a charter that has diverged from
its origin is refused, and is settled in the clone by hand. Nothing is
committed when origin cannot be fetched.

A sync pushes the commit it makes. Commits the clone already held that origin
does not have are not its own: an earlier sync whose push failed, or a commit
made in the clone by hand. It lists them, shows what they change against what
origin holds, and stops; --earlier <commit> pushes them too, where <commit>
is the commit the clone is on, as the refusal prints it: what is pushed is
what you were shown. A push that fails is a warning: the commit is kept, and
until origin has it no run starts on this machine.

Which commit origin is on is asked of origin itself, at the remote this
machine's config names for the charter, and the push goes to that remote.

Run from a terminal, once it has written the workspace, it moves the machine's
config from its old place, config.toml under the config root, into its own
folder, config/, when every project's workspace closes that folder, and says
in one line that it moved it or that it stays; ` + "`saasy serve`" + ` at its start
is the one other command that moves it. Once the file is in its folder, a
file whose accounts table is in the shape before this one, [accounts.<name>]
with its server, is written again as [accounts.<server>.<name>], every
account keeping its name, kind, and secret, and it says so in a
line of its own; every command reads either shape until then.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := clone(project)
			if err != nil {
				return err
			}
			res, err := c.Sync(cmd.Context(), opts)
			// Before the error of a later step, which does not say why the push
			// failed.
			if res.PushWarning != "" {
				out.Warnf("%s", res.PushWarning)
			}
			if res.UnseenRequests != "" {
				out.Warnf("%s", res.UnseenRequests)
			}
			if err != nil {
				return err
			}
			if said, err := config.Move(config.Paths{Root: c.root}, policy.ClosesConfigDir); err != nil {
				return fmt.Errorf("the charter of project %s is at %s, and the workspace is written from it; moving this machine's config failed: %w", res.Project, short(res.Commit), err)
			} else if said != "" {
				fmt.Fprintln(out.Stderr, said)
			}
			return out.Emit(res, func(w io.Writer) {
				col := out.Color
				fmt.Fprintf(w, "%s %s\n", col.Dim("charter"), col.Bold(res.Charter))
				if res.Pulled {
					fmt.Fprintf(w, "  %s forward to origin's commit\n", col.Green("moved"))
				}
				if res.Committed {
					fmt.Fprintf(w, "  %s the files on disk as %s\n", col.Green("committed"), short(res.Commit))
				} else {
					fmt.Fprintln(w, "  "+col.Dim("nothing to commit"))
				}
				for _, u := range res.Earlier {
					fmt.Fprintf(w, "  %s %s\n", col.Yellow("an earlier commit, pushed as asked:"), u.String())
				}
				if more := res.EarlierCount - len(res.Earlier); more > 0 {
					fmt.Fprintf(w, "  %s\n", col.Yellow(fmt.Sprintf("and %d more earlier commit(s)", more)))
				}
				if len(res.Changed) > 0 {
					what := "sent to origin"
					switch {
					case !res.HasRemote:
						what = "committed (a local charter: there is no origin to send it to)"
					case !res.Pushed:
						what = "not yet on origin"
					}
					fmt.Fprintf(w, "  %s\n", col.Dim(what+":"))
					for _, ch := range res.Changed {
						fmt.Fprintf(w, "    %s %s\n", ch.Status, printable(ch.Path))
					}
				}
				switch {
				case res.Pushed:
					fmt.Fprintf(w, "  %s\n", col.Green("pushed"))
				case res.Unpushed > 0:
					fmt.Fprintln(w, "  "+col.Yellow(fmt.Sprintf("%d commit(s) not yet pushed", res.Unpushed)))
				}
				printWorkspace(w, col, res.Workspace)
			})
		},
	}
	cmd.Flags().StringVar(&project, "project", "", projectUsage)
	cmd.Flags().StringVarP(&opts.Message, "message", "m", "", "commit message (default: charter sync from <machine>)")
	cmd.Flags().StringVar(&opts.Earlier, "earlier", "", "also push the commits the clone holds that origin does not have and this sync did not make, up to this commit: the one the clone is on, whole, as the refusal prints it")
	return cmd
}

func newInitCmd(out *cli.Output) *cobra.Command {
	var opts InitOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Give a project registered before the charter its charter, from what the config holds",
		Long: `Make the charter of a project that was registered before charters existed:
clone it from --remote, or make a local one, write charter.toml from the
ticket_prefix and the builders this machine's config holds for the project,
commit it as you, push it, and rewrite the config without the two keys and
with the charter's remote.

Where the remote already holds a charter, that one is taken, and the config's
ticket_prefix and builders must equal it: the command stops and names the
difference otherwise. It can be run again after a failure at any point, and a
run that finds everything done changes nothing. For a project whose config
already has the new shape and whose clone is missing, it clones the charter
from the remote the config names.

Rewriting the config drops the comments written into it by hand.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.Root()
			if err != nil {
				return err
			}
			res, err := Init(cmd.Context(), config.Paths{Root: root}, opts)
			if err != nil {
				return err
			}
			return out.Emit(res, func(w io.Writer) {
				col := out.Color
				fmt.Fprintf(w, "%s %s %s\n", col.Dim("charter"), col.Bold(res.Charter), col.Dim("(project "+res.Project+")"))
				switch {
				case res.Cloned:
					fmt.Fprintf(w, "  %s from %s\n", col.Green("cloned"), res.Remote)
				case res.Made:
					fmt.Fprintf(w, "  %s a local charter, with no remote\n", col.Green("made"))
				}
				if res.Wrote {
					fmt.Fprintf(w, "  %s %s from this machine's config, committed as %s\n", col.Green("wrote"), File, short(res.Commit))
				} else {
					fmt.Fprintf(w, "  %s the charter that was there, at %s\n", col.Dim("took"), short(res.Commit))
				}
				if res.Pushed {
					fmt.Fprintf(w, "  %s to %s\n", col.Green("pushed"), res.Remote)
				}
				if res.ConfigRewritten {
					fmt.Fprintf(w, "  %s config.toml: the project keeps its remotes there, and nothing else\n", col.Green("rewrote"))
				}
				builders := "none registered"
				if len(res.Builders) > 0 {
					builders = strings.Join(res.Builders, ", ")
				}
				fmt.Fprintf(w, "  %s %s  %s %s\n", col.Dim("prefix"), res.TicketPrefix, col.Dim("builders"), builders)
				if !res.Cloned && !res.Made && !res.Wrote && !res.Pushed && !res.ConfigRewritten {
					fmt.Fprintln(w, "  "+col.Dim("nothing to do: the charter and the config were already in place"))
				}
				printWorkspace(w, col, res.Workspace)
			})
		},
	}
	cmd.Flags().StringVar(&opts.Project, "project", "", projectUsage)
	cmd.Flags().StringVar(&opts.Remote, "remote", "", "git URL of the charter repo; omit for the one the config names, or for a local-only charter")
	return cmd
}
