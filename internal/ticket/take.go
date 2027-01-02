package ticket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The Architect's session writes a records clone of its own, and the daemon
// takes from it each tick by fetching, as it takes a Builder's branch. What
// arrives is held to what a records repository may hold before it is merged:
// what the merge would apply, the clone's changes from each merge base with
// the records' branch, is read by ID, and every changed path must be a record
// under tickets/ or runs/, named for the ID it holds, valid by the schema,
// with nothing deleted, and nothing under conflicts/ at all. A branch that
// changes anything else refuses the whole take, until it moves.
//
// And what the record says is held to what a session says: a session files
// tickets, changes their fields, and comments as the Architect, as saasy's
// built-in settings have it, or as the person it runs for. A
// run's record, saasy's and a Builder's comments, and the fields only the
// daemon's side writes, a ticket's run among them, are the daemon's side's
// alone: the poll's and `saasy review`'s rule for a ticket's latest run rests
// on them, and Retry and the dead-run judgement go by them. So nothing under
// runs/ is added, and a run's record there changes in one way alone: a
// shadow's waiting record given the continuation `saasy ticket
// continue-shadow` would write (takenContinuation), nothing else of it
// changed. A ticket's daemon fields are as the records' branch has them, the
// comments its version of the ticket holds come first and as they were, and
// any after them are the session's, the Architect's or a person's.
// Held to the file's schema, name, and project alone, the clone could write
// all of it.
//
// The net change, and not each commit's: a session's clone merges the
// records' branch at every pull, and a merge commit judged against one
// parent reports what the other side brought; judged against any parent of
// the writer's choosing, an old commit of the records' history among them,
// it hides a deletion. What lands in the records is the change from the
// merge base, which is what git applies.

// maxRecord bounds one record read from a taken commit.
const maxRecord = 4 << 20

// maxTakenEntries bounds the changed entries one take judges: a session
// files records a few at a time, and a take that would judge more is one
// made so, and would hold the records lock and the tick for as long as it
// ran.
const maxTakenEntries = 20000

// takenRunRe is the shape of a run's ID, as the runner makes one: a
// lowercase UUID.
var takenRunRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// The folders of the records. A taken commit changes the first alone; under
// runs/, a path named for no run is refused as any other path is, and a
// run's record for being one; under conflicts/, likewise.
const (
	takenTickets   = "tickets/"
	takenRuns      = "runs/"
	takenConflicts = "conflicts/"
)

// unrelatedWhy is why a take refuses a clone whose branch shares no history
// with the records.
const unrelatedWhy = "shares no history with the records: the clone was not made from them, or its branch was rewritten"

// TakeRefusedError is a take refused for what the clone's branch holds:
// nothing of it is merged until its branch or the records move (until), and
// the daemon says so once, with the way out of its kind and case (WayOut),
// which names one command at most.
type TakeRefusedError struct {
	// Clone is the session's records clone, Tip its branch's commit, and
	// Base the merge base the change was judged from ("" for records with
	// no commit).
	Clone, Tip, Base string
	Why              string
	// Conflict is the ticket whose conflicts/ file the branch holds, a
	// conflict of the session's pull that resolve has not settled.
	Conflict string
	// Ticket and Fields are a ticket both sides changed, and the fields
	// both changed, each to its own value: the take's merge refused.
	Ticket string
	Fields []string
	// Person is a person's field (personsOwn) the branch sets or changes,
	// and PutBack the session's command that puts it back as the records'
	// branch has it, or drops it from a ticket the branch lacks; or, with
	// Waits, the session's command that puts the ticket's to back.
	Person, PutBack string
	// Waits is a ticket the records hold waiting for the Chief's approval,
	// which the branch readdresses or moves.
	Waits string
	// Keeps is a ticket whose lane or open pull request keeps it on its
	// repository (keepsRepository), and whose Builder the branch changes to one
	// of another; and LetsGo what lets it go, from where the records have it.
	Keeps, LetsGo string
	// Request is a ticket whose review_post in the records names its request
	// for changes (requestTaken), which the branch changes, files again under
	// that ID, or replaces while it posts; Rewrites says it changes that
	// request, and not only files a new one while that one posts.
	Request  string
	Rewrites bool
	// Continuation is why a shadow's continuation the branch adds to a run's
	// record is one `saasy ticket continue-shadow` would not write
	// (takenContinuation), "" for any other refusal.
	Continuation ContinueRefusal
}

func (e *TakeRefusedError) Error() string { return e.message() + "; " + e.WayOut() }

func (e *TakeRefusedError) message() string {
	from := "from nothing"
	if e.Base != "" {
		from = "from " + short(e.Base)
	}
	return fmt.Sprintf("the Architect's records at %s are refused: its branch at %s, %s, %s. Nothing of the clone is merged until %s", e.Clone, short(e.Tip), from, e.Why, e.until())
}

// until says what the refusal stands until: its branch or the records moving,
// when the take judges the branch again; for a waiting ticket's change of
// Builder or status, which is judged at every take, a threshold of the charter's that
// lets the round start on its own too; for a change to a Builder of another
// repository, the charter's word on where the two are; and for the request review_post
// names, judged at every take as well, the daemon's post of it or its
// leaving it.
func (e *TakeRefusedError) until() string {
	switch {
	case e.Waits != "":
		return "its branch or the records move, or the charter lets the ticket's round start on its own"
	case e.Keeps != "":
		return "its branch or the records move, or the charter has the two Builders on one repository"
	case e.Request != "":
		return "its branch or the records move, or the daemon posts the ticket's request or leaves it to a person"
	}
	return "its branch or the records move"
}

// Values are none but for the refusal of a change of repository, which has the
// code of the command's own refusal of it (leavesRepository).
func (e *TakeRefusedError) Values() cli.ErrorValues {
	if e.Keeps == "" {
		return cli.ErrorValues{}
	}
	return cli.ErrorValues{Code: CodeKeptOnRepository, Message: e.message(), Hint: e.WayOut()}
}

// WayOut says what moves the branch off the refusal, by its kind.
func (e *TakeRefusedError) WayOut() string {
	switch {
	case e.Waits != "" && e.PutBack != "":
		return fmt.Sprintf("`%s` in the Architect's session puts its to back as the records' branch has it, and its commit moves the branch on: the clone's copy does not wait, since the Builder it names lets the round start on its own", e.PutBack)
	case e.Waits != "":
		return fmt.Sprintf("a waiting ticket is approved first, then moved or readdressed: the Chief's `saasy ticket approve %s`, from a terminal, approves its round, and the records' move has the take judge the branch again", e.Waits)
	case e.Keeps != "" && e.PutBack != "":
		return fmt.Sprintf("`%s` in the Architect's session puts its to back as the records' branch has it, and its commit moves the branch on; to move the ticket all the same, %s", e.PutBack, e.LetsGo)
	case e.Keeps != "":
		return e.LetsGo
	case e.Request != "" && e.Rewrites:
		return fmt.Sprintf("once the daemon has posted ticket %s's request or left it to a person, `saasy ticket request-changes %s --body -` in the Architect's session files a new request in place of the change, which the take passes, and its commit moves the branch on", e.Request, e.Request)
	case e.Request != "":
		return fmt.Sprintf("the daemon posts ticket %s's request, or leaves it to a person, at its next ask of the pull request, and the take judges the branch again at every take: the new request passes once the one before it is posted or left", e.Request)
	case e.Conflict != "":
		return fmt.Sprintf("`saasy ticket resolve %s --keep local|remote` in the Architect's session settles the conflict in the clone, and its commit takes the file away again", e.Conflict)
	case e.PutBack != "":
		return fmt.Sprintf("`%s` in the Architect's session puts %s back as the records' branch has it, and its commit moves the branch on", e.PutBack, e.Person)
	case e.Person == "approved":
		return "no command of the Architect's session writes approved, which a person's approval from a terminal alone does: the clone holds only what the session has filed and the daemon has not taken, so it can be moved away, and `saasy charter sync` makes a fresh one"
	case e.Person != "":
		return fmt.Sprintf("a `saasy ticket update` in the Architect's session that puts %s back as the records' branch has it moves the branch on; the branch holds a path no command line printed here carries whole, so none is printed", e.Person)
	case e.Ticket != "":
		return fmt.Sprintf("the session's next `saasy ticket` command pulls the records and makes the same conflict of ticket %s in the clone, where resolve settles it", e.Ticket)
	}
	return "the clone holds only what the session has filed and the daemon has not taken, so it can be moved away, and `saasy charter sync` makes a fresh one"
}

// TakeResult says what a take did.
type TakeResult struct {
	// Tip is the clone's branch, "" when it has no commit.
	Tip string `json:"tip,omitempty"`
	// Commits is how many commits were new; 0 when the branch was already
	// in the records' history.
	Commits int `json:"commits"`
	// Merged is true when the records moved; Conflicts are the files both
	// sides changed that the merge kept as the records have them, unsettled:
	// none, every such file being replayed, the records', or a refusal.
	Merged    bool     `json:"merged"`
	Conflicts []string `json:"conflicts,omitempty"`
}

// TakeFrom takes the Architect's records clone into the records: its
// branch fetched by path into the daemon's own ref, the change it would
// bring judged against the records' branch (checkTaken), the ref merged into
// the branch with the session's changes to a ticket both sides changed
// replayed onto the daemon's version (replayTaken), a field both changed
// refusing the take, the index rebuilt, and the branch pushed. A push that
// fails is a warning: the merge stands, and the next take or write pushes
// it, so a take with nothing new, or one refused, still pushes what an
// earlier one could not. A branch refused once is not judged again until it
// or the records' branch moves, but for a refusal of a waiting ticket's
// change of Builder, or of one to another repository (keepsRepository), judged
// again at every take, since a change to the
// charter can lift either with neither moving, and one of the request for
// changes the records' review_post names, judged again at every take as
// well (requestTaken). A merge whose commit could
// not be read after it was made is held: the take pushes nothing while the
// records' branch descends from it, and the first take that can read it
// looks for it and judges it, before anything else (judgeUnjudged); any other
// write of the records pushes what they hold. The daemon runs git in its
// own folder and upload-pack in the clone, and nothing else there. Whether a
// ticket waits for the Chief's approval is judged by Thresholds
// (TakeJudging).
func (s *Service) TakeFrom(ctx context.Context, clone string) (TakeResult, error) {
	return s.TakeJudging(ctx, clone, nil)
}

// ThresholdOf reads a Builder's threshold, the rounds of its tickets that
// start on their own (config.Builder.Threshold).
type ThresholdOf func(ctx context.Context, builder string) (int, error)

// thresholdWait bounds the reads of Builders' thresholds one take makes, all
// of them together, under the records lock: well below the two minutes
// another writer waits for the lock (lockWait), so that a charter whose
// origin does not answer holds no write on this machine up for long.
var thresholdWait = 20 * time.Second

// TakeJudging is TakeFrom with threshold, where not nil, read in place of
// Thresholds when the take judges whether a ticket waits for the Chief's
// approval (waitsAtTake): the daemon's service holds no charter, and reads
// it only for a take that changes the Builder of a blocked task. Each
// Builder's is read once a take, under thresholdWait, and a read that fails
// or does not answer within it refuses nothing and takes nothing.
func (s *Service) TakeJudging(ctx context.Context, clone string, threshold ThresholdOf) (TakeResult, error) {
	var res TakeResult
	if s.Repo == nil {
		return res, errors.New("the records are not a repository, so nothing is taken into them")
	}
	release, err := s.lock(ctx)
	if err != nil {
		return res, err
	}
	defer release()
	if err := s.holdsRefusedMerge(ctx); err != nil {
		return res, err
	}
	// One set of thresholds for the whole take, every judge's.
	thresholds := &takeThresholds{read: threshold, got: map[string]int{}}
	if err := s.judgeUnjudged(ctx, clone, thresholds); err != nil {
		return res, err
	}
	// A clone with no commit yet is nothing to take, not a failed fetch.
	tip, err := vcs.FolderHead(ctx, clone, s.Repo.Branch)
	if err != nil {
		return res, fmt.Errorf("the Architect's records at %s: %w", clone, err)
	}
	if tip == "" {
		return res, s.pushTaken(ctx)
	}
	if err := s.Repo.FetchBranchFrom(ctx, clone, s.Repo.Branch, vcs.ArchitectRef); err != nil {
		return res, fmt.Errorf("the Architect's records at %s: %w", clone, err)
	}
	// What the fetch brought, not what the folder said a moment ago.
	if tip, err = s.Repo.TakenRef(ctx, vcs.ArchitectRef); err != nil || tip == "" {
		return res, err
	}
	res.Tip = tip
	head, err := s.Repo.Head(ctx)
	if err != nil {
		return res, err
	}
	if head == tip {
		return res, s.pushTaken(ctx)
	}
	if head != "" {
		taken, err := s.Repo.IsAncestor(ctx, tip, head)
		if err != nil {
			return res, err
		}
		if taken {
			return res, s.pushTaken(ctx)
		}
	}
	// Judged once: a branch refused against this same head is not read
	// again (the judgement depends on both). A refusal of a waiting ticket's
	// change of Builder depends on a threshold of the charter's too, which
	// moves with neither, so it is not remembered: the branch is judged again
	// at every take, the daemon saying the refusal once all the same. A
	// refusal of a change to the request the records' review_post names, or
	// of a new request while it posts, is not remembered either.
	if s.refusedTip != "" && tip == s.refusedTip && head == s.refusedHead {
		return res, errors.Join(s.refusedErr, s.pushTaken(ctx))
	}
	refuse := func(err *TakeRefusedError) error {
		return s.refuseTake(ctx, err, clone, tip, head)
	}
	related, err := s.Repo.Related(ctx, tip)
	if err != nil {
		return res, err
	}
	if !related {
		return res, refuse(&TakeRefusedError{Why: unrelatedWhy})
	}
	commits, err := s.Repo.NewCommits(ctx, tip)
	if err != nil {
		return res, refuse(&TakeRefusedError{Why: err.Error()})
	}
	// Refused for the history's shape alone. Any other failure of the fold, a
	// commit of the records' folder that fails its ID or its bound, or a git
	// call that fails, is the records' own: said as it is, and tried again
	// next tick, since moving the clone away would lose its writes and mend
	// nothing.
	fold, err := s.Repo.MergeFold(ctx, tip)
	var many *vcs.ManyMergeBasesError
	if errors.As(err, &many) {
		return res, refuse(&TakeRefusedError{Why: err.Error()})
	}
	if err != nil {
		return res, err
	}
	bases := fold.Commits
	if len(bases) == 0 {
		bases = []string{""}
	}
	// What the tip says is judged against the records' branch as it is now,
	// whatever base it is read from: with two bases, the session's pull racing
	// the take's push, a base's version reads the daemon's own writes as the
	// session's. And where the records changed a ticket since the virtual base
	// git merges against, what is judged is what the merge will make of it,
	// the session's change replayed onto the records' version against the fold
	// of the bases.
	j := &takeJudge{fold: fold, thresholds: thresholds}
	if j.main, err = s.entriesAt(ctx, head); err != nil {
		return res, err
	}
	if j.tip, err = s.entriesAt(ctx, tip); err != nil {
		return res, err
	}
	for _, base := range bases {
		tree, err := s.entriesAt(ctx, base)
		if err != nil {
			return res, err
		}
		j.bases = append(j.bases, tree)
	}
	// Two bases with one merge base of their own: each ticket is judged once,
	// against the entry git's virtual base holds.
	if len(fold.Commits) == 2 && !fold.Over && fold.Under[1] != nil && len(fold.Under[1].Commits) == 1 {
		if j.under, err = s.entriesAt(ctx, fold.Under[1].Commits[0]); err != nil {
			return res, err
		}
		j.judged = map[string]bool{}
	}
	budget := maxTakenEntries
	for i, base := range bases {
		if why := s.checkTaken(ctx, j, i, base, tip, &budget); why != nil {
			var refused *TakeRefusedError
			if errors.As(why, &refused) {
				refused.Base = base
				if refused.Ticket != "" {
					// A field both sides changed is judged as the merge
					// judges it, against the records' branch.
					refused.Base = head
				}
				return res, refuse(refused)
			}
			return res, why
		}
	}
	res.Commits = len(commits)
	merge := s.takeMerge
	if merge == nil {
		merge = func(ctx context.Context) (vcs.PullResult, error) {
			return s.Repo.MergeRef(ctx, vcs.ArchitectRef, "the Architect's records", vcs.ConflictFunc(s.replayTaken))
		}
	}
	merged, err := merge(ctx)
	// A field both sides changed, a replay that is no valid ticket, or a side
	// deleted (replayTaken): the merge was aborted and the branch is where it
	// was. Wrapped, the abort itself failed, and that is no refusal of the
	// clone's.
	if refused, ok := err.(*TakeRefusedError); ok {
		refused.Base = head
		return res, refuse(refused)
	}
	if err != nil {
		return res, fmt.Errorf("merging the Architect's records: %w", err)
	}
	// The result, judged as the inputs were: what the merge made of the two
	// sides is read against the branch as it was, and a result that holds
	// anything but records, or that could not be judged, is undone before it
	// is indexed or pushed, or held where it cannot be undone (undoMerge). One
	// whose commit cannot be read is held: the take remembers it (unjudgedTip)
	// and pushes nothing while the records' branch descends from it, and the
	// first take that can read it looks for it and judges it before anything
	// else, moving it back where it fails, or holding it still where commits
	// written after it would go with the move (judgeUnjudged). Nothing rests
	// on how git merged: of a merge, the take pushes only what passed its
	// judgement.
	if merged.Updated && head != "" {
		// Read whatever became of ctx, as the move back is made: a take cut
		// short after its merge still names what it undoes.
		after, known := s.mergedHead(ctx)
		if !known {
			s.unjudgedTip, s.unjudgedHead = tip, head
			return res, s.unjudgedErr(unreadMerge)
		}
		// By the thresholds the check before the merge read.
		if why := s.checkMerge(ctx, head, after, j.main, j.thresholds); why != nil {
			err := s.undoMerge(ctx, head, after, why)
			if refused, ok := err.(*TakeRefusedError); ok {
				return res, refuse(refused)
			}
			return res, err
		}
	}
	s.refusedTip, s.refusedHead, s.refusedErr = "", "", nil
	res.Merged, res.Conflicts = merged.Updated, merged.Conflicts
	for _, p := range merged.Conflicts {
		s.warn("conflict kept for " + p)
	}
	if err := s.reindexIfStale(ctx); err != nil {
		return res, err
	}
	return res, s.pushTaken(ctx)
}

// Untaken is how many commits the Architect's records clone at clone holds
// that the records' branch does not: what the daemon's next take would bring
// in, 0 where there is no clone, its branch has no commit, or the records
// hold it already. The clone is read as a take reads it, under the records
// lock, so that no take is under way between its fetch and its merge: its
// branch fetched by path into the take's own ref, git running in the
// records' folder and upload-pack alone in the clone, which nothing is
// written in. A branch the take refuses for its history, one that shares
// none with the records or is too far ahead, is the take's TakeRefusedError,
// in its words; a refusal for what the branch changes is the take's alone to
// judge, and its commits are counted here as any others are.
func (s *Service) Untaken(ctx context.Context, clone string) (int, error) {
	if _, err := os.Lstat(filepath.Join(clone, ".git")); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	release, err := s.lock(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	return s.untaken(ctx, clone)
}

// untaken is Untaken under a lock the caller holds.
func (s *Service) untaken(ctx context.Context, clone string) (int, error) {
	if _, err := os.Lstat(filepath.Join(clone, ".git")); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if s.Repo == nil {
		return 0, errors.New("the records are not a repository, so nothing is taken into them")
	}
	tip, err := vcs.FolderHead(ctx, clone, s.Repo.Branch)
	if err != nil {
		return 0, fmt.Errorf("the Architect's records at %s: %w", clone, err)
	}
	if tip == "" {
		return 0, nil
	}
	if err := s.Repo.FetchBranchFrom(ctx, clone, s.Repo.Branch, vcs.ArchitectRef); err != nil {
		return 0, fmt.Errorf("the Architect's records at %s: %w", clone, err)
	}
	if tip, err = s.Repo.TakenRef(ctx, vcs.ArchitectRef); err != nil || tip == "" {
		return 0, err
	}
	head, err := s.Repo.Head(ctx)
	if err != nil || head == tip {
		return 0, err
	}
	if head != "" {
		if taken, err := s.Repo.IsAncestor(ctx, tip, head); err != nil || taken {
			return 0, err
		}
	}
	refused := func(why string) error {
		return &TakeRefusedError{Clone: clone, Tip: tip, Why: why}
	}
	related, err := s.Repo.Related(ctx, tip)
	if err != nil {
		return 0, err
	}
	if !related {
		return 0, refused(unrelatedWhy)
	}
	commits, err := s.Repo.NewCommits(ctx, tip)
	if err != nil {
		return 0, refused(err.Error())
	}
	return len(commits), nil
}

// refuseTake says a refusal of the clone's branch at tip, judged against the
// records at head, and keeps it, so that the branch is not judged again while
// neither moves (refusedTip), but for a refusal of a waiting ticket's change
// of Builder, of one to another repository, or of the request review_post names,
// which turn on more; what an earlier take could not push is pushed all the same.
func (s *Service) refuseTake(ctx context.Context, err *TakeRefusedError, clone, tip, head string) error {
	err.Clone, err.Tip = clone, tip
	s.refusedTip, s.refusedHead, s.refusedErr = "", "", nil
	if err.Waits == "" && err.Keeps == "" && err.Request == "" {
		s.refusedTip, s.refusedHead, s.refusedErr = tip, head, err
	}
	return errors.Join(err, s.pushTaken(ctx))
}

// checkMerge judges after, the records' commit after a take's merge, as the
// branch was judged, against over, the commit the merge was made over, whose
// tree is main: every changed ticket held to main's version as it is, with
// nothing replayed, by the take's thresholds (th). Its own budget: the
// result's change is about the size of the branch's, and one bound is for
// each. The error is checkTaken's.
func (s *Service) checkMerge(ctx context.Context, over, after string, main map[string]vcs.Entry, th *takeThresholds) error {
	budget := maxTakenEntries
	return s.checkTaken(ctx, &takeJudge{main: main, bases: []map[string]vcs.Entry{main}, thresholds: th}, 0, over, after, &budget)
}

// undoMerge moves the records back from after, the commit a take's merge
// made, to over, the commit it was made over, for why, the error of the
// merge's judgement (checkMerge). A refusal is returned as one, said of the
// result ("once merged"), and any other error as a result that could not be
// judged. One that cannot be moved back is held (refusedMerge).
func (s *Service) undoMerge(ctx context.Context, over, after string, why error) error {
	var refused *TakeRefusedError
	isRefusal := errors.As(why, &refused)
	if err := s.Repo.MoveBackTo(ctx, after, over); err != nil {
		// Held: while the branch descends from it, a take stops at its start
		// and the take's push pushes nothing (holdsRefusedMerge, which both
		// ask); any other write of the records pushes what they hold.
		s.refusedMerge = after
		return fmt.Errorf("the merge of the Architect's records %s and could not be undone: %v. The records hold the refused merge %s at %s, and the take pushes nothing from them until it is gone: `git -C %s reset --keep %s`", judged(why), err, short(after), s.Store.Dir, s.Store.Dir, short(over))
	}
	if !isRefusal {
		return fmt.Errorf("the merge of the Architect's records could not be judged, and is undone: %w", why)
	}
	refused.Why = "once merged, " + refused.Why
	refused.Base = over
	return refused
}

// judged says what the judgement of a merge's result found, by its error.
func judged(why error) string {
	var refused *TakeRefusedError
	if errors.As(why, &refused) {
		return "was refused (" + refused.Why + ")"
	}
	return "could not be judged (" + why.Error() + ")"
}

// maxMergeWalk bounds the commits a take walks back from the records'
// branch, by first parent, to find a merge an earlier take made and could not
// read the commit after (mergeOf): between two takes the branch gains a few,
// a tick's pull and the writes of runs.
const maxMergeWalk = 100

// judgeUnjudged settles, before a take does anything else, the merge of the
// clone's branch at unjudgedTip over the records at unjudgedHead that an
// earlier take made and could not read the commit after. Where the records'
// branch no longer holds it, it is forgotten. Where it is the branch's commit,
// it is judged as the result check judges one, by this take's thresholds
// (th): kept where it passes, and else moved back (undoMerge), a refusal said
// and kept as the result check's is. Where commits were written after it, it
// is judged alike, and kept where it passes; else it is held, since a move
// back would take those commits with it, and judged again at the next take.
// While it is held, the take pushes nothing from the records, and says the
// hold (unjudgedErr); any other write of the records pushes what they hold.
func (s *Service) judgeUnjudged(ctx context.Context, clone string, th *takeThresholds) error {
	at, err := s.unjudgedAt(ctx)
	if err != nil || at == "" {
		return err
	}
	tip, over := s.unjudgedTip, s.unjudgedHead
	merge, err := s.mergeOf(ctx, at, tip, over)
	if err != nil {
		return s.unjudgedErr("the records' history could not be read to find it: " + err.Error())
	}
	if merge == "" {
		return s.unjudgedErr(fmt.Sprintf("it is not among the last %d commits of the records' branch, by first parent", maxMergeWalk))
	}
	main, err := s.entriesAt(ctx, over)
	if err != nil {
		return s.unjudgedErr("it could not be judged: " + err.Error())
	}
	why := s.checkMerge(ctx, over, merge, main, th)
	switch {
	case why == nil:
		s.unjudgedTip, s.unjudgedHead = "", ""
		return s.reindexIfStale(ctx)
	case merge == at:
		s.unjudgedTip, s.unjudgedHead = "", ""
		err := s.undoMerge(ctx, over, merge, why)
		if refused, ok := err.(*TakeRefusedError); ok {
			return s.refuseTake(ctx, refused, clone, tip, over)
		}
		return err
	}
	return s.unjudgedErr(fmt.Sprintf("it is the records' commit %s, which %s, and the commits written after it, which a move back would take with it, keep it where it is", short(merge), judged(why)))
}

// unjudgedAt is the records' commit while their branch holds the merge a take
// made and could not read the commit after (unjudgedTip), judged since or not:
// while it descends from the clone's tip merged and is not the commit the
// merge was made over (unjudgedHead). It is "" once the branch does not, the
// merge forgotten, and the hold's error where the commit, or its history,
// cannot be read.
func (s *Service) unjudgedAt(ctx context.Context) (string, error) {
	if s.unjudgedTip == "" {
		return "", nil
	}
	at, known := s.mergedHead(ctx)
	if !known {
		return "", s.unjudgedErr(unreadMerge)
	}
	holds := at == s.unjudgedTip
	if !holds && at != "" && at != s.unjudgedHead {
		var err error
		if holds, err = s.Repo.IsAncestor(ctx, s.unjudgedTip, at); err != nil {
			return "", s.unjudgedErr("whether the records' branch descends from it could not be read: " + err.Error())
		}
	}
	if !holds {
		s.unjudgedTip, s.unjudgedHead = "", ""
		return "", nil
	}
	return at, nil
}

// mergeOf is the merge of the clone's branch at tip over the records at over,
// found among the records' commits from at back by first parent, as a merge
// keeps the branch it is made on: tip itself where the merge moved the branch
// forward, or the commit whose parents are over and tip. It is "" where none
// is found before over, or within maxMergeWalk commits.
func (s *Service) mergeOf(ctx context.Context, at, tip, over string) (string, error) {
	for c, n := at, 0; n < maxMergeWalk; n++ {
		if c == tip {
			return c, nil
		}
		parents, err := s.Repo.Parents(ctx, c)
		if err != nil {
			return "", err
		}
		if len(parents) == 2 && parents[0] == over && parents[1] == tip {
			return c, nil
		}
		if len(parents) == 0 || parents[0] == over {
			return "", nil
		}
		c = parents[0]
	}
	return "", nil
}

// unreadMerge is why a merge is held while the records' commit after it
// cannot be read: said in the same words at the take that made the merge and
// at each take after, so that the daemon says it once.
const unreadMerge = "the records' commit after it could not be read, and the first take that reads it looks for the merge to judge it"

// unjudgedErr says the take's hold of the merge a take made and could not
// read the commit after (unjudgedTip), with why, and the command that removes
// it. It says nothing of whether the merge was judged: why says so where it
// was.
func (s *Service) unjudgedErr(why string) error {
	return fmt.Errorf("the take holds the merge of the Architect's records at %s over %s, which the records at %s may hold: %s. The take pushes nothing from them while their branch descends from %s and is not at %s, and `git -C %s reset --keep %s` removes it", short(s.unjudgedTip), short(s.unjudgedHead), s.Store.Dir, why, short(s.unjudgedTip), short(s.unjudgedHead), s.Store.Dir, short(s.unjudgedHead))
}

// mergedHead is the records' commit after a take's merge, read whatever
// became of ctx (head), or by the stand-in a test sets (takeHead).
func (s *Service) mergedHead(ctx context.Context) (string, bool) {
	if s.takeHead != nil {
		return s.takeHead(ctx)
	}
	return s.head(ctx)
}

// pushTaken pushes the branch when it holds commits origin does not, and
// warns when the push fails: the commits stay for the next push. While the
// branch descends from a merge that was refused and could not be undone
// (refusedMerge), or from one a take made and could not read the commit after
// (unjudgedTip), it pushes nothing, and says the hold again; any other write
// of the records pushes what they hold.
func (s *Service) pushTaken(ctx context.Context) error {
	if err := s.holdsRefusedMerge(ctx); err != nil {
		return err
	}
	if at, err := s.unjudgedAt(ctx); err != nil || at != "" {
		if err == nil {
			err = s.unjudgedErr("their branch descends from it")
		}
		return err
	}
	n, err := s.Repo.Unpushed(ctx)
	if err != nil || n == 0 {
		return err
	}
	if err := s.Repo.Push(ctx); err != nil && !errors.Is(err, vcs.ErrNoRemote) {
		var pe *vcs.PushError
		if !errors.As(err, &pe) {
			return err
		}
		s.warn(pe.Error())
	}
	return nil
}

// holdsRefusedMerge is the error while the records' branch still descends
// from a merge the take refused and could not undo; nil once it is gone.
func (s *Service) holdsRefusedMerge(ctx context.Context) error {
	if s.refusedMerge == "" {
		return nil
	}
	head, err := s.Repo.Head(ctx)
	if err != nil {
		return err
	}
	holds := head == s.refusedMerge
	if !holds && head != "" {
		if holds, err = s.Repo.IsAncestor(ctx, s.refusedMerge, head); err != nil {
			return err
		}
	}
	if !holds {
		s.refusedMerge = ""
		return nil
	}
	return fmt.Errorf("the records at %s hold the refused merge %s of the Architect's records, and the take pushes nothing from them until it is gone: `git -C %s reset --keep %s~1`", s.Store.Dir, short(s.refusedMerge), s.Store.Dir, short(s.refusedMerge))
}

// entriesAt is a commit's tree by path, read by ID (TreeAt); none for "".
func (s *Service) entriesAt(ctx context.Context, commit string) (map[string]vcs.Entry, error) {
	entries := map[string]vcs.Entry{}
	if commit == "" {
		return entries, nil
	}
	tree, err := s.Repo.TreeAt(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("reading the records at %s: %w", short(commit), err)
	}
	for _, e := range tree {
		entries[e.Path] = e
	}
	return entries, nil
}

// takeJudge is what a take judges a branch against: main, the records'
// branch as the take read it; the tree of each merge base, in the order of
// the bases, and their fold (the replay's base); and the tip's tree, nil for
// a merge's result. With two merge bases that have one merge base of their
// own, under is that one's tree, and judged the tickets judged once already.
// thresholds are the Builders' thresholds the take judges by, one set for
// every judge it makes: an earlier take's merge's (judgeUnjudged), the
// branch's, and the merge's result's.
type takeJudge struct {
	main, tip, under map[string]vcs.Entry
	bases            []map[string]vcs.Entry
	fold             *vcs.Fold
	judged           map[string]bool
	thresholds       *takeThresholds
}

// takeThresholds are the Builders' thresholds one take judges by, each read
// once and kept (got), so that one ticket is judged by one value throughout
// the take, from the check before the merge to the result's: by the take's
// own reader where it has one (read), every read of the take under one bound
// from the first (thresholdWait, deadline), and from Thresholds where it has
// none.
type takeThresholds struct {
	read     ThresholdOf
	got      map[string]int
	deadline time.Time
}

// thresholdAt is builder's threshold for the take (takeThresholds). A read
// that fails, or that gives no answer by the take's deadline, is an error;
// the reader is left to end on its own, its answer dropped, so that the
// records lock is freed in time whatever the reader does with ctx.
func (s *Service) thresholdAt(ctx context.Context, th *takeThresholds, builder string) (int, error) {
	if n, ok := th.got[builder]; ok {
		return n, nil
	}
	if th.read == nil {
		th.got[builder] = s.threshold(builder)
		return th.got[builder], nil
	}
	n, err := answerIn(ctx, th, func(ctx context.Context) (int, error) { return th.read(ctx, builder) })
	if err == nil {
		th.got[builder] = n
	}
	return n, err
}

// answerIn is one read of the charter's for the take, by its one deadline.
func answerIn[T any](ctx context.Context, th *takeThresholds, read func(context.Context) (T, error)) (T, error) {
	if th.deadline.IsZero() {
		th.deadline = time.Now().Add(thresholdWait)
	}
	ctx, cancel := context.WithDeadline(ctx, th.deadline)
	defer cancel()
	type answer struct {
		value T
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		value, err := read(ctx)
		answered <- answer{value, err}
	}()
	var none T
	select {
	case a := <-answered:
		if a.err != nil {
			return none, a.err
		}
		return a.value, nil
	case <-ctx.Done():
		if !time.Now().Before(th.deadline) {
			return none, fmt.Errorf("no answer within the take's %s", thresholdWait)
		}
		return none, context.Cause(ctx)
	}
}

// sameEntry reports whether two entries are one file: the same object and
// mode.
func sameEntry(a, b vcs.Entry) bool { return a.Object == b.Object && a.Mode == b.Mode }

// written reports whether an entry is a file as saasy writes a record: a
// blob at mode 100644 (writeAtomic), never 100755, which git counts a regular
// file too (vcs.Entry.Regular) and merges apart from the content.
func written(e vcs.Entry) bool { return e.Type == "blob" && e.Mode == "100644" }

// sameAt reports whether two trees hold one file at a path, or neither holds
// one.
func sameAt(a vcs.Entry, inA bool, b vcs.Entry, inB bool) bool {
	return inA == inB && (!inA || sameEntry(a, b))
}

// bothAdded stands for the empty blob git's inner merge makes of a path two
// merge bases added apart where their merge base lacks it: no entry of a
// tree is it, and no record is empty.
var bothAdded = vcs.Entry{Mode: "100644", Type: "blob", Object: "the empty blob of two adds"}

// gitsBase is the entry git's virtual base holds at path, built as git
// builds it of the two merge bases and their one merge base
// (.saasy/blueprints/knowledge/gotchas.md): the entry the two hold alike;
// held apart, the one that differs from their merge base's; both changed,
// their merge base's entry, the binary driver's result in an inner merge;
// both added where their merge base lacks the path, the empty blob
// (bothAdded).
func (j *takeJudge) gitsBase(path string) (vcs.Entry, bool) {
	a, inA := j.bases[0][path]
	b, inB := j.bases[1][path]
	m, inM := j.under[path]
	switch {
	case sameAt(a, inA, b, inB), sameAt(b, inB, m, inM):
		return a, inA
	case sameAt(a, inA, m, inM):
		return b, inB
	case inM:
		return m, true
	}
	return bothAdded, true
}

// plainAt reports whether every entry main, the tip, the two merge bases, and
// their merge base hold at path is a record as saasy writes one (written).
// git merges a file's mode apart from its content, while gitsBase compares
// the two together, so a path any of them holds otherwise is judged by the
// per-base rule: only a commit no take judged, an intermediate commit of a
// taken tip, can hold one.
func (j *takeJudge) plainAt(path string) bool {
	for _, tree := range []map[string]vcs.Entry{j.main, j.tip, j.bases[0], j.bases[1], j.under} {
		if e, ok := tree[path]; ok && !written(e) {
			return false
		}
	}
	return true
}

// checkTaken holds what the clone's branch changes from base, the i-th merge
// base ("" for records with no commit), to what a records repository may
// hold: every changed entry as checkTakenEntry judges it against main, under
// the take's budget. The base says only that the tip touched a path: an entry
// the tip holds as main holds it, or a path neither holds, is no change, and
// so is a run's record the tip holds as any merge base holds it: the merge's
// callback returns main's version for every run file both sides changed
// (replayTaken), and the result check holds what the merge made, so nothing
// rests on main having held it; a merge base is a commit of main's history,
// not a version main's tree held. A ticket is judged against the base, main's
// entry there saying whether the merge replays it; with two merge bases that
// have one merge base of their own, once, against the entry git's virtual
// base holds (gitsBase): where main's is it, git takes the tip's whole; where
// the tip's is it, git keeps main's, and nothing is judged; else the replay.
// A path one of those commits holds as anything but a 100644 blob keeps the
// per-base rule (plainAt). The error is a TakeRefusedError for what the
// branch holds, and anything else for a commit that could not be read.
func (s *Service) checkTaken(ctx context.Context, j *takeJudge, i int, base, tip string, budget *int) error {
	entries, err := s.Repo.ChangedEntries(ctx, base, tip)
	if err != nil {
		return fmt.Errorf("reading what %s changes: %w", short(tip), err)
	}
	for _, e := range entries {
		if *budget <= 0 {
			return &TakeRefusedError{Why: fmt.Sprintf("changes more than %d entries, which is more than a session files", maxTakenEntries)}
		}
		*budget--
		was, held := j.main[e.Path]
		if e.Status == "D" && !held || e.Status != "D" && held && sameEntry(was, e.Entry) {
			continue
		}
		if e.Status != "D" && strings.HasPrefix(e.Path, takenRuns) && slices.ContainsFunc(j.bases, func(tree map[string]vcs.Entry) bool {
			at, ok := tree[e.Path]
			return ok && sameEntry(at, e.Entry)
		}) {
			continue
		}
		at, inBase := j.bases[i][e.Path]
		if j.under != nil && ticketOf(e.Path) != "" && j.plainAt(e.Path) {
			if j.judged[e.Path] {
				continue
			}
			j.judged[e.Path] = true
			at, inBase = j.gitsBase(e.Path)
			if now, inTip := j.tip[e.Path]; sameAt(now, inTip, at, inBase) {
				continue
			}
		}
		moved := !sameAt(was, held, at, inBase)
		if err := s.checkTakenEntry(ctx, j, e, was, held, moved); err != nil {
			return err
		}
	}
	return nil
}

// takenContinuation holds a changed run record of a taken branch, e, run id,
// to the one change a session makes of one (ContinueShadow): a continuation
// added to a shadow's record that main holds, held and not moved since the
// merge base, at mode 100644, and nothing else of the record changed, main's
// version holding none, or one this machine cannot run; and that continuation one `saasy ticket
// continue-shadow` would write, judged against the records as the take holds
// them by the command's own check (continuable): the ticket's newest record
// of the Builder its mark names, waiting so by the retry table, the mark
// standing, the real pull request not settled, written by the Architect or a
// person, and its answer by the answer's rules. Any other change of a run's
// record is refused: a run's record is written by the daemon's side alone.
func (s *Service) takenContinuation(ctx context.Context, e vcs.ChangedEntry, main vcs.Entry, held, moved bool, id string, refuse func(string) *TakeRefusedError) error {
	daemons := "which is a run's record, and a run's record is written by the daemon's side alone: a session files tickets and comments as the Architect or as the person it runs for, and continues a waiting shadow on that shadow's record alone"
	if !held || moved || e.Status != "M" {
		return refuse(daemons)
	}
	if !written(e.Entry) {
		return refuse(fmt.Sprintf("which is not a regular file (git mode %s), and a record is a file at mode 100644, the one saasy writes", e.Mode))
	}
	read := func(entry vcs.Entry) (*RunRecord, error) {
		raw, err := s.Repo.Blob(ctx, entry, maxRecord)
		if err != nil {
			return nil, err
		}
		return validateRunJSON(raw, s.Store.Kinds)
	}
	tip, err := read(e.Entry)
	if err != nil {
		var mismatch *vcs.ObjectError
		if errors.As(err, &mismatch) {
			return err
		}
		return refuse("which is not a valid run record: " + err.Error())
	}
	was, err := read(main)
	if err != nil {
		return refuse("whose version in the records cannot be read: " + err.Error())
	}
	// Nothing of the record but its continuation: one added, or one written
	// again in place of one that cannot run on this machine, which the
	// command's check admits (continuable).
	bare, wasBare := *tip, *was
	bare.Continuation, wasBare.Continuation = nil, nil
	tipRaw, berr := Encode(&bare)
	wasRaw, werr := Encode(&wasBare)
	switch {
	case tip.RunID != id || tip.Project != s.Project:
		return refuse("which is not the record of run " + id + " of this project")
	case !was.IsShadow() || tip.Continuation == nil, berr != nil || werr != nil || !bytes.Equal(tipRaw, wasRaw):
		return refuse(daemons + ", a continuation added and nothing else of it changed")
	}
	t, err := s.Store.ReadTicket(was.Ticket)
	if err != nil {
		return refuse("whose ticket the records cannot read, so its continuation cannot be judged: " + err.Error())
	}
	// The record as the records' branch holds it, whatever the folder holds
	// once the merge whose result is judged has written it.
	runs := append(s.Store.RunsOf(t.ID), s.Store.ShadowsOf(t.ID)...)
	for i, r := range runs {
		if r.RunID == was.RunID {
			runs[i] = was
		}
	}
	if err := s.continuable(t, runs, was, *tip.Continuation); err != nil {
		refused := refuse("which adds a continuation `saasy ticket continue-shadow` would not write: " + err.Error())
		var why *ContinueRefusedError
		if errors.As(err, &why) {
			refused.Continuation = why.Code
		}
		return refused
	}
	return nil
}

// checkTakenEntry holds one changed path of a taken branch to the records:
// under tickets/, runs/, or conflicts/, one level down, named <id>.json for
// a valid ID of its kind; a file at mode 100644 (written), since git merges a
// mode apart from the content, and a record at 100755, which no saasy write
// makes, would carry its mode through a merge judged by content; its content
// a record by the schema whose ID is the file's name and whose project is
// this one; and never deleted. Nothing under conflicts/ is added, changed, or
// deleted: the records' conflicts/ is the two machines' alone, and a
// conflict the session's pull made is the session's to settle in its clone
// with resolve, whose commit nets the file away. And to what a session says:
// nothing under runs/ added or changed but a waiting shadow's continuation
// (takenContinuation), and a ticket under tickets/ held to
// main's version of it (main's entry, held when main has one), read by ID as
// the change's own is (sessionsWords), a person's fields as main has them
// (personsWords), refused with the session's command that puts the field
// back, its request for changes as main has it where main's review_post names
// it, no new one while it posts, and none filed again under the ID
// review_post names (requestTaken), and its to as main has it
// where main's version waits for the Chief's approval (waitsAtTake), since
// another Builder's threshold could lift the wait. Where main's entry is the
// base's, git takes the tip's version whole,
// and the tip's version is what is judged; where main moved the path since
// the base (moved), the merge replays the tip's version onto main's against
// the fold of the merge bases (replayTaken), and that replay is what is
// judged, a field both changed, a replay that is no valid ticket, or a
// version of main's this binary cannot read refused here as the merge would
// refuse it, with the field kind's way out, and a ticket main no longer holds
// refused as one side deleted.
func (s *Service) checkTakenEntry(ctx context.Context, j *takeJudge, e vcs.ChangedEntry, main vcs.Entry, held, moved bool) error {
	refuse := func(why string) *TakeRefusedError {
		return &TakeRefusedError{Why: fmt.Sprintf("%s %s, %s", describe(e.Status), vcs.Printable(e.Path, 120), why)}
	}
	folder, name, ok := strings.Cut(e.Path, "/")
	if !ok || strings.Contains(name, "/") || !strings.HasSuffix(name, ".json") {
		return refuse("which is not a record under tickets/, runs/, or conflicts/")
	}
	folder += "/"
	id := strings.TrimSuffix(name, ".json")
	switch folder {
	case takenTickets, takenConflicts:
		if !ValidID(id) {
			return refuse("which is not named for a ticket ID")
		}
	case takenRuns:
		if !takenRunRe.MatchString(id) {
			return refuse("which is not named for a run ID")
		}
	default:
		return refuse("which is not a record under tickets/, runs/, or conflicts/")
	}
	if folder == takenConflicts {
		// resolve runs on a ticket the clone holds; for any other, the clone
		// is moved away (the third way out).
		if _, ok := j.tip[takenTickets+id+".json"]; !ok {
			return refuse(fmt.Sprintf("which names ticket %s, which the clone does not hold, and nothing under conflicts/ is taken: the records' conflicts are the two machines'", id))
		}
		err := refuse(fmt.Sprintf("which is a conflict of ticket %s kept for resolve, and nothing under conflicts/ is taken: the records' conflicts are the two machines', and one of the session's pull is settled in its clone", id))
		err.Conflict = id
		return err
	}
	if e.Status == "D" {
		return refuse("and a record is never deleted")
	}
	if folder == takenRuns {
		return s.takenContinuation(ctx, e, main, held, moved, id, refuse)
	}
	if !written(e.Entry) {
		return refuse(fmt.Sprintf("which is not a regular file (git mode %s), and a record is a file at mode 100644, the one saasy writes", e.Mode))
	}
	raw, err := s.Repo.Blob(ctx, e.Entry, maxRecord)
	if err != nil {
		var mismatch *vcs.ObjectError
		if errors.As(err, &mismatch) {
			return err
		}
		return refuse("which could not be read as a record: " + err.Error())
	}
	t, err := ValidateTicketJSON(raw)
	if err != nil {
		return refuse("which is not a valid ticket: " + err.Error())
	}
	if t.ID != id {
		return refuse(fmt.Sprintf("which is ticket %s, not the ticket its file is named for", vcs.Printable(t.ID, 80)))
	}
	if t.Project != s.Project {
		return refuse(fmt.Sprintf("which belongs to project %s, not %s", vcs.Printable(t.Project, 80), s.Project))
	}
	// Main's version, read by ID from main's own entry and never from a work
	// tree or an index; a ticket main lacks is judged as a new one. One the
	// merge would replay onto and cannot read is refused as the merge refuses
	// it, and the session's next pull keeps it in the clone (replayPulled).
	unread := func(why string) *TakeRefusedError {
		err := refuse(why)
		if moved {
			err.Ticket = id
		}
		return err
	}
	var was *Ticket
	if held {
		raw, err := s.Repo.Blob(ctx, main, maxRecord)
		if err != nil {
			var mismatch *vcs.ObjectError
			if errors.As(err, &mismatch) {
				return err
			}
			return unread("whose version on the records' branch could not be read as a record, so what it changes cannot be judged: " + err.Error())
		}
		if was, err = ValidateTicketJSON(raw); err != nil {
			return unread("whose version on the records' branch is not a valid ticket, so what it changes cannot be judged: " + err.Error())
		}
	}
	if moved && !held {
		return refuse("which the records' branch no longer holds, and a ticket one side deleted is not merged")
	}
	if moved {
		bases, err := s.Repo.BasesAt(ctx, j.fold, e.Path)
		if err != nil {
			return err
		}
		merged, conflicts, err := replay(bases, was, t, s.now(), true)
		if err != nil {
			return refuse("which cannot be judged: " + err.Error())
		}
		if len(conflicts) > 0 {
			err := refuse(fmt.Sprintf("whose %s the records changed too, to another value, so the two versions do not meet", strings.Join(conflicts, ", ")))
			err.Ticket, err.Fields = id, conflicts
			return err
		}
		if _, verr := encodeValid(merged); verr != nil {
			err := refuse("which replayed onto the records' version is no valid ticket: " + verr.Error())
			err.Ticket = id
			return err
		}
		t = merged
	}
	if why := sessionsWords(was, t); why != "" {
		return refuse(why)
	}
	if field, why := personsWords(was, t); field != "" {
		err := refuse(why)
		err.Person, err.PutBack = field, putBack(id, field, was)
		return err
	}
	if why, rewrites := requestTaken(was, t); why != "" {
		err := refuse(why)
		err.Request, err.Rewrites = id, rewrites
		return err
	}
	if movesPastWait(was, t) {
		waits, threshold, err := s.waitsAtTake(ctx, j, was)
		if err != nil {
			return err
		}
		if waits && t.To == was.To {
			err := refuse(fmt.Sprintf("which moves ticket %s from %s to %s, and the records hold it blocked at round %d, past its Builder %s's rounds_before_approval of %d, waiting for the Chief's approval, and an approval or a close alone moves a waiting ticket", id, was.Status, t.Status, was.Round(), vcs.Printable(was.To, 80), threshold))
			err.Waits = id
			return err
		}
		if waits {
			err := refuse(fmt.Sprintf("which changes ticket %s's to from %s to %s, and the records hold it blocked at round %d, past its Builder %s's rounds_before_approval of %d, waiting for the Chief's approval, and a waiting ticket keeps the Builder whose threshold judges the wait", id, vcs.Printable(was.To, 80), vcs.Printable(t.To, 80), was.Round(), vcs.Printable(was.To, 80), threshold))
			err.Waits = id
			// The session's own update puts the to back where the clone's
			// copy, as the session's next pull leaves it, does not wait under
			// the Builder it names; else, and where its status moved too, which no
			// session's command puts back, the Chief's approval is the way on.
			own, rerr := s.thresholdOf(ctx, j, t)
			if rerr != nil {
				return rerr
			}
			if word, ok := shellWord(was.To); ok && t.Status == was.Status && !t.WaitsForApproval(own) {
				err.PutBack = "saasy ticket update " + id + " --to " + word
			}
			return err
		}
	}
	if was != nil && t.To != was.To {
		return s.keptAtTake(ctx, j, was, t, refuse)
	}
	return nil
}

// movesPastWait reports whether the change from was, nil for a new ticket, to
// now is one that a ticket waiting for the Chief's approval is refused: another
// Builder, or any status but done, a close.
func movesPastWait(was, now *Ticket) bool {
	return was != nil && (now.To != was.To || now.Status != was.Status && now.Status != StatusDone)
}

// keptAtTake refuses the branch's change of a ticket from was, main's version
// of it, to now, a Builder of another repository, while the ticket's lane or
// its open pull request keeps it (keepsRepository): by now's own lane, since a
// close or a parking in the same change lets go of it.
func (s *Service) keptAtTake(ctx context.Context, j *takeJudge, was, now *Ticket, refuse func(string) *TakeRefusedError) error {
	if s.Repository == nil {
		return nil
	}
	why, pull, err := s.keepsRepository(ctx, now, was.To, now.To, func(ctx context.Context, builder string) (string, error) {
		return answerIn(ctx, j.thresholds, func(ctx context.Context) (string, error) { return s.Repository(ctx, builder) })
	})
	if err != nil {
		return fmt.Errorf("whether ticket %s may go to builder %s could not be judged: %w", now.ID, vcs.Printable(now.To, 80), err)
	}
	if why == "" {
		return nil
	}
	_, threshold, err := s.waitsAtTake(ctx, j, was)
	if err != nil {
		return err
	}
	refused := refuse(fmt.Sprintf("which changes ticket %s's to from %s to %s, and %s", now.ID, vcs.Printable(was.To, 80), vcs.Printable(now.To, 80), why))
	refused.Keeps, refused.LetsGo = now.ID, was.letsGo(was.Parking(threshold), pull, byTake)
	if word, ok := shellWord(was.To); ok {
		refused.PutBack = "saasy ticket update " + now.ID + " --to " + word
	}
	return refused
}

// requestTaken holds a ticket's request for changes from was, main's version
// of it, to now, where main's review_post names main's request, whose post
// the daemon began: its text, its commit, and its round as main has them,
// and no new request in its place while it posts (Posting); one filed once
// main's is posted or left passes. Where main's review_post names an earlier
// request, any change of the request passes but one filed under the ID
// review_post names, and where main has no review_post, any change passes:
// the take holds the one request review_post names, and no earlier one,
// whose ID nothing keeps. It says what the change
// does, or "", and whether it changes the request review_post names. Like a
// waiting ticket's change of Builder, it turns on the ticket's state, and the
// take keeps no refusal of it (refuseTake).
func requestTaken(was, now *Ticket) (why string, rewrites bool) {
	if was == nil || was.ReviewPost == nil {
		return "", false
	}
	old, post, req := was.ReviewRequest, was.ReviewPost, now.ReviewRequest
	takenUp := old != nil && old.ID == post.Request
	taken := "which the daemon has begun to post"
	switch {
	case post.Review != "":
		taken = "which the daemon posted as review " + post.Review
	case post.Left != "":
		taken = "which the daemon left to a person to post"
	}
	switch {
	case req != nil && old != nil && *req == *old:
		return "", false
	case !takenUp && req != nil && req.ID == post.Request:
		return fmt.Sprintf("which files a request for changes on ticket %s under the ID of request %s, %s, and the request review_post names is filed once", was.ID, post.Request, taken), true
	case !takenUp:
		return "", false
	case req == nil || req.ID == old.ID:
		return fmt.Sprintf("which changes or takes away ticket %s's request for changes %s, %s, and the request review_post names keeps its text, its commit, and its round, so that what is posted is what was filed, once", was.ID, old.ID, taken), true
	case post.Posting():
		return fmt.Sprintf("which files a new request for changes on ticket %s while its request %s is posting, and no request takes the place of one the daemon is posting, which it posts once or leaves to a person", was.ID, old.ID), false
	}
	return "", false
}

// waitsAtTake reports whether was, the records' version of a ticket, waits
// for the Chief's approval (WaitsForApproval), by the threshold of the
// Builder it names (thresholdOf). Only a blocked task is asked, so the daemon
// reads its charter for no other.
func (s *Service) waitsAtTake(ctx context.Context, j *takeJudge, was *Ticket) (waits bool, threshold int, err error) {
	if was.Type != TypeTask || was.Status != StatusBlocked {
		return false, 0, nil
	}
	if threshold, err = s.thresholdOf(ctx, j, was); err != nil {
		return false, 0, err
	}
	return was.WaitsForApproval(threshold), threshold, nil
}

// thresholdOf is the threshold of t's Builder for the take (thresholdAt). An
// error is one the threshold could not be read for, which refuses nothing
// and is tried again.
func (s *Service) thresholdOf(ctx context.Context, j *takeJudge, t *Ticket) (int, error) {
	n, err := s.thresholdAt(ctx, j.thresholds, t.To)
	if err != nil {
		return 0, fmt.Errorf("the threshold of ticket %s's Builder %s, which judges whether the ticket waits for the Chief's approval, could not be read: %w", t.ID, vcs.Printable(t.To, 80), err)
	}
	return n, nil
}

// whyOwn says, for each field only the daemon's side writes, why it is so.
var whyOwn = map[string]string{
	"run":         "a ticket's run is the run that filed it, written by the daemon's side alone",
	"retries":     "a ticket's retries are the daemon's count of its returns, cleared by a person's move to ready alone, which clears its retries, returned_by, and round_runs and leaves its rounds",
	"rounds":      "a ticket's rounds are its round, 1 from its first run's claim and raised by the daemon's poll alone at each request for changes, never lowered: a person's move to ready, which clears its retries, returned_by, and round_runs, leaves them",
	"returned_by": "a ticket's returned_by is the run whose return sent it back, written by the daemon's side alone and cleared by a person's move of its status alone, to whatever status",
	"round_runs":  "a ticket's round_runs are the daemon's count of the claims of its round, started again by the poll's move to changes_requested on a request for changes and cleared by a person's move to ready alone, which clears its retries, returned_by, and round_runs and leaves its rounds",
	fieldLane:     "a ticket's holds_lane is the repo Builder lane its run took at its claim, written by the daemon's side alone and let go of by a close or a parking alone",
	fieldOwed:     "a ticket's gate_again_owed is the run whose commit the daemon is to have judged again, written and settled by the daemon's side alone, and ended by any move out of failed",
	"last_review": "a ticket's last_review is the daemon's poll's mark, which belongs to the pull request and is cleared by the run that opens one alone",
	"review_post": "a ticket's review_post is the daemon's post of its request for changes, written by the daemon alone before and after it posts, so that no request is posted twice",
	"merge_ask":   "a ticket's merge_ask is the daemon's record of whom it asked for their review, or why the pull request waits, once it was said to be ready to merge, written by the daemon alone",
	"merge":       "a ticket's merge is the daemon's record of the merge it is about to ask the code host for, which the check of that merge goes by, written by the daemon alone",
	"request":     "a ticket's access request is a Builder's run's, filed through the bridge alone",
	"author":      "a ticket's author is who filed it",
}

// sessionsWords holds a ticket's change from was, main's version of it (nil
// when main lacks it), to now, to what a session says, and says what it says
// beyond that, or "": every field only the daemon's side writes (daemonsOwn)
// as main has it, empty on a ticket main lacks, except the clears a person's
// moves make (SetStatusByHand): a field of clearedOnReady cleared together
// with a status of ready that names no run that sent the ticket back, and what
// the moves between two takes, however many, may have ended (endedByMoves);
// and a new ticket's author the session's, the
// Architect's or any person's, while rounds, the ticket's round, and
// last_review, the pull request's, are held with no exception;
// main's comments first, each as it was, compared whole; and every
// comment after them the session's, the Architect's or a person's, with no
// run, since neither's comment ever carries one (newComment). The hold is on
// the author and not on the run alone: a Builder's comment with no run is a
// Builder's still.
func sessionsWords(was, now *Ticket) string {
	var held []Comment
	before := &Ticket{}
	if was != nil {
		held, before = was.Comments, was
	}
	w, err := fieldsOf(before)
	if err != nil {
		return "which cannot be judged: " + err.Error()
	}
	n, err := fieldsOf(now)
	if err != nil {
		return "which cannot be judged: " + err.Error()
	}
	cleared := clearedByHand(now)
	for _, f := range daemonsOwn {
		switch {
		case bytes.Equal(w[f], n[f]):
		case slices.Contains(clearedOnReady, f) && cleared && n[f] == nil:
		case n[f] == nil && endedByMoves(f, before.Status, now.Status):
		case f == "author" && was == nil:
			if DaemonsName(now.Author) {
				return fmt.Sprintf("which files the ticket as %s, and what saasy or a Builder files is filed by the daemon's side alone: a session files as the Architect or as the person it runs for", vcs.Printable(now.Author, 80))
			}
		case w[f] == nil:
			return fmt.Sprintf("which sets the ticket's %s to %s, and %s", f, shown(n[f]), whyOwn[f])
		case n[f] == nil:
			return fmt.Sprintf("which takes the ticket's %s %s away, and %s", f, shown(w[f]), whyOwn[f])
		default:
			return fmt.Sprintf("which changes the ticket's %s from %s to %s, and %s", f, shown(w[f]), shown(n[f]), whyOwn[f])
		}
	}
	for i, c := range held {
		if i >= len(now.Comments) || !sameComment(c, now.Comments[i]) {
			return fmt.Sprintf("which does not hold comment %d of the %d the ticket held as it was, where it was (by %s at %s), and a comment once written is neither changed nor dropped", i+1, len(held), vcs.Printable(c.Author, 80), c.At.UTC().Format(time.RFC3339))
		}
	}
	for _, c := range now.Comments[len(held):] {
		switch {
		case DaemonsName(c.Author):
			return fmt.Sprintf("which holds a new comment by %s, and what saasy or a Builder writes on a ticket is written by the daemon's side alone: a session comments as the Architect or as the person it runs for", vcs.Printable(c.Author, 80))
		case c.Run != "":
			return fmt.Sprintf("which holds a new comment carrying run %s, and the Architect's or a person's comment carries no run", vcs.Printable(c.Run, 80))
		}
	}
	return ""
}

// endedByMoves reports whether a person's moves from one status to another,
// several where the two takes stand far apart, may have ended field f. The
// status alone does not show each move between: a parking and then a schedule
// leave a ticket ready with no lane, and a move out of failed and back leaves
// it failed with no debt.
func endedByMoves(f, from, to string) bool {
	switch f {
	case clearedOnMove:
		return from != to
	case fieldLane:
		return ends(f, to) || to == StatusReady && contains(parkedFrom, from)
	}
	return f == fieldOwed
}

// whyPersons says, for each of a person's fields, what it decides or states.
var whyPersons = map[string]string{
	"tests_for_existing_code": "that the ticket's tests are for code that exists, which nothing before the merge goes by",
	"test_allowance":          "which protected tests a run may change",
	"allow_below_tier":        "whether a Builder whose entry's tier is below the task's level may take it",
	"approved":                "which round past the Builder's threshold the Chief approved to start, written by a person's approval alone",
	"contract_allowance":      "which contract files a run may add, change, or remove",
}

// personsWords holds a ticket's change from was, main's version of it (nil
// when main lacks it), to now, to a person's fields (personsOwn): each as
// main has it, and empty on a ticket main lacks. It names the first field the
// change sets, changes, or takes away, and says so, or returns "", "". No
// author is excepted: a person's own command writes the machine's records,
// and only the clone's path crosses the take.
func personsWords(was, now *Ticket) (field, why string) {
	before := &Ticket{}
	if was != nil {
		before = was
	}
	show := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return shown(raw)
	}
	for _, f := range []struct {
		name                     string
		same, wasEmpty, nowEmpty bool
		from, to                 any
	}{
		{"tests_for_existing_code", before.TestsForExistingCode == now.TestsForExistingCode, !before.TestsForExistingCode, !now.TestsForExistingCode, before.TestsForExistingCode, now.TestsForExistingCode},
		{"test_allowance", slices.Equal(before.TestAllowance, now.TestAllowance), len(before.TestAllowance) == 0, len(now.TestAllowance) == 0, before.TestAllowance, now.TestAllowance},
		{"allow_below_tier", before.AllowBelowTier == now.AllowBelowTier, !before.AllowBelowTier, !now.AllowBelowTier, before.AllowBelowTier, now.AllowBelowTier},
		{"approved", before.Approved == now.Approved, before.Approved == 0, now.Approved == 0, before.Approved, now.Approved},
		{"contract_allowance", slices.Equal(before.ContractAllowance, now.ContractAllowance), len(before.ContractAllowance) == 0, len(now.ContractAllowance) == 0, before.ContractAllowance, now.ContractAllowance},
	} {
		switch {
		case f.same:
			continue
		case f.wasEmpty:
			why = fmt.Sprintf("which sets the ticket's %s to %s", f.name, show(f.to))
		case f.nowEmpty:
			why = fmt.Sprintf("which takes the ticket's %s %s away", f.name, show(f.from))
		default:
			why = fmt.Sprintf("which changes the ticket's %s from %s to %s", f.name, show(f.from), show(f.to))
		}
		return f.name, fmt.Sprintf("%s, and %s says %s: a person's word, set from a terminal on the machine's records and never from the Architect's clone", why, f.name, whyPersons[f.name])
	}
	return "", ""
}

// putBack is the session's command that sets a person's field of ticket id
// back to what was, main's version of it, holds, or drops it from a ticket
// main lacks (was nil): the way out of personsWords' refusal. Each of main's
// paths is printed as main holds it, read back unchanged by bash and zsh
// (shellWord), or no command at all is, "", where one cannot be.
func putBack(id, field string, was *Ticket) string {
	cmd := "saasy ticket update " + id
	switch field {
	case "tests_for_existing_code":
		if was != nil && was.TestsForExistingCode {
			return cmd + " --tests-for-existing-code"
		}
		return cmd + " --no-tests-for-existing-code"
	case "allow_below_tier":
		if was != nil && was.AllowBelowTier {
			return cmd + " --allow-below-tier"
		}
		return cmd + " --no-allow-below-tier"
	case "approved":
		// No command of the session's writes it (TakeRefusedError.WayOut).
		return ""
	}
	// The two lists of paths, test_allowance and contract_allowance, each
	// cleared and then put back path by path.
	flag, paths := "test-allowance", func(t *Ticket) []string { return t.TestAllowance }
	if field == "contract_allowance" {
		flag, paths = "contract-allowance", func(t *Ticket) []string { return t.ContractAllowance }
	}
	cmd += " --clear-" + flag
	if was == nil {
		return cmd
	}
	for _, path := range paths(was) {
		word, ok := shellWord(path)
		if !ok {
			return ""
		}
		cmd += " --" + flag + " " + word
	}
	return cmd
}

// plainWordRe is a word a shell reads as it is written, but for a first
// `=`, which zsh reads as a command's path (its EQUALS option).
var plainWordRe = regexp.MustCompile(`^[A-Za-z0-9_./@:+,-][A-Za-z0-9_./@:+,=-]*$`)

// shellWord is s as one word of a command line a person can paste, which bash
// and zsh read back as s: as it is where nothing in it is read, and else in
// single quotes, each quote of its own closing them, escaped, and opening
// them again. It is not ok where s holds anything a message cannot carry as
// it is: a byte that is no UTF-8, or a rune that shows as nothing
// (cli.Unseen: a control character, a tab, a format character, a Hangul
// filler), which a log quotes or a terminal hides. Nothing is cut.
func shellWord(s string) (string, bool) {
	if !utf8.ValidString(s) || strings.IndexFunc(s, cli.Unseen) >= 0 {
		return "", false
	}
	if plainWordRe.MatchString(s) {
		return s, true
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", true
}

// shown is a field's canonical JSON as a message says it: a string without
// its quotes.
func shown(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return vcs.Printable(s, 80)
	}
	return vcs.Printable(string(raw), 120)
}

// DaemonsName reports whether an author is saasy's or a Builder's
// (`builder:<name>`), judged after case folding and with every space, Unicode
// format character (category Cf), other default-ignorable code point, and
// variation selector taken out, so that a look-alike (`Saasy`, `saasy ` with
// a space after, `builder` and a zero-width space before its colon, `saa`
// and a combining grapheme joiner before `sy`, `saasy` and an emoji's
// selector after it) is judged as the name it looks like. Letters that only
// look alike, of another script or a fullwidth form, stay display-only: every
// reader that acts on an author (Ticket.LatestRun, and run's workedElsewhere
// and BuilderSummary) matches it exactly and needs a run beside it, which no
// new comment may carry (sessionsWords). It is exported for a round's input
// (run.RoundSources), which gives a Builder's session the comments the
// Architect or a person wrote, and leaves out every author the take would
// hold to the daemon's side, look-alikes included.
func DaemonsName(author string) bool {
	plain := []rune(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			return -1
		}
		return r
	}, author))
	builder := []rune(BuilderAuthor(""))
	return strings.EqualFold(string(plain), config.ActorSaasy) ||
		len(plain) >= len(builder) && strings.EqualFold(string(plain[:len(builder)]), string(builder))
}

// sameComment compares two comments whole, every field as the record holds
// it, so that a field Comment gains is compared with no change here. Both
// are in canonical form (ValidateTicketJSON), their times in UTC: the same
// instant written another way is the same comment.
func sameComment(a, b Comment) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}

// describe says what a change's status did.
func describe(status string) string {
	switch status {
	case "A":
		return "adds"
	case "D":
		return "deletes"
	}
	return "changes"
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}
