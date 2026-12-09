//go:build integration

package ticket

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The tests here run commands in a home of their own, which sets the
// environment: each is serial.

// ticketState is a ticket's file in the records, and the records' commit.
type ticketState struct {
	file   []byte
	commit string
}

// stateOf is ticket id's state in the records at dir now.
func stateOf(t *testing.T, dir, id string) ticketState {
	t.Helper()
	return ticketState{mustRead(t, filepath.Join(dir, "tickets", id+".json")), head(t, dir)}
}

// unchanged fails the test unless the records at dir hold ticket id as was
// says, its file and their commit.
func unchanged(t *testing.T, dir, id string, was ticketState, what string) {
	t.Helper()
	now := stateOf(t, dir, id)
	if !bytes.Equal(now.file, was.file) {
		t.Errorf("%s wrote the ticket:\n%s", what, now.file)
	}
	if now.commit != was.commit {
		t.Errorf("%s moved the records to %s from %s", what, now.commit, was.commit)
	}
}

// A ticket the commands file of a home with ops on api's repository and cx, a
// Builder of Codex: a shadowed task's update --to a Builder of another
// repository, or to its own shadow, is refused; a ready task's update --to
// cx, whose harness its model is not, is refused; each writes nothing.
func TestAReaddressIsHeldToTheShadowAndTheModel(t *testing.T) {
	p, _ := backlogHome(t)
	ops := strings.Replace(testutil.CharterBuilder("ops", "https://example.invalid/Org/api", "go"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	cx := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).Replace(testutil.CharterBuilder("cx", "git@example.invalid:org/cx.git", "go"))
	tierCharter(t, p, ops+cx)
	records := p.Records("p")
	shadowed := ticketOut(t, "ticket", "create", "--to", "api", "--title", "shadowed", "--level", "2", "--shadow", "ops")
	was := stateOf(t, records, shadowed.ID)
	for _, to := range []string{"web", "ops"} {
		if _, _, err := command(t, true, "ticket", "update", shadowed.ID, "--to", to); err == nil || !strings.Contains(err.Error(), "names ops to shadow it") {
			t.Errorf("update --to %s of a task ops shadows: %v", to, err)
		}
	}
	unchanged(t, records, shadowed.ID, was, "a refused readdress of a shadowed task")
	modelled := ticketOut(t, "ticket", "create", "--to", "api", "--title", "modelled", "--level", "2", "--model", "claude-sonnet-5-5")
	was = stateOf(t, records, modelled.ID)
	if _, _, err := command(t, true, "ticket", "update", modelled.ID, "--to", "cx"); err == nil || !strings.Contains(err.Error(), "claude-sonnet-5-5") {
		t.Errorf("update --to cx of a task on claude-sonnet-5-5: %v", err)
	}
	unchanged(t, records, modelled.ID, was, "a refused readdress to another harness")
}

// close moves an open note to acked, an open dispute to ruled, and a blocked
// task to done, --reason adding the comment "closed: <reason>"; ack of a task,
// and of a dispute, is refused, writing nothing. update with no flag says
// there is nothing to change and writes nothing, and --urgent with
// --not-urgent leaves the ticket not urgent. note --builder is refused,
// naming --to. note --to chief files an open note, urgent where it says so,
// with its body; and a create wakes the project's daemon once, urgent or not.
func TestTheCommandsCloseAckUpdateAndNoteAsTheySay(t *testing.T) {
	p, _ := backlogHome(t)
	records := p.Records("p")
	woke := 0
	was := wakeDaemon
	wakeDaemon = func(at config.Paths, project string) bool {
		if at.Root == p.Root && project == "p" {
			woke++
		}
		return true
	}
	t.Cleanup(func() { wakeDaemon = was })
	for _, urgent := range []bool{true, false} {
		before := woke
		args := []string{"ticket", "create", "--to", "api", "--title", "wakes", "--level", "2"}
		if urgent {
			args = append(args, "--urgent")
		}
		if got := ticketOut(t, args...); got.Urgent != urgent || woke-before != 1 {
			t.Errorf("a create, urgent %v: %+v, woke the daemon %d times", urgent, got, woke-before)
		}
	}

	note := ticketOut(t, "ticket", "note", "--to", "chief", "--title", "t", "--body", "b", "--urgent")
	if note.Type != TypeNote || note.Status != StatusOpen || !note.Urgent || note.Body != "b" || note.To != "chief" {
		t.Errorf("ticket note: %+v", note)
	}
	if _, _, err := command(t, true, "ticket", "note", "--builder", "b", "--title", "t"); err == nil || !strings.Contains(err.Error(), "--builder is renamed --to") {
		t.Errorf("ticket note --builder: %v", err)
	}
	dispute := ticketOut(t, "ticket", "create", "--type", "dispute", "--to", "architect", "--title", "d")
	task := ticketOut(t, "ticket", "create", "--to", "api", "--title", "task", "--level", "2")
	for _, id := range []string{task.ID, dispute.ID} {
		stateWas := stateOf(t, records, id)
		if _, _, err := command(t, true, "ticket", "ack", id); err == nil || !strings.Contains(err.Error(), "only notes are acked") {
			t.Errorf("ack of %s: %v", id, err)
		}
		unchanged(t, records, id, stateWas, "a refused ack")
	}

	stateWas := stateOf(t, records, task.ID)
	if _, _, err := command(t, true, "ticket", "update", task.ID); err == nil || !strings.Contains(err.Error(), "nothing to change") {
		t.Errorf("update with no flag: %v", err)
	}
	unchanged(t, records, task.ID, stateWas, "an update with no flag")
	if got := ticketOut(t, "ticket", "update", task.ID, "--urgent", "--not-urgent"); got.Urgent {
		t.Errorf("update --urgent --not-urgent: %+v", got)
	}

	store := Store{Dir: records}
	held, err := store.ReadTicket(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	held.Status, held.Version = StatusBlocked, held.Version+1
	if err := store.WriteTicket(held); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "commit", "-q", "-a", "-m", "ticket "+task.ID+": blocked by hand")
	for _, c := range []struct {
		id, status string
		reason     bool
	}{{note.ID, StatusAcked, false}, {dispute.ID, StatusRuled, true}, {task.ID, StatusDone, false}} {
		args := []string{"ticket", "close", c.id}
		if c.reason {
			args = append(args, "--reason", "dup")
		}
		got := ticketOut(t, args...)
		if got.Status != c.status || c.reason && (len(got.Comments) == 0 || got.Comments[len(got.Comments)-1].Text != "closed: dup") {
			t.Errorf("close of %s: %+v", c.id, got)
		}
	}
}

// handWritten writes tickets of the given IDs into the records at dir, each
// changed by its fn, as a person's hand writes them.
func handWritten(t *testing.T, dir string, tickets map[string]func(*Ticket)) {
	t.Helper()
	store := Store{Dir: dir}
	for id, fn := range tickets {
		tk := validTicket()
		tk.ID, tk.To, tk.Level = id, "api", 2
		fn(&tk)
		if err := store.WriteTicket(&tk); err != nil {
			t.Fatal(err)
		}
	}
}

// get, claim, update, schedule, approve, close, ack, and resolve each take a
// unique prefix of a ticket's ID, and refuse one that names several, listing
// them; list and ready print each ticket's ID beside its title.
func TestTheCommandsTakeAPrefixAndListAnIDBesideItsTitle(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	records := p.Records("p")
	handWritten(t, records, map[string]func(*Ticket){
		"tw-abc1111": func(x *Ticket) { x.Title = "one of two" },
		"tw-abc2222": func(x *Ticket) { x.Title = "two of two" },
		"tw-d000001": func(x *Ticket) { x.Title = "to claim" },
		"tw-d100001": func(x *Ticket) { x.Title, x.Status = "to schedule", StatusBacklog },
		"tw-d200001": func(x *Ticket) { x.Title, x.Status, x.Rounds = "to approve", StatusBlocked, 3 },
		"tw-d300001": func(x *Ticket) { x.Title, x.Type, x.Status, x.Level = "to ack", TypeNote, StatusOpen, 0 },
		"tw-d400001": func(x *Ticket) { x.Title = "to resolve" },
		"tw-d500001": func(x *Ticket) { x.Title = "to get, update, and close" },
	})
	store := Store{Dir: records}
	if err := store.KeepConflict("tw-d400001", mustRead(t, store.TicketPath("tw-d400001"))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args       []string
		id, status string
	}{
		{[]string{"get", "tw-d5"}, "tw-d500001", StatusReady},
		{[]string{"claim", "tw-d0"}, "tw-d000001", StatusClaimed},
		{[]string{"update", "tw-d5", "--comment", "a word"}, "tw-d500001", StatusReady},
		{[]string{"schedule", "tw-d1"}, "tw-d100001", StatusReady},
		{[]string{"approve", "tw-d2"}, "tw-d200001", StatusChangesRequested},
		{[]string{"close", "tw-d5"}, "tw-d500001", StatusDone},
		{[]string{"ack", "tw-d3"}, "tw-d300001", StatusAcked},
		{[]string{"resolve", "tw-d4", "--keep", "local"}, "tw-d400001", StatusReady},
	} {
		// schedule prints a list of the tickets it moved, the others one.
		if out, _, err := command(t, true, append([]string{"ticket"}, c.args...)...); err != nil || !strings.Contains(out, `"id": "`+c.id+`"`) || !strings.Contains(out, `"status": "`+c.status+`"`) {
			t.Errorf("%v: %v\n%s\nwant %s at %s", c.args, err, out, c.id, c.status)
		}
		args := append([]string{"ticket", c.args[0], "tw-abc"}, c.args[2:]...)
		if _, _, err := command(t, true, args...); err == nil || !strings.Contains(err.Error(), "tw-abc1111") || !strings.Contains(err.Error(), "tw-abc2222") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if store.InConflict("tw-d400001") {
		t.Error("resolve by a prefix left the conflict")
	}

	for _, args := range [][]string{{"ticket", "list"}, {"ticket", "ready", "--to", "api"}} {
		out, _, err := command(t, false, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		for id, title := range map[string]string{"tw-abc1111": "one of two", "tw-abc2222": "two of two"} {
			if !slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool { return strings.HasPrefix(l, id+" ") && strings.HasSuffix(l, "  "+title) }) {
				t.Errorf("%v does not print %s beside its title:\n%s", args, id, out)
			}
		}
	}
}

// The records repository the commands build bounds each fetch and each push
// at 90 seconds.
func TestTheCommandsRecordsRepositoryIsBoundAt90Seconds(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	svc, err := OpenService(t.Context(), &cli.Output{Stdout: &stdout, Stderr: &stderr}, "p")
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Index.Close()
	if svc.Repo == nil || svc.Repo.Timeout != 90*time.Second {
		t.Errorf("the commands' records repository: %+v", svc.Repo)
	}
}

// doctor-state reads the records as they are, pulling nothing: with origin a
// commit ahead the records' commit is where it was. It says the remote in
// each state: none, local-only records; the session's clone's commits not yet
// taken; the clone level with the machine's records; commits not yet pushed;
// up to date. It lists an invalid file with its error, and a conflict with
// the command that resolves it.
func TestDoctorStateSaysTheRemoteInEachStateAndPullsNothing(t *testing.T) {
	doctor := func(want ...string) {
		t.Helper()
		out, _, err := command(t, false, "doctor-state")
		for _, w := range want {
			if err != nil || !strings.Contains(out, w) {
				t.Errorf("doctor-state does not say %q: %v\n%s", w, err, out)
			}
		}
	}
	local := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if err := vcs.Init(t.Context(), local.Records("p")); err != nil {
		t.Fatal(err)
	}
	ticketOut(t, "ticket", "create", "--to", "api", "--title", "local", "--level", "2")
	doctor("remote     none, local-only records")

	p, remote := backlogHome(t)
	records := p.Records("p")
	filed := ticketOut(t, "ticket", "create", "--to", "api", "--title", "filed", "--level", "2")
	doctor("remote     up to date", "invalid    none", "conflicts  none")
	seed := testutil.CloneOf(t, remote)
	testutil.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "ahead at origin")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	before := head(t, records)
	commitInClone(t, records, map[string]string{"notes.md": "not pushed\n"}, "here alone")
	bad := filepath.Join(records, "tickets", "tw-baadbad.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (Store{Dir: records}).KeepConflict(filed.ID, mustRead(t, filepath.Join(records, "tickets", filed.ID+".json"))); err != nil {
		t.Fatal(err)
	}
	ahead := head(t, records)
	doctor("remote     1 commit(s) not yet pushed", "invalid    "+bad+": not JSON", filed.ID+"  (saasy ticket resolve "+filed.ID+" --keep local|remote)")
	if got := head(t, records); got != ahead || got == before {
		t.Errorf("doctor-state moved the records to %s from %s", got, ahead)
	}

	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	doctor("remote     this session's clone, level with the machine's records")
	ticketOut(t, "ticket", "create", "--to", "api", "--title", "from the session", "--level", "2")
	doctor("commit(s) of this session's clone not yet taken by the daemon")
}
