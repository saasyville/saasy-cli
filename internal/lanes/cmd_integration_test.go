//go:build integration

package lanes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// command runs one command line and returns what it printed and the status saasy
// would exit with.
func command(t *testing.T, jsonOut bool, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	var out, errs bytes.Buffer
	o := &cli.Output{Stdout: &out, Stderr: &errs, JSON: jsonOut}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	ticket.RegisterCommands(root, o)
	RegisterCommands(root, o)
	root.SetArgs(args)
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		status = cli.Fail(o, err)
	}
	return out.String(), errs.String(), status
}

// lanesHome is a home whose project p has two Builders on one repository, on a
// machine with three machine Builder lanes and two CI lanes.
func lanesHome(t *testing.T) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	cfg.Daemon.MaxBuilderLanesPerMachine = 3
	cfg.Daemon.MaxCILanesPerMachine = 2
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	const remote = "git@example.invalid:org/shop.git"
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("tw")+testutil.CharterBuilder("api", remote, "go")+testutil.CharterBuilder("web", remote, "go"))
	return p
}

func filed(t *testing.T, to string) *ticket.Ticket {
	t.Helper()
	out, errs, status := command(t, true, "ticket", "create", "--to", to, "--title", "work", "--level", "2")
	var e ticket.Entry
	if status != 0 || json.Unmarshal([]byte(out), &e) != nil {
		t.Fatalf("ticket create: %d, %s%s", status, out, errs)
	}
	return e.Ticket
}

// commitPast commits a ticket to the records by hand, which no index has yet.
func commitPast(t *testing.T, p config.Paths, id, status string) {
	t.Helper()
	tk := &ticket.Ticket{SchemaVersion: ticket.SchemaVersion, ID: id, Project: "p", To: "web", Type: ticket.TypeTask, Status: status, Title: "work", Priority: ticket.PriorityNormal, Level: 2, Author: "mayor", Machine: "host-a", Version: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	tk.Normalize()
	if err := (ticket.Store{Dir: p.Records("p")}).WriteTicket(tk); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Records("p"), "add", "-A")
	testutil.Git(t, p.Records("p"), "commit", "-q", "-m", "ticket "+id+": by hand")
}

// The command brings the records here before it reads them, as `saasy ticket
// list` does, so it shows a ticket that they hold and the index does not.
func TestTheLanesCommandShowsATicketThatTheIndexHasNotSeen(t *testing.T) {
	p := lanesHome(t)
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	first := filed(t, "api")
	if out, errs, status := command(t, false, "lanes"); status != 0 || !strings.Contains(out, first.ID) {
		t.Fatalf("saasy lanes: %d\n%s%s", status, out, errs)
	}
	commitPast(t, p, "ex-7654321", ticket.StatusReady)
	if out, errs, status := command(t, false, "lanes"); status != 0 || lineWith(out, "waits", "ex-7654321") == "" {
		t.Errorf("saasy lanes past a commit to the records: %d\n%s%s", status, out, errs)
	}
}

// Through the command, from the Architect's session, to which the tickets' locks
// and the machine's lanes are closed: both forms show no closed ticket among the
// holders, say what is not looked at, and exit 0. From a terminal over the same files the closed ticket
// counts, and the machine's lanes fail the command.
func TestTheLanesCommandFailsForNothingThatIsClosedToTheArchitectsSession(t *testing.T) {
	asNoRoot(t)
	p := lanesHome(t)
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	waits := filed(t, "api")
	const closed = "ex-7654321"
	commitPast(t, p, closed, ticket.StatusDone)
	place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer place.Close()
	for _, dir := range []string{p.Locks("p"), p.Architect("p")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := vcs.CloneNoLocal(t.Context(), p.Records("p"), p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}
	modes(t, 0, p.Locks("p"), p.RunPlaces())
	t.Cleanup(func() { modes(t, 0o700, p.Locks("p"), p.RunPlaces()) })
	for _, session := range []string{"", config.SessionArchitect} {
		t.Setenv(config.EnvSession, session)
		want := 1
		if session != "" {
			want = 0
		}
		for _, jsonOut := range []bool{false, true} {
			out, errs, status := command(t, jsonOut, "lanes")
			if status != want || !strings.Contains(out, waits.ID) || strings.Contains(out, closed) != (want == 1) || strings.Contains(out, "is not looked at from the Architect's session") != (want == 0) {
				t.Errorf("%s=%q, --json %v: exit %d, want %d\n%s%s", config.EnvSession, session, jsonOut, status, want, out, errs)
			}
		}
	}
}

// Through the command, over records that hold the daemon's status note and its
// lease: from the Architect's session both forms show the closed ticket whose
// run the note has, and exit 0, as they do where the note does not read; and
// from a terminal both say with the note what they said without it.
func TestTheLanesCommandReadsTheStatusNoteFromTheArchitectsSessionAlone(t *testing.T) {
	p, must := lanesHome(t), (&world{t: t}).must
	must(vcs.Init(t.Context(), p.Records("p")))
	filed(t, "api")
	const closed = "ex-7654321"
	commitPast(t, p, closed, ticket.StatusDone)
	must(os.MkdirAll(p.Architect("p"), 0o755))
	must(vcs.CloneNoLocal(t.Context(), p.Records("p"), p.ArchitectRecords("p")))
	both := func(session string) (said [2]string) {
		t.Helper()
		t.Setenv(config.EnvSession, session)
		for i, jsonOut := range []bool{false, true} {
			out, errs, status := command(t, jsonOut, "lanes")
			if status != 0 {
				t.Fatalf("%s=%q, --json %v: exit %d\n%s%s", config.EnvSession, session, jsonOut, status, out, errs)
			}
			said[i] = out
		}
		return said
	}
	without := both("")

	repo, now := entries.Records(p, "p", config.Project{}), time.Now().UTC()
	repo.Name, repo.Email = "mayor", "mayor@host-a"
	held, err := json.Marshal(entries.Lease{SchemaVersion: entries.LeaseSchemaVersion, Machine: "host-a", PID: 7, Epoch: 1, TakenAt: now, ExpiresAt: now.Add(time.Hour)})
	must(err)
	lease, err := repo.WriteLeaseCommit(t.Context(), held)
	must(err)
	must(repo.MoveRefAtOrigin(t.Context(), entries.LeaseRef, lease, ""))
	ci, waiting := ciCounts(entries.CheckOfNobody, ciCount{waiting: 1}, ciCount{held: 1}, ciCount{}), "ex-1234567"
	ci.Jobs = []entries.CIJob{{Ticket: &waiting, Since: entries.At(now), Place: 1, Kind: entries.RunReal}}
	note := noteWith(entries.AtWork, &entries.Work{Runs: []entries.Run{noteRun(closed, "web")}, Machine: counts(1, 0, 0), CI: ci})
	note.WrittenAt = entries.At(now)
	raw, err := note.Encode()
	must(err)
	must(repo.KeepStatus(t.Context(), entries.NoteRef, raw))
	if with := both(""); with != without {
		t.Errorf("from a terminal with a note:\n%s\nwithout one:\n%s", with, without)
	}
	session := both(config.SessionArchitect)
	testutil.SaysEach(t, "from the session", session[0], closed, "its run still goes on this machine", "3 machine Builder lanes, 1 held", note.WrittenAt.Format(time.RFC3339), "2 CI lanes, 1 held, 1 waiting", "ticket "+waiting+", at place 1 of 1", "by 1 gate of other projects")
	testutil.SaysEach(t, "from the session, --json", session[1], closed, `"now": true`, `"written_at": "`+note.WrittenAt.Format(time.RFC3339), `"ticket": "`+waiting+`"`, `"waiting_of_other_projects": 0`)

	must(repo.KeepCommit(t.Context(), entries.NoteRef, lease))
	session = both(config.SessionArchitect)
	testutil.SaysEach(t, "from the session, a note that does not read", session[0], "could not be read", "is not looked at from the Architect's session")
}

// Through the command, where the project's tickets do not read: it still shows the
// repositories by their names and the machine's lanes of both kinds, and exits 1.
// With --json each list that is not known is there and null, a repository's three
// and, once they cannot be looked at either, each of the machine's.
func TestTheLanesCommandShowsTheMachineWhereTheTicketsDoNotRead(t *testing.T) {
	asNoRoot(t)
	p := lanesHome(t)
	waits := filed(t, "api")
	place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	noError(t, err)
	defer place.Close()
	lane, _ := take(t, ciTurn(p, CIRealRun, "ex-2222222"), 2)
	defer lane.Close()
	noError(t, errors.Join(os.RemoveAll(p.Tickets("p")), os.WriteFile(p.Tickets("p"), []byte("no folder"), 0o600)))
	text, errs, status := command(t, false, "lanes")
	if status != 1 || errs == "" || strings.Contains(text, waits.ID) {
		t.Errorf("saasy lanes: %d\n%s%s", status, text, errs)
	}
	testutil.SaysEach(t, "saasy lanes", text, "the project's tickets could not be read", "example.invalid/org/shop", "builders api, web", "3 machine Builder lanes, 1 held", "ticket ex-1111111", "2 CI lanes, 1 held, 0 waiting", "ticket ex-2222222")

	modes(t, 0, p.RunPlacesLock(), p.CILanesLock())
	raw, _, status := command(t, true, "lanes")
	type lists map[string]json.RawMessage
	var v struct {
		Repos   []lists `json:"builder_lanes_per_repo"`
		Machine lists   `json:"builder_lanes_per_machine"`
		CI      lists   `json:"ci_lanes_per_machine"`
	}
	noError(t, json.Unmarshal([]byte(raw), &v))
	if status != 1 || len(v.Repos) != 1 || string(v.Repos[0]["repository"]) != `"example.invalid/org/shop"` {
		t.Fatalf("--json: %d\n%s", status, raw)
	}
	for of, c := range map[string]struct {
		in   lists
		keys []string
	}{"the repository": {v.Repos[0], []string{"held", "waiting", "left_out"}}, "the machine": {v.Machine, []string{"held"}}, "the CI lanes": {v.CI, []string{"held", "waiting"}}} {
		for _, key := range c.keys {
			if list, there := c.in[key]; !there || string(list) != "null" {
				t.Errorf("--json, %s: %q is there %v, as %s, want null\n%s", of, key, there, list, raw)
			}
		}
	}
}

// Through the command, over a project's own charter and records: it says the
// same to a person and as one JSON object whose lists each have a name, changes
// no ticket, makes no folder of the machine's lanes, and exits 1 with the rest
// shown where the machine's or the repositories' cannot be looked at.
func TestTheLanesCommandShowsTheProjectAndFailsForWhatItCannotSee(t *testing.T) {
	asNoRoot(t)
	p := lanesHome(t)
	first, second := filed(t, "api"), filed(t, "web")
	version := func() int {
		t.Helper()
		got, err := ticket.Store{Dir: p.Records("p")}.ReadTicket(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Version
	}
	was := version()
	seen := func(jsonOut bool, status int) (string, string) {
		t.Helper()
		out, errs, got := command(t, jsonOut, "lanes")
		if got != status {
			t.Fatalf("saasy lanes exits %d, want %d\n%s%s", got, status, out, errs)
		}
		return out, errs
	}
	text, _ := seen(false, 0)
	testutil.SaysEach(t, "saasy lanes", text, "Builder lanes per repo\n", "Builder lanes per machine\n", "CI lanes per machine\n", "example.invalid/org/shop", "1 repo Builder lane, 0 held", first.ID, second.ID, "3 machine Builder lanes, 0 held", "2 CI lanes, 0 held, 0 waiting")
	if _, err := os.Lstat(p.RunPlaces()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command made the folder of the machine's: %v", err)
	}
	if now := version(); now != was {
		t.Errorf("the command moved a ticket from version %d to %d", was, now)
	}
	object := func(raw string) map[string]json.RawMessage {
		t.Helper()
		var v map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatalf("not one object: %v\n%s", err, raw)
		}
		return v
	}
	raw, _ := seen(true, 0)
	var repos []struct {
		Waiting []struct{ Ticket string }
	}
	if err := json.Unmarshal(object(raw)["builder_lanes_per_repo"], &repos); err != nil || len(repos) != 1 || len(repos[0].Waiting) != 2 || repos[0].Waiting[0].Ticket != first.ID {
		t.Errorf("--json: %v\n%s", err, raw)
	}

	place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer place.Close()
	modes(t, 0, p.RunPlacesLock())
	raw, errs := seen(true, 1)
	var machine struct {
		Held   []json.RawMessage
		Unread *cli.ErrorValues
	}
	if err := json.Unmarshal(object(raw)["builder_lanes_per_machine"], &machine); err != nil || machine.Held != nil || machine.Unread == nil || machine.Unread.Code != CodeRunPlaceUnreadable || !strings.Contains(raw, first.ID) || !strings.Contains(errs, string(CodeRunPlaceUnreadable)) {
		t.Errorf("the machine's out of reach, --json: %v\n%s%s", err, raw, errs)
	}
	modes(t, 0o600, p.RunPlacesLock())

	lane, _ := take(t, ciTurn(p, CIRealRun, "ex-2222222"), 2)
	defer lane.Close()
	modes(t, 0, p.CILanesLock())
	text, errs = seen(false, 1)
	testutil.SaysEach(t, "the CI lanes out of reach", text, first.ID, "3 machine Builder lanes, 1 held", "2 CI lanes\n    held      not known: ")
	testutil.SaysEach(t, "the CI lanes out of reach, the error", errs, p.CILanesLock(), "mend")
	modes(t, 0o600, p.CILanesLock())

	if err := os.Rename(p.Charter("p"), p.Charter("p")+".away"); err != nil {
		t.Fatal(err)
	}
	text, errs = seen(false, 1)
	testutil.SaysEach(t, "saasy lanes with no charter", text, "Builder lanes per repo\n", "not known: ", "3 machine Builder lanes, 1 held", "ticket ex-1111111")
	if errs == "" {
		t.Error("saasy lanes with no charter fails and says no error")
	}
}
