// Package templatescmd holds the commands over the template tree:
// `templates`, `scaffold`, and `bootstrap`. They are a package apart from
// templates because they open a project's charter, and the charter reads
// package templates to check what a project overrides.
package templatescmd

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds `templates list`, `templates show`, `scaffold`, and
// `bootstrap`.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	const projectUsage = "the project whose charter's overrides count; without it, the text saasy carries"
	tmpl := &cobra.Command{Use: "templates", Short: "Inspect the templates: what saasy carries, and what a project overrides in its charter"}
	var listProject string
	list := &cobra.Command{
		Use:   "list",
		Short: "List every template and where it comes from: embedded, or the project's charter",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := setFor(cmd.Context(), out, listProject)
			if err != nil {
				return err
			}
			entries, err := templates.List(set)
			if err != nil {
				return err
			}
			return out.Emit(entries, func(w io.Writer) {
				for _, e := range entries {
					src := out.Color.Dim(string(e.Source))
					if e.Source == templates.SourceCharter {
						src = out.Color.Yellow(string(e.Source))
					}
					fmt.Fprintf(w, "%-9s %s\n", src, e.Name)
				}
				if listProject == "" {
					fmt.Fprintf(w, "\nwhat saasy carries; --project <name> shows what a project uses, its charter's overrides included\n")
				} else {
					fmt.Fprintf(w, "\nwhat project %s uses: a project overrides a template by committing its own under templates/ in its charter\n", listProject)
				}
			})
		},
	}
	list.Flags().StringVar(&listProject, "project", "", projectUsage)
	tmpl.AddCommand(list)
	var showProject string
	show := &cobra.Command{
		Use:   "show <name>",
		Short: "Print the text of one template, byte for byte: saasy's own, or what a project uses with --project",
		Long: `Print the text of one template, byte for byte and nothing else. The name is
the one 'saasy templates list' prints. Without --project it is the text saasy
carries; with --project it is what that project uses: its charter's override
when it has one, at the commit the clone is on, else the text saasy carries.
In a charter's override, a character that draws nothing or moves what is
drawn, but a line end or a tab, is written out as its number, \u{001b};
--json carries the text as it is, each such character a JSON escape.
Nothing on disk changes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := setFor(cmd.Context(), out, showProject)
			if err != nil {
				return err
			}
			shown, err := templates.Show(set, args[0])
			if err != nil {
				return err
			}
			return out.Emit(shown, func(w io.Writer) {
				io.WriteString(w, shownText(shown))
			})
		},
	}
	show.Flags().StringVar(&showProject, "project", "", projectUsage)
	tmpl.AddCommand(show)
	root.AddCommand(tmpl)

	const builderProjectUsage = "the builder's project; needed only when the name is registered in several"
	var dir, scaffoldProject string
	var force bool
	scaffold := &cobra.Command{
		Use:   "scaffold <builder>",
		Short: "Render the files a Builder's repo carries into a checkout: .saasy/ with its README, gate.toml, risk-areas.toml, and blueprints/",
		Long: `Render the files a Builder's repository carries, from the templates saasy
carries, into a checkout the Chief then commits. Everything goes into one
folder, .saasy/: its README, gate.toml, which names the commands the gate
runs, risk-areas.toml, the paths whose changes are boundary or core, and
blueprints/, the Builder's knowledge of the repository. The commands and the
risk areas start empty, for the Builder's first ticket to fill. Nothing else
in the repository is created or changed, and its root AGENTS.md and CLAUDE.md
stay its owners'. The Builder's instructions and its rules are not written
into the repository: they are passed to each session at launch. Existing
files are left alone unless --force is given.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := builderData(cmd.Context(), out, scaffoldProject, args[0])
			if err != nil {
				return err
			}
			if dir == "" {
				dir = "."
			}
			res, err := templates.Scaffold(dir, data, force)
			if err != nil {
				return err
			}
			return out.Emit(res, func(w io.Writer) {
				for _, f := range res.Written {
					fmt.Fprintf(w, "  %s %s\n", out.Color.Dim("wrote"), f)
				}
				for _, f := range res.Kept {
					fmt.Fprintf(w, "  %s %s %s\n", out.Color.Dim("kept "), f, out.Color.Dim("(exists; --force to overwrite)"))
				}
				fmt.Fprintf(w, "%s review, then commit in %s\n", out.Color.Dim("next:"), dir)
			})
		},
	}
	scaffold.Flags().StringVar(&dir, "dir", "", "the checkout to render into (default: current directory)")
	scaffold.Flags().BoolVar(&force, "force", false, "overwrite files that exist")
	scaffold.Flags().StringVar(&scaffoldProject, "project", "", builderProjectUsage)
	root.AddCommand(scaffold)

	var bootstrapProject, line, kind, track string
	var level int
	bootstrap := &cobra.Command{
		Use:   "bootstrap <builder> --level <level>",
		Short: "File the bootstrap ticket for a newly registered Builder that takes tasks: survey the repo, draft its blueprints and risk areas, fill its gate.toml",
		Long: `File the bootstrap ticket for a newly registered Builder that takes tasks,
never one kept for shadowing, ready, as ticket create files a task: at its
level, --level, required, 1 to 5 from the risk levels' table, and held to the
tier rule on the Builder's entry, refused above its tier, nothing filed, where
another Builder of its repository that takes tasks reaches it; its public
line, --public-line with --public-kind, both or neither, held to the line's
rules and required where the charter's [mirror] publishes the Builder's
repository; its track, --track, held to a track the studio's last synced
commit holds opened. Filed with no track where that commit holds the
studio's tracks, it is warned of, since the claim refuses it until ticket
update --track sets one.

Its text is saasy's own, which no charter overrides, and every run holds a
ticket's body to the project's ticket template: where that template would
refuse it, naming each section it asks for that the text lacks and each
heading of the text it has no section for, nothing is filed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("level") {
				if err := ticket.CheckLevel(level); err != nil {
					return err
				}
			}
			data, at, err := openBuilder(cmd.Context(), out, bootstrapProject, args[0])
			if err != nil {
				return err
			}
			// The bootstrap ticket is the binary's: no project overrides it.
			body, err := templates.Render(templates.Set{}, "ticket-bootstrap.md.tmpl", data)
			if err != nil {
				return err
			}
			text := strings.TrimRight(string(body), "\n")
			if err := checkBootstrapBody(at.charter, text); err != nil {
				return err
			}
			// The service of the same charter, at the same commit.
			svc, err := ticket.NewService(cmd.Context(), out, at.paths, at.project, at.charter)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			if err := svc.Refresh(cmd.Context()); err != nil {
				return err
			}
			// Its acceptance criteria are its body's list, where preflight
			// reads them; its level, its line, and its track held as create
			// holds a ready task's.
			tk := ticket.Ticket{
				Type:       ticket.TypeTask,
				To:         data.Builder.Name,
				Title:      "Bootstrap: survey " + data.Repo + " and draft its blueprints",
				Body:       text,
				Priority:   ticket.PriorityHigh,
				Level:      level,
				PublicLine: ticket.PublicLine{Text: line, Kind: kind},
				Track:      track,
			}
			if err := svc.CheckNew(cmd.Context(), tk); err != nil {
				return err
			}
			created, err := svc.Create(cmd.Context(), tk)
			if err != nil {
				return err
			}
			trackless := svc.Filed(cmd.Context(), created)
			return out.Emit(created, func(w io.Writer) {
				fmt.Fprintf(w, "%s  %s\n", out.Color.Bold(created.ID), created.Title)
				if trackless {
					fmt.Fprintf(w, "filed for builder %s at level %d; as warned, the claim refuses it until `saasy ticket update %s --track <id>` gives it a track\n", created.To, created.Level, created.ID)
					return
				}
				fmt.Fprintf(w, "filed for builder %s at level %d; it runs when the daemon or `saasy run %s` picks it up\n", created.To, created.Level, created.ID)
			})
		},
	}
	bootstrap.Flags().StringVar(&bootstrapProject, "project", "", builderProjectUsage)
	bootstrap.Flags().IntVar(&level, "level", 0, "the ticket's risk level, 1 to 5, from the risk levels' table: the level its pull request is expected at, which picks the Builder: a Builder whose entry's tier is below it does not take it. Required")
	bootstrap.Flags().StringVar(&line, "public-line", "", "the ticket's public line, its public commit's message: one past-tense sentence for a reader with no context, one line of at most 72 characters that each show, its one space the ASCII space and none at either end, given with --public-kind; required where the charter's [mirror] publishes the Builder's repository")
	bootstrap.Flags().StringVar(&kind, "public-kind", "", "the public line's kind, given with --public-line: one of "+strings.Join(ticket.PublicKinds, ", "))
	bootstrap.Flags().StringVar(&track, "track", "", "the studio track the ticket belongs to, by its ID: a track the studio's last synced commit holds opened")
	root.AddCommand(bootstrap)
}

// checkBootstrapBody holds the bootstrap ticket's body to the ticket template
// of ch, its project's, as preflight holds every body
// (templates.BodySections), so that a bootstrap no run could take is never
// filed: the body is saasy's own, which no charter overrides, and the
// template the charter's. Its refusal names each section the template asks
// for that the body lacks and each heading of the body the template has no
// section for.
func checkBootstrapBody(ch *charter.Charter, body string) error {
	raw, source, err := templates.Read(ch.Templates, templates.TicketFile)
	if err != nil {
		return err
	}
	sections, err := templates.TicketSections(raw)
	if err != nil {
		return err
	}
	doc := markdown.Parse([]byte(body))
	missing, unknown := templates.BodySections(sections, doc)
	if len(missing) == 0 && len(unknown) == 0 {
		return nil
	}
	var faults, own []string
	if len(missing) > 0 {
		faults = append(faults, "asks for "+inWords(missing)+", which the bootstrap's body has no level-two heading of")
	}
	if len(unknown) > 0 {
		var headings []string
		for _, sec := range unknown {
			headings = append(headings, fmt.Sprintf("%q (line %d)", "## "+sec.Text, sec.Line))
		}
		heading := "heading"
		if len(headings) > 1 {
			heading = "headings"
		}
		faults = append(faults, "has no section for the body's "+heading+" "+inWords(headings))
	}
	// A charter's section names are written out where a character draws
	// nothing, as preflight's refusals are.
	fault := cli.WrittenOut("the template " + strings.Join(faults, ", and "))
	if source != templates.SourceCharter {
		return fmt.Errorf("the ticket template saasy carries would refuse the bootstrap ticket at every run's preflight: %s; nothing was filed", fault)
	}
	for _, sec := range doc.Sections() {
		if sec.Level == 2 {
			own = append(own, sec.Text)
		}
	}
	return fmt.Errorf("project %s's ticket template, the charter's %s%s, would refuse the bootstrap ticket at every run's preflight: %s. The bootstrap's text is saasy's own, which no charter overrides, and the template the charter's, so nothing was filed: a template whose sections are the bootstrap's, %s, with %s or without, takes it; or file the survey with `saasy ticket create`, its body in the template's sections, from the text `saasy templates show ticket-bootstrap.md.tmpl` prints",
		ch.Project, charter.TemplatesDir, templates.TicketFile, fault, inWords(own), templates.SpecChangeSection)
}

// inWords lists items as a sentence does: a, b, and c.
func inWords(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}

// shownText is a template's text as `templates show` prints it: saasy's own
// byte for byte, and a charter's with every character that draws nothing or
// moves what is drawn, but a line feed and a tab, written out
// (cli.WrittenOutLines), since the committed text of the Builder's
// instructions, a spec, the hooks, or the budgets is whatever somebody
// committed.
func shownText(shown *templates.Shown) string {
	if shown.Source == string(templates.SourceCharter) {
		return cli.WrittenOutLines(shown.Text)
	}
	return shown.Text
}

// setFor is the templates a command reads with: with a project, what its
// charter overrides at the commit the clone is on (nothing is fetched, as for
// every command that only reads the charter); with none, the zero Set, which
// is what saasy carries.
func setFor(ctx context.Context, out *cli.Output, project string) (templates.Set, error) {
	if project == "" {
		return templates.Set{}, nil
	}
	root, err := config.Root()
	if err != nil {
		return templates.Set{}, err
	}
	cp := config.Paths{Root: root}
	cfg, err := config.Read(cp)
	if err != nil {
		return templates.Set{}, err
	}
	proj, ok := cfg.Projects[project]
	if !ok {
		return templates.Set{}, fmt.Errorf("project %q is not registered; registered: %s", project, strings.Join(cfg.ProjectNames(), ", "))
	}
	ch, err := charter.At(cp, project, proj).Open(ctx)
	if err != nil {
		return templates.Set{}, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	return ch.Templates, nil
}

// builderData loads the config and fills Data for one registered builder,
// from the charter of its project as the clone's commit holds it. An empty
// project means the only project whose charter registers a builder of that
// name.
func builderData(ctx context.Context, out *cli.Output, project, name string) (templates.Data, error) {
	data, _, err := openBuilder(ctx, out, project, name)
	return data, err
}

// opened is the charter a command opened for a Builder, with what a ticket
// service of the same project is made from: a command opens the charter
// once, and everything it does uses that one commit.
type opened struct {
	paths   config.Paths
	project config.Project
	charter *charter.Charter
}

// openBuilder is builderData that also hands back the charter it opened.
func openBuilder(ctx context.Context, out *cli.Output, project, name string) (templates.Data, opened, error) {
	var none templates.Data
	root, err := config.Root()
	if err != nil {
		return none, opened{}, err
	}
	cp := config.Paths{Root: root}
	cfg, err := config.Read(cp)
	if err != nil {
		return none, opened{}, err
	}
	ch, b, err := charter.BuilderFor(ctx, cp, cfg, project, name)
	if err != nil {
		return none, opened{}, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	project = ch.Project
	repo, err := vcs.RepoName(b.Remote)
	if err != nil {
		return none, opened{}, err
	}
	data := templates.Data{
		Project:      project,
		TicketPrefix: ch.TicketPrefix,
		Builder:      templates.Builder{Name: name, Kind: b.Kind, Remote: b.Remote, Harness: b.Harness, Policy: b.Policy},
		Repo:         repo,
		Root:         root,
		Studio:       cp.Studio(project),
		Workspace:    cp.Workspace(project),
		Chief:        ticket.Actor(),
		Date:         time.Now().UTC().Format("2006-01-02"),
	}
	return data, opened{paths: cp, project: cfg.Projects[project], charter: ch}, nil
}
