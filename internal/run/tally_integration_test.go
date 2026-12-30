//go:build integration

package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// behaviourWork is a session that commits code, a test, a Markdown file, and a
// binary file, and posts its summary: ten lines of diff, four of them
// behaviour lines under a testing.md whose test_files are *_test.go.
func behaviourWork(t *testing.T) func(runner.RunSpec) {
	return func(spec runner.RunSpec) {
		builderCommit(t, spec, "thing.go", "package thing\n\nvar Thing = 1\n")
		builderCommit(t, spec, "thing_test.go", "package thing\n// a test\n")
		builderCommit(t, spec, "docs/thing.md", "# Thing\n\nIt is a thing.\nThat is all.\n")
		builderCommit(t, spec, "logo.bin", "\x00\x01\x02")
		if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": summaryMsg}); a.Error != "" {
			t.Fatalf("the summary comment was refused: %s", a.Error)
		}
	}
}

// testFilesOnly is a testing.md that names the repository's test files and no
// command.
const testFilesOnly = "---\ntest_files: [\"*_test.go\"]\n---\n"

// The gate's behaviour lines are written on the record of a run whose gate
// passed, of one whose gate failed, and of a shadow, code and a binary file
// counted and a test file and a Markdown file left out. The gate's count is
// gate's TestTheBehaviourLinesAtTheGate. And a studio with no commit writes
// none on the record, and the run says so, refusing nothing.
func TestTheBehaviourLinesOnTheRecord(t *testing.T) {
	t.Parallel()
	s := newScratch(t, map[string]string{gate.FrontMatterFile: testFilesOnly})
	if err := vcs.Init(t.Context(), s.p.Studio("proj")); err != nil {
		t.Fatal(err)
	}
	var said []string
	s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	tk, real := s.shadowed()
	if real.BehaviourLines == nil || *real.BehaviourLines != 1 || real.DiffLines != 1 || real.StudioCommit != "" {
		t.Errorf("the real run's record: behaviour lines %v, diff %d, studio commit %q", real.BehaviourLines, real.DiffLines, real.StudioCommit)
	}
	if !strings.Contains(strings.Join(said, "\n"), "has no commit, so none is written on the run's record") {
		t.Errorf("a studio with no commit is not said: %q", said)
	}
	s.session.work = behaviourWork(t)
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if rec := s.record(res.RunID); err != nil || rec.Status != ticket.StatusDone || rec.BehaviourLines == nil || *rec.BehaviourLines != 4 || rec.DiffLines != 10 {
		t.Errorf("the shadow's record: %+v, %v", rec, err)
	}
	s.landed(tk.ID)
	failing, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "Add a big thing", Body: goodBody, Level: 2, Limits: &config.Limits{MaxDiffLines: 5}})
	if err != nil {
		t.Fatal(err)
	}
	res, err = s.driver.Run(t.Context(), failing.ID)
	if rec := s.record(res.RunID); err == nil || rec.Failure == nil || rec.Failure.Stage != StageGate || rec.BehaviourLines == nil || *rec.BehaviourLines != 4 || rec.DiffLines != 10 {
		t.Errorf("a failed gate's record: %+v, %v", rec, err)
	}
}

// studio makes the scratch's studio a repository with one commit, as the
// Architect's session and studio sync leave it, and returns it.
func (s *scratch) studio() vcs.Repo {
	s.t.Helper()
	dir := s.p.Studio("proj")
	if err := vcs.Init(s.t.Context(), dir); err != nil {
		s.t.Fatal(err)
	}
	repo := vcs.Repo{Dir: dir, Name: "architect", Email: "architect@host-a", Held: true}
	s.studioMove(repo)
	return repo
}

// studioMove commits a change to the studio and returns its commit.
func (s *scratch) studioMove(repo vcs.Repo) string {
	s.t.Helper()
	n, _ := os.ReadDir(filepath.Join(repo.Dir, "blueprints"))
	if err := os.WriteFile(filepath.Join(repo.Dir, "blueprints", fmt.Sprintf("note-%d.md", len(n))), []byte("a note\n"), 0o644); err != nil {
		s.t.Fatal(err)
	}
	if _, err := repo.Commit(s.t.Context(), "the Architect's change"); err != nil {
		s.t.Fatal(err)
	}
	head, err := repo.Head(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return head
}

// skew is the shadows view's word on run's shadow.
func (s *scratch) skew(run string) (skew, by string) {
	s.t.Helper()
	conn, err := s.svc.Index.Conn(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.QueryRowContext(s.t.Context(), `SELECT skew, skewed_by FROM shadows WHERE run_id = ?`, run).Scan(&skew, &by); err != nil {
		s.t.Fatal(err)
	}
	return skew, by
}

// edit appends a line to the Inputs file the scratch's tickets name first, on
// disk and uncommitted, as the Architect's session edits the blueprints.
func (s *scratch) edit() {
	s.t.Helper()
	s.editStudio("blueprints/knowledge/architecture.md")
}

// editStep appends a line to the step file of the folder spec, which a ticket
// of folderBody names by its folder.
func (s *scratch) editStep() {
	s.t.Helper()
	s.editStudio("blueprints/" + stepFile)
}

// editStudio appends a line to the studio's file at rel, on disk and
// uncommitted.
func (s *scratch) editStudio(rel string) {
	s.t.Helper()
	path := filepath.Join(s.p.Studio("proj"), filepath.FromSlash(rel))
	raw, err := os.ReadFile(path)
	if err == nil {
		err = os.WriteFile(path, append(raw, "One more line.\n"...), 0o644)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// A shadow's skew, the run's half: a real run copies the ticket's version as
// its claim read it, the studio's commit, and its Inputs' digest at its claim;
// a shadow copies the version of the ticket's text it was handed, the studio's
// commit, and the Inputs' digest at its start, and the last two again at its
// end. A shadow is not skewed by its real run's own moves and comments, nor by
// studio commits that changed only other files; it is skewed by a ticket a
// person revised after its real run's claim, by an Inputs file edited before
// its start, and by one edited during it, each named by the shadows view; and,
// its ticket naming a spec kept as a folder, by a step file of it edited
// before its start and during it. Both records name the commit the rules of
// both were read at, the real run's, and a sync of others before the shadow's
// start or during it skews nothing. A shadow from before version 5 is ticket's
// TestTheIndexViewsRowEachPullRequestAndShadow.
func TestARunsInputsAndAShadowsSkew(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		folder        bool // the ticket names the folder spec
		before        func(s *scratch, repo vcs.Repo, tk *ticket.Ticket)
		during        func(s *scratch, repo vcs.Repo)
		skew, by      string
		start, finish bool // the shadow's digests are its real run's
	}{
		"a spec folder as its real run": {folder: true, skew: "no", start: true, finish: true},
		"a spec folder's step file edited before": {folder: true, before: func(s *scratch, _ vcs.Repo, _ *ticket.Ticket) { s.editStep() },
			skew: "skewed", by: "inputs_digest inputs_digest_end"},
		"a spec folder's step file edited during": {folder: true, during: func(s *scratch, _ vcs.Repo) { s.editStep() }, skew: "skewed", by: "inputs_digest_end", start: true},
		"as its real run":                         {skew: "no", start: true, finish: true},
		"a ticket revised": {before: func(s *scratch, _ vcs.Repo, tk *ticket.Ticket) {
			s.set(tk.ID, func(x *ticket.Ticket) { x.Body += "\nOne more line.\n" })
		}, skew: "skewed", by: "ticket_version", start: true, finish: true},
		"an Inputs file edited before": {before: func(s *scratch, _ vcs.Repo, _ *ticket.Ticket) { s.edit() }, skew: "skewed", by: "inputs_digest inputs_digest_end"},
		"an Inputs file edited during": {during: func(s *scratch, _ vcs.Repo) { s.edit() }, skew: "skewed", by: "inputs_digest_end", start: true},
		"studio commits of other files": {before: func(s *scratch, repo vcs.Repo, _ *ticket.Ticket) { s.studioMove(repo) },
			during: func(s *scratch, repo vcs.Repo) { s.studioMove(repo) }, skew: "no", start: true, finish: true},
		"other rules synced": {before: func(s *scratch, _ vcs.Repo, _ *ticket.Ticket) {
			s.rulesInForce(townWords("As reworded."), `"builder"`, "town-words")
		}, during: func(s *scratch, _ vcs.Repo) {
			s.rulesInForce(townWords("Reworded again."), `"builder"`, "town-words")
		}, skew: "no", start: true, finish: true},
	} {
		s := newScratch(t, nil)
		body := goodBody
		if c.folder {
			for rel, text := range folderSpec {
				writeStudio(t, s.p.Studio("proj"), rel, text)
			}
			body = folderBody
		}
		repo := s.studio()
		rules := s.rulesInForce(townWords("As first written."), `"builder"`, "town-words")
		at := s.studioMove(repo)
		tk, real := s.shadowedOf(body)
		if real.TicketVersion != 1 || real.StudioCommit != at || real.RulesCommit != rules || len(real.InputsDigest) != 64 {
			t.Errorf("%s: the real run's inputs: ticket_version %d, studio_commit %s, the studio at %s, rules_commit %s, synced at %s, inputs_digest %q", name, real.TicketVersion, real.StudioCommit, at, real.RulesCommit, rules, real.InputsDigest)
		}
		if c.before != nil {
			c.before(s, repo, tk)
		}
		s.session.work = func(spec runner.RunSpec) {
			goodWork(t)(spec)
			if c.during != nil {
				c.during(s, repo)
			}
		}
		read := s.read(tk.ID)
		start, err := repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if err != nil {
			t.Fatalf("%s: the shadow: %v", name, err)
		}
		rec := s.record(res.RunID)
		end, err := repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		version := real.TicketVersion
		if c.by == "ticket_version" {
			version = read.Version
		}
		// The real run's own writes have raised the ticket's version, a
		// revision or none.
		if read.Version <= real.TicketVersion+1 {
			t.Errorf("%s: the ticket is at version %d at the shadow's start, its real run's claim read %d", name, read.Version, real.TicketVersion)
		}
		if rec.TicketVersion != version || rec.StudioCommit != start || rec.StudioCommitEnd != end || rec.RulesCommit != rules {
			t.Errorf("%s: the shadow's inputs: ticket_version %d (want %d, the ticket at %d), studio %s to %s (want %s to %s), rules %s (want %s)", name, rec.TicketVersion, version, read.Version, rec.StudioCommit, rec.StudioCommitEnd, start, end, rec.RulesCommit, rules)
		}
		if len(rec.InputsDigest) != 64 || len(rec.InputsDigestEnd) != 64 || (rec.InputsDigest == real.InputsDigest) != c.start || (rec.InputsDigestEnd == real.InputsDigest) != c.finish {
			t.Errorf("%s: the shadow's digests %q to %q, its real run's %q", name, rec.InputsDigest, rec.InputsDigestEnd, real.InputsDigest)
		}
		if skew, by := s.skew(rec.RunID); skew != c.skew || by != c.by {
			t.Errorf("%s: the shadows view says %q by %q", name, skew, by)
		}
	}
}

// A gate judged again after a failed gate copies its first run's
// ticket_version, studio_commit, rules_commit, and inputs_digest, though the
// ticket, the studio's commit, the rules in force, and an Inputs file have all
// moved since, and the digest of a ticket naming no studio file is the digest
// of none.
func TestAGateJudgedAgainCopiesItsRunsInputs(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	repo := s.studio()
	rules := s.rulesInForce(townWords("As first written."), `"builder"`, "town-words")
	at := s.studioMove(repo)
	tk := s.ticket(goodBody)
	s.setLimit(tk.ID, 2)
	s.session.work = threeLines(t)
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StageGate {
		t.Fatalf("the first run should fail at the gate: %+v, %v", first, err)
	}
	was := s.record(first.RunID)
	if was.TicketVersion == 0 || was.StudioCommit != at || was.RulesCommit != rules || len(was.InputsDigest) != 64 {
		t.Fatalf("the first run's inputs: %d %q %q %q, the studio at %s, its rules synced at %s", was.TicketVersion, was.StudioCommit, was.RulesCommit, was.InputsDigest, at, rules)
	}
	s.rulesInForce(townWords("As reworded."), `"builder"`, "town-words")
	moved := s.studioMove(repo)
	s.edit()
	s.setLimit(tk.ID, 10)
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if rec := s.record(again.RunID); rec.TicketVersion != was.TicketVersion || rec.StudioCommit != was.StudioCommit || rec.RulesCommit != rules || rec.InputsDigest != was.InputsDigest || s.read(tk.ID).Version == was.TicketVersion || moved == at {
		t.Errorf("the gate judged again's inputs: %d %q %q %q, its first run's %d %q %q %q, the studio moved to %s", rec.TicketVersion, rec.StudioCommit, rec.RulesCommit, rec.InputsDigest, was.TicketVersion, was.StudioCommit, was.RulesCommit, was.InputsDigest, moved)
	}
	studio, err := OpenStudio(s.p, templates.Set{}, []string{"api"}, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if digest, why := studio.InputsDigest(&ticket.Ticket{Body: "## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | `internal/` | whole | code |\n"}); digest != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" || why != "" {
		t.Errorf("the digest of no studio file: %q, %q", digest, why)
	}
	if _, why := studio.InputsDigest(&ticket.Ticket{Body: "## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| blueprints | `knowledge/gone.md` | whole | x |\n"}); !strings.Contains(why, "knowledge/gone.md cannot be read") {
		t.Errorf("an Inputs file that cannot be read: %q", why)
	}
}

// A round whose claim was refused as moved, a person's ready on the machine's
// return between its read and its claim, reads its ticket again, and its
// record takes the ticket's round and its version as read again and the digest
// of its Inputs files as they stand at that second claim, an Inputs file
// edited after the first read among them.
func TestARoundsClaimAfterItsTicketMovedTakesANewDigest(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, _, was := gateFailed(t, s, threeLines(t))
	s.set(tk.ID, func(x *ticket.Ticket) { x.Status, x.Rounds, x.ReturnedBy = ticket.StatusReady, 2, was.RunID })
	read := s.read(tk.ID)
	s.driver.Versions = func(context.Context) map[string]string {
		s.driver.Versions = nil
		s.ready(tk.ID)
		s.edit()
		return nil
	}
	s.session.work = goodWork(t)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("the round: %+v, %v", res, err)
	}
	studio, err := OpenStudio(s.p, templates.Set{}, []string{"api"}, "proj")
	if err != nil {
		t.Fatal(err)
	}
	now, why := studio.InputsDigest(s.read(tk.ID))
	if rec := s.record(res.RunID); rec.Round != 2 || rec.TicketVersion <= read.Version || rec.InputsDigest != now || now == was.InputsDigest || why != "" {
		t.Errorf("the round's inputs: round %d, ticket_version %d (the ticket at %d when first read), inputs_digest %q, want %q (%s), its first run's %q",
			rec.Round, rec.TicketVersion, read.Version, rec.InputsDigest, now, why, was.InputsDigest)
	}
}
