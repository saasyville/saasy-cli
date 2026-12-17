package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// keepRow is a done ticket of b as the keep judges it: marked to be shadowed
// by c or not, judged owed no shadow by the daemon or not, its first try
// started first ago where that is set, and a shadow's record where shadow is
// set, of that status, started started ago and, where ended is set, ended
// ended ago, its bound an hour.
type keepRow struct {
	marked, owedNone      bool
	first, started, ended time.Duration
	shadow                string
	kept                  bool
}

const day = 24 * time.Hour

// keepRows are the cases of the keep, each clause held and past.
var keepRows = map[string]keepRow{
	"a shadow in_progress within its bound and 30 minutes, its mark cleared":              {first: 20 * day, shadow: ticket.StatusInProgress, started: time.Hour + 29*time.Minute, kept: true},
	"a shadow in_progress past its bound and 30 minutes, never settled, its mark cleared": {first: 20 * day, shadow: ticket.StatusInProgress, started: time.Hour + 31*time.Minute},
	"a marked ticket not judged yet, within 14 days of its first try's start":             {marked: true, first: 13 * day, kept: true},
	"a marked ticket past 14 days of its first try's start":                               {marked: true, first: 15 * day},
	"a marked ticket judged owed no shadow, within 14 days of its first try's start":      {marked: true, owedNone: true, first: 13 * day},
	"a ticket judged owed no shadow holding a shadow's record within 3 days of its end":   {marked: true, owedNone: true, first: 15 * day, shadow: ticket.StatusDone, started: 4 * day, ended: 2 * day, kept: true},
	"a ticket holding a shadow's record within 3 days of its end, its mark cleared":       {first: 15 * day, shadow: ticket.StatusDone, started: 4 * day, ended: 2 * day, kept: true},
	"a ticket holding a shadow's record past 3 days of its end, its mark cleared":         {first: 15 * day, shadow: ticket.StatusDone, started: 5 * day, ended: 4 * day},
	"a ticket whose mark was cleared before any shadow":                                   {first: time.Hour},
}

// keptTicket files row's ticket in svc, done, with its runs' records as of
// now, and plants a copy in its folder for the reads and in its shadow's,
// which it returns.
func keptTicket(t *testing.T, p config.Paths, svc *ticket.Service, row keepRow, now time.Time) (tk *ticket.Ticket, folders []string) {
	t.Helper()
	ctx := t.Context()
	svc.Builders = []string{"b", "c"}
	tk, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "shadowed", Shadow: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if tk, err = svc.Update(ctx, tk.ID, "a test's move", func(x *ticket.Ticket) error {
		x.Status = ticket.StatusDone
		if !row.marked {
			x.Shadow = ""
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(time.Hour)}.WithDefaults()
	const realID, shadowID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a01", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a02"
	recs := []*ticket.RunRecord{{RunID: realID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, StartedAt: now.Add(-row.first), Limits: &limits,
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}}
	if row.shadow != "" {
		shadow := &ticket.RunRecord{RunID: shadowID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: row.shadow, StartedAt: now.Add(-row.started), Machine: "host-b", Limits: &limits,
			BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: realID, BaseCommit: strings.Repeat("a", 40)}}
		if row.ended > 0 {
			ended := now.Add(-row.ended)
			shadow.EndedAt = &ended
		}
		recs = append(recs, shadow)
	}
	for _, rec := range recs {
		if err := svc.As(config.ActorSaasy, rec.RunID).WriteRun(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	folders = []string{p.PullsOf("p", tk.ID), p.ShadowPullsOf("p", tk.ID)}
	for _, dir := range folders {
		plantCopy(t, dir)
	}
	return tk, folders
}

// The merge's removal and the sweep each keep a done ticket's folder for the
// reads and its shadow's while a shadow of it is in_progress within its bound
// and 30 minutes, whatever its mark, and, where it holds a shadow's record or
// is marked and not judged owed no shadow, within 14 days of its first try's
// start or 3 days of its shadow's end; and remove both once none of these
// holds. A ticket judged owed none is so whatever the version and the
// charter's commit it was judged at. The merge says a keep. The keep's merge
// through the poll is TestAMergeKeepsAShadowedTicketsFolders and
// TestAMergeRemovesTheFoldersOfAMarkOwedNoShadow.
func TestTheKeepHoldsAShadowedTicketsFoldersPastItsMerge(t *testing.T) {
	for name, row := range keepRows {
		for _, by := range []string{"the merge", "the sweep"} {
			p, svc := recordsWithoutGit(t)
			s, clk, logged := daemonOver(t, p, svc)
			tk, folders := keptTicket(t, p, svc, row, clk.Now())
			if row.owedNone {
				s.notOwed = map[string]notOwedAt{tk.ID: {version: tk.Version - 1, commit: "an older charter's"}}
			}
			if by == "the merge" {
				s.removePulls(tk, nil)
			} else {
				s.sweepPulls()
			}
			for _, dir := range folders {
				if there(dir) != row.kept {
					t.Errorf("%s, by %s: %s there %v, want %v\n%s", name, by, dir, there(dir), row.kept, logged.String())
				}
			}
			if said := strings.Contains(logged.String(), "are kept for its shadow's grade"); by == "the merge" && said != row.kept {
				t.Errorf("%s: the merge's keep said %v, want %v\n%s", name, said, row.kept, logged.String())
			}
		}
	}
}

// The poll's merge of a ticket whose shadow ended a day ago keeps its folder
// for the reads and its shadow's, and says why; the sweep three days later
// removes both.
func TestAMergeKeepsAShadowedTicketsFolders(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("merged", pollRunA, pollPR)
	ended := w.clk.Now().Add(-day)
	shadow := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a03", Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: ticket.StatusDone,
		StartedAt: ended.Add(-time.Hour), EndedAt: &ended, BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: pollRunA, Gate: []ticket.GateResult{}}}
	if err := w.svc.As(config.ActorSaasy, shadow.RunID).WriteRun(w.t.Context(), shadow); err != nil {
		t.Fatal(err)
	}
	folders := []string{w.p.PullsOf("p", tk.ID), w.p.ShadowPullsOf("p", tk.ID)}
	for _, dir := range folders {
		plantCopy(t, dir)
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.s.poll(t.Context())
	if got := w.ticket(tk.ID); got.Status != ticket.StatusDone || !there(folders[0]) || !there(folders[1]) || !strings.Contains(w.logged.String(), "its shadow ended fewer than 3 days ago") {
		t.Errorf("the merged ticket at %s, its folders there %v and %v\n%s", got.Status, there(folders[0]), there(folders[1]), w.logged.String())
	}
	w.clk.Advance(2 * day)
	w.s.sweepPulls()
	if there(folders[0]) || there(folders[1]) {
		t.Errorf("the sweep past the keep left the folders: %v and %v\n%s", there(folders[0]), there(folders[1]), w.logged.String())
	}
}

// The poll's merge of two marked tickets whose first tries started within 14
// days, which moves each one's version: the folders of the one the daemon
// judged owed no shadow, at its version before the merge, are removed, and
// those of the one not judged yet are kept for its shadow, as a mark keeps
// them, and why is said.
func TestAMergeRemovesTheFoldersOfAMarkOwedNoShadow(t *testing.T) {
	w := newPollWorld(t)
	w.svc.Builders = []string{"b", "c"}
	ctx := t.Context()
	judged, unjudged := w.inReview("judged owed no shadow", pollRunA, pollPR), w.inReview("not judged yet", pollRunB, pollPR8)
	folders := map[string][]string{}
	for id, runID := range map[string]string{judged.ID: pollRunA, unjudged.ID: pollRunB} {
		if _, err := w.svc.Update(ctx, id, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
			t.Fatal(err)
		}
		rec, err := w.svc.Store.ReadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		rec.BaseCommit = strings.Repeat("a", 40)
		if err := w.svc.As(config.ActorSaasy, runID).WriteRun(ctx, rec); err != nil {
			t.Fatal(err)
		}
		folders[id] = []string{w.p.PullsOf("p", id), w.p.ShadowPullsOf("p", id)}
		for _, dir := range folders[id] {
			plantCopy(t, dir)
		}
	}
	w.s.notOwedNow(w.ticket(judged.ID), "a charter's commit")
	merged := `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`
	w.gh.set(pulls7, pullJSON(7, "closed", true, merged))
	w.gh.set(pulls8, pullJSON(8, "closed", true, merged))
	w.s.poll(ctx)
	if got := w.ticket(judged.ID); got.Status != ticket.StatusDone || got.Version == judged.Version || there(folders[judged.ID][0]) || there(folders[judged.ID][1]) {
		t.Errorf("the ticket judged owed no shadow, at %s, version %d: its folders there %v and %v\n%s", got.Status, got.Version, there(folders[judged.ID][0]), there(folders[judged.ID][1]), w.logged.String())
	}
	if got := w.ticket(unjudged.ID); got.Status != ticket.StatusDone || !there(folders[unjudged.ID][0]) || !there(folders[unjudged.ID][1]) || countLines(w.logged.String(), "kept for its shadow's grade", "its first try, run "+pollRunB+", started fewer than 14 days ago") != 1 {
		t.Errorf("the ticket not judged yet, at %s: its folders there %v and %v\n%s", got.Status, there(folders[unjudged.ID][0]), there(folders[unjudged.ID][1]), w.logged.String())
	}
}

// The sweep of the pulls folder's shadows folder: it removes both folders of
// a ticket the records do not hold, keeps both of a failed ticket, and takes
// a half-made copy in a shadow's folder over an hour old, leaving a newer
// one; it says nothing of the shadows folder at the pulls folder's top, and
// says a name in the shadows folder that is no ticket's folder, a link at a
// ticket's name among them, which it leaves alone with what it leads to. A
// done ticket whose runs cannot be read keeps both folders, which is said.
func TestTheSweepTakesTheShadowsFolder(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	failed, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), failed.ID, "a test's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusFailed; return nil }); err != nil {
		t.Fatal(err)
	}
	gone := "ex-0000001"
	for _, id := range []string{failed.ID, gone} {
		plantCopy(t, p.PullsOf("p", id))
		plantCopy(t, p.ShadowPullsOf("p", id))
	}
	shadow := p.ShadowPullsOf("p", failed.ID)
	stale, fresh, stranger := filepath.Join(shadow, ".new-1"), filepath.Join(shadow, ".new-2"), filepath.Join(p.ShadowPulls("p"), "notes")
	for _, dir := range []string{stale, fresh, stranger} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere := t.TempDir()
	plantCopy(t, filepath.Join(elsewhere, "ex-0000002"))
	linked := p.ShadowPullsOf("p", "ex-0000002")
	if err := os.Symlink(filepath.Join(elsewhere, "ex-0000002"), linked); err != nil {
		t.Fatal(err)
	}
	for dir, when := range map[string]time.Time{stale: clk.Now().Add(-pullsSweepEvery - time.Minute), fresh: clk.Now().Add(-time.Minute)} {
		if err := os.Chtimes(dir, when, when); err != nil {
			t.Fatal(err)
		}
	}
	s.sweepPulls()
	for path, kept := range map[string]bool{
		p.PullsOf("p", gone): false, p.ShadowPullsOf("p", gone): false, p.PullsOf("p", failed.ID): true,
		filepath.Join(shadow, vcs.HistoryDir): true, stale: false, fresh: true, stranger: true, linked: true,
		filepath.Join(elsewhere, "ex-0000002", vcs.HistoryDir): true,
	} {
		if there(path) != kept {
			t.Errorf("%s kept %v, want %v", path, there(path), kept)
		}
	}
	said := logged.String()
	if strings.Contains(said, "the project's pulls folder holds what is no ticket's folder") {
		t.Errorf("the shadows folder at the pulls folder's top is said:\n%s", said)
	}
	for _, path := range []string{stranger, linked} {
		if !strings.Contains(said, fmt.Sprintf("the project's pulls folder's shadows folder holds what is no ticket's folder, and it is left alone: move it away\" path=%s", path)) {
			t.Errorf("%s is not said:\n%s", path, said)
		}
	}

	// The records' runs unread: a done ticket keeps both folders, and that is
	// said.
	p, svc = recordsWithoutGit(t)
	s, clk, logged = daemonOver(t, p, svc)
	tk, folders := keptTicket(t, p, svc, keepRows["a ticket whose mark was cleared before any shadow"], clk.Now())
	if err := os.RemoveAll(svc.Store.Runs()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Store.Runs(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.sweepPulls()
	s.removePulls(tk, nil)
	for _, dir := range folders {
		if !there(dir) {
			t.Errorf("%s is removed with the runs unread\n%s", dir, logged.String())
		}
	}
	if said := logged.String(); !strings.Contains(said, "a done ticket's runs cannot be read") || !strings.Contains(said, "the merged ticket's runs cannot be read") {
		t.Errorf("the runs unread are not said:\n%s", said)
	}
}

// A pass of the merge's removal or of the sweep with a run file it cannot
// take, one not valid or one that cannot be read, keeps a done ticket's
// folders though its keep is held by that file alone, its shadow's record,
// and says the file once. A sweep with no done ticket's folder to judge reads
// no run: it says no file, and removes the folders of a ticket the records do
// not hold, as a merge with no folder there reads none.
func TestTheKeepJudgesADoneTicketOnlyByRunsReadWhole(t *testing.T) {
	row := keepRows["a ticket holding a shadow's record within 3 days of its end, its mark cleared"]
	for _, spoil := range []string{"not valid", "unreadable"} {
		for _, by := range []string{"the merge", "the sweep"} {
			p, svc := recordsWithoutGit(t)
			s, clk, logged := daemonOver(t, p, svc)
			tk, folders := keptTicket(t, p, svc, row, clk.Now())
			file := svc.Store.RunPath(svc.Store.ShadowsOf(tk.ID)[0].RunID)
			if err := map[string]func() error{
				"not valid":  func() error { return os.WriteFile(file, []byte("{}"), 0o644) },
				"unreadable": func() error { return os.Chmod(file, 0) },
			}[spoil](); err != nil {
				t.Fatal(err)
			}
			if by == "the merge" {
				s.removePulls(tk, nil)
			} else {
				s.sweepPulls()
			}
			if said := logged.String(); !there(folders[0]) || !there(folders[1]) || strings.Count(said, "file="+file) != 1 {
				t.Errorf("a shadow's record %s, by %s: the folders there %v and %v\n%s", spoil, by, there(folders[0]), there(folders[1]), said)
			}
		}
	}

	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	if err := os.MkdirAll(svc.Store.Runs(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Store.RunPath("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a09"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := p.ShadowPullsOf("p", "ex-0000001")
	plantCopy(t, gone)
	s.sweepPulls()
	s.removePulls(&ticket.Ticket{ID: "ex-0000002"}, nil)
	if said := logged.String(); there(gone) || strings.Contains(said, "a run file cannot be read") {
		t.Errorf("with no done ticket's folder to judge: the folder of a ticket the records do not hold there %v\n%s", there(gone), said)
	}
}

// With the pulls folder's shadows folder a link, the merge's removal and the
// sweep remove nothing where it leads, and say so; the ticket's own folder
// is removed all the same. The removal's own half, a link at the pulls
// folder among it, is vcs's test of this name.
func TestNothingIsRemovedThroughALinkAtTheShadowsFolder(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	for _, by := range []string{"the merge", "the sweep"} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "merged"})
		if err != nil {
			t.Fatal(err)
		}
		if tk, err = svc.Update(t.Context(), tk.ID, "a test's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusDone; return nil }); err != nil {
			t.Fatal(err)
		}
		plantCopy(t, p.PullsOf("p", tk.ID))
		elsewhere := t.TempDir()
		plantCopy(t, filepath.Join(elsewhere, tk.ID))
		_ = os.Remove(p.ShadowPulls("p"))
		if err := os.Symlink(elsewhere, p.ShadowPulls("p")); err != nil {
			t.Fatal(err)
		}
		before := len(logged.String())
		if by == "the merge" {
			s.removePulls(tk, nil)
		} else {
			s.sweepPulls()
		}
		said := logged.String()[before:]
		if !there(filepath.Join(elsewhere, tk.ID, vcs.HistoryDir)) || there(p.PullsOf("p", tk.ID)) {
			t.Errorf("%s: the folder the link leads to lost the shadow's copies, or the ticket's own folder is there\n%s", by, said)
		}
		if want := map[string]string{
			"the merge": "nothing is removed: " + p.ShadowPulls("p") + " is not a folder of its own",
			"the sweep": "the project's pulls folder's shadows folder is no folder of its own, and is not swept",
		}[by]; !strings.Contains(said, want) {
			t.Errorf("%s: the refusal is not said:\n%s", by, said)
		}
	}
}
