package charter

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// RegisterRosterCommands adds `roster`, `roster add`, `roster update`, and
// `tags` to the root.
func RegisterRosterCommands(root *cobra.Command, out *cli.Output) {
	var project string
	roster := &cobra.Command{
		Use:   "roster",
		Short: "Print saasy's model list beside the project's roster: each key, saasy's starting tier, and the project's own",
		Long: `Print saasy's model list beside the project's roster.toml: each key
(role;kind;harness;model;effort), saasy's starting tier for it and its reason,
and where the roster holds it, the project's tier, since, active, and by. The
roster's own lines saasy's list does not hold (by = "project", a model too new
for it) follow. --json carries the same.

Every table of charter.toml names an entry by its role, kind, harness, model,
and effort, and the charter's check refuses one that is not in the roster,
inactive, or at tier 0. "saasy roster add <key>" turns an entry on, and
"saasy roster update" takes saasy's newer starting tiers; any other change to
the roster is yours, through "saasy charter apply" or "sync".`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := clone(project)
			if err != nil {
				return err
			}
			ch, err := failedCheck(out, c, cmd.Context(), "saasy's list is printed without the project's lines")
			if err != nil {
				return err
			}
			if warning := ch.Warning(); warning != "" {
				out.Warnf("%s", warning)
			}
			lines := ch.RosterListing()
			return out.Emit(lines, func(w io.Writer) { printRoster(w, out.Color, lines) })
		},
	}
	roster.PersistentFlags().StringVar(&project, "project", "", projectUsage)
	roster.AddCommand(newRosterChangeCmd(out, &project, "add <key>...", "Turn entries on: saasy's starting tier and reason, since today, active, by saasy",
		`Turn the entry of each <key> on (role;kind;harness;model;effort, quoted,
since a shell reads ; itself), all in one commit: an entry the roster holds is
set active, its tier kept; one it does not is written with saasy's starting
tier and reason, since today, active = true, and by = "saasy". A key saasy's
list does not hold is refused: a model too new for it is your own line, by =
"project", through "saasy charter apply" or "sync". Only the lines of the
entries changed change; your comments and layout stay as they are.`, cobra.MinimumNArgs(1), Clone.RosterAdd))
	roster.AddCommand(newRosterChangeCmd(out, &project, "update [<key>]", "Take saasy's newer starting tiers: one entry's, or each entry whose tier is still saasy's",
		`Take saasy's newer starting tier and reason: with a key, for that entry,
whatever its tier; without one, for each entry whose tier is still saasy's, by
= "saasy" and its reason ending "(saasy's starting tier N)" with N its tier,
and differs from saasy's newer one, its tier, since, and reason alone, so an
entry whose tier the project moved, and a reason you edited at saasy's tier,
are passed over. A tier that changes starts again since today. Only those
lines change; your comments and layout stay as they are.`, cobra.MaximumNArgs(1), Clone.RosterUpdate))
	tags := &cobra.Command{
		Use:   "tags",
		Short: "Print saasy's tag list by group, each word with its aliases, and the project's own words",
		Long: `Print saasy's tag list, by group (language, area, task): each word, and its
aliases, which are written as the word wherever a tag is written; then the
project's own words from charter.toml's [tags]. A Builder's tags = [...] and a
ticket's are held to these, at most 10, in GitHub's topics' format: lowercase
letters, digits, and hyphens, at most 50 characters. --json carries the same.
With no project registered, saasy's list alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var own config.ProjectTags
			c, err := clone(project)
			switch {
			case err != nil && project != "":
				return err
			case err == nil:
				ch, err := failedCheck(out, c, cmd.Context(), "saasy's list is printed without the project's own words")
				if err != nil {
					return err
				}
				own = ch.Tags
			}
			groups := TagListing(own)
			return out.Emit(groups, func(w io.Writer) { printTags(w, out.Color, groups) })
		},
	}
	tags.Flags().StringVar(&project, "project", "", projectUsage)
	root.AddCommand(roster, tags)
}

// failedCheck opens the clone's charter for `saasy roster` and `saasy tags`,
// which print saasy's lists whatever the charter holds: a charter that fails
// its check is said as a warning, with what is printed without it, and read
// as an empty one.
func failedCheck(out *cli.Output, c Clone, ctx context.Context, without string) (*Charter, error) {
	ch, err := c.Open(ctx)
	var check *CheckError
	if errors.As(err, &check) {
		out.Warnf("%v\n%s", err, without)
		return &Charter{Project: c.Project}, nil
	}
	return ch, err
}

// newRosterChangeCmd is `roster add` or `roster update`.
func newRosterChangeCmd(out *cli.Output, project *string, use, summary, long string, args cobra.PositionalArgs, change func(Clone, context.Context, []string, RosterOptions) (RosterResult, error)) *cobra.Command {
	var opts RosterOptions
	cmd := &cobra.Command{
		Use:   use,
		Short: summary,
		Long: long + `

It shows each change and the roster's lines that go and come, and asks yes or
no on the terminal; on yes it commits as you and pushes, as "saasy charter
apply" does. It is refused from a session, and without a terminal.`,
		Args: args,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := clone(*project)
			if err != nil {
				return err
			}
			opts.In, opts.Out, opts.IsTerminal = cmd.InOrStdin(), out.Stdout, terminal
			res, err := change(c, cmd.Context(), args, opts)
			if err != nil {
				return err
			}
			if res.PushWarning != "" {
				out.Warnf("%s", res.PushWarning)
			}
			return out.Emit(res, func(w io.Writer) {
				if res.Declined {
					return
				}
				fmt.Fprintf(w, "%s %s\n  %s %s\n", out.Color.Dim("charter"), out.Color.Bold(res.Charter), out.Color.Green("committed"), short(res.Commit))
				if res.Pushed {
					fmt.Fprintf(w, "  %s\n", out.Color.Green("pushed"))
				}
			})
		},
	}
	cmd.Flags().StringVarP(&opts.Message, "message", "m", "", "commit message (default: saasy roster <add|update> from <machine>)")
	return cmd
}

// RosterLine is one key of `saasy roster`: saasy's starting tier for it, and
// the roster's entry where it holds one.
type RosterLine struct {
	Key         config.Key `json:"key"`
	SaasyTier   *int       `json:"saasy_tier,omitempty"`
	SaasyReason string     `json:"saasy_reason,omitempty"`
	Project     *Entry     `json:"project,omitempty"`
}

// RosterListing is saasy's list beside the roster: every key of the list
// saasy gives a starting tier, and then the roster's own lines of the keys it
// gives none.
func (ch *Charter) RosterListing() []RosterLine {
	var lines []RosterLine
	for _, k := range config.ListedKeys() {
		tier, reason, ok := config.StartingTier(k)
		if !ok {
			continue
		}
		line := RosterLine{Key: k, SaasyTier: &tier, SaasyReason: reason}
		if e, ok := ch.Roster.Find(k); ok {
			line.Project = &e
		}
		lines = append(lines, line)
	}
	for _, e := range ch.Roster.sortedEntries() {
		if _, _, listed := config.StartingTier(e.Key); !listed {
			lines = append(lines, RosterLine{Key: e.Key, Project: &e})
		}
	}
	return lines
}

func printRoster(w io.Writer, col cli.Palette, lines []RosterLine) {
	width := 0
	for _, l := range lines {
		width = max(width, len(l.Key.String()))
	}
	fmt.Fprintf(w, "%s %s\n", col.Dim(fmt.Sprintf("%-*s", width, "key")), col.Dim("saasy's tier and reason | the project's"))
	for _, l := range lines {
		saasys := col.Dim("not in saasy's list")
		if l.SaasyTier != nil {
			saasys = fmt.Sprintf("%d %s", *l.SaasyTier, col.Dim(l.SaasyReason))
		}
		theirs := ""
		if e := l.Project; e != nil {
			state := col.Green("active")
			if !e.Active {
				state = col.Yellow("inactive")
			}
			theirs = fmt.Sprintf(" | %s %d since %s, %s, by %s", col.Bold("tier"), e.Tier, e.Since, state, e.By)
		}
		fmt.Fprintf(w, "%s %s%s\n", fmt.Sprintf("%-*s", width, l.Key), saasys, theirs)
	}
}

// TagGroup is one group of `saasy tags`: saasy's words and the project's.
type TagGroup struct {
	Group string           `json:"group"`
	Words []config.TagWord `json:"words"`
	Own   []string         `json:"own"`
}

// TagListing is saasy's tag list by group, with the project's own words.
func TagListing(own config.ProjectTags) []TagGroup {
	var out []TagGroup
	for _, g := range config.TagGroups {
		words := own.Groups()[g]
		if words == nil {
			words = []string{}
		}
		out = append(out, TagGroup{Group: g, Words: config.Tags[g], Own: words})
	}
	return out
}

func printTags(w io.Writer, col cli.Palette, groups []TagGroup) {
	for _, g := range groups {
		fmt.Fprintln(w, col.Bold(g.Group))
		width := 0
		for _, t := range g.Words {
			width = max(width, len(t.Word))
		}
		for _, t := range g.Words {
			fmt.Fprintf(w, "  %-*s %s\n", width, t.Word, col.Dim(strings.Join(t.Aliases, ", ")))
		}
		if len(g.Own) > 0 {
			fmt.Fprintf(w, "  %s %s\n", col.Dim("the project's own:"), strings.Join(g.Own, ", "))
		}
	}
}

// RosterOptions are the flags and the terminal of `saasy roster add` and
// `update`, as ApplyOptions are apply's.
type RosterOptions struct {
	Message    string
	In         io.Reader
	Out        io.Writer
	IsTerminal func() bool
}

// RosterResult is what `saasy roster add` or `update` did.
type RosterResult struct {
	Project string `json:"project"`
	Charter string `json:"charter"`
	// Changes are the entries changed, one line each.
	Changes     []string `json:"changes"`
	Declined    bool     `json:"declined"`
	Commit      string   `json:"commit,omitempty"`
	Pushed      bool     `json:"pushed"`
	PushWarning string   `json:"push_warning,omitempty"`
}

// RosterAdd is `saasy roster add <key>...`: the entry of each key turned on,
// in one commit.
func (c Clone) RosterAdd(ctx context.Context, keys []string, opts RosterOptions) (RosterResult, error) {
	var ks []config.Key
	for _, key := range keys {
		k, err := config.ParseKey(key)
		if err != nil {
			return RosterResult{}, err
		}
		if slices.Contains(ks, k) {
			return RosterResult{}, fmt.Errorf("%s is named twice; name each key once", k)
		}
		ks = append(ks, k)
	}
	return c.changeRoster(ctx, opts, "add", func(r *Roster, day Day) ([]string, error) {
		var changes []string
		for _, k := range ks {
			change, err := r.turnOn(k, day)
			if err != nil {
				return nil, err
			}
			changes = append(changes, change)
		}
		return changes, nil
	})
}

// turnOn turns the entry of k on, and says how: an entry the roster holds
// set active, its tier kept; one it does not added at saasy's starting tier.
func (r *Roster) turnOn(k config.Key, day Day) (string, error) {
	if err := config.CheckKey(k); err != nil {
		return "", err
	}
	for i, e := range r.Entries {
		switch {
		case e.Key != k:
			continue
		case e.Active:
			return "", fmt.Errorf("entry %s is active already, at tier %d: there is nothing to turn on", k, e.Tier)
		}
		r.Entries[i].Active = true
		if e.Tier == 0 {
			return fmt.Sprintf("%s set active, its tier 0 kept: at tier 0 it is retired and still takes no work; `saasy roster update '%s'` takes saasy's starting tier", k, k), nil
		}
		return fmt.Sprintf("%s turned on, its tier %d kept", k, e.Tier), nil
	}
	e, ok := StartingEntry(k, day)
	if !ok {
		return "", fmt.Errorf("%s is not a key of saasy's list (`saasy roster` prints it). %s", k, turnOn(k))
	}
	r.Entries = append(r.Entries, e)
	return fmt.Sprintf("%s added at saasy's starting tier %d (%s), since %s, active, by %s", k, e.Tier, e.Reason, e.Since, BySaasy), nil
}

// RosterUpdate is `saasy roster update [<key>]`: saasy's newer starting
// tiers, for key's entry, or for each entry whose tier is still saasy's and
// differs from saasy's newer one, its tier, since, and reason alone, so that
// a reason the person edited at saasy's tier stays as written.
func (c Clone) RosterUpdate(ctx context.Context, keys []string, opts RosterOptions) (RosterResult, error) {
	var only *config.Key
	if len(keys) > 0 {
		k, err := config.ParseKey(keys[0])
		if err != nil {
			return RosterResult{}, err
		}
		only = &k
	}
	return c.changeRoster(ctx, opts, "update", func(r *Roster, day Day) ([]string, error) {
		var changes []string
		found := false
		for i, e := range r.Entries {
			if only != nil && e.Key != *only || only == nil && !e.saasys() {
				continue
			}
			found = true
			tier, reason, listed := config.StartingTier(e.Key)
			if !listed {
				return nil, fmt.Errorf("entry %s is not a key of saasy's list, and has no starting tier to take", e.Key)
			}
			want := saasysReason(tier, reason)
			if e.Tier == tier && (only == nil || e.Reason == want && e.By == BySaasy) {
				continue
			}
			changes = append(changes, fmt.Sprintf("%s: tier %d to %d, reason %q", e.Key, e.Tier, tier, want))
			if e.Tier != tier {
				r.Entries[i].Since = day
			}
			r.Entries[i].Tier, r.Entries[i].Reason, r.Entries[i].By = tier, want, BySaasy
		}
		switch {
		case only != nil && !found:
			return nil, fmt.Errorf("the roster holds no entry %s: `saasy roster add '%s'` turns it on", *only, *only)
		case len(changes) == 0:
			return nil, errors.New("every entry it would take is at saasy's starting tier already: there is nothing to update")
		}
		return changes, nil
	})
}

// changeRoster makes one change to the roster as `charter apply` makes one
// to the charter: refused from a session and with no terminal, and on a
// charter with uncommitted changes or commits origin lacks; the new roster
// laid over the commit and checked as a charter, each change and the lines
// that go and come shown, yes asked, and on yes committed as the person,
// written into the folder, and pushed. Nothing on disk changes before the
// yes. change makes the change on the commit's roster, saying each one, or
// refuses it; the text is changed in place (inPlace), so the lines shown are
// the change committed and nothing else of the person's file moves.
func (c Clone) changeRoster(ctx context.Context, opts RosterOptions, what string, change func(*Roster, Day) ([]string, error)) (RosterResult, error) {
	res := RosterResult{Project: c.Project, Charter: c.Dir, Changes: []string{}}
	if v := os.Getenv(config.EnvSession); v != "" {
		return res, fmt.Errorf("saasy roster %s is not run from a session (%s is set): the roster is the Chief's, changed from your own terminal; a session proposes a change in the workspace's %s/, which `saasy charter apply` applies. Nothing was changed", what, config.EnvSession, DraftDir)
	}
	if opts.IsTerminal == nil || !opts.IsTerminal() {
		return res, fmt.Errorf("`saasy roster %s` asks yes or no on a terminal before it changes the roster, and there is none here. Nothing was changed; run it from your own terminal", what)
	}
	if err := c.guard(ctx); err != nil {
		return res, err
	}
	head, err := c.repo.Head(ctx)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if head == "" {
		return res, fmt.Errorf("the charter of project %s, at %s, has no commit; `saasy charter init --project %s` writes its first one", c.Project, c.Dir, c.Project)
	}
	held, err := c.checkCommit(ctx, head)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if uncommitted, err := c.uncommitted(ctx, held); err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	} else if len(uncommitted) > 0 {
		return res, fmt.Errorf("the charter of project %s has uncommitted changes (%s), and the roster is changed over the commit: commit them first with `saasy charter sync`, or put the files in %s back as the commit has them. Nothing was changed", c.Project, paths(uncommitted), c.Dir)
	}
	pull, err := c.pull(ctx)
	if err != nil {
		return res, fmt.Errorf("nothing was changed: %w", err)
	}
	if pull.HasRemote && pull.To != "" && !pull.Level() {
		return res, fmt.Errorf("the charter of project %s holds %d commit(s) its origin does not have, and the roster is changed over what origin holds: `saasy charter sync` lists them and pushes them when told to. Nothing was changed", c.Project, pull.Ahead)
	}
	before, err := c.repo.Head(ctx)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if held, err = c.checkCommit(ctx, before); err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	// The commit's files, every regular one saasy reads: the new commit is
	// built from these bytes and the new roster.
	all := map[string][]byte{}
	nodes := make([]node, 0, len(held.entries)+1)
	for path, e := range held.entries {
		kind := other
		switch {
		case e.Regular():
			kind = regular
		case e.Mode == "120000":
			kind = link
		case e.Mode == "160000":
			kind = submodule
		}
		if path != RosterFile {
			nodes = append(nodes, node{Path: path, Kind: kind})
		}
		if kind != regular || !mayHold(path) {
			continue
		}
		raw, err := c.repo.Blob(ctx, e, maxFile)
		if err != nil {
			return res, fmt.Errorf("the charter of project %s: %s: %w", c.Project, printable(path), err)
		}
		all[path] = raw
	}
	was := all[RosterFile]
	roster, _, err := ParseRoster(was, rosterToday())
	if err != nil {
		return res, fmt.Errorf("the charter of project %s, at %s: %w. Mend it through `saasy charter apply` or `sync` first. Nothing was changed", c.Project, short(before), err)
	}
	roster.missing = false
	day := DayOf(rosterToday())
	old := slices.Clone(roster.Entries)
	if res.Changes, err = change(roster, day); err != nil {
		return res, fmt.Errorf("%w. Nothing was changed", err)
	}
	now, err := inPlace(was, old, roster.Entries)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s, at %s: %w. Nothing was changed", c.Project, short(before), err)
	}
	all[RosterFile] = now
	nodes = append(nodes, node{Path: RosterFile, Kind: regular})
	if got := checkFiles(c.here(), nodes, all); len(got.problems) > 0 {
		return res, &CheckError{Project: c.Project, What: "the commit " + short(before) + " with the roster changed", Problems: got.problems, Fix: "Nothing was changed. Mend the rest through `saasy charter apply` or `sync`, and run this again." + got.blocks}
	}

	fmt.Fprintf(opts.Out, "charter %s, at %s, its %s changed:\n", c.Dir, short(before), RosterFile)
	for _, line := range res.Changes {
		fmt.Fprintf(opts.Out, "  %s\n", whole(line))
	}
	for _, line := range lineDiff(was, now) {
		fmt.Fprintf(opts.Out, "    %s\n", line)
	}
	fmt.Fprintln(opts.Out, "  Every line that goes (-) and comes (+) is shown, whole.")
	fmt.Fprint(opts.Out, "Commit this as you and push it? Type yes to change the roster, anything else to stop: ")
	answer, err := bufio.NewReader(opts.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return res, fmt.Errorf("reading the answer: %w; nothing was changed", err)
	}
	if strings.TrimSpace(answer) != "yes" {
		res.Declined = true
		fmt.Fprintln(opts.Out, "Nothing was changed.")
		return res, nil
	}
	message := opts.Message
	if message == "" {
		message = "saasy roster " + what + " from " + config.Machine()
	}
	if res.Commit, err = c.repo.CommitFiles(ctx, before, all, message); err != nil {
		return res, fmt.Errorf("committing the charter of project %s: %w", c.Project, err)
	}
	if err := c.writeInto(map[string][]byte{RosterFile: now}); err != nil {
		return res, fmt.Errorf("the charter of project %s is committed as %s, and its folder could not be brought in line: %w. `saasy charter status` says what differs", c.Project, short(res.Commit), err)
	}
	if pull.HasRemote {
		var sync SyncResult
		if err := c.push(ctx, &sync, pull.Origin, res.Commit); err != nil {
			return res, err
		}
		res.Pushed, res.PushWarning = sync.Pushed, sync.PushWarning
	}
	return res, nil
}
