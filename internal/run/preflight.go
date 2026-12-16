package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/hook"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Preflight checks a ticket, and the spec it names, against what the
// Architect owns, before a run is claimed. It is plain code
// with no model call, it opens the studio and never a code repo, and it takes
// milliseconds: a ticket that points at nothing is refused here instead of
// after a Builder session. `saasy spec check` runs the spec's half by hand
// while a spec is being written.
//
// It is one of the refusals a run makes before its claim, which Driver
// lists. A ticket that passes it can still be refused: among the others is
// the bound's rule, that run_timeout is above timeout and check_timeout
// together (bound), judged after preflight once the Builder's limits are laid
// under the ticket's.
//
// What it reads is the studio, which the Architect's session writes. Every
// file is opened inside a root on the studio's folder, so a link that leads
// out of it is not followed, and is read up to a bound.

// Problem is one thing preflight found: where, and what would be accepted.
type Problem struct {
	// Where is the ticket, or a file of the studio by its path from the
	// studio's top folder.
	Where string `json:"where"`
	What  string `json:"what"`
}

func (p Problem) String() string { return p.Where + ": " + p.What }

// maxStudioFile bounds one studio file preflight reads.
const maxStudioFile = 2 << 20

// The folders of a studio preflight names, the specs' folder by its path
// from the studio's top with its slash, the file a spec kept as a folder
// opens at, and the living specs' index, from the studio's layout.
const (
	blueprintsDir = config.StudioBlueprintsDir
	specsDir      = config.StudioSpecsDir
	specsBase     = blueprintsDir + "/" + specsDir + "/"
	indexFile     = config.StudioIndexFile
	specsIndex    = blueprintsDir + "/" + config.StudioSpecsIndexFile
)

// strayRefusal says that a folder of the specs' folder no S-number names is
// no spec.
const strayRefusal = "it is a folder whose name is no S-number, which an old spec's folder is named by, and a living spec is one Markdown file, " + specsDir + "/<name>.md: name that file, or an old spec's folder by its S-number"

// oldSpecSections are the sections an old spec, an S-folder or an S-file, is
// held to until the old specs go: the level-two headings of the spec
// template they were written from.
var oldSpecSections = []string{"Purpose", "Scope", "Inputs", "Steps", "Out of scope", "Open questions"}

// indexRefusal says that the living specs' index is no spec.
const indexRefusal = "it is the index `saasy studio sync` writes of the living specs, and no spec: name a living spec, " + specsDir + "/<name>.md, or an old spec's folder or file"

// Studio is a project's studio as preflight reads it.
type Studio struct {
	// Dir is the studio's top folder (config.Paths.Studio).
	Dir string
	// Builders are the project's registered Builders, and KeptForShadowing
	// those of them the charter keeps for shadowing
	// (config.Builders.KeptForShadowing), to whom no task is run.
	Builders         []string
	KeptForShadowing map[string]bool
	// Budgets is the size-budget table.
	Budgets templates.Budgets
	// Sections are the sections a living spec holds, each once and in their
	// order: the level-two headings of the spec template, the charter's or
	// the built-in (templates.SpecSections); and Statements those of them
	// that hold statements (templates.StatementSections).
	Sections, Statements []string
	// Prefix is the project's ticket prefix, of the backlog ticket a living
	// spec's Test: line names in place of a test; "" holds no ticket to be
	// one.
	Prefix string
	// TicketSections are the sections a ticket's body is held to: the
	// level-two headings of the ticket template, the charter's or the
	// built-in, Inputs and Acceptance among them (templates.TicketSections).
	TicketSections []string
	// Place is the one lookup of a ticket's entry and its tier, its Builder's
	// table with its --model or --effort laid over it, held to the charter's
	// roster (charter.Charter.Place), which the tier rule
	// judges the ticket's level against (ticket.TierRule); nil checks neither.
	Place func(to, model, effort string) (charter.Placement, error)
	// Publishes reports whether the charter's [mirror] publishes the
	// repository of the Builder named (charter.Charter.Publishes), whose
	// tasks carry a public line (ticket.LineMissing); nil publishes none.
	Publishes func(builder string) bool
	// Tracks is what the studio's last synced commit holds of its tracks
	// (ReadTracks), which holds every task to a track once it holds any; its
	// zero value holds none, and nothing is checked.
	Tracks SyncedTracks
}

// SyncedTracks is whether the studio's last synced commit holds a tracks'
// folder, Held, that commit as a message names it, Where, and why it could
// not be read, Err, which only a task with no track is refused for.
type SyncedTracks struct {
	Held  bool
	Where string
	Err   error
}

// ReadTracks reads whether the studio of project holds its tracks at its last
// synced commit, origin's (its remote) or its own, found as the sync finds it
// (studioindex.LastSynced): through git, read-only, the tracks' folder alone
// (studioindex.TrackFolders). A studio that is no git repository holds none.
func ReadTracks(ctx context.Context, p config.Paths, project, remote string) SyncedTracks {
	dir := p.Studio(project)
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return SyncedTracks{}
	}
	repo := vcs.Repo{Dir: dir, Held: true, Origin: remote}
	if err := repo.Guard(ctx); err != nil {
		return SyncedTracks{Err: err}
	}
	synced, err := studioindex.LastSynced(ctx, repo)
	if err != nil {
		return SyncedTracks{Err: err}
	}
	_, held, err := studioindex.TrackFolders(ctx, repo, synced)
	if err != nil {
		return SyncedTracks{Err: fmt.Errorf("could not read the tracks %s (%s) holds: %w", synced.Where, synced.At, err)}
	}
	return SyncedTracks{Held: held, Where: synced.Where + " (" + synced.At + ")"}
}

// ClaimStudio is OpenStudio of the project ch is the charter of, with what
// preflight takes beyond the templates: the Builders it keeps for shadowing,
// the charter's one lookup of an entry and its tier (Place) and its [mirror]
// (Publishes), and what the studio's last synced commit holds of its tracks,
// its remote the machine config's (ReadTracks). A run's claim, a gate judged
// again, a shadow, and `saasy spec check --ticket` each check a ticket against
// it.
func ClaimStudio(ctx context.Context, p config.Paths, remote string, ch *charter.Charter) (Studio, error) {
	s, err := OpenStudio(p, ch.Templates, ch.Builders.Names(), ch.Project)
	if err != nil {
		return s, err
	}
	s.KeptForShadowing = ch.Builders.KeptForShadowing()
	s.Place, s.Publishes, s.Prefix = ch.Place, ch.Publishes, ch.TicketPrefix
	s.Tracks = ReadTracks(ctx, p, ch.Project, remote)
	return s, nil
}

// studioRemote is the studio's origin the machine config names for project,
// "" for none.
func studioRemote(cfg *config.Config, project string) string {
	if cfg == nil {
		return ""
	}
	return cfg.Projects[project].StudioRemote
}

// OpenStudio builds the Studio of a registered project. set are the
// templates of its charter, and builders its registered Builders, as the
// charter names them: both of the one commit the command opened. It reads the
// spec template's sections and the ticket template's, and refuses either
// template where preflight would have nothing to hold a spec or a ticket to.
func OpenStudio(p config.Paths, set templates.Set, builders []string, name string) (Studio, error) {
	budgets, err := hook.LoadBudgets(set)
	if err != nil {
		return Studio{}, err
	}
	raw, _, err := templates.Read(set, templates.SpecFile)
	if err != nil {
		return Studio{}, err
	}
	sections, statements := templates.SpecSections(raw), templates.StatementSections(raw)
	switch {
	case len(sections) == 0:
		return Studio{}, errors.New("the spec template has no level-two heading, so preflight has no required section to check a spec for; restore spec.md.tmpl")
	case len(statements) == 0:
		return Studio{}, errors.New("the spec template shows no example statement under any level-two heading, so preflight would read no heading of a living spec as one that holds statements; restore spec.md.tmpl")
	}
	raw, _, err = templates.Read(set, templates.TicketFile)
	if err != nil {
		return Studio{}, err
	}
	tickets, err := templates.TicketSections(raw)
	if err != nil {
		return Studio{}, err
	}
	return Studio{Dir: p.Studio(name), Builders: builders, Budgets: budgets, Sections: sections, Statements: statements, TicketSections: tickets}, nil
}

// StudioCommit is the commit the project's studio is at, the HEAD of the
// folder OpenStudio reads its blueprints from, which a run copies at its
// claim and a shadow at its start and its end, descriptive only. The
// Architect's session writes the studio's files and not its git folder, which
// the floor closes to it; the studio is
// a held repository still (vcs.Repo.Held), as one a person writes, guarded
// before git runs there. A studio with no commit, or one that cannot be read,
// gives none, and why says so, for the run to say; nothing is refused for it.
func StudioCommit(ctx context.Context, p config.Paths, cfg *config.Config, project string) (commit, why string) {
	dir := p.Studio(project)
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return "", fmt.Sprintf("the studio at %s is no git repository, so no studio commit is written on the run's record", dir)
	}
	repo := vcs.Repo{Dir: dir, Held: true, Origin: studioRemote(cfg, project)}
	head, err := "", repo.Guard(ctx)
	if err == nil {
		head, err = repo.Head(ctx)
	}
	switch {
	case err != nil:
		return "", fmt.Sprintf("the studio's commit could not be read, so none is written on the run's record: %v", err)
	case head == "":
		return "", fmt.Sprintf("the studio at %s has no commit, so none is written on the run's record", dir)
	}
	return head, ""
}

// InputsDigest is the fingerprint of what the ticket's Inputs hand a run of
// the studio, which a run copies at its claim and a shadow at its start and
// its end: each studio file its spec and blueprints rows name,
// a spec row naming a folder by every file CheckSpec reads of it (specFiles)
// and a row naming one file by that file alone, once, in path
// order, its path, its length, and its bytes as the file stands on disk,
// under one SHA-256, in lower-case hex; a ticket that names no studio file
// gives the digest of none. A file that cannot be read gives none, and why
// says so, for the run to say; nothing is refused for it.
func (s Studio) InputsDigest(t *ticket.Ticket) (digest, why string) {
	none := func(format string, args ...any) (string, string) {
		return "", fmt.Sprintf(format, args...) + ", so no inputs_digest is written on the run's record"
	}
	rows, _, err := ParseInputs(t.Body)
	if err != nil {
		return none("the ticket's Inputs table cannot be read (%v)", err)
	}
	var paths []string
	for _, row := range rows {
		source, _, named := strings.Cut(strings.ToLower(row.Source), ":")
		if named || source != SourceSpec && source != SourceBlueprints {
			continue
		}
		rel, ok := inStudio(blueprintsDir, row.File)
		if !ok {
			return none("the Inputs row %s names no file of the studio", quote(printable(row.File)))
		}
		files := []string{rel}
		if source == SourceSpec && s.kind(rel) == "dir" {
			files = s.specFiles(rel)
		}
		for _, file := range files {
			if !contains(paths, file) {
				paths = append(paths, file)
			}
		}
	}
	sort.Strings(paths)
	sum := sha256.New()
	for _, rel := range paths {
		raw, err := s.read(rel)
		if err != nil {
			return none("the Inputs file %s cannot be read (%v)", printable(rel), err)
		}
		fmt.Fprintf(sum, "%s\x00%d\x00", rel, len(raw))
		sum.Write(raw)
	}
	return hex.EncodeToString(sum.Sum(nil)), ""
}

// ScanList is the studio's exact list for the gate's leak scan, read from the
// folder the run's blueprints and Inputs are read from, as it stands on disk
// (studioindex.ScanList): a run reads it at its claim, a shadow at its start,
// and a gate judged again at its own, each handing it to its gate. One that
// cannot be read is a problem naming its file, which refuses the run before
// its claim as preflight's do: no gate could scan the work.
func (s Studio) ScanList(ticketID string) (scan.List, error) {
	list, p := studioindex.ScanList(s.Dir)
	if p != nil {
		return scan.List{}, &PreflightError{Ticket: ticketID, Problems: []Problem{{Where: p.File,
			What: fmt.Sprintf("the leak scan's list of the studio's decision IDs and codes cannot be read, so no gate could scan the work: %s; %s", p.Text, p.Mend)}}}
	}
	return list, nil
}

// listOnto writes on a run's record the list its gate is handed: its
// fingerprint and its count, as the studio gave it.
func listOnto(rec *ticket.RunRecord, list scan.List) {
	n := list.Len()
	rec.ScanListDigest, rec.ScanListCount = list.Fingerprint(), &n
}

// read returns a studio file by its path from the studio's top folder.
func (s Studio) read(rel string) ([]byte, error) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", rel)
	}
	if info.Size() > maxStudioFile {
		return nil, fmt.Errorf("%s is %d bytes, more than preflight reads of one file", rel, info.Size())
	}
	return io.ReadAll(io.LimitReader(f, maxStudioFile))
}

// kind says what is at a path of the studio: "file", "dir", or "" for
// nothing, or for something a link leads out of the studio to.
func (s Studio) kind(rel string) string {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	info, err := root.Stat(rel)
	switch {
	case err != nil:
		return ""
	case info.IsDir():
		return "dir"
	case info.Mode().IsRegular():
		return "file"
	}
	return ""
}

// inStudio cleans a path written in a studio file, taken from the folder
// base, and reports whether it stays inside the studio.
func inStudio(base, written string) (string, bool) {
	if written == "" || path.IsAbs(written) || strings.ContainsRune(written, 0) {
		return "", false
	}
	rel := path.Clean(path.Join(base, written))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// CheckTicket is the ticket's half of preflight, and the spec's when the
// ticket names one. It reads the ticket's body through the markdown package,
// holds it to the ticket template's sections (checkSections), and asks a task
// for a Builder not kept for shadowing, for a criterion under its Acceptance
// heading, for its public line where the charter's [mirror] publishes its
// Builder's repository, and for its track once the studio's last synced
// commit holds tracks; a body's spec change it
// holds to the living spec its spec row names (checkChange). It returns the
// ticket's Inputs rows, which the run puts into the launch prompt, and every
// problem found; a ticket may be run when there is none.
func (s Studio) CheckTicket(t *ticket.Ticket) ([]Row, []Problem) {
	where := "ticket " + t.ID
	var problems []Problem
	add := func(format string, args ...any) {
		problems = append(problems, Problem{Where: where, What: fmt.Sprintf(format, args...)})
	}
	if t.Type != ticket.TypeTask {
		add("it is a %s; only a task is run", t.Type)
	}
	// A task's level, and the tier rule on its entry.
	level := ticket.LevelMissing(t)
	if level != nil {
		add("%v", level)
	}
	registered := contains(s.Builders, t.To)
	if !registered {
		add("its builder %q is not registered in the project (%s)", t.To, names(s.Builders))
	}
	// A task's Builder is never one kept for shadowing, whatever the charter
	// said when the task was addressed: the charter at this run's commit
	// judges it.
	if registered && t.Type == ticket.TypeTask && s.KeptForShadowing[t.To] {
		add("%s", ticket.KeptForShadowingProblem(t.ID, t.To))
	}
	if registered && s.Place != nil {
		p, err := s.Place(t.To, t.Model, t.Effort)
		switch {
		case err != nil && (t.Model != "" || t.Effort != ""):
			add("its --model or --effort: %v", err)
		case err != nil:
			add("its Builder's entry: %v", err)
		default:
			if _, _, err := ticket.TierRule(t, p); err != nil && level == nil && t.Type == ticket.TypeTask {
				add("%v", err)
			}
			// Its shadow, another Builder on its repository whose entry takes
			// work.
			if err := ticket.ShadowRule(t, p); err != nil {
				add("%v", err)
			}
		}
	}
	// A task whose Builder's repository the charter's [mirror] publishes
	// carries the line its public commit carries.
	if s.Publishes != nil {
		if err := ticket.LineMissing(t, s.Publishes(t.To)); err != nil {
			add("%v", err)
		}
	}
	// Once the studio's last synced commit holds its tracks, every task
	// belongs to one; the track a task names is not judged again, a merged or
	// closed track's tickets keeping its ID.
	if t.Type == ticket.TypeTask && t.Track == "" {
		switch {
		case s.Tracks.Err != nil:
			add("it has no track, and whether the studio's last synced commit holds tracks, which every task then belongs to, could not be read: %v", s.Tracks.Err)
		case s.Tracks.Held:
			add("it has no track, and %s holds the studio's tracks, one of which every task belongs to: `saasy ticket update %s --track <id>` sets it, bugs and upkeep going to a standing track", s.Tracks.Where, t.ID)
		}
	}
	// A ticket written before the threshold moved to the charter may hold the
	// old rounds key, which counts for nothing and is not run with.
	if t.Limits != nil && t.Limits.OldRounds != 0 {
		add("its limits hold rounds = %d: %v. `saasy ticket update %s --clear-limits` takes its limits away, and --limit sets the others again", t.Limits.OldRounds, config.OldRoundsRefused("limits."+config.OldRoundsKey), t.ID)
	}
	doc := markdown.Parse([]byte(t.Body))
	for _, what := range s.checkSections(doc) {
		add("%s", what)
	}
	if t.Type == ticket.TypeTask && !hasAcceptance(doc) {
		what := "it has no acceptance criterion: a task lists what a test or a reading can check when it is done, each a list item under its body's `## Acceptance` heading. A run with none has nothing for the gate or the Chief to hold it to"
		if slices.ContainsFunc(t.Acceptance, func(a string) bool { return strings.TrimSpace(a) != "" }) {
			what += ". The criteria the ticket kept from before in a field of their own are not read: move them into that list"
		}
		add("%s", what)
	}
	// A spec change is read against the spec the Inputs table's spec row
	// names, none where it has none.
	change := func(specs []Row, living *studioindex.Spec) {
		if sec, ok := section(doc, templates.SpecChangeSection); ok && s.hasSection(templates.SpecChangeSection) {
			for _, what := range s.checkChange(sec, specs, living) {
				add("%s", what)
			}
		}
	}
	sec, found := section(doc, inputsHeading)
	if !found {
		// Named with the sections it lacks.
		change(nil, nil)
		return nil, problems
	}
	rows, table, err := inputsIn(sec)
	switch {
	case err != nil:
		add("its Inputs table cannot be read: %v", err)
		return nil, problems
	case len(rows) == 0:
		add("line %d: its Inputs table has no row; name at least the code the Builder will change (a repo row)", table)
	}
	var specs []Row
	for _, row := range rows {
		problems = append(problems, s.checkRow(where, row, t.To)...)
		if strings.EqualFold(row.Source, SourceSpec) {
			specs = append(specs, row)
		}
	}
	var living *studioindex.Spec
	switch len(specs) {
	case 0:
	case 1:
		// A spec row that does not resolve, or names the living specs' index
		// or a folder no S-number names, has been named above; a spec that is
		// there is checked whole.
		if rel, ok := inStudio(blueprintsDir, specs[0].File); ok && strings.HasPrefix(rel, specsBase) && rel != specsIndex && s.kind(rel) != "" && !s.strayFolder(rel) {
			var found []Problem
			living, found = s.ReadSpec(specs[0].File)
			problems = append(problems, found...)
		}
	default:
		add("its Inputs table names %d specs; a ticket is built from one spec, or from none", len(specs))
	}
	change(specs, living)
	return rows, problems
}

// checkChange holds a body's spec change to the spec its spec rows name: with
// none, refused, since a spec change names the living spec it changes; with
// one naming a living spec's file, held strictly through
// studioindex.CheckSpecChange against living, the spec as it was read, nil
// where it could not be; with one naming an old spec, an S-file, an S-folder,
// or a file of one, left in its free form until its area's living spec lands.
// A row naming anything else, and a body naming several specs, are refused
// as rows, and the change is not read. Each problem names its line from the
// body's top.
func (s Studio) checkChange(change markdown.Section, specs []Row, living *studioindex.Spec) []string {
	switch len(specs) {
	case 0:
		return []string{fmt.Sprintf("its body's line %d: it holds a %s, and its Inputs table no spec row; a spec change names the living spec it changes in the ticket's spec row: add a spec row naming %s/<name>.md and the headings the change touches, or take the section out where no studio living spec changes", change.Line, templates.SpecChangeSection, specsDir)}
	case 1:
	default:
		return nil
	}
	if !namesLivingSpec(specs[0].File) {
		return nil
	}
	var out []string
	for _, p := range studioindex.CheckSpecChange(change, living) {
		out = append(out, "its body's "+p.Text+"; "+p.Mend)
	}
	return out
}

// namesLivingSpec reports whether file, a spec row's, names a living spec's file
// as checkChange holds a spec change against it: a Markdown file in the
// specs' folder itself, neither an old spec nor the specs' index.
func namesLivingSpec(file string) bool {
	rel, ok := inStudio(blueprintsDir, file)
	name, nested := strings.CutPrefix(rel, specsBase)
	return ok && nested && !strings.Contains(name, "/") && strings.HasSuffix(name, ".md") && !studioindex.OldSpec(name) && rel != specsIndex
}

// livingRow reports whether rows, a ticket's Inputs rows as preflight read
// them, hold one spec row, naming a living spec's file (namesLivingSpec): the
// ticket's spec-question then names its statement by an ID alone, and its
// spec change's statements are the ones its statements report names.
func livingRow(rows []Row) bool {
	var specs []Row
	for _, row := range rows {
		if strings.EqualFold(row.Source, SourceSpec) {
			specs = append(specs, row)
		}
	}
	return len(specs) == 1 && namesLivingSpec(specs[0].File)
}

// changeIDs are the IDs of the New and the Changed items of t's spec change
// that read (studioindex.ReadSpecChange), where its spec row names a living
// spec (livingRow), in their order; none otherwise, a ticket under an old
// spec among them, whose statements have no IDs.
func changeIDs(t *ticket.Ticket, rows []Row) []string {
	if !livingRow(rows) {
		return nil
	}
	sec, ok := section(markdown.Parse([]byte(t.Body)), templates.SpecChangeSection)
	if !ok {
		return nil
	}
	var ids []string
	for _, it := range studioindex.ReadSpecChange(sec) {
		if it.ID != "" && (it.Word == studioindex.WordNew || it.Word == studioindex.WordChanged) {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

// checkSections holds a ticket's body to the ticket template's sections
// (templates.BodySections), and says each section it lacks and each heading
// it holds that is none, all at once: each section of the template is a
// level-two heading of the body but the spec change, held only where it
// stands; a level-two heading the template lacks is refused, its words saying
// where its text goes; a heading below level two is free; and the order is
// not held, a section being the first level-two heading of its name wherever
// it stands.
func (s Studio) checkSections(doc markdown.Document) []string {
	listed := strings.Join(s.TicketSections, ", ")
	held := listed + ") as a level-two heading, in any order"
	if s.hasSection(templates.SpecChangeSection) {
		held += ", " + templates.SpecChangeSection + " only where a studio living spec changes"
	}
	missing, unknown := templates.BodySections(s.TicketSections, doc)
	var problems []string
	for _, name := range missing {
		problems = append(problems, fmt.Sprintf("its body has no %s section: a ticket's body holds each section of the ticket template (%s", name, held))
	}
	for _, sec := range unknown {
		problems = append(problems, fmt.Sprintf("line %d: its heading %q is no section of the ticket template (%s): %s; a heading below level two is free", sec.Line, "## "+sec.Text, listed, s.mend()))
	}
	return problems
}

// hasSection reports whether the ticket template has the section name.
func (s Studio) hasSection(name string) bool {
	return slices.ContainsFunc(s.TicketSections, func(x string) bool { return named(x, name) })
}

// mend says where the text under a heading the ticket template lacks goes,
// by the sections it has.
func (s Studio) mend() string {
	var into []string
	if s.hasSection(templates.SpecChangeSection) {
		into = append(into, "a lasting rule into "+templates.SpecChangeSection+", as a change to a studio living spec")
	}
	into = append(into, "a check into "+templates.AcceptanceSection)
	if s.hasSection("Notes") {
		into = append(into, "a hint into Notes")
	}
	return "move its text into one of them, " + strings.Join(into, ", ")
}

// hasAcceptance reports whether a ticket's body carries at least one
// acceptance criterion: a list item with text inside its `## Acceptance`
// section, at any depth there, none in code. The ticket's acceptance field,
// kept on an old record, is not read.
func hasAcceptance(doc markdown.Document) bool {
	sec, ok := section(doc, templates.AcceptanceSection)
	return ok && len(sec.Items()) > 0
}

// checkRow resolves one Inputs row. owner is the ticket's Builder, or "" for
// a row of a spec, which may name any registered Builder's repo.
func (s Studio) checkRow(where string, row Row, owner string) []Problem {
	var problems []Problem
	add := func(format string, args ...any) {
		problems = append(problems, Problem{Where: where, What: "Inputs row " + quote(row.File) + ": " + fmt.Sprintf(format, args...)})
	}
	source, builder, named := strings.Cut(strings.ToLower(row.Source), ":")
	switch source {
	case SourceRepo:
		// A file of a code repo. Preflight opens no repo: the Builder finds
		// out, in its clone.
		switch {
		case !named:
		case !contains(s.Builders, builder):
			add("its source names the repo of %q, which is not a registered builder (%s)", builder, names(s.Builders))
		case owner != "" && builder != owner:
			add("its source names the repo of %q, and this ticket's Builder is %q: a Builder reads its own repo and no other. What it needs from another repo goes into the blueprints, or into a ticket for that Builder", builder, owner)
		}
		if strings.TrimSpace(row.File) == "" {
			add("it names no file")
		}
		return problems
	case SourceBlueprints, SourceSpec:
		if named {
			add("source %q: only a repo row names a builder", row.Source)
			return problems
		}
	default:
		add("source %q is not one of %s, %s, %s", row.Source, SourceBlueprints, SourceSpec, SourceRepo)
		return problems
	}

	if strings.ContainsAny(row.File, "<>") {
		add("the file is still the template's placeholder")
		return problems
	}
	rel, ok := inStudio(blueprintsDir, row.File)
	if !ok || (rel != blueprintsDir && !strings.HasPrefix(rel, blueprintsDir+"/")) {
		add("the file is not a path under the studio's %s/", blueprintsDir)
		return problems
	}
	if source == SourceSpec && !strings.HasPrefix(rel, blueprintsDir+"/"+specsDir+"/") {
		add("a spec row names a file under %s/", specsDir)
		return problems
	}
	if source == SourceSpec && rel == specsIndex {
		add("%s", indexRefusal)
		return problems
	}
	if source == SourceSpec && s.strayFolder(rel) {
		add("%s", strayRefusal)
		return problems
	}
	kind := s.kind(rel)
	if kind == "dir" && source == SourceSpec {
		// A spec kept as a folder is named by the folder, and read from its
		// index.
		rel, kind = rel+"/"+indexFile, s.kind(rel+"/"+indexFile)
	}
	if kind != "file" {
		add("no such file in the studio (%s)", rel)
		return problems
	}
	raw, err := s.read(rel)
	if err != nil {
		add("%s cannot be read: %v", rel, err)
		return problems
	}
	// Its front matter set aside, so no line of it reads as a heading, and its
	// lines counted from the file's top.
	heads := headingTexts(markdown.ParseAfterFrontMatter(raw))
	if missing := missingSections(heads, row.Section); len(missing) > 0 {
		add("section %s is not a heading of %s; name a heading as it is written there, several separated by ';', or %q", quoteAll(missing), rel, Whole)
	}
	return problems
}

// CheckSpec is the spec's half of preflight. ref is the spec as an Inputs row
// names it, by its path under blueprints/: a living spec, a file
// "specs/<name>.md" directly in the specs folder not named by an S-number,
// held to the spec template (checkLiving); or, until the old specs go, an old
// spec, a file named by its S-number, "specs/<ID>-x.md", a spec kept as a
// folder named by its S-number, "specs/<ID>-x", or one file of such a
// folder, which stands for the folder, held to the old template's sections
// and its own Inputs table. The living specs' index is no spec, and a folder
// no S-number names is neither a living spec nor an old one.
func (s Studio) CheckSpec(ref string) []Problem {
	_, problems := s.ReadSpec(ref)
	return problems
}

// ReadSpec is CheckSpec with the living spec it read, as
// studioindex.CheckSpec reads one: nil for an old spec, or a living spec
// whose file could not be read.
func (s Studio) ReadSpec(ref string) (*studioindex.Spec, []Problem) {
	rel, ok := inStudio(blueprintsDir, ref)
	if !ok || !strings.HasPrefix(rel, specsBase) {
		return nil, []Problem{{Where: ref, What: fmt.Sprintf("a spec is a file or a folder under the studio's %s%s", blueprintsDir+"/", specsDir)}}
	}
	if rel == specsIndex {
		return nil, []Problem{{Where: rel, What: indexRefusal}}
	}
	// The spec is the first path element under specs/: a file, or a folder
	// whose index.md is its top.
	first, _, _ := strings.Cut(strings.TrimPrefix(rel, specsBase), "/")
	top := specsBase + first
	var files []string // every file of the spec, the index first
	var folder string
	switch s.kind(top) {
	case "file":
		if rel != top {
			return nil, []Problem{{Where: rel, What: "no such file in the studio"}}
		}
		if !studioindex.OldSpec(first) {
			return s.checkLiving(top)
		}
		files = []string{top}
	case "dir":
		if !studioindex.OldSpec(first) {
			return nil, []Problem{{Where: top, What: strayRefusal}}
		}
		folder = top
		index := top + "/" + indexFile
		if s.kind(index) != "file" {
			return nil, []Problem{{Where: top, What: "a spec kept as a folder has an " + indexFile + ", which holds its required sections or points at the files that do"}}
		}
		if rel != top && s.kind(rel) != "file" {
			return nil, []Problem{{Where: rel, What: "no such file in the studio"}}
		}
		files = s.specFiles(top)
	default:
		return nil, []Problem{{Where: top, What: "no such spec in the studio"}}
	}

	var problems []Problem
	docs := map[string]markdown.Document{}
	for _, file := range files {
		raw, err := s.read(file)
		if err != nil {
			problems = append(problems, Problem{Where: file, What: fmt.Sprintf("cannot be read: %v", err)})
			continue
		}
		doc := markdown.ParseAfterFrontMatter(raw)
		docs[file] = doc
		problems = append(problems, s.fileProblems(file, raw, doc)...)
	}

	// Every section the old template has: a level-two heading of the spec's
	// top file, or for a folder a file named for the section.
	index := files[0]
	inputsFile := index
	for _, name := range oldSpecSections {
		_, have := section(docs[index], name)
		if !have && folder != "" {
			own := folder + "/" + slug(name) + ".md"
			if _, read := docs[own]; read {
				have = true
				if named(name, inputsHeading) {
					inputsFile = own
				}
			}
		}
		if !have {
			what := fmt.Sprintf("the required section %q is missing: a spec has a level-two heading for each of %s", name, strings.Join(oldSpecSections, ", "))
			if folder != "" {
				what += fmt.Sprintf(" (in a folder, a file %s.md does as well)", slug(name))
			}
			problems = append(problems, Problem{Where: index, What: what})
		}
	}

	// The spec's own Inputs rows: the first table of the index's Inputs
	// section, or of the file named for the section, which is the section
	// whole.
	if doc, ok := docs[inputsFile]; ok {
		sec, found := section(doc, inputsHeading)
		if inputsFile != index {
			sec, found = doc.Whole(), true
		}
		if found {
			rows, _, err := inputsIn(sec)
			if err != nil {
				problems = append(problems, Problem{Where: inputsFile, What: fmt.Sprintf("its Inputs table cannot be read: %v", err)})
			}
			for _, row := range rows {
				problems = append(problems, s.checkRow(inputsFile, row, "")...)
			}
		}
	}
	return nil, problems
}

// checkLiving holds a living spec, file, to the spec template: its front
// matter, its headings, and its statements, by the check the sync holds it
// to (studioindex.CheckSpec), a Test: line naming a backlog ticket refusing
// nothing; and, as an old spec's files, to its size budget and its links. It
// returns the spec as the check read it, nil where its file could not be read.
func (s Studio) checkLiving(file string) (*studioindex.Spec, []Problem) {
	if !strings.HasSuffix(file, ".md") {
		return nil, []Problem{{Where: file, What: "a living spec is a Markdown file, " + specsDir + "/<name>.md"}}
	}
	raw, err := s.read(file)
	if err != nil {
		return nil, []Problem{{Where: file, What: fmt.Sprintf("cannot be read: %v", err)}}
	}
	problems := s.fileProblems(file, raw, markdown.ParseAfterFrontMatter(raw))
	spec, found := studioindex.CheckSpec(raw, studioindex.SpecForm{Sections: s.Sections, Statements: s.Statements, Prefix: s.Prefix})
	for _, p := range found {
		if p.Kind != studioindex.TestOwed {
			problems = append(problems, Problem{Where: file, What: p.Text + "; " + p.Mend})
		}
	}
	return &spec, problems
}

// strayFolder reports whether rel, a path from the studio's top, is a folder
// of the specs' folder no S-number names, or a path inside one: no living
// spec, which is one file, and no old spec.
func (s Studio) strayFolder(rel string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(rel, specsBase), "/")
	return strings.HasPrefix(rel, specsBase) && first != "" && !studioindex.OldSpec(first) && s.kind(specsBase+first) == "dir"
}

// fileProblems are what preflight finds of any file of a spec: past its tier
// budget, and each link to a studio path that leads out of the studio or to
// nothing.
func (s Studio) fileProblems(file string, raw []byte, doc markdown.Document) []Problem {
	var problems []Problem
	if warning := hook.SizeCheck(s.Budgets, file, raw); warning != "" {
		problems = append(problems, Problem{Where: file, What: strings.TrimPrefix(warning, file+" ")})
	}
	for _, target := range links(doc) {
		to, ok := inStudio(path.Dir(file), target)
		switch {
		case !ok:
			problems = append(problems, Problem{Where: file, What: fmt.Sprintf("the link to %s leads out of the studio", quote(target))})
		case s.kind(to) == "":
			problems = append(problems, Problem{Where: file, What: fmt.Sprintf("the link to %s is dangling: no %s in the studio", quote(target), to)})
		}
	}
	return problems
}

// specFiles are the files of a spec kept as a folder that CheckSpec reads, and
// InputsDigest digests: its index first, then every other Markdown file
// directly in it.
func (s Studio) specFiles(folder string) []string {
	index := folder + "/" + indexFile
	return append([]string{index}, s.markdownIn(folder, index)...)
}

// markdownIn lists the Markdown files directly in a folder of the studio,
// sorted, leaving out skip.
func (s Studio) markdownIn(folder, skip string) []string {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), folder)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		file := folder + "/" + e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") && file != skip {
			files = append(files, file)
		}
	}
	sort.Strings(files)
	return files
}

// FindSpec turns what `saasy spec check` was given into a spec's path under
// blueprints/: that path itself; a living spec's name or its code, in any
// letter case; or an old spec's ID, which names the one old entry of specs/,
// an S-file or an S-folder, that starts with it up to a word's end (begins).
// The living specs' index is no spec, and a folder no S-number names is
// neither a living spec nor an old one.
func (s Studio) FindSpec(ref string) (string, error) {
	ref = strings.TrimSuffix(strings.TrimSpace(ref), "/")
	if rel, ok := inStudio(blueprintsDir, ref); ok && strings.HasPrefix(rel, specsBase) && s.kind(rel) != "" {
		switch {
		case rel == specsIndex:
			return "", fmt.Errorf("%s: %s", config.StudioSpecsIndexFile, indexRefusal)
		case s.strayFolder(rel):
			first, _, _ := strings.Cut(strings.TrimPrefix(rel, specsBase), "/")
			return "", fmt.Errorf("%s/%s: %s", specsDir, first, strayRefusal)
		}
		return strings.TrimPrefix(rel, blueprintsDir+"/"), nil
	}
	if ref == "" || strings.ContainsAny(ref, "/\\") {
		return "", fmt.Errorf("no spec %q in the studio: give a path under %s/ such as %s/<name>.md, a living spec's name or code, or an old spec's ID", ref, blueprintsDir, specsDir)
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), blueprintsDir+"/"+specsDir)
	if err != nil {
		return "", fmt.Errorf("the studio has no %s/%s folder: %w", blueprintsDir, specsDir, err)
	}
	var matches []string
	stray := ""
	for _, e := range entries {
		name := e.Name()
		stem := strings.TrimSuffix(name, ".md")
		switch {
		case !e.IsDir() && stem == name, !e.IsDir() && name == indexFile:
		case studioindex.OldSpec(name):
			if begins(stem, ref) {
				matches = append(matches, specsDir+"/"+name)
			}
		case e.IsDir():
			if strings.EqualFold(name, ref) {
				stray = name
			}
		case strings.EqualFold(stem, ref):
			matches = append(matches, specsDir+"/"+name)
		default:
			// A living spec named by its code, read from its front matter.
			if raw, err := s.read(blueprintsDir + "/" + specsDir + "/" + name); err == nil {
				if code := studioindex.HeldIn(stem, raw).Code; code != "" && strings.EqualFold(code, ref) {
					matches = append(matches, specsDir+"/"+name)
				}
			}
		}
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case len(matches) == 0 && stray != "":
		return "", fmt.Errorf("%s/%s: %s", specsDir, stray, strayRefusal)
	case len(matches) == 0:
		return "", fmt.Errorf("no spec in %s/%s starts with %q, and no living spec there has it as its name or its code", blueprintsDir, specsDir, ref)
	}
	return "", fmt.Errorf("%q names more than one spec: %s", ref, strings.Join(matches, ", "))
}

// slug is a section's name as a file's: "Open questions" is open-questions.
func slug(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), "-")
}

func quote(s string) string { return "`" + s + "`" }

func quoteAll(list []string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = quote(s)
	}
	return strings.Join(out, ", ")
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func names(list []string) string {
	if len(list) == 0 {
		return "none registered"
	}
	return strings.Join(list, ", ")
}
