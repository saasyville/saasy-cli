//go:build integration

package ticket

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// backlogHome is a home whose project p has records cloned from a remote,
// for the backlog's command tests; it returns the remote.
func backlogHome(t *testing.T) (config.Paths, string) {
	t.Helper()
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	testutil.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "records")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	if err := vcs.Clone(t.Context(), remote, p.Records("p")); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["p"] = config.Project{RecordsRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p, remote
}

// ticketOut runs a command that prints one ticket, with --json.
func ticketOut(t *testing.T, args ...string) *Ticket {
	t.Helper()
	out, warned, err := command(t, true, args...)
	var e Entry
	if err != nil || json.Unmarshal([]byte(out), &e) != nil {
		t.Fatalf("%v: %s, %v, warnings %q", args, out, err, warned)
	}
	return e.Ticket
}

// Through the command, `ticket update --model` refuses an alias of its
// Builder's harness, naming it; and `update --status ready`, a person's move
// of a backlog task as schedule's is, checks the model as schedule does, so a
// task filed with an alias before the rule is refused there, and taken once
// its model is mended in the same command. TestModelsAreExactIDs holds the
// filing and the schedule.
func TestModelsAreExactIDsAtUpdate(t *testing.T) {
	p, _ := backlogHome(t)
	// The override's entry, which the roster holds.
	roster, err := os.ReadFile(filepath.Join(p.Charter("p"), "roster.toml"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.CharterCommit(t, p.Charter("p"), map[string]string{"roster.toml": string(roster) + testutil.RosterEntry("builder;code;claudecode;claude-opus-5-5;high")}, "roster add")
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "parked", "--backlog", "--model", "claude-opus-5-5", "--level", "2")
	if _, _, err := command(t, true, "ticket", "update", tk.ID, "--model", "fable"); err == nil || !strings.Contains(err.Error(), `model "fable" is an alias`) {
		t.Errorf("an alias at an update: %v", err)
	}
	// One filed before the rule, as a person's hand edit leaves one.
	store := Store{Dir: p.Records("p")}
	held, err := store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	held.Model, held.Version = "sonnet", held.Version+1
	if err := store.WriteTicket(held); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Records("p"), "commit", "-q", "-a", "-m", "ticket "+tk.ID+": by hand")
	if _, _, err := command(t, true, "ticket", "update", tk.ID, "--status", "ready"); err == nil || !strings.Contains(err.Error(), `model "sonnet" is an alias`) {
		t.Errorf("an alias at a move to ready: %v", err)
	}
	if got, err := store.ReadTicket(tk.ID); err != nil || got.Status != StatusBacklog {
		t.Errorf("the refused move wrote the ticket: %+v, %v", got, err)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--status", "ready", "--model", "claude-sonnet-5-5"); got.Status != StatusReady || got.Model != "claude-sonnet-5-5" {
		t.Errorf("a move to ready with the model mended: %+v", got)
	}
}

// Through the command, `ticket update --to` of a task waiting for the
// Chief's approval, to a Builder whose rounds_before_approval in the charter
// reaches its round, is refused, naming the approval and a close, and nothing
// is written; once `ticket approve` has approved the round, the same update
// is taken. A task blocked at a round its own Builder's threshold lets start
// does not wait, and is readdressed.
func TestUpdateToOfAWaitingTaskIsRefused(t *testing.T) {
	p, _ := backlogHome(t)
	text, err := os.ReadFile(filepath.Join(p.Charter("p"), "charter.toml"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.CharterCommit(t, p.Charter("p"), map[string]string{"charter.toml": strings.Replace(string(text), "[builders.web]\n", "[builders.web]\nrounds_before_approval = 3\n", 1)}, "web's threshold")
	store := Store{Dir: p.Records("p")}
	// blocked files a task of to and leaves it blocked at round 3, as the
	// poll's wait leaves one.
	blocked := func(to string) *Ticket {
		tk := ticketOut(t, "ticket", "create", "--to", to, "--title", "asked again", "--level", "2")
		held, err := store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		held.Status, held.Rounds, held.Version = StatusBlocked, 3, held.Version+1
		if err := store.WriteTicket(held); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, p.Records("p"), "commit", "-q", "-a", "-m", "ticket "+tk.ID+": by hand")
		return held
	}
	waiting := blocked("api")
	_, _, err = command(t, true, "ticket", "update", waiting.ID, "--to", "web")
	if err == nil || !strings.Contains(err.Error(), "waits for the Chief's approval, and it keeps its Builder api") || !strings.Contains(err.Error(), "`saasy ticket approve "+waiting.ID+"`") || !strings.Contains(err.Error(), "`saasy ticket close "+waiting.ID+"`") {
		t.Errorf("update --to of a waiting task: %v", err)
	}
	if got, err := store.ReadTicket(waiting.ID); err != nil || got.To != "api" || got.Version != waiting.Version {
		t.Errorf("the refused update wrote the ticket: %+v, %v", got, err)
	}
	ticketOut(t, "ticket", "approve", waiting.ID)
	if got := ticketOut(t, "ticket", "update", waiting.ID, "--to", "web"); got.To != "web" || got.Status != StatusChangesRequested || got.Approved != 3 {
		t.Errorf("update --to once the round is approved: %+v", got)
	}
	if got := ticketOut(t, "ticket", "update", blocked("web").ID, "--to", "api"); got.To != "api" || got.Status != StatusBlocked {
		t.Errorf("update --to of a task blocked within its Builder's threshold: %+v", got)
	}
}

// The backlog through the commands, on records with a remote: create --backlog
// files a task there and a plain create stays ready; ready leaves backlog
// tasks out and the tasks that depend on them, list shows them; schedule
// moves each task named from the backlog to ready, one commit each, pushed,
// with the comment "scheduled" and retries at 0, refusing one that is not in
// the backlog by its status and moving the others; update --status ready
// does the same for one, and --status backlog parks a ready or failed task
// and nothing else; close drops a backlog task as it drops any.
func TestTheBacklogThroughTheCommands(t *testing.T) {
	p, remote := backlogHome(t)
	ticketOf := func(args ...string) *Ticket {
		t.Helper()
		return ticketOut(t, args...)
	}
	listOf := func(args ...string) []string {
		t.Helper()
		out, _, err := command(t, true, args...)
		var entries []*Entry
		if err != nil || json.Unmarshal([]byte(out), &entries) != nil {
			t.Fatalf("%v: %s, %v", args, out, err)
		}
		return sortedIDs(entries)
	}

	parked := ticketOf("ticket", "create", "--to", "api", "--title", "parked", "--backlog", "--level", "2")
	plain := ticketOf("ticket", "create", "--to", "api", "--title", "plain", "--level", "2")
	if parked.Status != StatusBacklog || plain.Status != StatusReady {
		t.Fatalf("create --backlog filed %s, a plain create %s", parked.Status, plain.Status)
	}
	if _, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "n", "--type", "note", "--backlog"); err == nil || !strings.Contains(err.Error(), "a note has no backlog") {
		t.Errorf("a note filed in the backlog: %v", err)
	}
	waits := ticketOf("ticket", "create", "--to", "api", "--title", "waits", "--depends-on", parked.ID, "--level", "2")
	if got := listOf("ticket", "ready", "--to", "api"); strings.Join(got, ",") != plain.ID {
		t.Errorf("ready = %v, want %s alone (parked %s, waits %s)", got, plain.ID, parked.ID, waits.ID)
	}
	if got := listOf("ticket", "list"); len(got) != 3 || !contains(got, parked.ID) {
		t.Errorf("list = %v, want the backlog task among the three", got)
	}

	// A failed task with its retries used, parked by hand; the commit that
	// leaves it failed is the daemon's in life.
	tried := ticketOf("ticket", "create", "--to", "api", "--title", "tried twice", "--level", "2")
	store := Store{Dir: p.Records("p")}
	tk, err := store.ReadTicket(tried.ID)
	if err != nil {
		t.Fatal(err)
	}
	tk.Status, tk.Retries, tk.Version = StatusFailed, MaxRetries, tk.Version+1
	if err := store.WriteTicket(tk); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Records("p"), "commit", "-q", "-a", "-m", "ticket "+tried.ID+": retry")
	if got := ticketOf("ticket", "update", tried.ID, "--status", "backlog"); got.Status != StatusBacklog || got.Retries != MaxRetries {
		t.Fatalf("parking a failed task: %+v", got)
	}

	// The schedule: the ready one refused by its status, the two others moved.
	out, _, err := command(t, true, "ticket", "schedule", parked.ID[:8], plain.ID, tried.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+plain.ID+" is a task at ready, not a task in the backlog") || strings.Contains(err.Error(), parked.ID) || strings.Contains(err.Error(), tried.ID) {
		t.Errorf("the schedule's refusal: %v", err)
	}
	var scheduled []*Entry
	if jerr := json.Unmarshal([]byte(out), &scheduled); jerr != nil || strings.Join(sortedIDs(scheduled), ",") != strings.Join(sortedIDs([]*Entry{{Ticket: parked}, {Ticket: tried}}), ",") {
		t.Fatalf("the schedule printed %s, %v", out, jerr)
	}
	for _, id := range []string{parked.ID, tried.ID} {
		got, err := store.ReadTicket(id)
		if err != nil || got.Status != StatusReady || got.Retries != 0 {
			t.Errorf("%s after the schedule: %+v, %v", id, got, err)
			continue
		}
		if last := got.Comments[len(got.Comments)-1]; last.Text != ScheduledComment || last.Author != config.Actor() {
			t.Errorf("%s's comment: %+v", id, last)
		}
		// One commit of its own, of its file alone, at origin.
		commits := strings.Fields(testutil.GitOut(t, remote, "log", "--format=%H", "--grep", "^ticket "+id+": schedule$", "main"))
		if len(commits) != 1 {
			t.Errorf("%s's schedule commits at origin: %v", id, commits)
			continue
		}
		if files := testutil.GitOut(t, remote, "show", "--name-only", "--format=", commits[0]); files != "tickets/"+id+".json" {
			t.Errorf("%s's schedule commit holds %q", id, files)
		}
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != testutil.GitOut(t, p.Records("p"), "rev-parse", "HEAD") {
		t.Error("the schedule's commits are not all at origin")
	}
	if log := testutil.GitOut(t, remote, "log", "--format=%s", "main"); strings.Contains(log, "ticket "+plain.ID+": schedule") {
		t.Errorf("the refused schedule was committed:\n%s", log)
	}
	if got := listOf("ticket", "ready", "--to", "api"); len(got) != 3 || contains(got, waits.ID) {
		t.Errorf("ready after the schedule = %v, want the three that wait on nothing", got)
	}

	// update --status: backlog parks a ready task, and ready schedules it.
	if got := ticketOf("ticket", "update", plain.ID, "--status", "backlog"); got.Status != StatusBacklog {
		t.Errorf("parking a ready task: %+v", got)
	}
	if _, _, err := command(t, true, "ticket", "update", plain.ID, "--status", "in_review"); err == nil || !strings.Contains(err.Error(), "is backlog, and a task leaves the backlog for ready only") {
		t.Errorf("a backlog task moved to in_review: %v", err)
	}
	got := ticketOf("ticket", "update", plain.ID, "--status", "ready")
	if got.Status != StatusReady || got.Comments[len(got.Comments)-1].Text != ScheduledComment {
		t.Errorf("update --status ready on a backlog task: %+v", got)
	}
	if got := ticketOf("ticket", "update", plain.ID, "--status", "in_review"); got.Status != StatusInReview {
		t.Fatalf("a task moved to in_review: %+v", got)
	}
	if _, _, err := command(t, true, "ticket", "update", plain.ID, "--status", "backlog"); err == nil || !strings.Contains(err.Error(), "is in_review, and only a ready, a failed, or a blocked task is parked") {
		t.Errorf("an in_review task parked: %v", err)
	}
	if got, err := store.ReadTicket(plain.ID); err != nil || got.Status != StatusInReview {
		t.Errorf("the refused park wrote: %+v, %v", got, err)
	}
	// A backlog task nobody wants is closed, never scheduled first.
	dropped := ticketOf("ticket", "create", "--to", "api", "--title", "not wanted", "--backlog", "--level", "2")
	if got := ticketOf("ticket", "close", dropped.ID, "--reason", "not wanted"); got.Status != StatusDone {
		t.Errorf("closing a backlog task: %+v", got)
	}
}

// A schedule whose commit fails is put back, the ticket's file and its index
// entry as they were, as a run's transition is, so the next schedule sees
// the ticket in the backlog. The command reports the refusals of the tickets
// before the failure, and stops at it: the next write would meet it too.
// Once git can commit again, the schedule goes through, one commit each at
// origin.
func TestAScheduleWhoseCommitFailsIsPutBack(t *testing.T) {
	p, remote := backlogHome(t)
	plain := ticketOut(t, "ticket", "create", "--to", "api", "--title", "plain", "--level", "2")
	first := ticketOut(t, "ticket", "create", "--to", "api", "--title", "first", "--backlog", "--level", "2")
	second := ticketOut(t, "ticket", "create", "--to", "api", "--title", "second", "--backlog", "--level", "2")
	records := p.Records("p")
	store := Store{Dir: records}
	before := map[string][]byte{}
	for _, id := range []string{first.ID, second.ID} {
		raw, err := os.ReadFile(store.TicketPath(id))
		if err != nil {
			t.Fatal(err)
		}
		before[id] = raw
	}
	head := testutil.GitOut(t, remote, "rev-parse", "main")

	// Another git process holds the index: what a killed commit leaves behind.
	lock := filepath.Join(records, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := command(t, true, "ticket", "schedule", plain.ID, first.ID, second.ID)
	if err == nil {
		t.Fatal("a schedule whose commit fails went through")
	}
	for _, want := range []string{
		"ticket " + plain.ID + " is a task at ready, not a task in the backlog",
		lock, "ticket " + first.ID + " is as it was, and nothing was committed",
		"the schedule stopped there, and did not try " + second.ID,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the schedule's error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "ticket "+second.ID+" is as it was") {
		t.Errorf("the schedule went on past the failed commit: %v", err)
	}
	var scheduled []*Entry
	if jerr := json.Unmarshal([]byte(out), &scheduled); jerr != nil || len(scheduled) != 0 {
		t.Errorf("the schedule printed %s, %v", out, jerr)
	}
	for id, was := range before {
		if raw, err := os.ReadFile(store.TicketPath(id)); err != nil || string(raw) != string(was) {
			t.Errorf("%s's file is not as it was: %v", id, err)
		}
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records have changes left from the failed schedule:\n%s", status)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != head {
		t.Error("the failed schedule reached origin")
	}
	// The records' HEAD has not moved, so the index is not rebuilt: what it
	// says is what the failed schedule left in it.
	if got := ticketOut(t, "ticket", "get", first.ID); got.Status != StatusBacklog || got.Version != first.Version {
		t.Errorf("the index after the failed schedule: %+v", got)
	}

	out, _, err = command(t, true, "ticket", "schedule", first.ID, second.ID)
	if err != nil {
		t.Fatalf("the schedule once git can commit: %s, %v", out, err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if got, err := store.ReadTicket(id); err != nil || got.Status != StatusReady {
			t.Errorf("%s after the schedule: %+v, %v", id, got, err)
		}
		commits := strings.Fields(testutil.GitOut(t, remote, "log", "--format=%H", "--grep", "^ticket "+id+": schedule$", "main"))
		if len(commits) != 1 {
			t.Errorf("%s's schedule commits at origin: %v", id, commits)
		}
	}
}

// A create whose commit fails is put back as a schedule is: the ticket did
// not exist before, so its file and its index row are removed, and a second
// create makes no duplicate. Once git can commit again, the create makes one
// ticket, in one commit at origin.
func TestACreateWhoseCommitFailsIsPutBack(t *testing.T) {
	p, remote := backlogHome(t)
	records := p.Records("p")
	store := Store{Dir: records}
	listed := func() []string {
		t.Helper()
		out, _, err := command(t, true, "ticket", "list")
		var entries []*Entry
		if err != nil || json.Unmarshal([]byte(out), &entries) != nil {
			t.Fatalf("ticket list: %s, %v", out, err)
		}
		return sortedIDs(entries)
	}
	if got := listed(); len(got) != 0 {
		t.Fatalf("the records hold tickets already: %v", got)
	}
	head := testutil.GitOut(t, remote, "rev-parse", "main")

	// Another git process holds the index: what a killed commit leaves behind.
	lock := filepath.Join(records, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "filed once", "--level", "2")
	if err == nil || !strings.Contains(err.Error(), lock) || !strings.Contains(err.Error(), "was not filed: its file and its index row are removed, and nothing was committed") {
		t.Fatalf("a create whose commit fails: %v", err)
	}
	if files := listJSON(store.Tickets()); len(files) != 0 {
		t.Errorf("the failed create left files: %v", files)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records have changes left from the failed create:\n%s", status)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != head {
		t.Error("the failed create reached origin")
	}
	// The records' HEAD has not moved, so the index is not rebuilt: what it
	// lists is what the failed create left in it.
	if got := listed(); len(got) != 0 {
		t.Errorf("the failed create left an index row: %v", got)
	}

	created := ticketOut(t, "ticket", "create", "--to", "api", "--title", "filed once", "--level", "2")
	if files := listJSON(store.Tickets()); len(files) != 1 || filepath.Base(files[0]) != created.ID+".json" {
		t.Errorf("the tickets after the second create: %v, want %s alone", files, created.ID)
	}
	if got := listed(); strings.Join(got, ",") != created.ID {
		t.Errorf("the index after the second create: %v, want %s alone", got, created.ID)
	}
	commits := strings.Fields(testutil.GitOut(t, remote, "log", "--format=%H", "--grep", ": create (filed once)$", "main"))
	if len(commits) != 1 {
		t.Fatalf("the create's commits at origin: %v", commits)
	}
	if files := testutil.GitOut(t, remote, "show", "--name-only", "--format=", commits[0]); files != "tickets/"+created.ID+".json" {
		t.Errorf("the create's commit holds %q", files)
	}
}
