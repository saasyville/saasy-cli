package ticket

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Filing is what a person's filing gives beside the ticket's own fields: New
// for a new task's, `ticket create`'s and `templates bootstrap`'s, whose
// public line is required where the charter's [mirror] publishes its
// Builder's repository; and Track where it gives the task's track, which is
// then held to an opened track of the studio's last synced commit.
type Filing struct {
	New, Track bool
}

// CheckFiling is the one check of a task's public line and its track that
// `ticket create`, `ticket update`, and `templates bootstrap` file through, t
// the ticket as it would be written. The line is both its parts or neither,
// held to its rules alone (PublicLine.Check), never scanned here; a new task
// whose Builder's repository [mirror] publishes is refused without one
// (LineMissing). A track given is held to one the studio's last synced
// commit holds opened (checkTrack); none is required here, the claim
// requiring it. The bridge's filing never calls it: no Builder writes a
// line, and a Builder's task takes its run's ticket's track unchecked.
func (s *Service) CheckFiling(ctx context.Context, t Ticket, f Filing) error {
	typ := t.Type
	if typ == "" {
		typ = TypeTask
	}
	if typ != TypeTask && (t.PublicLine != PublicLine{} || t.Track != "") {
		return fmt.Errorf("--public-line, --public-kind, and --track are a task's, which is run and published; a %s takes none", typ)
	}
	if err := t.PublicLine.Check(); err != nil {
		return fmt.Errorf("%w: give --public-line \"<sentence>\" and --public-kind <kind>, both, its kind one of %s", err, strings.Join(PublicKinds, ", "))
	}
	if f.New && s.Publishes != nil {
		t.Type = typ
		if err := LineMissing(&t, s.Publishes(t.To)); err != nil {
			return err
		}
	}
	if f.Track {
		return s.checkTrack(ctx, t.Track)
	}
	return nil
}

// checkTrack holds a track given at filing to one the studio's last synced
// commit holds opened, a standing track among them: its folder in the
// tracks' folder, holding track.md whose front matter, read by the sync's
// strict reader, says status: opened. The commit is found as the sync finds
// it (studioindex.LastSynced), and only its tracks' folder and the one
// track.md are read, through git commands that write nothing, bounded as the
// sync bounds its reads. While there is no such commit, or it holds no
// tracks' folder, no track is taken. Each refusal names the track; those once
// the commit is found name its place too, and what was found there, and those
// before it (an ID of another form, no studio, no git repository, a guard's
// refusal, no synced commit yet) name none.
func (s *Service) checkTrack(ctx context.Context, id string) error {
	if !studioindex.IsTrackID(id) {
		return fmt.Errorf("--track %s is not a track's ID: lowercase letters and digits in words joined by single hyphens, within 64 characters, as the studio names a track's folder", cli.CodeSpan(id))
	}
	repo := s.Studio
	if repo.Dir == "" {
		return fmt.Errorf("--track %s: project %s has no studio to read its tracks from, so a task is filed without --track", id, s.Project)
	}
	if _, err := os.Lstat(filepath.Join(repo.Dir, ".git")); err != nil {
		return fmt.Errorf("--track %s: the studio at %s is no git repository, so it has no synced tracks yet: a task is filed without --track", id, repo.Dir)
	}
	if err := repo.Guard(ctx); err != nil {
		return fmt.Errorf("--track %s: the studio of project %s: %w", id, s.Project, err)
	}
	synced, err := studioindex.LastSynced(ctx, repo)
	if err != nil {
		return fmt.Errorf("--track %s: %w", id, err)
	}
	if synced.At == "" {
		return fmt.Errorf("--track %s: the studio has no synced commit yet, %s not found, so it has no tracks: a task is filed without --track", id, synced.Where)
	}
	ids, held, err := studioindex.TrackFolders(ctx, repo, synced)
	if err != nil {
		return fmt.Errorf("--track %s: could not read the tracks %s (%s) holds: %w", id, synced.Where, synced.At, err)
	}
	at := synced.Where + " (" + synced.At + ")"
	folder := path.Join(config.StudioTracksDir, id)
	file := path.Join(folder, config.StudioTrackFile)
	if !held {
		return fmt.Errorf("--track %s: the studio has no tracks yet, %s holding no %s/ folder, so a task is filed without --track", id, at, config.StudioTracksDir)
	}
	if !slices.Contains(ids, id) {
		return fmt.Errorf("--track %s: %s holds no track %s, no folder %s/: a task is filed on a track the synced studio holds, and a track made since is synced first (`saasy studio sync`)", id, at, id, folder)
	}
	raw, err := repo.FileAt(ctx, synced.At, file, studioindex.MaxSynced)
	switch {
	case err != nil:
		return fmt.Errorf("--track %s: could not read %s at %s: %w", id, file, at, err)
	case raw == nil:
		return fmt.Errorf("--track %s: %s holds the folder %s/ with no %s, so its status is not known", id, at, folder, config.StudioTrackFile)
	case len(raw) == 0:
		// FileAt gives a link, a folder, or a submodule as empty too: the
		// folder's entry tells a plain file that is empty apart.
		entries, err := repo.FolderAt(ctx, synced.At, folder)
		if err != nil {
			return fmt.Errorf("--track %s: could not read %s/ at %s: %w", id, folder, at, err)
		}
		if slices.ContainsFunc(entries, func(e vcs.Entry) bool { return e.Path == file && e.Regular() }) {
			return fmt.Errorf("--track %s: %s holds %s empty, so its status is not known", id, at, file)
		}
		return fmt.Errorf("--track %s: %s holds %s as no plain file, so its status is not known", id, at, file)
	}
	fields, p := studioindex.TrackFields(raw)
	if p != nil {
		return fmt.Errorf("--track %s: the front matter of %s at %s does not read: %s", id, file, at, cli.WrittenOut(p.Text))
	}
	if status := fields["status"]; status != "opened" {
		found := "no status"
		if status != "" {
			found = "status " + cli.CodeSpan(status)
		}
		return fmt.Errorf("--track %s: %s at %s says %s: a task is filed on an opened track alone, a standing track among them", id, file, at, found)
	}
	return nil
}

// CheckNew is what a person's filing of t asks before anything is written,
// `ticket create`'s and `templates bootstrap`'s alike: the filing check
// (CheckFiling); a task's level, required, the ticket's own checks (Check)
// asked first so that what it names is said before the level is; and of a
// task that starts ready, Check and preflight's tier rule as a schedule asks
// them, so that one above its tier is refused with nothing filed. A level
// given outside 1 to 5 is the flag's, refused before (CheckLevel).
func (s *Service) CheckNew(ctx context.Context, t Ticket) error {
	if t.Type == "" {
		t.Type = TypeTask
	}
	if err := s.CheckFiling(ctx, t, Filing{New: true, Track: t.Track != ""}); err != nil {
		return err
	}
	if t.Type == TypeTask && t.Level == 0 {
		if err := s.Check(t); err != nil {
			return err
		}
		return fmt.Errorf("a task is filed with its level, --level %d to %d from the risk levels' table: the level its pull request is expected at, which picks the Builder", MinLevel, MaxLevel)
	}
	if t.Type != TypeTask || t.Status == StatusBacklog {
		return nil
	}
	if err := s.Check(t); err != nil {
		return err
	}
	_, err := s.checkTier(t)
	return err
}

// Filed says of a task CheckNew passed, once Create filed it ready, which way
// the tier rule went, by its ID, a warning where it is taken below its tier,
// and warns of it where it has no track the claim asks for (WarnNoTrack). It
// says nothing of a ticket that is no ready task. warned reports that the
// claim, as warned, refuses the task while it has no track.
func (s *Service) Filed(ctx context.Context, t *Ticket) (warned bool) {
	if t == nil || t.Type != TypeTask || t.Status != StatusReady {
		return false
	}
	if said, err := s.checkTier(*t); err == nil && said != nil {
		said()
	}
	return s.WarnNoTrack(ctx, t)
}

// WarnNoTrack warns of a ready task with no track where the studio's last
// synced commit holds its tracks' folder, which the claim then refuses it for
// (run.Studio.CheckTicket), and where whether it holds one could not be read,
// which the claim refuses it for too; warned reports that it warned. A
// schedule, a move to ready, an update --to of a ready task, and a ready
// filing ask it once written; it refuses nothing, the track being required
// at the claim alone.
func (s *Service) WarnNoTrack(ctx context.Context, t *Ticket) (warned bool) {
	if t == nil || t.Type != TypeTask || t.Status != StatusReady || t.Track != "" {
		return false
	}
	held, at, err := s.tracksHeld(ctx)
	mend := fmt.Sprintf("`saasy ticket update %s --track <id>` sets it, bugs and upkeep going to a standing track", t.ID)
	switch {
	case err != nil:
		s.warn(fmt.Sprintf("ticket %s has no track, and whether the studio's last synced commit holds tracks could not be read (%v): nothing is refused here, and the claim refuses a task with no track while that read fails; %s", t.ID, err, mend))
	case held:
		s.warn(fmt.Sprintf("ticket %s has no track, and %s holds the studio's tracks, so the claim will refuse it: %s", t.ID, at, mend))
	default:
		return false
	}
	return true
}

// tracksHeld reads whether the studio's last synced commit holds its tracks'
// folder, as checkTrack reads it, and that commit's place for a message. A
// service with no studio, or a studio that is no git repository, holds none.
func (s *Service) tracksHeld(ctx context.Context) (held bool, at string, err error) {
	repo := s.Studio
	if repo.Dir == "" {
		return false, "", nil
	}
	if _, err := os.Lstat(filepath.Join(repo.Dir, ".git")); err != nil {
		return false, "", nil
	}
	if err := repo.Guard(ctx); err != nil {
		return false, "", err
	}
	synced, err := studioindex.LastSynced(ctx, repo)
	if err != nil {
		return false, "", err
	}
	if _, held, err = studioindex.TrackFolders(ctx, repo, synced); err != nil {
		return false, "", fmt.Errorf("could not read the tracks %s (%s) holds: %w", synced.Where, synced.At, err)
	}
	return held, synced.Where + " (" + synced.At + ")", nil
}
