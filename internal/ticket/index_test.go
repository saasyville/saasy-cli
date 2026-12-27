package ticket

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// newTestService returns a Service on temp dirs with no git and a fixed clock.
func newTestService(t *testing.T, project string) *Service {
	t.Helper()
	ix, err := OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	base := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	tick := 0
	svc := &Service{
		Project: project, Prefix: "sv",
		Store: Store{Dir: filepath.Join(t.TempDir(), "records")},
		Index: ix, Actor: "tester", Machine: "m1", Builders: []string{"b", "c"},
		Now: func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) },
	}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	return svc
}

func mustCreate(t *testing.T, svc *Service, tk Ticket) *Ticket {
	t.Helper()
	if tk.To == "" {
		tk.To = "b"
	}
	if tk.Title == "" {
		tk.Title = "title"
	}
	created, err := svc.Create(t.Context(), tk)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestTheIndexCountsAProjectsRunRecordsThatNameAMerge(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for i, r := range []RunRecord{
		{Project: "p", BuilderPart: BuilderPart{Builder: "b"}},
		{Project: "p", BuilderPart: BuilderPart{Builder: "b", MergedCommit: "1111111"}},
		{Project: "p", BuilderPart: BuilderPart{Builder: "b", MergedHead: "2222222"}},
		{Project: "p", BuilderPart: BuilderPart{Builder: "b", MergedCommit: "3333333", MergedHead: "3333333"}},
		{Project: "q", BuilderPart: BuilderPart{Builder: "b", MergedCommit: "4444444"}},
	} {
		r.RunID, r.Ticket, r.StartedAt = fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2%d", i), "ex-3f9a1c2", svc.now()
		r.RunEntry = BuilderEntry("contracts", "codex", "gpt-6-astra", "max")
		if err := svc.Index.UpsertRun(&r); err != nil {
			t.Fatal(err)
		}
	}
	for project, want := range map[string]int{"p": 3, "q": 1, "none": 0} {
		if n, err := svc.Index.MergedRuns(project); err != nil || n != want {
			t.Errorf("project %s has %d records that name a merge, %v; want %d", project, n, err, want)
		}
	}
}

// indexRows is every row the index holds of the records' tickets and runs.
func indexRows(t *testing.T, svc *Service) string {
	t.Helper()
	var rows string
	if err := svc.Index.db.QueryRow(`SELECT coalesce((SELECT group_concat(json, '|') FROM (SELECT json FROM tickets ORDER BY id)), '') || '#' ||
		coalesce((SELECT group_concat(json, '|') FROM (SELECT json FROM runs ORDER BY run_id)), '')`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestIndexRebuildSkipsInvalidFiles(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	good := mustCreate(t, svc, Ticket{Title: "good"})
	bad := filepath.Join(svc.Store.Tickets(), "ex-baadbad.json")
	if err := os.WriteFile(bad, []byte(`{"id": "ex-baadbad", "schema_version": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	invalid, err := svc.Index.Rebuild("p", "h1", svc.Store)
	if err != nil {
		t.Fatal(err)
	}
	if len(invalid) != 1 || invalid[0].Path != bad {
		t.Fatalf("invalid = %+v, want the hand-edited file", invalid)
	}
	if _, err := svc.Index.Get("p", good.ID); err != nil {
		t.Errorf("valid ticket should still be indexed: %v", err)
	}
	if _, err := svc.Index.Get("p", "ex-baadbad"); err == nil {
		t.Error("invalid ticket must not be indexed")
	}
	listed, err := svc.Index.Invalid("p")
	if err != nil || len(listed) != 1 {
		t.Errorf("Invalid() = %v, %v", listed, err)
	}
}

func TestResolvePrefix(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for _, id := range []string{"ex-abc1111", "ex-abc2222", "ex-def3333"} {
		tk := validTicket()
		tk.ID, tk.Project, tk.Title = id, "p", id
		if err := svc.Store.WriteTicket(&tk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil {
		t.Fatal(err)
	}
	if id, err := svc.Index.ResolveID("p", "ex-def"); err != nil || id != "ex-def3333" {
		t.Errorf("unique prefix: %q, %v", id, err)
	}
	if id, err := svc.Index.ResolveID("p", "ex-abc1111"); err != nil || id != "ex-abc1111" {
		t.Errorf("full id: %q, %v", id, err)
	}
	_, err := svc.Index.ResolveID("p", "ex-abc")
	var amb *ErrAmbiguous
	if !errors.As(err, &amb) || len(amb.Candidates) != 2 {
		t.Fatalf("ambiguous prefix should list both candidates, got %v", err)
	}
	if !strings.Contains(err.Error(), "ex-abc1111") || !strings.Contains(err.Error(), "ex-abc2222") {
		t.Errorf("candidates missing from message: %v", err)
	}
	if _, err := svc.Index.ResolveID("p", "ex-zzz"); err == nil || !strings.Contains(err.Error(), "no ticket") {
		t.Errorf("unknown prefix: %v", err)
	}
}

func TestReadyReturnsOnlyUnblockedTasks(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	done := mustCreate(t, svc, Ticket{Title: "done", Status: StatusDone})
	open := mustCreate(t, svc, Ticket{Title: "still open"})
	free := mustCreate(t, svc, Ticket{Title: "free"})
	blocked := mustCreate(t, svc, Ticket{Title: "blocked", DependsOn: []string{open.ID}})
	unblocked := mustCreate(t, svc, Ticket{Title: "unblocked", DependsOn: []string{done.ID}})
	mustCreate(t, svc, Ticket{Title: "other builder", To: "c"})
	mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote})
	claimed := mustCreate(t, svc, Ticket{Title: "claimed"})
	if _, err := svc.Claim(t.Context(), claimed.ID); err != nil {
		t.Fatal(err)
	}

	ready, err := svc.Index.Ready("p", "b")
	if err != nil {
		t.Fatal(err)
	}
	got := sortedIDs(ready)
	want := sortedIDs([]*Entry{{Ticket: open}, {Ticket: free}, {Ticket: unblocked}})
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("ready = %v, want %v (blocked %s must be absent)", got, want, blocked.ID)
	}
}

// An empty result marshals as [] so a --json reader always gets an array.
// The same encoder as cli.Output.Emit, on the same values the list, ready,
// and search commands hand it.
func TestEmptyResultsMarshalAsEmptyArray(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	mustCreate(t, svc, Ticket{Title: "only for other", To: "c", Status: StatusDone})

	cases := []struct {
		name  string
		query func() ([]*Entry, error)
	}{
		{"list", func() ([]*Entry, error) { return svc.Index.List(Filter{Project: "p"}) }},
		{"ready", func() ([]*Entry, error) { return svc.Index.Ready("p", "b") }},
		{"search", func() ([]*Entry, error) { return svc.Index.Search("p", "no such text") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entries, err := tc.query()
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("expected nothing to match, got %d", len(entries))
			}
			raw, err := json.Marshal(entries)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != "[]" {
				t.Errorf("empty %s marshals as %s, want []", tc.name, raw)
			}
		})
	}
}

func TestListHidesClosedByDefault(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	mustCreate(t, svc, Ticket{Title: "open"})
	mustCreate(t, svc, Ticket{Title: "closed", Status: StatusDone})
	urgent := mustCreate(t, svc, Ticket{Title: "urgent low", Priority: PriorityLow, Urgent: true})

	entries, err := svc.Index.List(Filter{Project: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("default list should hide done, got %d", len(entries))
	}
	if entries[0].Ticket.ID != urgent.ID {
		t.Errorf("urgent tickets sort first, got %s", entries[0].Ticket.Title)
	}
	all, err := svc.Index.List(Filter{Project: "p", IncludeClosed: true})
	if err != nil || len(all) != 3 {
		t.Errorf("--all should include done: %d, %v", len(all), err)
	}
	found, err := svc.Index.Search("p", "URGENT")
	if err != nil || len(found) != 1 {
		t.Errorf("search is case-insensitive: %d, %v", len(found), err)
	}
}

// A ticket's file named for another ticket's ID is listed invalid by the
// scan and by the rebuild, naming the mismatch; a run record's file named for
// another run is refused by its read, naming the run it holds.
func TestARecordFiledUnderAnotherIDIsInvalid(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	b := mustCreate(t, svc, Ticket{Title: "b"})
	misnamed := svc.Store.TicketPath("ex-aaaaaaa")
	if err := os.WriteFile(misnamed, mustRead(t, svc.Store.TicketPath(b.ID)), 0o644); err != nil {
		t.Fatal(err)
	}
	said := "file name does not match ticket id " + b.ID
	_, _, scanned, err := svc.Store.Scan()
	if err != nil || len(scanned) != 1 || scanned[0].Path != misnamed || !strings.Contains(scanned[0].Err, said) {
		t.Errorf("the scan's invalid files: %+v, %v", scanned, err)
	}
	rebuilt, err := svc.Index.Rebuild("p", "h", svc.Store)
	if err != nil || len(rebuilt) != 1 || rebuilt[0].Path != misnamed || !strings.Contains(rebuilt[0].Err, said) {
		t.Errorf("the rebuild's invalid files: %+v, %v", rebuilt, err)
	}
	run := tallyRun("000000000y01", b.ID, 0, 5, "passed", 1, func(r *RunRecord) { r.Project = "p" })
	if err := svc.Store.WriteRun(run); err != nil {
		t.Fatal(err)
	}
	other := "0b5c1c9e-6a53-4c5e-9a55-000000000y02"
	if err := os.WriteFile(svc.Store.RunPath(other), mustRead(t, svc.Store.RunPath(run.RunID)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.ReadRun(other); err == nil || !strings.Contains(err.Error(), `the record names run "`+run.RunID+`", not the run its file is named for`) {
		t.Errorf("the read of a run file named for another run: %v", err)
	}
	if _, err := svc.Store.ReadRun(run.RunID); err != nil {
		t.Errorf("the control, the run's own file: %v", err)
	}
}

// The rebuild lists a ticket of another project invalid, naming the project;
// a ticket with a file under conflicts/ is flagged in conflict; the reindex
// warns of each invalid file; with no repository the index is rebuilt at
// every read; and an update reads the ticket's file, not a row the index
// holds stale.
func TestTheRebuildFlagsWhatTheFilesHoldAndAnUpdateReadsTheFile(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	var warned []string
	svc.Warn = func(m string) { warned = append(warned, m) }
	tk := mustCreate(t, svc, Ticket{Title: "here"})
	theirs := validTicket()
	theirs.ID, theirs.Project = "ex-bbbbbbb", "q"
	if err := svc.Store.WriteTicket(&theirs); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.KeepConflict(tk.ID, mustRead(t, svc.Store.TicketPath(tk.ID))); err != nil {
		t.Fatal(err)
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := "skipped invalid record " + svc.Store.TicketPath(theirs.ID) + `: ticket belongs to project "q", not "p"`; !slices.Contains(warned, want) {
		t.Errorf("the reindex's warnings: %q, want %q", warned, want)
	}
	if e, err := svc.Index.Get("p", tk.ID); err != nil || !e.Conflict {
		t.Errorf("the ticket with a conflicts/ file: %+v, %v", e, err)
	}
	if err := svc.Store.ClearConflict(tk.ID); err != nil {
		t.Fatal(err)
	}
	// Records that are no repository: the next read rebuilds again.
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e, err := svc.Index.Get("p", tk.ID)
	if err != nil || e.Conflict {
		t.Fatalf("the second read's rebuild: %+v, %v", e, err)
	}
	// The file changed by hand, the index's row left as it was.
	held, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	held.Title = "on disk"
	if err := svc.Store.WriteTicket(held); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Comment(t.Context(), tk.ID, "a word")
	if err != nil || got.Title != "on disk" || len(got.Comments) != 1 {
		t.Errorf("an update over a stale row: %+v, %v", got, err)
	}
}
