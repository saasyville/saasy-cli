package ticket

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// NoRunStatuses are where a claimed ticket stands with no run of it going: a
// merge moves it to done from each, and the poll looks for one at each.
var NoRunStatuses = []string{StatusInReview, StatusChangesRequested, StatusBlocked, StatusFailed, StatusReady}

// Service is one project's ticket store as the commands use it: files,
// index, and git sync in a fixed order: pull before read; file, then index,
// then commit and push after write. A run's transition is the one write that
// commits before it indexes, so that a transition which could not be
// committed never shows in the index (Transition).
type Service struct {
	Project string
	Prefix  string
	Store   Store
	Index   *Index
	// Repo is nil when the records dir is not managed by git (tests).
	Repo *vcs.Repo
	// Actor is the handle recorded as author; Machine the hostname.
	Actor   string
	Machine string
	// Run is the ID of the Builder run writing through this service, recorded
	// on every ticket and comment it creates. The CLI leaves it empty: no
	// human command can set it.
	Run string
	// Builders are the project's registered Builders, the names a ticket may
	// be addressed to beside the reserved roles. The list comes from the
	// project's charter; with none registered no task can be filed.
	Builders []string
	// KeptForShadowing are the Builders the charter keeps for shadowing, by
	// name (config.Builders.KeptForShadowing): no task is addressed to one, at
	// filing, at an update of its Builder, at a schedule, or at a move to
	// ready; a note may be.
	KeptForShadowing map[string]bool
	// Harnesses are the Builders' harnesses by name, from the charter, whose
	// aliases and efforts a ticket's override is held to where Place is not
	// set (checkModel).
	Harnesses map[string]string
	// Thresholds are the Builders' rounds that start on their own by name,
	// from the charter (config.Builder.Threshold), which a person's move, a
	// change of a ticket's Builder, and an approval are held to (threshold).
	Thresholds map[string]int
	// Repository gives a Builder's repository from the charter, by which a
	// person's change of a ticket's Builder and the take's are held to the
	// repository its lane and its open pull request are on (keepsRepository);
	// nil holds neither.
	Repository RepositoryOf
	// Place is the one lookup of a ticket's entry and its tier: its Builder's
	// table with its --model or --effort laid over it, held to the charter's
	// roster (charter.Charter.Place). Nil judges no tier.
	Place func(to, model, effort string) (charter.Placement, error)
	// TagWords writes a ticket's tags each as its word, saasy's or the
	// project's own (config.ProjectTags.Canonical); nil holds them to saasy's
	// list alone.
	TagWords func(tags []string) ([]string, error)
	// Publishes reports whether the charter's [mirror] publishes the
	// repository of the Builder named (charter.Charter.Publishes), where a
	// task is filed, scheduled, and made ready with its public line
	// (CheckFiling, lineMissing); nil publishes none.
	Publishes func(builder string) bool
	// Studio is the project's studio, a held repository, whose last synced
	// commit a track given at filing is held to (CheckFiling), and which a
	// ready task with no track is warned of by (WarnNoTrack); its Dir "" where
	// the service has none.
	Studio vcs.Repo
	// Warn receives non-fatal sync problems (network down, push refused), a
	// ticket scheduled below its tier, and a ready task with no track; Say
	// what a write did that is no warning, a ticket scheduled at its tier, a
	// line cleared. Say may be nil.
	Warn func(msg string)
	Say  func(msg string)
	// Wake, when set, wakes the project's daemon on this machine; the
	// commands call it after a write (servelock.Wake).
	Wake func()
	// Now is overridable for tests.
	Now func() time.Time
	// Architect marks the service of a command started from the Architect's
	// session, which works in the session's own records clone: its commits
	// are not pushed, and the daemon takes them.
	Architect bool
	// Unattended marks the service of a run the daemon started: its claim is
	// a claim once its push has landed. The records are pulled again under the
	// lock just before the claim, the claim's commit is pushed expecting
	// origin's branch where that pull left it, and a push that does not land
	// undoes the commit and refuses the run (ClaimLostError). Every other
	// write is as a plain run's.
	Unattended bool
	// Lane, where set, says whether a repo Builder lane is there for a run's
	// claim: asked of the ticket under the records lock, after an unattended
	// claim's pull and on every try after a lost push, before a first claim, a
	// round's, or a gate judged again is written; its refusal writes nothing.
	Lane func(t *Ticket) error
	// Unpaused, where set, refuses while a pause holds the run. It is asked last
	// before a run's first write, under the records lock and, for an unattended
	// claim, after its pull and on every try: before a claim, before each of the
	// writes made in a claim's place, and before a record is first written alone
	// (WriteRun). Its refusal writes nothing.
	Unpaused func() error

	// claimPush is the push of a write pushed expecting origin, an
	// unattended claim's and a machine's own at origin (writeAtOrigin); tests
	// replace it.
	claimPush func(ctx context.Context, commit, expect string) error
	// fetched is a ticket as the clone last fetched it from the records'
	// origin (fetchedTicket); tests replace it.
	fetched func(ctx context.Context, id string) (*Ticket, error)
	// takeMerge is the take's merge of the fetched ref into the records
	// (TakeJudging, which TakeFrom calls); tests replace it, to hand the
	// judgement of the merge's result one that git's merge has not been found
	// to make.
	takeMerge func(ctx context.Context) (vcs.PullResult, error)
	// takeHead is the take's read of the records' commit after its merge
	// (mergedHead), at the result check and while a merge after which it
	// could not read that commit is held; tests replace it, to stand in for a
	// read that fails.
	takeHead func(ctx context.Context) (string, bool)
	// refusedTip is the Architect clone's branch a take refused against the
	// records at refusedHead, with the refusal, so that a branch that has
	// not moved is not judged again (TakeJudging), a refusal of a waiting
	// ticket's change of Builder never kept; refusedMerge is a merge commit
	// refused, or one that could not be judged, and not undone: the take
	// pushes nothing while the records' branch descends from it (pushTaken).
	// unjudgedTip is the clone's branch a take merged over the records at
	// unjudgedHead and could not read the commit after: the records may hold
	// that merge, and the take pushes nothing while their branch descends
	// from it (pushTaken), until a take keeps it where it passes its
	// judgement, moves it back, or finds the branch no longer descends from it
	// (judgeUnjudged, unjudgedAt). Neither holds any push but the take's own:
	// any other write of the records pushes what they hold.
	refusedTip, refusedHead, refusedMerge string
	unjudgedTip, unjudgedHead             string
	refusedErr                            error
}

// ClaimLostError is the refusal of an unattended claim whose push did not
// land, or of a write a run makes in its place, at a round that waits for the
// Chief's approval (HoldForApproval), at the limit on its round's runs
// (BlockAtLimit), or on a
// settled pull request (SettleAtClaim): another machine's commit landed
// first, or origin did not answer. The move was undone, and the ticket is as
// origin has it.
type ClaimLostError struct {
	ID string
	// Move says the write that was lost, with its ticket (moveOf): the claim,
	// the move to blocked waiting for the Chief's approval or at the limit on the round's
	// runs, or the move to in_review on a settled pull request.
	Move string
	Why  string
	// Rejected is true when origin refused the push for holding another
	// commit, which may or may not be a claim of this ticket; false when
	// the push got no answer and origin was where the pull left it, or
	// could not be asked.
	Rejected bool
}

func (e *ClaimLostError) Error() string {
	return fmt.Sprintf("%s was not pushed and has been undone: %s", e.Move, e.Why)
}

// moveOf names the move of ticket id to status to that claims pushes as a
// claim, for what is said of it, where being the place of a write in a
// claim's place (move.place): such a write is no claim, and "" names a claim.
func moveOf(id, to, where string) string {
	if where == "" {
		return "the claim of ticket " + id
	}
	return fmt.Sprintf("the move of ticket %s to %s %s", id, to, where)
}

// landedAnyway is what the reason of a lost move to status to says of a push
// that may have landed at origin all the same (commitClaim), where being the
// place of a write in a claim's place as for moveOf; the refusal
// (ClaimLostError) says already that the move was undone here. For a claim,
// the ticket shown taken by a run that never ran, which a person's ready
// returns. For a write in a claim's place, the ticket shown where the write
// put it, blocked or in_review for the poll, which is what the write meant,
// and no ready named: a person's ready goes on past what the limit's write
// held, the round's runs counted again, and is the person's own word to give,
// and a round that waits for the Chief's approval is left by an approval
// alone, which its own comment names.
func landedAnyway(id, to, where string) string {
	if where == "" {
		return fmt.Sprintf("if it landed at origin all the same, the next pull shows the ticket %s by this run, which never ran, and `saasy ticket update %s --status ready` returns it", to, id)
	}
	poll := ""
	if to == StatusInReview {
		poll = ", for the poll"
	}
	return fmt.Sprintf("if it landed at origin all the same, the next pull may show the ticket %s %s%s, which is what the write meant", to, where, poll)
}

// checkAddressee refuses a ticket addressed to a name that is neither a
// registered Builder of the project nor a role that reads its notes. A task
// goes to a Builder only, never one kept for shadowing
// (KeptForShadowingRefused); a note may also go to the Architect or the
// Chief; a dispute is ruled by the Architect and may be addressed to a
// Builder or to the Architect. The Chief's old name is refused, naming the
// new (refuseOldChief).
func (s *Service) checkAddressee(typ, to string) error {
	if err := refuseOldChief(to); err != nil {
		return err
	}
	if contains(s.Builders, to) {
		if typ == TypeTask && s.KeptForShadowing[to] {
			return KeptForShadowingRefused("", to)
		}
		return nil
	}
	switch typ {
	case TypeNote:
		if contains(config.NoteAddressees, to) {
			return nil
		}
		if to == config.ActorSaasy {
			return fmt.Errorf("a note cannot be addressed to %q: it is the name the run command writes under, and nothing reads notes sent to it; address it to %s or to a registered builder (%s)", to, strings.Join(config.NoteAddressees, " or "), names(s.Builders))
		}
		if config.Reserved(to) {
			return fmt.Errorf("a note cannot be addressed to %q yet: no %s session reads notes; address it to %s or to a registered builder (%s)", to, to, strings.Join(config.NoteAddressees, " or "), names(s.Builders))
		}
		return fmt.Errorf("%q is not a registered builder of project %s (%s), nor %s; a note needs an addressee that will read it", to, s.Project, names(s.Builders), strings.Join(config.NoteAddressees, " or "))
	case TypeDispute:
		if to == config.RoleArchitect {
			return nil
		}
		return fmt.Errorf("%q is not a registered builder of project %s (%s) nor the architect; a dispute is addressed to one of them", to, s.Project, names(s.Builders))
	}
	return fmt.Errorf("%q is not a registered builder of project %s (%s); a task is addressed to a builder that takes tasks on the repo it changes", to, s.Project, names(s.Builders))
}

// refuseOldChief refuses the Chief's old name where a person or a Builder
// types an addressee, naming the new, and writes nothing: a record that holds
// it is read as the new (readOld), and only there is it taken.
func refuseOldChief(to string) error {
	if to == config.OldRoleChief {
		return fmt.Errorf("%q is the Chief's old name, and the Chief is now %q: name %s instead", to, config.RoleChief, config.RoleChief)
	}
	return nil
}

func names(list []string) string {
	if len(list) == 0 {
		return "none registered"
	}
	return strings.Join(list, ", ")
}

// newComment is a comment by the service's actor, carrying its run.
func (s *Service) newComment(text string) Comment {
	return Comment{Author: s.Actor, At: s.now(), Text: text, Run: s.Run}
}

// Actor returns the handle for records: $SAASY_ACTOR, else the OS user.
func Actor() string { return config.Actor() }

// Machine returns the hostname, or "unknown".
func Machine() string { return config.Machine() }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) warn(msg string) {
	if s.Warn != nil {
		s.Warn(msg)
	}
}

// ErrConflict is returned for any operation on a ticket whose sync
// conflicted and has not been resolved.
type ErrConflict struct {
	ID string
	// Pulled marks a conflict the Architect's session's own pull made, of
	// its change and the records', and not one two machines made.
	Pulled bool
}

// Cause says who made the conflict: two machines, or this session and the
// records (Pulled).
func (e *ErrConflict) Cause() string {
	if e.Pulled {
		return "this session and the records both changed it"
	}
	return "edited on two machines"
}

func (e *ErrConflict) Error() string {
	why := e.Cause()
	if e.Pulled {
		why += ", and this session's pull kept the two versions"
	}
	return fmt.Sprintf("ticket %s is in conflict (%s); run `saasy ticket resolve %s --keep local|remote` first", e.ID, why, e.ID)
}

// ConflictOf is the ErrConflict of a ticket in conflict: in the Architect's
// clone, one the records do not hold is the session's pull's.
func (s *Service) ConflictOf(ctx context.Context, id string) *ErrConflict {
	err := &ErrConflict{ID: id}
	if s.Architect {
		held, herr := s.recordsHoldConflict(ctx, id)
		err.Pulled = herr == nil && !held
	}
	return err
}

// Refresh pulls the records repo and rebuilds the index when HEAD moved
// or the project has never been indexed. Call before any read.
func (s *Service) Refresh(ctx context.Context) error {
	_, err := s.Pull(ctx)
	return err
}

// Pull is Refresh, and reports whether origin answered: false when the
// fetch failed and the records are this machine's copy as it stood, which
// Refresh takes for a warning and not an error. Records with no remote are
// their own origin.
func (s *Service) Pull(ctx context.Context) (fetched bool, err error) {
	res, err := s.PullWithWarning(ctx)
	return res.Fetched, err
}

// RecordsPull says whether the records were brought up to date before
// indexing, and why the fetch failed where the local copy stood in.
type RecordsPull struct {
	Fetched  bool
	FetchErr error
}

// RequireFetch is the error for a caller that cannot use local records alone.
func (r RecordsPull) RequireFetch() error {
	if r.Fetched {
		return nil
	}
	return fmt.Errorf("the records could not be fetched: %w", r.FetchErr)
}

// PullWithWarning is Pull with the fetch error beside the usable local
// records. A failure of the pull itself still returns an error.
func (s *Service) PullWithWarning(ctx context.Context) (RecordsPull, error) {
	if err := s.Store.Ensure(); err != nil {
		return RecordsPull{}, err
	}
	// A pull changes the work tree and may commit a merge: it is a write.
	release, err := s.lock(ctx)
	if err != nil {
		return RecordsPull{}, err
	}
	defer release()
	return s.pull(ctx)
}

// pullLocked is Refresh under a lock the caller holds: the pull, and the
// index rebuilt when HEAD moved.
func (s *Service) pullLocked(ctx context.Context) error {
	_, err := s.pull(ctx)
	return err
}

// pull is pullLocked with the result of the pull (PullWithWarning). The
// Architect's clone replays the session's changes onto the folder's version
// of a ticket both changed (replayPulled), and a conflict it kept follows the
// folder (followConflicts); the machines' records keep their own version and
// the other under conflicts/.
func (s *Service) pull(ctx context.Context) (RecordsPull, error) { return s.pullSaying(ctx, s.warn) }

// pullSaying is pull with a failed fetch said through unfetched.
func (s *Service) pullSaying(ctx context.Context, unfetched func(msg string)) (RecordsPull, error) {
	var fetchErr error
	if s.Repo != nil {
		var onConflict vcs.OnConflict = vcs.SidesFunc(s.keepRemoteOnConflict)
		kept, held := map[string]string{}, map[string][]byte{}
		if s.Architect {
			for _, id := range s.Store.ConflictIDs() {
				if raw, err := os.ReadFile(s.Store.TicketPath(id)); err == nil {
					held[id] = raw
				}
			}
			onConflict = s.replayPulled(held, kept)
		}
		res, err := s.Repo.Pull(ctx, onConflict)
		if err != nil && !errors.Is(err, vcs.ErrNoRemote) {
			return RecordsPull{}, s.lockLeft(fmt.Errorf("syncing records: %w", err))
		}
		if res.FetchErr != nil {
			fetchErr = res.FetchErr
			unfetched(res.Warning)
		}
		for _, p := range res.Conflicts {
			if said, ok := kept[p]; ok {
				s.warn(said)
			} else {
				s.warn("conflict kept for " + p)
			}
		}
		if res.Updated && len(held) > 0 {
			if err := s.followConflicts(ctx, held, kept); err != nil {
				return RecordsPull{}, err
			}
		}
	}
	return RecordsPull{Fetched: fetchErr == nil, FetchErr: fetchErr}, s.reindexIfStale(ctx)
}

// followConflicts carries each conflict the session's pull kept onto the
// folder's later version of its ticket: for every ticket held in conflict
// before the pull (held, its tickets/ file as it was then) whose tickets/
// file the pull changed, by the callback or by git taking the folder's
// version cleanly, conflicts/ becomes itself replayed onto the new tickets/
// against the old, the session's fields carried, the conflicting ones
// included, and the pull warns again. A replay that is no valid ticket
// leaves conflicts/ the session's own, saying why. A conflict the records
// hold is the machines', and the pull never settles one: resolve does.
func (s *Service) followConflicts(ctx context.Context, held map[string][]byte, kept map[string]string) error {
	var moved []string
	for _, id := range slices.Sorted(maps.Keys(held)) {
		path := takenTickets + id + ".json"
		now, err := os.ReadFile(s.Store.TicketPath(id))
		if err != nil || bytes.Equal(now, held[id]) || kept[path] != "" || !s.Store.InConflict(id) {
			continue
		}
		if records, err := s.recordsHoldConflict(ctx, id); err != nil || records {
			continue
		}
		raw, err := os.ReadFile(s.Store.ConflictPath(id))
		if err != nil {
			return err
		}
		why, fields := "", []string(nil)
		_, werr := ValidateTicketJSON(held[id])
		folder, ferr := ValidateTicketJSON(now)
		session, serr := ValidateTicketJSON(raw)
		switch {
		case ferr != nil:
			why = "the records' version is no ticket this binary can read: " + ferr.Error()
		case werr != nil:
			why = "the version tickets/ held before the pull is no ticket this binary can read: " + werr.Error()
		case serr != nil:
			why = "this session's version is no valid ticket: " + serr.Error()
		}
		if why == "" {
			merged, _, err := replay(&vcs.Bases{Versions: [][]byte{held[id]}}, folder, session, s.now(), true)
			if err != nil {
				return err
			}
			out, err := encodeValid(merged)
			if err != nil {
				why = "this session's changes replayed onto the records' version are no valid ticket: " + err.Error()
			} else {
				if err := s.Store.KeepConflict(id, out); err != nil {
					return err
				}
				moved = append(moved, s.Store.ConflictPath(id))
				fields = apart(folder, merged)
			}
		}
		if why != "" {
			s.warn(fmt.Sprintf("conflict kept for %s still stands: the records moved the ticket again, and %s, so conflicts/ is left as this session's own; %s", path, why, keepsSay(id)))
			continue
		}
		apartIn := "apart from it in " + strings.Join(fields, ", ")
		if len(fields) == 0 {
			apartIn = "with no field apart from it, and the conflict stands until resolve settles it"
		}
		s.warn(fmt.Sprintf("conflict kept for %s still stands: the records moved the ticket again, and conflicts/ now holds this session's changes replayed onto their new version, %s; %s%s", path, apartIn, keepsSay(id), bothKeep))
	}
	if len(moved) == 0 {
		return nil
	}
	return s.commit(ctx, "conflicts follow the records' later versions", moved...)
}

// apart are the replayed fields two versions of a ticket hold apart, in the
// record's order.
func apart(a, b *Ticket) []string {
	x, errA := fieldsOf(a)
	y, errB := fieldsOf(b)
	var names []string
	for _, name := range replayed {
		if errA != nil || errB != nil || !bytes.Equal(x[name], y[name]) {
			names = append(names, name)
		}
	}
	return names
}

func (s *Service) reindexIfStale(ctx context.Context) error {
	head := "local"
	if s.Repo != nil {
		h, err := s.Repo.Head(ctx)
		if err != nil {
			return err
		}
		head = h
	}
	last, err := s.Index.Head(s.Project)
	if err != nil {
		return err
	}
	if last == head && head != "" && head != "local" {
		return nil
	}
	invalid, err := s.Index.Rebuild(s.Project, head, s.Store)
	if err != nil {
		return fmt.Errorf("rebuilding index: %w", err)
	}
	for _, inv := range invalid {
		s.warn("skipped invalid record " + inv.Path + ": " + inv.Err)
	}
	return nil
}

// keepRemoteOnConflict is the machines' records' callback for a file both
// sides changed, a vcs.SidesFunc, which uses no merge base: the local ticket
// stays, the remote version is kept under conflicts/ for resolve. A run's
// record that says the run has ended wins over one that does not.
func (s *Service) keepRemoteOnConflict(path string, ours, theirs []byte) ([]byte, []string, error) {
	if strings.HasPrefix(path, takenRuns) {
		here, herr := validateRunJSON(ours, s.Store.Kinds)
		there, terr := validateRunJSON(theirs, s.Store.Kinds)
		if herr == nil && terr == nil && here.RunID == there.RunID && here.EndedAt == nil && there.EndedAt != nil {
			return theirs, nil, nil
		}
	}
	if !strings.HasPrefix(path, "tickets/") || !strings.HasSuffix(path, ".json") {
		return nil, nil, nil // runs and other files: ours wins, nothing kept
	}
	id := strings.TrimSuffix(filepath.Base(path), ".json")
	if len(theirs) == 0 {
		return nil, nil, nil // deleted remotely: ours wins
	}
	if err := s.Store.KeepConflict(id, theirs); err != nil {
		return nil, nil, err
	}
	return nil, []string{s.Store.Rel(s.Store.ConflictPath(id))}, nil
}

// Trailers a run's commits carry: the run and the author, where `git log`
// and `git interpret-trailers` find them, and where a title cannot put a
// fake one ahead of the real one.
const (
	RunTrailer    = "Saasy-Run"
	AuthorTrailer = "Saasy-Author"
)

// commitPaths is Service.commit's commit and push of its paths
// (vcs.Repo.CommitAndPush), and readHead Service.head's read of the records'
// commit (vcs.Repo.Head), which commitOrUndo and a run's move make on each
// side of their commit, and the take after its merge. The claim's commit and
// its reads (commitClaim), a going run's record brought to origin
// (WriteRunToOrigin), reindexIfStale, Doctor, and the take's other reads
// call the repository themselves. Tests replace them, to stand in for a
// commit that lands and still reports a failure, and for a commit after which
// the records' commit cannot be read.
var (
	commitPaths = (*vcs.Repo).CommitAndPush
	readHead    = (*vcs.Repo).Head
)

// commit records the change in the records repo. The subject is one line of
// printable text of bounded length: a ticket's title is agent-written data
// and does not shape the commit. A write by a Builder's run names the run
// and the author in trailers.
func (s *Service) commit(ctx context.Context, msg string, paths ...string) error {
	if s.Repo == nil {
		return nil
	}
	_, err := commitPaths(s.Repo, ctx, s.message(msg), s.rel(paths)...)
	var pe *vcs.PushError
	if errors.As(err, &pe) {
		s.warn(pe.Error())
		return nil
	}
	return s.lockLeft(err)
}

// UndoneError is a write to the records that failed before it was committed
// and was put back: nothing of it is in the records (putBack).
type UndoneError struct{ Err error }

func (e *UndoneError) Error() string { return e.Err.Error() }
func (e *UndoneError) Unwrap() error { return e.Err }

// UnknownCommitError is a write to the records whose commit failed when git
// could not say whether the commit was made: what was written is left as it
// is now, committed or not (commitOrUndo).
type UnknownCommitError struct{ Err error }

func (e *UnknownCommitError) Error() string { return e.Err.Error() }
func (e *UnknownCommitError) Unwrap() error { return e.Err }

// commitOrUndo commits paths, written under the lock the caller holds, as
// msg. A commit that fails with the records where they were is undone, so
// that a write git refused leaves the records as it found them; one that
// moved them stands; one whose outcome git cannot say leaves what was
// written as it is now, and says so (UnknownCommitError). written names what
// was written in the error, and undone says what is so once it is put back.
func (s *Service) commitOrUndo(ctx context.Context, msg, written, undone string, undo func() error, paths ...string) error {
	before, knownBefore := s.head(ctx)
	err := s.commit(ctx, msg, paths...)
	if err == nil {
		return nil
	}
	after, knownAfter := s.head(ctx)
	switch {
	case !knownBefore || !knownAfter:
		return &UnknownCommitError{Err: fmt.Errorf("%w; whether the commit was made could not be found out, so %s is left as it is now, committed or not: run `git status` in %s", err, written, s.Store.Dir)}
	case after != before:
		s.warn(fmt.Sprintf("%q was committed, though the commit reported: %v", msg, err))
		return nil
	}
	return s.putBack(err, written, undone, undo)
}

// putBack is err, a write that failed before it was committed, once undo has
// put back what was written, saying whether it could: an UndoneError saying
// undone when it could.
func (s *Service) putBack(err error, written, undone string, undo func() error) error {
	if uerr := undo(); uerr != nil {
		return fmt.Errorf("%w; and %s could not be put back as it was (%v): run `git status` in %s", err, written, uerr, s.Store.Dir)
	}
	return &UndoneError{Err: fmt.Errorf("%w; %s, and nothing was committed", err, undone)}
}

// lockLeft is err, a write to the records that failed, saying what to do
// when git's own lock file is in the records' git folder: a git process
// killed mid-commit leaves it behind, and every later write fails on it
// until it is removed. The file is looked at, not git's words: the records
// lock is held, so no other saasy runs git there.
func (s *Service) lockLeft(err error) error {
	if err == nil || s.Repo == nil {
		return err
	}
	lock := filepath.Join(s.Repo.Dir, ".git", "index.lock")
	if _, serr := os.Lstat(lock); serr != nil {
		return err
	}
	return fmt.Errorf("%w; git's lock file %s is there, left by a git process that was killed mid-commit, and every write to the records fails until it is gone: when no git process runs in %s, remove the file", err, lock, s.Repo.Dir)
}

// message is msg as the commit message of a write of this service's.
func (s *Service) message(msg string) string {
	msg = subject(msg)
	if s.Run != "" {
		msg += "\n\n" + RunTrailer + ": " + s.Run + "\n" + AuthorTrailer + ": " + s.Actor
	}
	return msg
}

// rel is paths relative to the records folder.
func (s *Service) rel(paths []string) []string {
	rel := make([]string, 0, len(paths))
	for _, p := range paths {
		rel = append(rel, s.Store.Rel(p))
	}
	return rel
}

// commitClaim is the commit of an unattended claim (Unattended): made, then
// pushed expecting origin's branch at expect; a push that does not land is
// settled by asking origin where its branch is, as the lease's is, since a
// push's answer can be lost when the push itself landed: at the commit, the
// push landed and its answer was lost;
// at expect, it did not land; anywhere else, another machine's commit
// landed first. A commit that did not land is undone and the records pulled,
// and the refusal is a ClaimLostError. A records repo with no remote has
// one machine, and its claim is a commit. to is the status the move writes,
// and where the place of a write in a claim's place, "" for a claim, for what
// is said of it (moveOf).
func (s *Service) commitClaim(ctx context.Context, id, to, where, msg, expect string, paths ...string) error {
	if s.Repo == nil {
		return nil
	}
	move := moveOf(id, to, where)
	before, err := s.Repo.Head(ctx)
	if err != nil {
		return err
	}
	committed, err := s.Repo.Commit(ctx, s.message(msg), s.rel(paths)...)
	if err != nil {
		return s.lockLeft(err)
	}
	if !committed {
		return fmt.Errorf("%s changed nothing in the records", move)
	}
	if !s.Repo.HasRemote(ctx) {
		return nil
	}
	commit, err := s.Repo.Head(ctx)
	if err != nil {
		return err
	}
	push := s.claimPush
	if push == nil {
		push = s.Repo.PushCommitExpecting
	}
	pushErr := push(ctx, commit, expect)
	if pushErr == nil {
		return nil
	}
	why, rejected := "", false
	var taken *vcs.RefTakenError
	if errors.As(pushErr, &taken) {
		why, rejected = "another commit landed at origin first", true
	} else {
		// Settled by asking origin where its branch is: over the wire
		// first, and through a fetch when the wire does not answer, since
		// the fetch is a second way to the same answer.
		at, err := vcs.RemoteHead(ctx, s.Repo.Origin, s.Repo.Branch)
		if err != nil {
			if ferr := s.Repo.Fetch(ctx); ferr == nil {
				at, err = s.Repo.OriginHead(ctx)
			}
		}
		switch {
		case err != nil:
			why = fmt.Sprintf("the push did not report (%v), and origin could not be asked where its branch is (%v); %s", pushErr, err, landedAnyway(id, to, where))
		case at == commit:
			// Landed, its answer lost: the claim stands. What follows only
			// brings the clone in line, which the next pull does as well, so
			// its failure refuses nothing.
			s.warn(move + " landed at origin, though the push reported: " + pushErr.Error())
			if err := s.Repo.NoteOriginAt(ctx, commit); err != nil {
				s.warn("the clone's note of origin was not moved to the claim: " + err.Error())
			}
			return nil
		case at == expect:
			why = fmt.Sprintf("the push did not land: %v", pushErr)
		default:
			// Origin is elsewhere: past this claim, when the claim landed and
			// its answer was lost and another commit followed; or on another
			// line, when another commit landed first. The fetch tells the two
			// apart; without it nothing is known.
			if ferr := s.Repo.Fetch(ctx); ferr != nil {
				why = fmt.Sprintf("the push did not report (%v), origin's branch is at %s, and whether this commit is in its history could not be found out (%v); %s", pushErr, at[:10], ferr, landedAnyway(id, to, where))
				break
			}
			if landed, aerr := s.Repo.IsAncestor(ctx, commit, at); aerr == nil && landed {
				s.warn(move + " landed at origin, and origin has moved on since, though the push reported: " + pushErr.Error())
				if err := s.pullLocked(ctx); err != nil {
					s.warn("the records were not brought up to origin after the claim: " + err.Error())
				}
				return nil
			}
			why, rejected = fmt.Sprintf("another commit landed at origin first (the push reported: %v)", pushErr), true
		}
	}
	if before == "" {
		return fmt.Errorf("%s is the records' first commit and its push did not land (%s); nothing is undone: run `git status` in %s", move, why, s.Store.Dir)
	}
	if err := s.Repo.UndoCommit(ctx, commit, before); err != nil {
		return fmt.Errorf("%s was not pushed (%s), and could not be undone: %v; the records hold a commit of it that is not at origin, at %s", move, why, err, s.Store.Dir)
	}
	if err := s.pullLocked(ctx); err != nil {
		s.warn("after " + move + " was undone: " + err.Error())
	}
	return &ClaimLostError{ID: id, Move: move, Why: why, Rejected: rejected}
}

// claimAttempts bounds how many times an unattended claim is tried when its
// push loses to a commit that is not a claim of its ticket: the records are
// read again after each loss, and a ticket somebody else changed meanwhile
// is refused by what it has become, as the lease's take reads again.
const claimAttempts = 3

// newTicketID draws a ticket ID (NewID); tests replace it.
var newTicketID = NewID

// idDraws bounds how many IDs a create draws before it gives up: with seven
// hex digits a second draw is already rare, so a run of taken ones says the
// generator is broken.
const idDraws = 100

// freeID draws a ticket ID again while a ticket file of the project's records
// or an index row of any project holds the one drawn, so that no lookup by
// the ID alone has two projects to ask between that it could have been
// spared: the index keys its rows by project and ID.
func (s *Service) freeID() (string, error) {
	for range idDraws {
		id, err := newTicketID(s.Prefix)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(s.Store.TicketPath(id)); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("looking for a ticket file named %s: %w", id, err)
		}
		var none *ErrNoTicket
		var both *ErrAmbiguous
		if _, err := s.Index.Get("", id); err == nil || errors.As(err, &both) {
			continue
		} else if !errors.As(err, &none) {
			return "", fmt.Errorf("looking for an index row of %s: %w", id, err)
		}
		return id, nil
	}
	return "", fmt.Errorf("no free ticket ID in %d draws: every one drawn names a ticket already", idDraws)
}

// Create files a new ticket. Fields the caller leaves empty get defaults:
// type task, status ready (or open for notes and disputes), priority normal.
// Its ID is one no ticket holds (freeID). A create that cannot be indexed or
// committed is put back as Update's write is (commitOrUndo): the ticket did
// not exist before, so its file is removed and its index row with it, the
// project's and no other's, and a second create makes no duplicate.
func (s *Service) Create(ctx context.Context, t Ticket) (*Ticket, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if t, err = s.draft(t); err != nil {
		return nil, err
	}
	if err := s.Store.WriteTicket(&t); err != nil {
		return nil, err
	}
	path, written := s.Store.TicketPath(t.ID), "ticket "+t.ID
	remove := func() error {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	// An upsert that fails changes nothing: the file alone is removed.
	if err := s.Index.Upsert(&t, false); err != nil {
		return nil, s.putBack(err, written, written+" was not filed: its file is removed, its index row was never written", remove)
	}
	undo := func() error { return errors.Join(remove(), s.Index.Delete(s.Project, t.ID)) }
	if err := s.commitOrUndo(ctx, fmt.Sprintf("ticket %s: create (%s)", t.ID, t.Title), written, written+" was not filed: its file and its index row are removed", undo, path); err != nil {
		return nil, err
	}
	return &t, nil
}

// Draft is the ticket Create would file of t, checked as Create checks it,
// with a fresh ID, and nothing written: what a shadow's bridge answers a
// filing with.
func (s *Service) Draft(t Ticket) (*Ticket, error) {
	t, err := s.draft(t)
	return &t, err
}

// draft is t as Create files it: its ID one no ticket holds (freeID), the
// defaults where it leaves them empty, its provenance the service's, checked
// (Check), and its tags each as its word.
func (s *Service) draft(t Ticket) (Ticket, error) {
	id, err := s.freeID()
	if err != nil {
		return t, err
	}
	now := s.now()
	t.ID = id
	t.SchemaVersion = SchemaVersion
	t.Project = s.Project
	if t.Type == "" {
		t.Type = TypeTask
	}
	if t.Status == "" {
		if t.Type == TypeTask {
			t.Status = StatusReady
		} else {
			t.Status = StatusOpen
		}
	}
	if t.Priority == 0 {
		t.Priority = PriorityNormal
	}
	t.Version = 1
	t.Author = s.Actor
	t.Machine = s.Machine
	// Provenance is the service's, never the caller's: a ticket filed by a
	// person carries no run, and one filed by a run carries that run.
	t.Run = s.Run
	for i := range t.Comments {
		t.Comments[i].Run = s.Run
	}
	t.CreatedAt = now
	t.UpdatedAt = now
	if err := s.Check(t); err != nil {
		return t, err
	}
	t.Tags, err = s.CanonicalTags(t.Tags)
	return t, err
}

// subject is msg as a commit subject: one line of printable runes, at most
// 120 of them. A rune that does not print (a NUL, an escape) becomes a
// space; exec refuses an argument with a NUL in it, and git's log is a
// terminal.
func subject(msg string) string {
	msg = line(msg)
	if runes := []rune(msg); len(runes) > 120 {
		return string(runes[:120]) + "..."
	}
	return msg
}

// line is s as one line of runes that show: a rune that shows as nothing
// (cli.Unseen) becomes a space, and a run of spaces one.
func line(s string) string {
	s = strings.Map(func(r rune) rune {
		if !cli.Unseen(r) {
			return r
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Check is what Create checks before it writes anything: the addressee and
// the dependencies against the project, and the ticket's own invariants as
// far as they can be judged before an ID and a version exist. The bridge's
// broker calls it before it counts a filing against the run's caps, so a
// refused filing uses no slot.
func (s *Service) Check(t Ticket) error {
	typ := t.Type
	if typ == "" {
		typ = TypeTask
	}
	if _, ok := statusesByType[typ]; !ok {
		return fmt.Errorf("type %q must be one of %s", typ, strings.Join(Types(), ", "))
	}
	if err := checkTitle(t.Title); err != nil {
		return err
	}
	if t.Priority != 0 && (t.Priority < PriorityHigh || t.Priority > PriorityLow) {
		return fmt.Errorf("priority %d must be 1 (high) to 3 (low)", t.Priority)
	}
	if err := s.checkAddressee(typ, t.To); err != nil {
		return err
	}
	if err := s.checkModel(t); err != nil {
		return err
	}
	if err := s.checkShadow(t); err != nil {
		return err
	}
	if err := s.checkFixes(t); err != nil {
		return err
	}
	return s.checkDependencies(t.DependsOn)
}

// checkFixes holds a task's fixes to another task of the project: a note
// fixes nothing, a task never fixes itself, and the ticket it names is the
// project's, a task, whose pull request it answers. Filing and an update of
// it ask it, after ResolveFixes.
func (s *Service) checkFixes(t Ticket) error {
	typ := t.Type
	if typ == "" {
		typ = TypeTask
	}
	switch {
	case t.Fixes == "":
		return nil
	case typ != TypeTask:
		return fmt.Errorf("fixes names the task whose pull request's findings a task answers; a %s fixes none, so leave --fixes out", typ)
	case t.Fixes == t.ID:
		return fmt.Errorf("ticket %s: fixes names the ticket itself, and a fix answers another task's pull request: name that task, or clear it with --no-fixes", t.ID)
	}
	e, err := s.Index.Get(s.Project, t.Fixes)
	if err != nil {
		return fmt.Errorf("fixes %s: no such ticket in project %s, and a fix answers a task of its own project", t.Fixes, s.Project)
	}
	if e.Ticket.Type != TypeTask {
		return fmt.Errorf("fixes %s: it is a %s, and only a task has a pull request whose findings a fix answers", t.Fixes, e.Ticket.Type)
	}
	return nil
}

// ResolveFixes turns ref, the ticket a task's --fixes names by its ID or a
// unique prefix of it, into the project's ticket's full ID, held to
// checkFixes for t.
func (s *Service) ResolveFixes(t Ticket, ref string) (string, error) {
	id, err := s.Index.ResolveID(s.Project, ref)
	if err != nil {
		return "", fmt.Errorf("--fixes %s: %w; a fix answers a task of project %s", ref, err, s.Project)
	}
	t.Fixes = id
	return id, s.checkFixes(t)
}

// checkShadow holds a task's shadow to another registered Builder on its
// Builder's repository whose entry takes work (ShadowRule), by the charter's
// one lookup where the service has it, and to a registered Builder that is not
// the task's own where it does not. Filing, scheduling, an update, and a move
// to ready ask it, and preflight asks ShadowRule.
func (s *Service) checkShadow(t Ticket) error {
	switch {
	case t.Shadow == "":
		return nil
	case t.Type != "" && t.Type != TypeTask, t.Shadow == t.To, !slices.Contains(s.Builders, t.Shadow):
		return shadowRefused(&t)
	case s.Place == nil:
		return nil
	}
	p, err := s.Place(t.To, t.Model, t.Effort)
	if err != nil {
		return fmt.Errorf("ticket %s: %w", t.ID, err)
	}
	return ShadowRule(&t, p)
}

// ShadowRule refuses a task whose shadow is not another Builder on its
// Builder's repository (one key) whose entry takes work, by its placement p
// (charter.Placement.Tiers); the shadow's tier is not judged, the real run's
// gating the task.
func ShadowRule(t *Ticket, p charter.Placement) error {
	if _, ok := p.Tiers[t.Shadow]; t.Shadow == "" || ok && t.Shadow != t.To {
		return nil
	}
	return shadowRefused(t)
}

func shadowRefused(t *Ticket) error {
	name := "ticket " + t.ID
	if t.ID == "" {
		name = "the task"
	}
	return fmt.Errorf("%s names %s to shadow it, which is not another registered Builder on the repository of its Builder %s whose entry takes work: a shadow builds the same ticket in a clone of its own, beside the real run. Name such a Builder with --shadow, or clear it with --no-shadow", name, vcs.Printable(t.Shadow, 80), vcs.Printable(t.To, 80))
}

// KeptForShadowingRefused is the refusal of a task addressed to builder, a
// Builder the charter keeps for shadowing: its effort was chosen for shadows,
// and its entry may stand where no real task should run, so it runs shadows of
// other Builders' tasks and never a task of its own. id is the task's, said
// with the command that readdresses it; "" says a task being filed or
// readdressed. Filing and an update of a task's Builder (checkAddressee), and
// a schedule and a move to ready (checkTier) ask it; preflight, which names
// the ticket before each problem it lists, asks KeptForShadowingProblem.
func KeptForShadowingRefused(id, builder string) error {
	if id == "" {
		return fmt.Errorf("a task is never addressed to builder %s, which is %s. Address the task to another Builder of its repository that takes tasks", vcs.Printable(builder, 80), keptForShadowing)
	}
	return fmt.Errorf("ticket %s is addressed to builder %s, which is %s. %s", id, vcs.Printable(builder, 80), keptForShadowing, readdressKept(id))
}

// KeptForShadowingProblem is KeptForShadowingRefused of the task id as
// preflight lists it, after the ticket's ID, which it does not say again.
func KeptForShadowingProblem(id, builder string) string {
	return fmt.Sprintf("its builder %s is %s. %s", vcs.Printable(builder, 80), keptForShadowing, readdressKept(id))
}

// keptForShadowing says, after a Builder's name, why no task goes to it.
const keptForShadowing = "kept for shadowing (shadow = true in its table in the charter): it runs shadows of other Builders' tasks and never a task of its own"

// readdressKept is the mend of the task id addressed to a Builder kept for
// shadowing: the command that addresses it to another.
func readdressKept(id string) string {
	return fmt.Sprintf("Address it to another Builder of its repository that takes tasks: `saasy ticket update %s --to <builder>`", id)
}

// checkModel refuses a ticket whose model or effort override makes an entry
// of its Builder's role, kind, and harness that no table could name: an
// alias, an effort the model lacks, or an entry the roster does not hold,
// holds inactive, or holds retired (Place). It is asked at filing, at
// scheduling, and at an update of the model, the effort, the addressee, or a
// move to ready. A service with no charter's Place holds the model to its
// harness's aliases and the effort to the model's.
func (s *Service) checkModel(t Ticket) error {
	if t.Model == "" && t.Effort == "" {
		return nil
	}
	var err error
	if harness := s.Harnesses[t.To]; s.Place != nil {
		_, err = s.Place(t.To, t.Model, t.Effort)
	} else {
		if t.Model != "" {
			err = config.CheckModel(harness, t.Model)
		}
		if err == nil && t.Effort != "" && config.HarnessEfforts(harness) != nil {
			err = config.CheckEffort(harness, t.Model, t.Effort)
		}
	}
	if err != nil {
		return fmt.Errorf("ticket %s: its --model or --effort: %w", t.ID, err)
	}
	return nil
}

// LevelMissing refuses a task with no level: one filed before records
// version 3, or by a Builder through the bridge, whose filing tool takes
// none. Scheduling, a move to ready, an update --to of a ready task, and
// preflight ask it.
func LevelMissing(t *Ticket) error {
	if t.Type != TypeTask || t.Level != 0 {
		return nil
	}
	return fmt.Errorf("ticket %s has no level, and a task is run on a Builder of its level's tier: `saasy ticket update %s --level <n>` sets it, %d to %d from the risk levels' table", t.ID, t.ID, MinLevel, MaxLevel)
}

// LineMissing refuses a task with no public line whose Builder's repository
// the charter's [mirror] publishes (published), since its public commit
// carries the line: one a Builder filed through the bridge, which writes
// none, or one filed before the line was required. A task being filed, with
// no ID yet, is said as the task, and its refusal's mend is the filing's
// flags. Filing (CheckFiling), a schedule, a move to ready, an update --to of
// a ready task (Service.lineMissing), and preflight ask it.
func LineMissing(t *Ticket, published bool) error {
	if t.Type != TypeTask || !published || t.PublicLine.Text != "" {
		return nil
	}
	kinds := strings.Join(PublicKinds, ", ")
	if t.ID == "" {
		return fmt.Errorf("the task is for %s, whose repository the charter's [mirror] publishes, so it is filed with its public line, the one past-tense sentence its public commit carries: give --public-line \"<sentence>\" and --public-kind <kind>, one of %s. Nothing was filed", vcs.Printable(t.To, 80), kinds)
	}
	return fmt.Errorf("ticket %s has no public line, and its Builder %s's repository is published by the charter's [mirror], whose commit carries the line: `saasy ticket update %s --public-line \"<sentence>\" --public-kind <kind>` sets it, its kind one of %s", t.ID, vcs.Printable(t.To, 80), t.ID, kinds)
}

// lineMissing is LineMissing as a schedule, a move to ready, and an update
// --to of a ready task ask it, before the claim would: whether the charter's
// [mirror] publishes t's Builder's repository from Publishes, none where it
// is nil.
func (s *Service) lineMissing(t Ticket) error {
	return LineMissing(&t, s.Publishes != nil && s.Publishes(t.To))
}

// TierRule is preflight's level and tier rule, for a task with a level at its
// placement p: at or below its entry's tier it is taken; above it, it is
// taken below its tier where a person set its allow_below_tier, or where none
// of the entries of the Builders on its repository that take tasks is at its
// level's tier at all, the Builders on other repositories not counted, nor
// those kept for shadowing, which no task is addressed to (p.Top), and
// refused otherwise, naming what mends it and the repository's Builders that
// take tasks at that tier (p.Reaching), or saying there is none. why says
// which way it went. A task with no ID yet, one being filed, is said as the
// task, and its refusal's mends are the filing's flags.
func TierRule(t *Ticket, p charter.Placement) (below bool, why string, err error) {
	k, tier := p.Entry.Key, p.Entry.Tier
	name := "ticket " + t.ID
	if t.ID == "" {
		name = "the task"
	}
	switch {
	case t.Level <= tier:
		return false, fmt.Sprintf("%s is level %d, on entry %s at tier %d", name, t.Level, k, tier), nil
	case t.AllowBelowTier:
		return true, fmt.Sprintf("%s is level %d, and is taken below its tier, on entry %s at tier %d, by a person's allow_below_tier; its pull request is read at its level", name, t.Level, k, tier), nil
	case p.Top < t.Level:
		return true, fmt.Sprintf("%s is level %d, and is taken below its tier, on entry %s at tier %d, since no Builder on its repository that takes tasks is at tier %d or above (the highest there is at %d); its pull request is read at its level", name, t.Level, k, tier, t.Level, p.Top), nil
	}
	at := ""
	if reaching := p.Reaching(t.Level); len(reaching) > 0 {
		at = " (" + strings.Join(reaching, ", ") + ")"
	}
	mend := fmt.Sprintf("Address it to a Builder of its repository that takes tasks at that tier (`saasy ticket update %s --to <builder>`), or name an entry there with --model or --effort; a person's `saasy ticket update %s --allow-below-tier`, from a terminal, lets this entry take it", t.ID, t.ID)
	if t.ID == "" {
		mend = "Nothing was filed. File it --to a Builder of its repository that takes tasks at that tier, or name an entry there with --model or --effort, or in the backlog with --backlog; a person's --allow-below-tier, from a terminal, lets this entry take it"
	}
	return false, "", fmt.Errorf("%s is level %d, and its entry %s is at tier %d: a level-%d ticket goes to an entry of tier %d or above, which the Builders on its repository that take tasks reach%s. %s", name, t.Level, k, tier, t.Level, t.Level, at, mend)
}

// checkTier is its Builder held to one not kept for shadowing
// (KeptForShadowingRefused), LevelMissing, the shadow's check (checkShadow),
// and then TierRule, as a schedule and a move to ready ask them, the ticket's
// placement from Place, none judged where it is nil. said, nil for nothing,
// says which way it went once the write is made.
func (s *Service) checkTier(t Ticket) (said func(), err error) {
	if t.Type == TypeTask && s.KeptForShadowing[t.To] {
		return nil, KeptForShadowingRefused(t.ID, t.To)
	}
	if err := LevelMissing(&t); err != nil {
		return nil, err
	}
	if err := s.checkShadow(t); err != nil || s.Place == nil {
		return nil, err
	}
	p, err := s.Place(t.To, t.Model, t.Effort)
	if err != nil {
		return nil, fmt.Errorf("ticket %s: %w", t.ID, err)
	}
	below, why, err := TierRule(&t, p)
	switch {
	case err != nil:
		return nil, err
	case below:
		return func() { s.warn(why) }, nil
	}
	return func() {
		if s.Say != nil {
			s.Say(why)
		}
	}, nil
}

// CanonicalTags are a ticket's tags each as its word, an alias written as
// the word it is of (golang as go), held to saasy's list and the project's
// own words as a Builder table's are (TagWords).
func (s *Service) CanonicalTags(tags []string) ([]string, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	if s.TagWords != nil {
		return s.TagWords(tags)
	}
	return config.ProjectTags{}.Canonical(tags)
}

// checkDependencies refuses unknown dependencies, any outside the project,
// and any that is not a task: only tasks reach done, so a note or dispute
// would block forever.
func (s *Service) checkDependencies(deps []string) error {
	for _, dep := range deps {
		e, err := s.Index.Get(s.Project, dep)
		if err != nil {
			return fmt.Errorf("depends_on %s: no such ticket in project %s", dep, s.Project)
		}
		if e.Ticket.Type != TypeTask {
			return fmt.Errorf("depends_on %s: it is a %s; only tasks can be depended on, because only tasks become done", dep, e.Ticket.Type)
		}
	}
	return nil
}

// Get resolves ref (full ID or unique prefix) and returns the ticket.
func (s *Service) Get(ref string) (*Entry, error) {
	id, err := s.Index.ResolveID(s.Project, ref)
	if err != nil {
		return nil, err
	}
	return s.Index.Get(s.Project, id)
}

// RefusedError is a write to a ticket refused before anything was written:
// the reference names no one ticket, the ticket is in conflict, what it is
// refuses the change (Update's fn), or its file fails validation, as read or
// as it was to be written. The records are as they were, so a command that
// writes several tickets goes on to the next; any other error of a write is
// the records' own, a database error of the index among them, and stops it.
type RefusedError struct{ Err error }

func (e *RefusedError) Error() string { return e.Err.Error() }
func (e *RefusedError) Unwrap() error { return e.Err }

// refused is err, an error of a write before anything was written, as a
// RefusedError when it is a refusal: a reference that names no one ticket
// (ErrNoTicket, ErrAmbiguous), or a ticket that fails validation
// (InvalidError). Anything else is the records' own, and is returned as it
// is.
func refused(err error) error {
	var none *ErrNoTicket
	var ambiguous *ErrAmbiguous
	var invalid *InvalidError
	if errors.As(err, &none) || errors.As(err, &ambiguous) || errors.As(err, &invalid) {
		return &RefusedError{Err: err}
	}
	return err
}

// Update applies fn to the ticket, bumps the version, and persists. A move of
// its status that fn makes clears the run that sent it back (ReturnedBy)
// unless fn writes one, as only the machine's returns do. A reference that
// names no one ticket, a ticket in conflict, an error of fn, and a ticket
// file that fails validation are refused with a RefusedError. A write that
// cannot be indexed or committed is put back, the file and the index entry as
// they were, so the next attempt sees the ticket as it was; a push that fails
// keeps the commit, which the next write pushes with its own.
func (s *Service) Update(ctx context.Context, ref, what string, fn func(*Ticket) error) (*Ticket, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	e, err := s.Get(ref)
	if err != nil {
		return nil, refused(err)
	}
	if e.Conflict {
		return nil, &RefusedError{Err: s.ConflictOf(ctx, e.Ticket.ID)}
	}
	t, err := s.Store.ReadTicket(e.Ticket.ID) // the file is the truth
	if err != nil {
		return nil, refused(err)
	}
	status, returned := t.Status, t.ReturnedBy
	if err := fn(t); err != nil {
		return nil, &RefusedError{Err: err}
	}
	if t.Status != status && t.ReturnedBy == returned {
		t.ReturnedBy = ""
	}
	t.Version++
	t.UpdatedAt = s.now()
	path := s.Store.TicketPath(t.ID)
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := s.Store.WriteTicket(t); err != nil {
		return nil, refused(err)
	}
	written := "ticket " + t.ID
	restore := func() error { return writeAtomic(path, old) }
	// An upsert that fails changes nothing: the file alone is put back.
	if err := s.Index.Upsert(t, false); err != nil {
		return nil, s.putBack(err, written, written+"'s file was restored, its index row was never changed", restore)
	}
	undo := func() error { return errors.Join(restore(), s.Index.Upsert(e.Ticket, e.Conflict)) }
	if err := s.commitOrUndo(ctx, fmt.Sprintf("ticket %s: %s", t.ID, what), written, written+" is as it was", undo, path); err != nil {
		return nil, err
	}
	return t, nil
}

// Comment appends a comment by the service's actor.
func (s *Service) Comment(ctx context.Context, ref, text string) (*Ticket, error) {
	return s.Update(ctx, ref, "comment", func(t *Ticket) error {
		t.Comments = append(t.Comments, s.newComment(text))
		return nil
	})
}

// SetStatus is a person's move of a ticket to status (moveByHand).
func (s *Service) SetStatus(ctx context.Context, ref, status string) (*Ticket, error) {
	return s.Update(ctx, ref, "status "+status, func(t *Ticket) error {
		return s.moveByHand(t, status)
	})
}

// ScheduledComment is the comment a schedule leaves on its ticket.
const ScheduledComment = "scheduled"

// moveByHand is a person's move of t to status (Ticket.SetStatusByHand),
// as `update --status` and `schedule` make it: a task that leaves the
// backlog, which it does for ready only, is scheduled, and its comment says
// so. A task that waits for the Chief's approval (WaitsForApproval) is
// refused any move, a ready above all, which would go on past the wait: an
// approval or a close is its way on.
func (s *Service) moveByHand(t *Ticket, status string) error {
	if t.WaitsForApproval(s.threshold(t.To)) {
		return fmt.Errorf("ticket %s is blocked at round %d, which waits for the Chief's approval, and a person's move to %s does not go on past the wait: `saasy ticket approve %s` approves that round and returns the ticket to changes_requested, or `saasy ticket close %s` ends it", t.ID, t.Round(), status, t.ID, t.ID)
	}
	scheduled := t.Status == StatusBacklog
	if err := t.SetStatusByHand(status); err != nil {
		return err
	}
	if scheduled {
		t.Comments = append(t.Comments, s.newComment(ScheduledComment))
	}
	return nil
}

// readdress is a person's change of t's Builder to to, as `update --to`
// makes it, the addressee held as at filing (checkAddressee), a task in any
// status never to a Builder kept for shadowing. A task that waits for the
// Chief's approval (WaitsForApproval) is refused: the wait is judged by the
// threshold of the Builder the task names, so another Builder's could lift
// it. It is approved first, then readdressed. Whether the task may leave its
// repository is asked beside it (leavesRepository).
func (s *Service) readdress(t *Ticket, to string) error {
	if t.WaitsForApproval(s.threshold(t.To)) {
		return fmt.Errorf("ticket %s is blocked at round %d, which waits for the Chief's approval, and it keeps its Builder %s while it waits, since another Builder's rounds_before_approval could lift the wait: `saasy ticket approve %s` approves that round, after which --to readdresses it, or `saasy ticket close %s` ends it", t.ID, t.Round(), vcs.Printable(t.To, 80), t.ID, t.ID)
	}
	if err := s.checkAddressee(t.Type, to); err != nil {
		return err
	}
	t.To = to
	return nil
}

// goesOn says what the next run of t, a task just addressed to its Builder
// from another, goes on with: the branch that its latest run's record says
// origin had, and may have lost since, which the record cannot tell, with the
// pull request it has, under the Builder it is addressed to now, since both
// stay with the ticket from one Builder of a repository to another; and that
// Builder's model, account, limits, and threshold, under those of the model,
// the effort, and the limits that the ticket sets itself. The pull request is
// named only where the poll would take it for this ticket, on the Builder's
// repository, since a record is text a person can edit; and not where the
// record says that it merged or was closed, since the next run opens another.
// builders are the charter's. "" where the next run goes on with no branch: a
// ticket that is done, one with no run, a record that does not read or names
// no branch at origin, and one whose run or branch is of a Builder that is not
// on that repository.
func (s *Service) goesOn(t *Ticket, builders config.Builders) string {
	on := builders.OnRepository(t.To)
	run := t.LatestRun()
	if t.Type != TypeTask || t.Status == StatusDone || run == "" {
		return ""
	}
	rec, err := s.Store.ReadRun(run)
	if err != nil || rec.IsShadow() || rec.Ticket != t.ID || !rec.Pushed && rec.ContinuedCommit == "" {
		return ""
	}
	opened, ticketed := vcs.TicketBranchBuilder(rec.Branch, t.ID)
	if !ticketed || !slices.Contains(on, opened) || !slices.Contains(on, rec.Builder) {
		return ""
	}
	with := "its branch " + vcs.Printable(rec.Branch, 120) + ", where origin still holds it,"
	pull := LatestPull{Ticket: t, Record: rec, Project: s.Project, On: on}
	if !rec.PullSettled() && pull.Unheld() == "" && pull.Elsewhere(builders[t.To].Remote) == "" {
		with += " and its pull request " + vcs.Printable(rec.PRURL, 200) + ","
	}
	var own []string
	if t.Model != "" {
		own = append(own, "model")
	}
	if t.Effort != "" {
		own = append(own, "effort")
	}
	if t.Limits != nil {
		own = append(own, "limits")
	}
	under := ""
	if len(own) > 0 {
		under = ", under the " + strings.Join(own, " and ") + " the ticket sets itself"
	}
	return fmt.Sprintf("ticket %s's next run goes on with %s under builder %s, with that Builder's model, account, limits, and rounds_before_approval%s", t.ID, with, t.To, under)
}

// Schedule moves a task from the backlog to ready, a person's move, with the
// comment "scheduled", in one commit, pushed. A ticket that is not a task in
// the backlog is refused, naming its status, and so is one addressed to a
// Builder kept for shadowing, or that preflight's tier rule would refuse, a
// task with no level among them (checkTier), or its line rule, a published
// task with no line (lineMissing); nothing is written.
// Once written, it says which way the tier rule went, a ticket taken below its
// tier as a warning, and warns of a task with no track (WarnNoTrack).
func (s *Service) Schedule(ctx context.Context, ref string) (*Ticket, error) {
	var said func()
	t, err := s.Update(ctx, ref, "schedule", func(t *Ticket) error {
		if t.Type != TypeTask || t.Status != StatusBacklog {
			return fmt.Errorf("ticket %s is a %s at %s, not a task in the backlog; schedule moves a backlog task to ready and nothing else", t.ID, t.Type, t.Status)
		}
		if err := s.checkModel(*t); err != nil {
			return err
		}
		var err error
		if said, err = s.checkTier(*t); err != nil {
			return err
		}
		if err := s.lineMissing(*t); err != nil {
			return err
		}
		return s.moveByHand(t, StatusReady)
	})
	if err == nil {
		if said != nil {
			said()
		}
		s.WarnNoTrack(ctx, t)
	}
	return t, err
}

// threshold is the rounds of builder's tickets that start on their own
// (Thresholds), the default for a Builder the charter does not name.
func (s *Service) threshold(builder string) int {
	if n := s.Thresholds[builder]; n > 0 {
		return n
	}
	return config.DefaultRoundsBeforeApproval
}

// Approve is the Chief's approval of the round a task waits at
// (WaitsForApproval), `saasy ticket approve`: its approved set to its round,
// and the ticket moved from blocked to changes_requested, raising nothing,
// so that the round answers the review the mark names whole, with a comment
// naming the round and that review, in one commit, pushed. A ticket that is
// not a task, is not blocked, stands at a round its Builder's threshold lets
// start on its own, or has its round approved already, is refused with
// nothing written, and so is the command from the Architect's session,
// whose clone the take refuses it from: each later round needs its own.
func (s *Service) Approve(ctx context.Context, ref string) (*Ticket, error) {
	if s.Architect {
		return nil, &RefusedError{Err: errors.New("an approval is the Chief's, given from a terminal on the machine's records: the take refuses approved from the Architect's clone, so `saasy ticket approve` is not run from this session")}
	}
	return s.Update(ctx, ref, "approve", func(t *Ticket) error {
		threshold := s.threshold(t.To)
		switch {
		case t.Type != TypeTask:
			return fmt.Errorf("ticket %s is a %s; only a task's round is approved", t.ID, t.Type)
		case t.Status != StatusBlocked:
			return fmt.Errorf("ticket %s is %s, and an approval is given to a task blocked at a round that waits for it; there is nothing to approve", t.ID, t.Status)
		case t.Round() <= threshold:
			return fmt.Errorf("ticket %s is blocked at round %d, which starts on its own (rounds_before_approval is %d for builder %s), so it waits for no approval: `saasy ticket update %s --status ready` continues it, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", t.ID, t.Round(), threshold, vcs.Printable(t.To, 80), t.ID, t.ID, t.ID)
		case t.Approved >= t.Round():
			return fmt.Errorf("ticket %s is blocked at round %d, which the Chief approved already, so it waits for no approval: `saasy ticket update %s --status ready` continues it, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", t.ID, t.Round(), t.ID, t.ID, t.ID)
		}
		t.Approved, t.Status = t.Round(), StatusChangesRequested
		said := fmt.Sprintf("round `%d` approved by the Chief: the ticket is at changes_requested for it", t.Round())
		if t.LastReview != "" {
			said += fmt.Sprintf(", and the round answers review `%s`", t.LastReview)
		}
		t.Comments = append(t.Comments, s.newComment(said))
		return nil
	})
}

// MaxRetries is how many times the daemon returns a ticket for another try
// after runs that failed through no fault of its own.
const MaxRetries = 2

// NoRetryComment is the comment the daemon leaves on a ticket whose retries
// are used up.
var NoRetryComment = fmt.Sprintf("no retry: %d retries used; the ticket waits for the Chief", MaxRetries)

// RetryRefusedError is the daemon's retry refused before anything was
// written: the ticket is no longer as the run that was judged left it.
type RetryRefusedError struct {
	ID  string
	Why string
}

func (e *RetryRefusedError) Error() string {
	return fmt.Sprintf("ticket %s is not tried again: %s", e.ID, e.Why)
}

// Retry is the daemon's write after it judged a failed run of the ticket worth
// trying again (internal/run/judge.go): below MaxRetries, the ticket's
// retries are raised by one with a comment naming the run, its stage, its
// reason, and what was judged ("returned to <to>" or "a gate-again is owed"),
// and with to the ticket is moved from failed to it for the pick, the run
// named as the one that sent it back (ReturnedBy), all in one commit, pushed;
// at MaxRetries the ticket stays failed and the comment says so. to is ready,
// or for a round's record the status its claim took the ticket from
// (claimed_from), changes_requested for a round that answered a review, so
// that it answers its review again; "" leaves the ticket failed, for a
// gate-again, which it is owed from that write on (GateAgainOwed). retried
// reports which. The service writes as the
// run (As). A ticket that is no longer failed, or whose latest run is not the
// run judged (latestRun), since somebody moved it or a hand run took it up
// after the run failed, is refused with a RetryRefusedError and left as it is.
func (s *Service) Retry(ctx context.Context, id, stage, reason, to string) (t *Ticket, retried bool, err error) {
	return s.retry(ctx, id, stage, reason, to, func(*Ticket) string { return "" })
}

// RetryGate is Retry for a gate-again, which judges the run's commit for
// builder, the run's own, and for no other: where the ticket, as the records
// lock finds it, is addressed to another Builder, no retry is counted and
// none is owed, retried is false, and the ticket stays failed with the
// comment elsewhere says of it, written before the retries are looked at. A
// ticket addressed to another and back again is its Builder's, and is
// retried.
func (s *Service) RetryGate(ctx context.Context, id, stage, reason, builder string, elsewhere func(*Ticket) string) (t *Ticket, retried bool, err error) {
	return s.retry(ctx, id, stage, reason, "", func(t *Ticket) string {
		if t.To == builder {
			return ""
		}
		return elsewhere(t)
	})
}

// retry is Retry and RetryGate: none says, of the ticket under the records
// lock, the comment that stands in a retry's place, "" for a retry.
func (s *Service) retry(ctx context.Context, id, stage, reason, to string, none func(*Ticket) string) (t *Ticket, retried bool, err error) {
	if to != "" && !contains(roundFrom, to) {
		return nil, false, fmt.Errorf("a retry returns its ticket to %s, or leaves it failed for a gate-again, and not to %q", strings.Join(roundFrom, " or "), to)
	}
	t, err = s.Update(ctx, id, "retry after run "+s.Run, func(t *Ticket) error {
		if err := s.judgedLatest(t); err != nil {
			return err
		}
		if said := none(t); said != "" {
			t.Comments = append(t.Comments, s.newComment(said))
			return nil
		}
		if t.Retries >= MaxRetries {
			t.Comments = append(t.Comments, s.newComment(NoRetryComment))
			return nil
		}
		t.Retries++
		retried = true
		judged := "a gate-again is owed"
		if to != "" {
			t.Status, t.ReturnedBy, judged = to, s.Run, "returned to "+to
		} else {
			t.GateAgainOwed = s.Run
		}
		t.Comments = append(t.Comments, s.newComment(fmt.Sprintf("retry %d of %d after run %s failed at %s: %s (%s)", t.Retries, MaxRetries, s.Run, stage, reason, judged)))
		return nil
	})
	return t, retried, err
}

// SettleGateAgain ends the gate-again of run that task id is owed, with none
// made: the debt cleared and text said, in one commit, so that a machine that
// stops leaves both or neither. A ticket no longer at version, as its caller
// judged it, or owed none for that run, is refused with a RetryRefusedError and
// left as it is.
func (s *Service) SettleGateAgain(ctx context.Context, id, run string, version int, text string) (*Ticket, error) {
	return s.Update(ctx, id, "gate-again of run "+run+" not made", func(t *Ticket) error {
		switch {
		case run == "" || t.GateAgainOwed != run:
			return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("it is owed no gate-again of run %s any more", run)}
		case t.Version != version:
			return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("it is at version %d, not at %d as it was judged", t.Version, version)}
		}
		t.GateAgainOwed = ""
		t.Comments = append(t.Comments, s.newComment(text))
		return nil
	})
}

// AgainFromBranch is the daemon's write after it judged a failed run's gate
// failure the work's own, its branch at origin, so that the next run mends it
// there (run.VerdictFromBranch): the ticket moved from failed to to, ready or
// the status a round's claim took it from (claimed_from), as Retry returns
// one, the run named as the one that sent it back (ReturnedBy), with the
// comment "again from the branch after run <id> failed at <stage>: <reason>",
// the reason as the caller made it printable and cut, in one commit, pushed.
// No retry is counted: the round's runs bound what follows, inside its
// round, the next run continuing the branch with the gate's report as its
// input. It is refused as Retry is, the ticket left as it is, where it is no
// longer failed or its latest run is not the run judged.
func (s *Service) AgainFromBranch(ctx context.Context, id, stage, reason, to string) (*Ticket, error) {
	if !contains(roundFrom, to) {
		return nil, fmt.Errorf("a run judged again from the branch returns its ticket to %s, not to %q", strings.Join(roundFrom, " or "), to)
	}
	return s.Update(ctx, id, "again from the branch after run "+s.Run, func(t *Ticket) error {
		if err := s.judgedLatest(t); err != nil {
			return err
		}
		t.Status, t.ReturnedBy = to, s.Run
		t.Comments = append(t.Comments, s.newComment(fmt.Sprintf("again from the branch after run %s failed at %s: %s", s.Run, stage, reason)))
		return nil
	})
}

// JudgedComment is a comment of the daemon's after it judged a failed run of
// the ticket, the service's run (the way on of a wait, a gate-again owed on
// another machine), written as AgainFromBranch is guarded: a comment as
// saasy that carries a run makes that run the ticket's latest
// (Ticket.LatestRun), so one written after a newer run's claim would make the
// judged run the latest again. It is refused as Retry is, with a
// RetryRefusedError and nothing written, where the ticket is no longer failed
// or its latest run is not the run judged. text says the comment of the
// ticket as the records lock finds it, since its ways on differ with the
// Builder it is addressed to by then.
func (s *Service) JudgedComment(ctx context.Context, id string, text func(*Ticket) string) (*Ticket, error) {
	return s.Update(ctx, id, "comment after run "+s.Run, func(t *Ticket) error {
		if err := s.judgedLatest(t); err != nil {
			return err
		}
		t.Comments = append(t.Comments, s.newComment(text(t)))
		return nil
	})
}

// judgedLatest is the guard of the daemon's writes after it judged a run of t
// (Retry, AgainFromBranch, JudgedComment), asked under the records lock: a
// RetryRefusedError where t is no longer a failed task, or its latest run
// (Ticket.LatestRun) is not the run judged, the service's, since somebody
// moved it or a hand run took it up after the run failed; or where the
// records' copy of the judged run's record does not say failed, or cannot be
// read. The run's own end and the daemon's failure of a dead run (run.FailDead)
// both write it failed before the judgement acts; a person's `--status failed`
// while the run went on leaves it where the run last wrote it, verifying say,
// the run's end write then refused, and the ticket failed is the person's
// word, which the daemon does not take for a failure it judged.
func (s *Service) judgedLatest(t *Ticket) error {
	if t.Type != TypeTask || t.Status != StatusFailed {
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("it is %s, not failed: it was moved since run %s failed", t.Status, s.Run)}
	}
	if latest := t.LatestRun(); latest != s.Run {
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("its latest run is %q, not run %s that was judged: a run took it up since", latest, s.Run)}
	}
	held, err := s.Store.ReadRun(s.Run)
	switch {
	case err != nil:
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("the records' copy of run %s, which was judged, could not be read (%v), so its failure there is not known", s.Run, err)}
	case held.Ticket != t.ID:
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("the records' copy of run %s, which was judged, is a run of ticket %s", s.Run, held.Ticket)}
	case held.IsShadow():
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("run %s is a shadow's, which no judgement of the ticket's runs reads", s.Run)}
	case held.Status != StatusFailed:
		return &RetryRefusedError{ID: t.ID, Why: fmt.Sprintf("the records' copy of run %s, which was judged, stands at %s, not failed: the ticket was set failed while the run went on, and the run's own end was not written", s.Run, held.Status)}
	}
	return nil
}

// MovedOnError is a write of the daemon's poll refused before anything was
// written: the ticket is no longer as the poll read it, at the status it
// read, with the run whose pull request it asked as its latest by its
// comments (Ticket.LatestRun), and with the mark it read. The ticket is left
// as it is.
type MovedOnError struct {
	ID  string
	Why string
}

func (e *MovedOnError) Error() string {
	return fmt.Sprintf("ticket %s moved on since its pull request was read: %s", e.ID, e.Why)
}

// movedOn says why t has moved on from where the poll read it, a task at
// status from whose latest run by its comments is run, as a MovedOnError;
// nil when it has not. It is asked under the records lock, as Retry asks
// after the run it judged, and reads no run file there: the poll found run
// to be the newest of the ticket's records as well before it asked the host,
// and every move of a run to in_review or on from there comments with the
// run.
func movedOn(t *Ticket, from, run string) error {
	if t.Type != TypeTask || t.Status != from {
		return &MovedOnError{ID: t.ID, Why: fmt.Sprintf("it is %s, not %s", t.Status, from)}
	}
	if latest := t.LatestRun(); latest != run {
		return &MovedOnError{ID: t.ID, Why: fmt.Sprintf("its latest run is %s, not run %s, whose pull request was read", orNone(latest), run)}
	}
	return nil
}

// orNone is a run's ID, or "none" for no run.
func orNone(run string) string {
	if run == "" {
		return "none"
	}
	return run
}

// MarkReviews is the daemon's poll's write after it read the reviews on the
// pull request of a task's latest run (internal/daemon/poll.go): the
// ticket's mark, last_review, set to mark, and with to, the ticket moved
// there, a move to changes_requested on a request for changes starting the
// ticket's next round, its round (Ticket.Round) raised by one and the round's
// runs (RoundRuns) counted again, and with comment, the comment added, each
// RoundsPlace in it said as the round the move starts, in one commit, pushed.
// A round that move starts past threshold, the rounds of the ticket's Builder
// that start on their own, unapproved (Ticket.Unapproved), waits for the
// Chief's approval: the ticket is written blocked in place of
// changes_requested, in the same write, with waiting in place of comment,
// its RoundsPlace said the same way. The service writes as the run (As). A
// ticket that is no longer a task at from, the status the poll read, whose
// latest run by its comments is no longer the service's run, or whose mark is
// no longer was, since somebody moved it after the poll read it, is refused
// with a MovedOnError and left as it is.
func (s *Service) MarkReviews(ctx context.Context, id, from, was, mark, to string, threshold int, comment, waiting string) (*Ticket, error) {
	if to == StatusChangesRequested {
		if err := checkThreshold(threshold); err != nil {
			return nil, err
		}
	}
	return s.Update(ctx, id, "reviews read on the pull request of run "+s.Run, func(t *Ticket) error {
		if err := movedOn(t, from, s.Run); err != nil {
			return err
		}
		if t.LastReview != was {
			return &MovedOnError{ID: t.ID, Why: fmt.Sprintf("its mark is %q, not %q", t.LastReview, was)}
		}
		t.LastReview = mark
		if to != "" {
			t.Status = to
		}
		if to == StatusChangesRequested {
			t.Rounds, t.RoundRuns = t.Round()+1, 0
			if t.Unapproved(threshold) {
				t.Status, comment = StatusBlocked, waiting
			}
			comment = strings.ReplaceAll(comment, RoundsPlace, strconv.Itoa(t.Rounds))
		}
		if comment != "" {
			t.Comments = append(t.Comments, s.newComment(comment))
		}
		return nil
	})
}

// LatestRun is the ticket's latest run, by what its runs wrote on it: the
// run of the last comment saasy wrote for a run. A run comments on its
// ticket when it fails, when it opens its pull request, and when a
// gate-again takes it up, and the daemon's writes after a run's end carry
// that run, so a failed ticket's last such comment is its last run's. The
// comments are in the order they were written, which no machine's clock
// decides; "" for a ticket no run wrote on. Retry goes by it, and so does
// the daemon's poll, which acts on it only while it is the newest of the
// ticket's records too (Store.LatestRun).
func (t *Ticket) LatestRun() string {
	for i := len(t.Comments) - 1; i >= 0; i-- {
		if c := t.Comments[i]; c.Author == config.ActorSaasy && c.Run != "" {
			return c.Run
		}
	}
	return ""
}

// headWait bounds each read of the records' commit (head), which runs
// whatever became of its caller's context.
const headWait = 15 * time.Second

// head is the records repo's current commit, read whatever became of ctx:
// "" for a repository with no commit yet, or for no repository. known is
// false when git gave no answer.
func (s *Service) head(ctx context.Context) (commit string, known bool) {
	h, err := s.headResult(ctx)
	return h, err == nil
}

func (s *Service) headResult(ctx context.Context) (string, error) {
	if s.Repo == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), headWait)
	defer cancel()
	return readHead(s.Repo, ctx)
}

// Claimable reports why a ticket cannot be claimed, or nil: it is a ready
// task and every ticket it depends on is done.
func (s *Service) Claimable(t *Ticket) error {
	return s.claimable(t, StatusReady)
}

// RoundClaimable is Claimable for a run that continues its ticket's branch:
// why the ticket cannot be claimed for a round, or nil: it is a task at
// changes_requested or ready, and every ticket it depends on is done. A run
// asks it before its clone, as a new run asks Claimable; the claim holds the
// ticket to it again under the records lock, with the approval its round
// needs (ClaimRound).
func (s *Service) RoundClaimable(t *Ticket) error {
	return s.claimable(t, roundFrom...)
}

// claimable is Claimable with the statuses a claim takes the task from: ready
// for a new run's, and changes_requested or ready for a round's (ClaimRound).
func (s *Service) claimable(t *Ticket, statuses ...string) error {
	if t.Type != TypeTask {
		return fmt.Errorf("ticket %s is a %s; only tasks are claimed", t.ID, t.Type)
	}
	if !contains(statuses, t.Status) {
		said := strings.Join(statuses, " or ")
		return fmt.Errorf("ticket %s is %s, not %s; only %s tasks can be claimed", t.ID, t.Status, said, said)
	}
	for _, dep := range t.DependsOn {
		d, err := s.Index.Get(s.Project, dep)
		if err != nil {
			return fmt.Errorf("ticket %s depends on %s, which is unknown", t.ID, dep)
		}
		if d.Ticket.Status != StatusDone {
			return fmt.Errorf("ticket %s depends on %s, which is %s, not done", t.ID, dep, d.Ticket.Status)
		}
	}
	return nil
}

// Claim moves a ready task to claimed for its builder (the run's first step).
func (s *Service) Claim(ctx context.Context, ref string) (*Ticket, error) {
	return s.Update(ctx, ref, "claim", func(t *Ticket) error {
		if err := s.Claimable(t); err != nil {
			return err
		}
		t.Status = StatusClaimed
		return nil
	})
}

// As returns a copy of the service that writes as actor on behalf of a run:
// the author of what it creates, the run on every ticket and comment, and the
// identity of its commits in the records repo. The service it is called on is
// left as it was.
//
// The take's memory (refusedTip and the rest, TakeJudging) is not carried, nor
// read: the daemon's tick writes it while a child's end makes a copy on its
// own goroutine (run.FailDead), and a copy that writes as a run has no use
// for it. A field added to Service is added here, or to the test that says
// what is not carried.
func (s *Service) As(actor, run string) *Service {
	own := &Service{
		Project: s.Project, Prefix: s.Prefix, Store: s.Store, Index: s.Index, Repo: s.Repo,
		Actor: actor, Machine: s.Machine, Run: run, Builders: s.Builders, KeptForShadowing: s.KeptForShadowing, Harnesses: s.Harnesses, Thresholds: s.Thresholds, Repository: s.Repository, Place: s.Place, TagWords: s.TagWords,
		Publishes: s.Publishes, Studio: s.Studio, Warn: s.Warn, Say: s.Say, Wake: s.Wake, Now: s.Now, Architect: s.Architect, Unattended: s.Unattended, Lane: s.Lane, Unpaused: s.Unpaused,
		claimPush: s.claimPush, fetched: s.fetched,
	}
	if s.Repo != nil {
		repo := *s.Repo
		repo.Name, repo.Email = actor, actor+"@"+own.Machine
		own.Repo = &repo
	}
	return own
}

// Transition moves a run's ticket to status to and writes the run's record
// with it, in one commit of the records repo: a transition and what the run
// knew at that point are one fact. The ticket must be a task standing at one
// of from: a status somebody else set while the run was going is not written
// over. comment, when not empty, is added to the ticket in the same write.
// The record's status is set to to. A move to in_review leaves the poll's
// mark: the pull request was open already (TransitionOpened).
func (s *Service) Transition(ctx context.Context, id string, from []string, to, comment string, rec *RunRecord) (*Ticket, error) {
	return s.transition(ctx, id, from, to, comment, rec, move{})
}

// TransitionOpened is Transition to in_review by a run that has just opened
// its pull request: the poll's mark, last_review, set to "" in the same
// commit, since the mark belongs to the pull request and this one is new.
func (s *Service) TransitionOpened(ctx context.Context, id string, from []string, comment string, rec *RunRecord) (*Ticket, error) {
	return s.transition(ctx, id, from, StatusInReview, comment, rec, move{opened: true})
}

// RoundsPlace marks, in the comment of a round's claim, of the hold's write in
// a claim's place, or of the poll's move on a request for changes, where the
// task's round is said: each RoundsPlace is replaced by the round
// (Ticket.Round) as the ticket file reads under the records lock, raised by
// the poll's move (MarkReviews), since a move that lost at origin reads the
// ticket again.
const RoundsPlace = "<rounds>"

// roundFrom are the statuses a run that continues its ticket's branch takes
// it from: a request for changes, or ready, for the gate's report, a resume,
// or a retry.
var roundFrom = []string{StatusChangesRequested, StatusReady}

// UnapprovedError is a claim that would start a session refused under the
// records lock (ClaimRun, ClaimRound): the task's round, as its file reads
// after the pull, is past the threshold and not approved (Ticket.Unapproved).
// Nothing was written; the caller writes HoldForApproval in its place.
type UnapprovedError struct {
	ID string
	// Round and Approved are the task's as read; Threshold the rounds that
	// start on their own it was judged by.
	Round, Approved, Threshold int
}

func (e *UnapprovedError) Error() string {
	return fmt.Sprintf("ticket %s is not claimed: round %d is past the %d that start on their own and waits for the Chief's approval (the highest approved is %d), and the run writes the ticket blocked instead", e.ID, e.Round, e.Threshold, e.Approved)
}

// ApprovedError is the hold's write refused under the records lock
// (HoldForApproval): the task's round, as its file reads after the pull,
// needs no approval it lacks, approved since the run read it or at a round
// that starts on its own. Nothing was written; the caller claims in its
// place.
type ApprovedError struct {
	ID string
	// Round and Approved are the task's as read; Threshold the rounds that
	// start on their own it was judged by.
	Round, Approved, Threshold int
}

func (e *ApprovedError) Error() string {
	return fmt.Sprintf("ticket %s is not held for the Chief's approval: round %d is within the %d that start on their own or approved (the highest approved is %d), and the run claims it instead", e.ID, e.Round, e.Threshold, e.Approved)
}

// RoundMovedError is a round's claim refused under the records lock
// (ClaimRound): the task's rounds, its latest run by its comments, or the run
// that sent it back (ReturnedBy) are not what the round's input was built
// from, as a person's ready or another machine's round between the run's read
// and its claim leaves them. Nothing was written; the caller reads the ticket
// again and builds its round anew. Its text keeps the run IDs it was given
// whole, a comment's and a record's text: the caller says it through its own
// filter, its redaction, and then any cut, in that order so that no cut
// leaves part of a secret the redaction would no longer know, and a cut made
// here would come before them.
type RoundMovedError struct {
	ID string
	// Rounds, Latest, and Returned are the task's rounds, latest run, and the
	// run that sent it back as read under the lock; Read, Continues, and
	// ReadReturned are what the round was built from.
	Rounds, Read           int
	Latest, Continues      string
	Returned, ReadReturned string
}

func (e *RoundMovedError) Error() string {
	run := func(id string) string {
		if id == "" {
			return "none"
		}
		return "run " + id
	}
	back := ""
	if e.Returned != e.ReadReturned {
		back = fmt.Sprintf("; the run that sent it back is %s, and the round was built where it was %s", run(e.Returned), run(e.ReadReturned))
	}
	return fmt.Sprintf("ticket %s is not claimed for this round: its rounds are %d and its latest run is %s, and the round was built from %d rounds and %s%s, so the ticket is read again", e.ID, e.Rounds, run(e.Latest), e.Read, run(e.Continues), back)
}

// AtLimitError is a claim that would start a session refused under the
// records lock (ClaimRun, ClaimRound): the runs of the task's current round
// (RoundRuns), as its file reads after the pull, are at or past the limits'
// runs_per_round. Nothing was written; the caller writes BlockAtLimit in its
// place.
type AtLimitError struct {
	ID string
	// Runs are the round's runs as read; Limit the limit they were judged by.
	Runs, Limit int
}

func (e *AtLimitError) Error() string {
	return fmt.Sprintf("ticket %s is not claimed: the runs of its round are %d, at or past the limit of %d (runs_per_round), and the run writes it blocked instead", e.ID, e.Runs, e.Limit)
}

// BelowLimitError is the limit's write refused under the records lock
// (BlockAtLimit): the runs of the task's round, as its file reads after the
// pull, are below the limit, as a person's return to ready leaves them.
// Nothing was written; the caller claims in its place.
type BelowLimitError struct {
	ID string
	// Runs are the round's runs as read; Limit the limit they were judged by.
	Runs, Limit int
}

func (e *BelowLimitError) Error() string {
	return fmt.Sprintf("ticket %s is not blocked at the runs of its round: they are %d, below the limit of %d (runs_per_round), as a person's return to ready leaves them, and the run claims it instead", e.ID, e.Runs, e.Limit)
}

// RunsPlace marks, in the comment of the write in place of a claim at the
// round's runs (BlockAtLimit), where they are said, as the ticket file reads
// under the records lock.
const RunsPlace = "<runs>"

// ClaimRound is the claim of a run that continues its ticket's branch
// (internal/run/continued.go): Transition to
// claimed from from, which names changes_requested, ready, or both, with the
// task's round's runs raised by one, its round left as it is, and comment
// added, each RoundsPlace in it said as the round, in the same commit as rec,
// which names that round. The ticket is held to what Claimable holds it to
// but its status, which from holds, and one in conflict is refused; then to
// threshold, the rounds of its Builder that start on their own, and its
// round's runs, limits.RunsPerRound, each a whole number above zero (refused
// before the lock otherwise): a task whose round, as the ticket file reads
// under the records lock after the pull, waits for an approval it lacks
// (Ticket.Unapproved) is refused with an UnapprovedError, and after that one
// whose round's runs are at or past their limit with an AtLimitError,
// nothing written. Before both, the task's rounds are held to rounds, the
// count the round's input was built from, its latest run (Ticket.LatestRun)
// to the run rec continues, the one that input was built on, and the run
// that sent it back to returned, which tells whose move put it where the
// round read it: any moved is a RoundMovedError, nothing written. The claim's
// record names the status it took the ticket from (claimed_from). An
// unattended run's claim is pushed expecting origin and undone whole on a
// loss, as a claim is (claims), and a loss tried again judges all of it again
// on the ticket the winner left. A new run's claim is ClaimRun.
func (s *Service) ClaimRound(ctx context.Context, id string, from []string, limits config.Limits, threshold, rounds int, returned, comment string, rec *RunRecord) (*Ticket, error) {
	if err := fromRound(from, StatusClaimed); err != nil {
		return nil, err
	}
	if err := checkThreshold(threshold); err != nil {
		return nil, err
	}
	if err := checkRuns(limits.RunsPerRound); err != nil {
		return nil, err
	}
	return s.transition(ctx, id, from, StatusClaimed, comment, rec, move{round: true, threshold: threshold, rounds: rounds, returned: returned, runs: limits.RunsPerRound})
}

// ClaimRun is a new run's claim of its ticket: Transition to claimed from
// ready with rec, the round's runs raised by one and the ticket's round set to
// 1 where none is counted, a ticket's first run opening its round 1, in the
// same commit, rec naming the round, which a fresh branch after a person
// deleted the old one keeps. It is held under the records lock after the pull
// as a round's claim is (ClaimRound), to threshold and then to runs, the
// limits' runs_per_round, each a whole number above zero (refused before the
// lock otherwise): a task whose round waits for an approval it lacks is
// refused with an UnapprovedError, the caller writing HoldForApproval in its
// place, and one whose round's runs are at or past runs with an
// AtLimitError, the caller writing BlockAtLimit; nothing is written. It is
// pushed and undone on a loss as a claim is (claims).
func (s *Service) ClaimRun(ctx context.Context, id string, threshold, runs int, rec *RunRecord) (*Ticket, error) {
	if err := checkThreshold(threshold); err != nil {
		return nil, err
	}
	if err := checkRuns(runs); err != nil {
		return nil, err
	}
	return s.transition(ctx, id, []string{StatusReady}, StatusClaimed, "", rec, move{first: true, threshold: threshold, runs: runs})
}

// BlockAtLimit is the write a run that would start a session makes in place
// of its claim when the runs of the task's round are at or past runs, the
// limits' runs_per_round: Transition to blocked from from, which names
// changes_requested, ready, or both, with rec, which the caller fills, and
// comment, each RunsPlace in it said as the round's runs read, pushed and
// undone on a loss as a claim is (claims), rec naming the ticket's round. The
// counts are left as they are. A task whose round's runs, as the ticket file
// reads under the records lock after the pull, are below runs (a person's
// return to ready landed first) is refused with a BelowLimitError and nothing
// written, on every attempt.
func (s *Service) BlockAtLimit(ctx context.Context, id string, from []string, runs int, comment string, rec *RunRecord) (*Ticket, error) {
	if err := fromRound(from, StatusBlocked); err != nil {
		return nil, err
	}
	if err := checkRuns(runs); err != nil {
		return nil, err
	}
	return s.transition(ctx, id, from, StatusBlocked, comment, rec, move{atLimit: true, runs: runs})
}

// HoldForApproval is the write a run that would start a session makes in
// place of its claim when the task's round waits for an approval it lacks
// (Ticket.Unapproved), threshold being the claim's: Transition to blocked
// from from, which names changes_requested, ready, or both, with rec, which
// the caller fills and which names the ticket's round, and comment, each
// RoundsPlace in it said as the round read (WaitComment), pushed and undone
// on a loss as a claim is (claims). The counts are left as they are. A task
// whose round, as the ticket file reads under the records lock after the
// pull, needs no approval it lacks (approved since the run read it) is
// refused with an ApprovedError and nothing written, on every attempt; so is
// one no longer at the status from names.
func (s *Service) HoldForApproval(ctx context.Context, id string, from []string, threshold int, comment string, rec *RunRecord) (*Ticket, error) {
	if err := fromRound(from, StatusBlocked); err != nil {
		return nil, err
	}
	if err := checkThreshold(threshold); err != nil {
		return nil, err
	}
	return s.transition(ctx, id, from, StatusBlocked, comment, rec, move{held: true, threshold: threshold})
}

// SettleAtClaim is the write a round makes in place of its claim at ready
// where the machine made the ticket's last move to ready and the pull request
// the ticket's latest record names, which the round would have kept, the host
// answers merged, closed, or into another base: Transition to in_review from
// ready with rec, which the caller fills and which names that pull request,
// and comment, pushed and undone on a loss as a claim is (claims), for the
// poll to settle. Rounds and the mark are left as they are. Under the records
// lock, after the pull, on every attempt, the ticket is held to what the
// round was read from: its last move to ready still the machine's
// (Ticket.ReadiedByHand), and its latest run (Ticket.LatestRun) still the run
// rec continues; a person's ready or another run since is refused with
// nothing written, the refusal keeping the run IDs it names whole, a
// comment's and a record's text, for the caller to say through its own
// filter and redaction, as RoundMovedError's.
func (s *Service) SettleAtClaim(ctx context.Context, id, comment string, rec *RunRecord) (*Ticket, error) {
	return s.transition(ctx, id, []string{StatusReady}, StatusInReview, comment, rec, move{settled: true})
}

// TransitionBack is the failure's write of a round whose session the vendor or
// an interrupt cut short with nothing committed: Transition with the run's
// record failed, as rec, which names its failure, says, and the ticket
// returned from from to back, the status it had at the round's claim,
// changes_requested or ready, the run named as the one that sent it back
// (ReturnedBy), with comment, in one commit. Its round is left as it is, the
// next run going on inside it, and its round's runs as the claim counted
// them, since the session was paid for; its branch is at origin where the
// round found it, for the next run to go on from.
func (s *Service) TransitionBack(ctx context.Context, id string, from []string, back, comment string, rec *RunRecord) (*Ticket, error) {
	if !contains(roundFrom, back) {
		return nil, fmt.Errorf("a round that committed nothing returns its ticket to %s, not to %q", strings.Join(roundFrom, " or "), back)
	}
	if rec == nil || rec.Failure == nil {
		return nil, fmt.Errorf("a round's ticket is returned to %s with the record of its failure", back)
	}
	return s.transition(ctx, id, from, back, comment, rec, move{back: true})
}

// fromRound refuses a round's move to status from anything but roundFrom.
func fromRound(from []string, to string) error {
	if len(from) == 0 || slices.ContainsFunc(from, func(st string) bool { return !contains(roundFrom, st) }) {
		return fmt.Errorf("a run continuing a ticket's branch moves it to %s from %s, not from %s", to, strings.Join(roundFrom, " or "), strings.Join(from, " or "))
	}
	return nil
}

// checkThreshold refuses a threshold that is not a whole number above zero:
// the caller reads it from the Builder's table of the charter
// (config.Builder.Threshold).
func checkThreshold(threshold int) error {
	if threshold < 1 {
		return fmt.Errorf("a threshold of %d rounds: the rounds that start on their own are a whole number above zero, read from the Builder's rounds_before_approval (%d when left out)", threshold, config.DefaultRoundsBeforeApproval)
	}
	return nil
}

// checkRuns refuses a limit on a round's runs that is not a whole number
// above zero: the caller reads it from the limits' runs_per_round, which are
// three when left out.
func checkRuns(limit int) error {
	if limit < 1 {
		return fmt.Errorf("a limit of %d on a round's runs: the limit is a whole number above zero, read from the limits' runs_per_round (three when left out)", limit)
	}
	return nil
}

// move is what a transition writes beside the status: with opened, the mark
// cleared by the run that opened a pull request (TransitionOpened); with
// first, a new run's claim, which opens the ticket's round 1 where none is
// counted (ClaimRun); with round, a round's claim (ClaimRound); with held,
// the write in a claim's place at a round that waits for the Chief's approval
// (HoldForApproval); with atLimit, the write in a claim's place at the
// round's runs (BlockAtLimit); with settled, the write in its place on a
// settled pull request (SettleAtClaim); with back, the ticket returned to
// where a round took it from and the record failed (TransitionBack).
// threshold is the rounds that start on their own the claims and the hold's
// write are judged by, under the records lock, rounds the count a round's
// input was built from, and returned the run that sent the ticket back as it
// read; runs, above zero on a claim that starts a session and on the limit's
// write, the limit on the round's runs they are judged by.
type move struct {
	opened, first, round, held, atLimit, settled, back bool
	threshold, rounds, runs                            int
	returned                                           string
}

// namesRound reports whether the move is a Builder's claim or a write in a
// claim's place, whose record names the ticket's round as the lock reads it.
func (mv move) namesRound() bool {
	return mv.first || mv.round || mv.held || mv.atLimit || mv.settled
}

// place is where a write in a claim's place is made, for what is said of it
// when its push is lost (moveOf, landedAnyway): "" for a claim.
func (mv move) place() string {
	switch {
	case mv.held:
		return "waiting for the Chief's approval"
	case mv.atLimit:
		return "at the limit on its round's runs (runs_per_round)"
	case mv.settled:
		return "on its settled pull request"
	}
	return ""
}

// transition is Transition, with what mv says written beside the move.
func (s *Service) transition(ctx context.Context, id string, from []string, to, comment string, rec *RunRecord, mv move) (*Ticket, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	// An unattended claim is made against the records as origin has them
	// now, under the lock: what the pull brings is read below, and origin's
	// branch as the pull left it is what the push expects. A push that
	// loses to a commit that is not a claim of this ticket is read again
	// and tried again, a bounded number of times; the ticket as the winner
	// left it decides. The claim is an unattended run's first move, known by
	// the move itself (claims).
	claim := s.Unattended && s.Repo != nil && claims(from, to)
	for attempt := 1; ; attempt++ {
		expect := ""
		if claim {
			if err := s.pullLocked(ctx); err != nil {
				return nil, err
			}
			if expect, err = s.Repo.OriginHead(ctx); err != nil {
				return nil, err
			}
		}
		t, err := s.transitionLocked(ctx, id, from, to, comment, rec, claim, expect, mv)
		var lost *ClaimLostError
		if claim && errors.As(err, &lost) && lost.Rejected && attempt < claimAttempts {
			s.warn(fmt.Sprintf("another commit landed at origin first; reading ticket %s again (attempt %d)", id, attempt))
			continue
		}
		return t, err
	}
}

// TransitionLatest is the daemon's poll's Transition of a task whose pull
// request merged or was closed: made only while, under the records lock, the
// ticket still stands at from, the status the poll read, and rec's run is
// still its latest by its comments (Ticket.LatestRun); the guard reads no run
// file. A ticket that moved on since the poll read it is refused with a
// MovedOnError and left as it is.
func (s *Service) TransitionLatest(ctx context.Context, id, from, to, comment string, rec *RunRecord) (*Ticket, error) {
	return s.transitionLatest(ctx, id, from, to, comment, rec, nil)
}

// TransitionMerged guards the check and the move with the same merge
// record, including a check that found no record.
func (s *Service) TransitionMerged(ctx context.Context, checked *Ticket, comment string, rec *RunRecord) (*Ticket, error) {
	return s.transitionLatest(ctx, checked.ID, checked.Status, StatusDone, comment, rec, checked)
}

func (s *Service) transitionLatest(ctx context.Context, id, from, to, comment string, rec *RunRecord, checked *Ticket) (*Ticket, error) {
	if rec == nil || rec.Ticket != id {
		return nil, fmt.Errorf("a transition of ticket %s is written with the record of a run of that ticket", id)
	}
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	t, err := s.Store.ReadTicket(id)
	if err != nil {
		return nil, err
	}
	if err := movedOn(t, from, rec.RunID); err != nil {
		return nil, err
	}
	if checked != nil && !t.HoldsMerge(checked.Merge) {
		return nil, &MovedOnError{ID: id, Why: "its merge record changed after the check"}
	}
	return s.transitionLocked(ctx, id, []string{from}, to, comment, rec, false, "", move{})
}

// claims reports whether a move is a run's claim of its ticket: a ready
// ticket's move to claimed, or a gate-again's move of a failed ticket to
// verifying; a round's move to claimed from changes_requested, and the write
// a run makes in its place at a round that waits for the Chief's approval or
// at the limit on its round's runs, to blocked from changes_requested or
// ready, or on a settled pull
// request, to in_review from ready (SettleAtClaim). It is the move that says
// so, and nothing the run's record holds.
func claims(from []string, to string) bool {
	switch to {
	case StatusClaimed, StatusBlocked:
		return contains(from, StatusReady) || contains(from, StatusChangesRequested)
	case StatusVerifying:
		return contains(from, StatusFailed)
	case StatusInReview:
		return contains(from, StatusReady)
	}
	return false
}

// transitionLocked is Transition under the records lock, for one attempt.
func (s *Service) transitionLocked(ctx context.Context, id string, from []string, to, comment string, rec *RunRecord, claim bool, expect string, mv move) (*Ticket, error) {
	e, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if e.Conflict {
		return nil, s.ConflictOf(ctx, e.Ticket.ID)
	}
	t, err := s.Store.ReadTicket(e.Ticket.ID) // the file is the truth
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.Ticket != t.ID {
		return nil, fmt.Errorf("a transition of ticket %s is written with the record of a run of that ticket", t.ID)
	}
	// The record's status is the ticket's, but for a round's failure that
	// returns the ticket to where the round took it from.
	status := to
	if mv.back {
		status = StatusFailed
	}
	if !contains(runStatuses, status) {
		return nil, fmt.Errorf("a run moves its ticket to one of %s, not to %q", strings.Join(runStatuses, ", "), to)
	}
	if t.Type != TypeTask {
		return nil, fmt.Errorf("ticket %s is a %s; only a task is run", t.ID, t.Type)
	}
	if !contains(from, t.Status) {
		return nil, fmt.Errorf("ticket %s is %s, and the run expected it at %s: something else changed it while the run was going, so the run does not write over it", t.ID, t.Status, strings.Join(from, " or "))
	}
	if to == StatusDone && !contains(NoRunStatuses, t.Status) {
		return nil, fmt.Errorf("ticket %s is %s: a run's ticket is done when its pull request merged, from %s, and never while a run of it goes", t.ID, t.Status, strings.Join(NoRunStatuses, ", "))
	}
	// A run takes up a ticket for the Builder it is addressed to alone: a
	// person may have addressed it to another since the run read it, and the
	// run holds the first one's entry, account, and clone.
	if claims(from, to) && rec.Builder != t.To {
		return nil, fmt.Errorf("ticket %s is addressed to builder %s now, and run %s is builder %s's, so the run takes up nothing: the ticket's next run is %s's", t.ID, vcs.Printable(t.To, 80), rec.RunID, vcs.Printable(rec.Builder, 80), vcs.Printable(t.To, 80))
	}
	if to == StatusClaimed {
		statuses := []string{StatusReady}
		if mv.round {
			statuses = roundFrom
		}
		if err := s.claimable(t, statuses...); err != nil {
			return nil, err
		}
	}
	// The repository's lanes, judged again on the records as they hold now, for
	// a claim that starts work: never for the writes in a claim's place, which
	// take none.
	takesLane := claims(from, to) && !mv.held && !mv.atLimit && !mv.settled
	if s.Lane != nil && takesLane {
		if err := s.Lane(t); err != nil {
			return nil, err
		}
	}
	// The round's input, the approval, and the round's runs are judged here,
	// on every attempt, on the ticket file as it holds now: after the pull for
	// an unattended run, and after the winner's commit when a push lost, since
	// another machine's word may have moved any of them in between.
	switch {
	case mv.round && (t.Rounds != mv.rounds || t.LatestRun() != rec.Continues || t.ReturnedBy != mv.returned):
		return nil, &RoundMovedError{ID: t.ID, Rounds: t.Rounds, Read: mv.rounds, Latest: t.LatestRun(), Continues: rec.Continues, Returned: t.ReturnedBy, ReadReturned: mv.returned}
	case (mv.first || mv.round) && t.Unapproved(mv.threshold):
		return nil, &UnapprovedError{ID: t.ID, Round: t.Round(), Approved: t.Approved, Threshold: mv.threshold}
	case mv.runs > 0 && !mv.atLimit && t.RoundRuns >= mv.runs:
		return nil, &AtLimitError{ID: t.ID, Runs: t.RoundRuns, Limit: mv.runs}
	case mv.held && !t.Unapproved(mv.threshold):
		return nil, &ApprovedError{ID: t.ID, Round: t.Round(), Approved: t.Approved, Threshold: mv.threshold}
	case mv.atLimit && t.RoundRuns < mv.runs:
		return nil, &BelowLimitError{ID: t.ID, Runs: t.RoundRuns, Limit: mv.runs}
	case mv.settled && t.ReadiedByHand():
		return nil, fmt.Errorf("ticket %s is not moved to in_review in place of its round's claim: a person set it ready since the round read it, and the pull request the machine's return would have kept is not the round's after a person's word, so the run starts nothing on it: start it again", t.ID)
	case mv.settled && t.LatestRun() != rec.Continues:
		return nil, fmt.Errorf("ticket %s is not moved to in_review in place of its round's claim: its latest run is %s, not run %s, which the round continued, so the run starts nothing on it: start it again", t.ID, orNone(t.LatestRun()), rec.Continues)
	}
	if s.Unpaused != nil && claims(from, to) {
		if err := s.Unpaused(); err != nil {
			return nil, err
		}
	}
	if mv.round {
		rec.ClaimedFrom = t.Status
	}
	// A round sent back is the machine's return, which names its run; every
	// other move of a run's clears that.
	t.Status, t.ReturnedBy = to, ""
	if takesLane {
		t.HoldsLane = true
	}
	if mv.back {
		t.ReturnedBy = rec.RunID
	}
	if mv.opened {
		t.LastReview = ""
	}
	if mv.first && t.Rounds == 0 {
		t.Rounds = 1
	}
	if mv.runs > 0 && !mv.atLimit {
		t.RoundRuns++
	}
	if mv.namesRound() {
		rec.Round = t.Round()
	}
	if mv.round || mv.held {
		comment = strings.ReplaceAll(comment, RoundsPlace, strconv.Itoa(t.Round()))
	}
	if mv.atLimit {
		comment = strings.ReplaceAll(comment, RunsPlace, strconv.Itoa(t.RoundRuns))
	}
	if strings.TrimSpace(comment) != "" {
		t.Comments = append(t.Comments, s.newComment(comment))
	}
	t.Version++
	t.UpdatedAt = s.now()

	// What the two files hold now, to put back if the transition cannot be
	// written whole: a ticket file that says claimed beside a message that
	// says it was not would be worse than either.
	ticketPath, runPath := s.Store.TicketPath(t.ID), s.Store.RunPath(rec.RunID)
	oldTicket, err := os.ReadFile(ticketPath)
	if err != nil {
		return nil, err
	}
	oldRun, err := os.ReadFile(runPath)
	hadRun := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	oldStatus := rec.Status
	undo := func(cause error) error {
		rec.Status = oldStatus
		problems := []error{writeAtomic(ticketPath, oldTicket)}
		if hadRun {
			problems = append(problems, writeAtomic(runPath, oldRun))
		} else if rerr := os.Remove(runPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			problems = append(problems, rerr)
		}
		if back := errors.Join(problems...); back != nil {
			return fmt.Errorf("%w; and the ticket and the run's record could not be put back as they were (%v): they are written and not committed", cause, back)
		}
		return fmt.Errorf("%w; the ticket and the run's record were put back as they were", cause)
	}

	rec.Status = status
	rec.SchemaVersion = SchemaVersion
	rec.Project = s.Project
	if rec.Machine == "" {
		rec.Machine = s.Machine
	}
	// The record first: it is the one a schema can refuse, and nothing is
	// written yet when it does.
	if err := s.Store.WriteRun(rec); err != nil {
		rec.Status = oldStatus
		return nil, err
	}
	if err := s.Store.WriteTicket(t); err != nil {
		return nil, undo(err)
	}
	before, knownBefore := s.head(ctx)
	msg := fmt.Sprintf("run %s: ticket %s %s", rec.RunID, t.ID, to)
	var commitErr error
	if claim {
		// A claim that did not land has been undone whole, the files with
		// it, and the records pulled: the refusal is returned as it is.
		commitErr = s.commitClaim(ctx, t.ID, to, mv.place(), msg, expect, runPath, ticketPath)
		var lost *ClaimLostError
		if errors.As(commitErr, &lost) {
			rec.Status = oldStatus
			return nil, commitErr
		}
	} else {
		commitErr = s.commit(ctx, msg, runPath, ticketPath)
	}
	if commitErr != nil {
		// A commit can be made and still be reported as failed, when the
		// context ends as git finishes, or when a claim's push did not land
		// and the commit could not be undone. The records are locked, so a
		// HEAD that moved is this commit: it stands, and nothing is put
		// back over it. A HEAD that cannot be read says nothing either way,
		// and the files are then left as written rather than put back over
		// a commit that may be there.
		after, knownAfter := s.head(ctx)
		switch {
		case !knownBefore || !knownAfter:
			return nil, fmt.Errorf("%w; whether the commit was made could not be found out, so the ticket and the run's record are left as written, committed or not: run `git status` in %s", commitErr, s.Store.Dir)
		case after == before:
			return nil, undo(commitErr)
		case claim:
			return nil, fmt.Errorf("%w: the commit stands here and is not at origin", commitErr)
		}
		s.warn("the transition of ticket " + t.ID + " to " + to + " was committed, though the commit reported: " + commitErr.Error())
	}
	// The index after the commit, so a transition that was not committed
	// never shows in it. A failure here is mended by the next read: the
	// records repo's HEAD has moved, and the index is rebuilt from the files.
	if err := s.Index.UpsertRun(rec); err != nil {
		s.warn("the index was not updated with run " + rec.RunID + ": " + err.Error())
	}
	if err := s.Index.Upsert(t, false); err != nil {
		s.warn("the index was not updated with ticket " + t.ID + ": " + err.Error())
	}
	return t, nil
}

// Ack marks a note acked.
func (s *Service) Ack(ctx context.Context, ref string) (*Ticket, error) {
	return s.Update(ctx, ref, "ack", func(t *Ticket) error {
		if t.Type != TypeNote {
			return fmt.Errorf("ticket %s is a %s; only notes are acked", t.ID, t.Type)
		}
		t.Status = StatusAcked
		return nil
	})
}

// Resolve settles a conflict by keeping the local or the remote version. In
// the Architect's clone the keep is held first (keepable). A ticket whose
// tickets/ file this binary cannot read, or whose file is gone, is in no
// index, and its conflict is settled by its full ID; the ticket is then nil,
// the local version being one that cannot be read or none. On a machine, a
// ticket whose file is gone is one this machine deleted while the other
// changed it: --keep remote puts the other's version back, and --keep local
// takes conflicts/ away and commits that alone.
func (s *Service) Resolve(ctx context.Context, ref, keep string) (*Ticket, error) {
	if keep != "local" && keep != "remote" {
		return nil, fmt.Errorf("--keep must be local or remote, got %q", keep)
	}
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	id, err := s.Index.ResolveID(s.Project, ref)
	var none *ErrNoTicket
	if errors.As(err, &none) && ValidID(ref) && s.Store.InConflict(ref) {
		id, err = ref, nil
	}
	if err != nil {
		return nil, err
	}
	if !s.Store.InConflict(id) {
		return nil, fmt.Errorf("ticket %s is not in conflict", id)
	}
	_, err = os.Lstat(s.Store.TicketPath(id))
	gone := errors.Is(err, os.ErrNotExist)
	if s.Architect {
		if err := s.keepable(ctx, id, keep, gone); err != nil {
			return nil, err
		}
	}
	if keep == "remote" {
		raw, err := os.ReadFile(s.Store.ConflictPath(id))
		if err != nil {
			return nil, err
		}
		t, err := ValidateTicketJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("the remote version of %s is not valid: %w", id, err)
		}
		if err := s.Store.WriteTicket(t); err != nil {
			return nil, err
		}
	}
	if err := s.Store.ClearConflict(id); err != nil {
		return nil, err
	}
	t, err := s.Store.ReadTicket(id)
	if err != nil && keep == "remote" {
		return nil, err
	}
	if t != nil {
		if err := s.Index.Upsert(t, false); err != nil {
			return nil, err
		}
	}
	// Only what a commit can stage: a path neither on disk nor in the index,
	// a ticket deleted before the pull, is one git refuses as matching nothing.
	paths := []string{s.Store.TicketPath(id), s.Store.ConflictPath(id)}
	if s.Repo != nil {
		tracked, err := s.Repo.Tracked(ctx, s.rel(paths)...)
		if err != nil {
			return nil, err
		}
		paths = slices.DeleteFunc(paths, func(p string) bool {
			_, err := os.Lstat(p)
			return err != nil && !tracked[s.Store.Rel(p)]
		})
	}
	if len(paths) == 0 {
		return t, nil
	}
	if err := s.commit(ctx, fmt.Sprintf("ticket %s: resolve conflict, keep %s", id, keep), paths...); err != nil {
		return nil, err
	}
	return t, nil
}

// recordsHoldConflict reports whether the records themselves hold ticket
// id's conflict: its conflicts/ file in the folder's origin/main as the clone
// last fetched it, a two-machine conflict.
func (s *Service) recordsHoldConflict(ctx context.Context, id string) (bool, error) {
	if s.Repo == nil {
		return false, nil
	}
	origin, err := s.Repo.OriginHead(ctx)
	if err != nil || origin == "" {
		return false, err
	}
	entries, err := s.Repo.TreeAt(ctx, origin)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(entries, func(e vcs.Entry) bool { return e.Path == takenConflicts+id+".json" }), nil
}

// fetchedTicket is ticket id as the records' clone last fetched it from its
// origin (refs/remotes/origin/main), nil where origin holds none or the
// records have no repository: in the Architect's session, what the take
// judges a change of the session's against while the records' branch holds
// the ticket as it was fetched.
func (s *Service) fetchedTicket(ctx context.Context, id string) (*Ticket, error) {
	if s.fetched != nil {
		return s.fetched(ctx, id)
	}
	if s.Repo == nil {
		return nil, nil
	}
	origin, err := s.Repo.OriginHead(ctx)
	if err != nil || origin == "" {
		return nil, err
	}
	entries, err := s.Repo.TreeAt(ctx, origin)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(entries, func(e vcs.Entry) bool { return e.Path == takenTickets+id+".json" })
	if i < 0 {
		return nil, nil
	}
	raw, err := s.Repo.Blob(ctx, entries[i], maxRecord)
	if err != nil {
		return nil, err
	}
	return ValidateTicketJSON(raw)
}

// warnPersons warns, in the Architect's session, of each of a person's
// fields among fields, those a command of the session set, changed, or took
// away, that now, the ticket as the command leaves it, holds otherwise than
// the clone last fetched it from origin (fetchedTicket), a field origin's
// version lacks read as unset, and says nothing of one it holds as origin
// does, the take's put-back among them (personsField). A version that cannot
// be read is said, and the command stands.
func (s *Service) warnPersons(ctx context.Context, now *Ticket, fields ...string) {
	if !s.Architect || len(fields) == 0 {
		return
	}
	was, err := s.fetchedTicket(ctx, now.ID)
	if err != nil {
		s.warn(fmt.Sprintf("ticket %s: the version this clone last fetched from the records could not be read, so whether it leaves a person's field as the records' branch has it is not known (%v); a person's field is set from a terminal", now.ID, err))
		return
	}
	before := &Ticket{}
	if was != nil {
		before = was
	}
	if slices.Contains(fields, fieldExisting) && before.TestsForExistingCode != now.TestsForExistingCode {
		s.warn(personsField(now.ID, fieldExisting))
	}
	if slices.Contains(fields, fieldAllowance) && !slices.Equal(before.TestAllowance, now.TestAllowance) {
		s.warn(personsField(now.ID, fieldAllowance))
	}
	if slices.Contains(fields, fieldBelowTier) && before.AllowBelowTier != now.AllowBelowTier {
		s.warn(personsField(now.ID, fieldBelowTier))
	}
	if slices.Contains(fields, fieldContract) && !slices.Equal(before.ContractAllowance, now.ContractAllowance) {
		s.warn(personsField(now.ID, fieldContract))
	}
}

// A person's four fields a command sets, by their names in the records.
const (
	fieldExisting  = "tests_for_existing_code"
	fieldAllowance = "test_allowance"
	fieldBelowTier = "allow_below_tier"
	fieldContract  = "contract_allowance"
)

// personsField is the warning of a command of the Architect's session that
// leaves a person's field of ticket id otherwise than the clone last fetched
// it, what the take does with it said once: written in the clone all the
// same, since the session may draft and the take judges.
func personsField(id, field string) string {
	return fmt.Sprintf("%s is a person's field, and ticket %s now holds it otherwise than the records' branch did at this clone's last fetch: the daemon's take refuses this clone while that branch holds the ticket as fetched, and where the branch has moved the ticket since, the take's merge keeps the branch's value and drops this change. The Chief sets the field from a terminal, with no SAASY_SESSION. Written in this clone all the same", field, id)
}

// keepable holds a resolve in the Architect's clone. A conflict the records
// hold is a two-machine conflict, the Chief's to settle on a machine,
// whichever keep is asked and whatever tickets/ holds: asked first. And the
// version kept is held to the take's rule against the version tickets/ holds
// (sessionsWords, personsWords), its to and its status too where that version
// waits for the Chief's approval by the session's thresholds (WaitsForApproval),
// so that a
// keep the take would refuse is refused here, naming the other. Where either
// version cannot be read, --keep local proceeds, saying so: it leaves
// tickets/ as it is, which the take judges as it judges any; --keep remote is
// refused.
// Where tickets/ holds none (gone), deleted by a writer of the records,
// --keep local keeps nothing to hold, and --keep remote is refused: the take
// would judge a ticket put back from a conflict file as a new one.
func (s *Service) keepable(ctx context.Context, id, keep string, gone bool) error {
	records, err := s.recordsHoldConflict(ctx, id)
	if err != nil {
		return err
	}
	if records {
		return fmt.Errorf("ticket %s is in conflict in the records themselves, edited on two machines: the conflict is settled on a machine, by `saasy ticket resolve %s` there, and this session's next command brings the settlement here", id, id)
	}
	if gone && keep == "remote" {
		return fmt.Errorf("ticket %s: --keep remote is refused, since tickets/%s.json is gone, and a deleted ticket is not put back from a conflict file in this clone, where the take would judge it a new ticket; `saasy ticket resolve %s --keep local` takes the conflict file away and nothing else", id, id, id)
	}
	if gone {
		return nil
	}
	local, remote, err := s.conflictVersions(id)
	if err != nil && keep == "local" {
		s.warn(fmt.Sprintf("ticket %s: %v; --keep local leaves the version tickets/ holds as it is, and takes the other away", id, err))
		return nil
	}
	if err != nil {
		return fmt.Errorf("ticket %s: --keep remote is refused, since %v, so the take's rule cannot be held to it; `saasy ticket resolve %s --keep local` keeps the other", id, err, id)
	}
	kept, other := local, "remote"
	if keep == "remote" {
		kept, other = remote, "local"
	}
	why := sessionsWords(local, kept)
	if why == "" {
		_, why = personsWords(local, kept)
	}
	if why == "" && movesPastWait(local, kept) && local.WaitsForApproval(s.threshold(local.To)) {
		why = fmt.Sprintf("which moves it to %s while it is blocked at round %d, waiting for the Chief's approval, and an approval or a close alone moves a waiting ticket", kept.Status, local.Round())
		if kept.To != local.To {
			why = fmt.Sprintf("which changes its to from %s to %s while it is blocked at round %d, waiting for the Chief's approval, and a waiting ticket keeps the Builder whose threshold judges the wait", vcs.Printable(local.To, 80), vcs.Printable(kept.To, 80), local.Round())
		}
	}
	if why != "" {
		return fmt.Errorf("ticket %s: --keep %s is refused, since the take would refuse the version it keeps, %s; `saasy ticket resolve %s --keep %s` keeps the other", id, keep, why, id, other)
	}
	return nil
}

// conflictVersions are the two versions of a ticket in conflict: as tickets/
// holds it (local) and as conflicts/ does (remote).
func (s *Service) conflictVersions(id string) (local, remote *Ticket, err error) {
	if local, err = s.Store.ReadTicket(id); err != nil {
		return nil, nil, fmt.Errorf("the local version of %s cannot be read: %w", id, err)
	}
	raw, err := os.ReadFile(s.Store.ConflictPath(id))
	if err != nil {
		return nil, nil, err
	}
	if remote, err = ValidateTicketJSON(raw); err != nil {
		return nil, nil, fmt.Errorf("the remote version of %s is not valid: %w", id, err)
	}
	return local, remote, nil
}

// FieldDiff is one field the two versions of a ticket in conflict hold
// apart, each value in its canonical JSON, "" where the record leaves the
// field out.
type FieldDiff struct {
	Field, Local, Remote string
}

// ConflictFields lists the fields the two versions of a ticket in conflict
// hold apart, in the record's order: what resolve shows in the Architect's
// clone before it acts. A ticket not in conflict has none.
func (s *Service) ConflictFields(ref string) ([]FieldDiff, error) {
	id, err := s.Index.ResolveID(s.Project, ref)
	if err != nil || !s.Store.InConflict(id) {
		return nil, err
	}
	local, remote, err := s.conflictVersions(id)
	if err != nil {
		return nil, err
	}
	l, err := fieldsOf(local)
	if err != nil {
		return nil, err
	}
	r, err := fieldsOf(remote)
	if err != nil {
		return nil, err
	}
	var diffs []FieldDiff
	for _, name := range ticketFields {
		if !bytes.Equal(l[name], r[name]) {
			diffs = append(diffs, FieldDiff{Field: name, Local: string(l[name]), Remote: string(r[name])})
		}
	}
	return diffs, nil
}

// CodeRunRecordUnseen is of a run whose record could not be looked for before a
// write of it.
const CodeRunRecordUnseen cli.ErrorCode = "run-record-unseen"

// RecordUnseenError is a write of a run's record refused, with nothing written,
// because whether the run has a record already could not be looked at.
type RecordUnseenError struct {
	RunID string
	// First is set where no write of the record went before, so that the run has
	// done nothing yet and may be started again.
	First bool
	Err   error
}

func (e *RecordUnseenError) coded() *cli.CodedError {
	hint := "mend what keeps saasy from reading the project's records"
	if e.First {
		hint += ", then start the run again"
	}
	return cli.WithHint(CodeRunRecordUnseen, fmt.Errorf("whether run %s has a record already could not be looked at, so none was written: %w", e.RunID, e.Err), "; ", hint)
}

func (e *RecordUnseenError) Error() string           { return e.coded().Error() }
func (e *RecordUnseenError) Unwrap() error           { return e.Err }
func (e *RecordUnseenError) Values() cli.ErrorValues { return e.coded().Values() }

// WriteRun persists a run record and indexes it.
func (s *Service) WriteRun(ctx context.Context, r *RunRecord) error {
	return s.writeRun(ctx, r, s.putRun)
}

func (s *Service) writeRun(ctx context.Context, r *RunRecord, put func(*RunRecord) error) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := put(r); err != nil {
		return err
	}
	return s.commit(ctx, runWrite(r), s.Store.RunPath(r.RunID))
}

func runWrite(r *RunRecord) string { return fmt.Sprintf("run %s: ticket %s", r.RunID, r.Ticket) }

// putRun writes r to its file and its index's row, under the lock the caller
// holds.
func (s *Service) putRun(r *RunRecord) error {
	if s.Unpaused != nil {
		switch _, err := os.Lstat(s.Store.RunPath(r.RunID)); {
		case errors.Is(err, os.ErrNotExist):
			if err := s.Unpaused(); err != nil {
				return err
			}
		case err != nil:
			return &RecordUnseenError{RunID: r.RunID, First: r.SchemaVersion == 0, Err: err}
		}
	}
	r.SchemaVersion = SchemaVersion
	r.Project = s.Project
	if r.Machine == "" {
		r.Machine = s.Machine
	}
	if err := s.Store.WriteRun(r); err != nil {
		return err
	}
	return s.Index.UpsertRun(r)
}

// exportLine is one JSONL record: kind is "ticket", "run", or "publication".
type exportLine struct {
	Kind   string          `json:"kind"`
	Record json.RawMessage `json:"record"`
}

// Export writes every ticket, run, and publication as JSONL, one canonical
// record per line, each line escaped as every --json output is
// (cli.EscapedJSON): nothing that shows as nothing reaches a terminal raw, and
// each record decodes to what it was. A publication that cannot be read
// refuses the export, which would otherwise leave out the record a later
// publication goes by.
func (s *Service) Export(w io.Writer) error {
	tickets, runs, invalid, err := s.Store.Scan()
	if err != nil {
		return err
	}
	pubs, err := s.Store.ReadPublications()
	if err != nil {
		return err
	}
	for _, inv := range invalid {
		s.warn("export skipped invalid record " + inv.Path + ": " + inv.Err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	put := func(kind string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Reset()
		if err := enc.Encode(exportLine{Kind: kind, Record: raw}); err != nil {
			return err
		}
		_, err = w.Write(cli.EscapedJSON(buf.Bytes()))
		return err
	}
	for _, t := range tickets {
		if err := put("ticket", t); err != nil {
			return err
		}
	}
	for _, r := range runs {
		if err := put("run", r); err != nil {
			return err
		}
	}
	for _, p := range pubs {
		if err := put(kindPublication, p); err != nil {
			return err
		}
	}
	return nil
}

// Import reads JSONL from Export into the store, validating every record.
// Existing records are overwritten only when the import's version is not
// older. Returns the number of records written. In the Architect's session a
// ticket written that holds a person's field otherwise than the clone last
// fetched it is warned of (warnPersons).
func (s *Service) Import(ctx context.Context, r io.Reader) (int, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	var paths []string
	n := 0
	line := 0
	for sc.Scan() {
		line++
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var el exportLine
		if err := json.Unmarshal(sc.Bytes(), &el); err != nil {
			return n, fmt.Errorf("line %d: %w", line, err)
		}
		switch el.Kind {
		case "ticket":
			t, err := ValidateTicketJSON(el.Record)
			if err != nil {
				return n, fmt.Errorf("line %d: %w", line, err)
			}
			if t.Project != s.Project {
				return n, fmt.Errorf("line %d: ticket %s belongs to project %q, importing into %q", line, t.ID, t.Project, s.Project)
			}
			if existing, err := s.Store.ReadTicket(t.ID); err == nil && existing.Version > t.Version {
				s.warn(fmt.Sprintf("kept local %s (version %d) over import (version %d)", t.ID, existing.Version, t.Version))
				continue
			}
			if err := s.Store.WriteTicket(t); err != nil {
				return n, err
			}
			if err := s.Index.Upsert(t, s.Store.InConflict(t.ID)); err != nil {
				return n, err
			}
			paths = append(paths, s.Store.TicketPath(t.ID))
			s.warnPersons(ctx, t, fieldExisting, fieldAllowance, fieldBelowTier, fieldContract)
		case "run":
			rr, err := validateRunJSON(el.Record, s.Store.Kinds)
			if err != nil {
				return n, fmt.Errorf("line %d: %w", line, err)
			}
			if rr.Project != s.Project {
				return n, fmt.Errorf("line %d: run %s belongs to project %q, importing into %q", line, rr.RunID, rr.Project, s.Project)
			}
			if err := s.Store.WriteRun(rr); err != nil {
				return n, err
			}
			if err := s.Index.UpsertRun(rr); err != nil {
				return n, err
			}
			paths = append(paths, s.Store.RunPath(rr.RunID))
		case kindPublication:
			p, err := ValidatePublicationJSON(el.Record)
			if err != nil {
				return n, fmt.Errorf("line %d: %w", line, err)
			}
			path, err := s.Store.writePublication(p)
			if err != nil {
				return n, err
			}
			paths = append(paths, path)
		default:
			return n, fmt.Errorf("line %d: unknown kind %q", line, el.Kind)
		}
		n++
	}
	if err := sc.Err(); err != nil {
		return n, err
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.commit(ctx, fmt.Sprintf("import %d records", n), paths...)
}

// DoctorReport is what doctor-state prints.
type DoctorReport struct {
	Project string `json:"project"`
	Records string `json:"records"`
	Tickets int    `json:"tickets"`
	Runs    int    `json:"runs"`
	// Publications counts the publications' records; their folder, when one
	// of them cannot be read, is among Invalid.
	Publications int       `json:"publications"`
	Invalid      []Invalid `json:"invalid"`
	Conflicts    []string  `json:"conflicts"`
	Unpushed     int       `json:"unpushed_commits"`
	Remote       bool      `json:"has_remote"`
	// Architect is true for the Architect's session's own clone, whose
	// unpushed commits are the ones the daemon has not taken yet.
	Architect bool `json:"architect_clone,omitempty"`
	// Contracts are the project's Builders whose contract config is half
	// set, one line each. They come from the charter, not from the records: a
	// repo with contract paths and no check is reported here, not silently
	// treated as one whose contracts are prose.
	Contracts []string `json:"contract_problems"`
}

// Doctor rebuilds the index from the files and reports what is wrong with
// the records repo: invalid files, conflicts, unpushed commits.
func (s *Service) Doctor(ctx context.Context) (*DoctorReport, error) {
	if err := s.Store.Ensure(); err != nil {
		return nil, err
	}
	head := "local"
	rep := &DoctorReport{Project: s.Project, Records: s.Store.Dir, Conflicts: s.Store.ConflictIDs(), Contracts: []string{}, Architect: s.Architect}
	if s.Repo != nil {
		h, err := s.Repo.Head(ctx)
		if err != nil {
			return nil, err
		}
		head = h
		rep.Remote = s.Repo.HasRemote(ctx)
		if n, err := s.Repo.Unpushed(ctx); err == nil {
			rep.Unpushed = n
		}
	}
	invalid, err := s.Index.Rebuild(s.Project, head, s.Store)
	if err != nil {
		return nil, err
	}
	rep.Invalid = invalid
	if rep.Invalid == nil {
		rep.Invalid = []Invalid{}
	}
	pubs, err := s.Store.ReadPublications()
	if err != nil {
		rep.Invalid = append(rep.Invalid, Invalid{Path: s.Store.Publications(), Err: err.Error()})
	}
	rep.Publications = len(pubs)
	if rep.Conflicts == nil {
		rep.Conflicts = []string{}
	}
	tickets, runs, _, _ := s.Store.Scan()
	rep.Tickets = len(tickets)
	rep.Runs = len(runs)
	return rep, nil
}
