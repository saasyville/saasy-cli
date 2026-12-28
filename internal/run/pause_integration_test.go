//go:build integration

package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// withRecords gives the project of home a records repository with a remote,
// as `saasy project add --records-remote` leaves one: a bare repository
// seeded with one commit, and this machine's clone of it, made by the
// fixtures' git, which reads no config of the machine's. It returns the
// remote.
func withRecords(t *testing.T, p config.Paths) string {
	t.Helper()
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	if err := os.MkdirAll(filepath.Join(seed, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "records")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["proj"] = config.Project{RecordsRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Project("proj"), "clone", "-q", "--", remote, p.Records("proj"))
	return remote
}

// recordWakes stands in for the wake of the daemon and returns the projects
// it was asked to wake, in order.
func recordWakes(t *testing.T) *[]string {
	t.Helper()
	var woken []string
	was := wakeDaemon
	wakeDaemon = func(_ config.Paths, project string) bool { woken = append(woken, project); return true }
	t.Cleanup(func() { wakeDaemon = was })
	return &woken
}

// `saasy pause --reason` with no builder writes pause.json at the root of the
// records, commits "pause: <reason>", and pushes, seen through another clone
// of the same remote; a second pause keeps the first and names it;
// `saasy unpause` removes it, commits "unpause", and pushes; both wake the
// daemon on this machine. The builder forms are unchanged and touch no record.
// `saasy paused` lists the project's pause before the builders'.
func TestPauseAndUnpauseWithNoBuilderWriteThePushedRecord(t *testing.T) {
	p := home(t)
	remote := withRecords(t, p)
	woken := recordWakes(t)
	other := testutil.CloneOf(t, remote)
	pull := func() {
		t.Helper()
		testutil.Git(t, other, "pull", "-q", "--ff-only", "origin", "main")
	}
	actor, machine := config.Actor(), config.Machine()

	if _, err := saasy(t, "pause"); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Errorf("a project's pause with no reason: %v", err)
	}
	before := time.Now().UTC().Add(-time.Second)
	got, err := saasy(t, "pause", "--reason", "the vendor is down")
	if err != nil || !strings.Contains(got, "paused project proj") || !strings.Contains(got, "`saasy unpause --project proj`") || !strings.Contains(got, "lifts it") {
		t.Fatalf("pause: %q, %v", got, err)
	}
	if len(*woken) != 1 || (*woken)[0] != "proj" {
		t.Errorf("the pause woke %v", *woken)
	}
	pull()
	pause, err := ticket.Store{Dir: other}.ReadPause()
	if err != nil || pause == nil || pause.By != actor || pause.Machine != machine || pause.Reason != "the vendor is down" || pause.At.Before(before) || pause.At.After(time.Now().UTC()) {
		t.Fatalf("the pause seen through another clone: %+v, %v", pause, err)
	}
	raw, err := os.ReadFile(filepath.Join(other, ticket.PauseFile))
	if err != nil || !strings.Contains(string(raw), fmt.Sprintf(`"schema_version": %d`, ticket.SchemaVersion)) || !strings.Contains(string(raw), "Z\",") {
		t.Errorf("the record as written, its time in UTC:\n%s, %v", raw, err)
	}
	if log := testutil.GitOut(t, other, "log", "-1", "--format=%s"); log != "pause: the vendor is down" {
		t.Errorf("the pause's commit: %q", log)
	}

	if _, err := saasy(t, "pause", "--reason", "another"); err == nil || !strings.Contains(err.Error(), "already paused by "+actor+"@"+machine) || !strings.Contains(err.Error(), "the vendor is down") {
		t.Errorf("a second pause: %v", err)
	}
	if len(*woken) != 1 {
		t.Errorf("a refused pause woke the daemon: %v", *woken)
	}

	// The builder forms: the machine's flag, as before, and no record.
	head := testutil.GitOut(t, p.Records("proj"), "rev-parse", "HEAD")
	if got, err := saasy(t, "pause", "api", "--reason", "working in the repo by hand"); err != nil || !strings.Contains(got, "paused builder api") {
		t.Fatalf("a builder's pause: %q, %v", got, err)
	}
	if flag, err := ReadPause(p, "proj", "api"); err != nil || flag == nil {
		t.Errorf("the builder's flag: %+v, %v", flag, err)
	}

	got, err = saasy(t, "paused")
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], "project proj") || !strings.Contains(lines[0], "paused by "+actor+"@"+machine) || !strings.HasSuffix(lines[0], ": the vendor is down") || !strings.HasPrefix(lines[1], "api") {
		t.Errorf("paused, the project's first:\n%s, %v", got, err)
	}
	got, err = saasy(t, "paused", "--json")
	var report pausedReport
	if err != nil || json.Unmarshal([]byte(got), &report) != nil || report.Project == nil || report.Project.Reason != "the vendor is down" || report.Project.Machine != machine || len(report.Builders) != 1 || report.Builders[0].Builder != "api" {
		t.Errorf("paused --json:\n%s, %v", got, err)
	}

	if got, err := saasy(t, "unpause", "api"); err != nil || !strings.Contains(got, "unpaused builder api") {
		t.Errorf("a builder's unpause: %q, %v", got, err)
	}
	if now := testutil.GitOut(t, p.Records("proj"), "rev-parse", "HEAD"); now != head {
		t.Error("a builder's pause or unpause wrote the records")
	}
	if pause, _ := (ticket.Store{Dir: p.Records("proj")}).ReadPause(); pause == nil {
		t.Error("a builder's unpause lifted the project's pause")
	}

	woken = recordWakes(t)
	got, err = saasy(t, "unpause")
	if err != nil || !strings.Contains(got, "unpaused project proj") {
		t.Fatalf("unpause: %q, %v", got, err)
	}
	if len(*woken) != 1 || (*woken)[0] != "proj" {
		t.Errorf("the unpause woke %v", *woken)
	}
	pull()
	if pause, err := (ticket.Store{Dir: other}).ReadPause(); pause != nil || err != nil {
		t.Errorf("the pause after the unpause, through another clone: %+v, %v", pause, err)
	}
	if log := testutil.GitOut(t, other, "log", "-1", "--format=%s"); log != "unpause" {
		t.Errorf("the unpause's commit: %q", log)
	}
	got, err = saasy(t, "unpause", "--json")
	if err != nil || strings.Join(strings.Fields(got), " ") != `{ "project": "proj", "was_paused": false }` {
		t.Errorf("a second unpause: %q, %v", got, err)
	}
	if len(*woken) != 1 {
		t.Errorf("an unpause of a project not paused woke the daemon: %v", *woken)
	}
}

// The project's pause and its lift are refused from the Architect's
// session, naming a terminal, and change nothing; the builder forms are not
// the project's pause and are as they were.
func TestTheProjectsPauseIsRefusedFromTheArchitectsSession(t *testing.T) {
	p := home(t)
	withRecords(t, p)
	woken := recordWakes(t)
	records := p.Records("proj")
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")

	t.Setenv(config.EnvSession, config.SessionArchitect)
	for _, args := range [][]string{{"pause", "--reason", "from the session"}, {"unpause"}} {
		_, err := saasy(t, args...)
		if err == nil || !strings.Contains(err.Error(), "refused from the Architect's session") || !strings.Contains(err.Error(), config.EnvSession) || !strings.Contains(err.Error(), "from a terminal") {
			t.Errorf("%v from the session: %v", args, err)
		}
	}
	if pause, _ := (ticket.Store{Dir: records}).ReadPause(); pause != nil {
		t.Errorf("the session paused the project: %+v", pause)
	}

	// Paused from a terminal, the session cannot lift it either.
	t.Setenv(config.EnvSession, "")
	if _, err := saasy(t, "pause", "--reason", "the Chief's"); err != nil {
		t.Fatal(err)
	}
	paused := testutil.GitOut(t, records, "rev-parse", "HEAD")
	if paused == head {
		t.Fatal("the terminal's pause made no commit")
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if _, err := saasy(t, "unpause"); err == nil || !strings.Contains(err.Error(), "refused from the Architect's session") {
		t.Errorf("an unpause from the session: %v", err)
	}
	if pause, _ := (ticket.Store{Dir: records}).ReadPause(); pause == nil || pause.Reason != "the Chief's" {
		t.Errorf("the pause after the session's unpause: %+v", pause)
	}
	if now := testutil.GitOut(t, records, "rev-parse", "HEAD"); now != paused {
		t.Error("a refused command moved the records")
	}
	if len(*woken) != 1 {
		t.Errorf("wakes: %v; want the terminal's pause alone", *woken)
	}
}

// The project's pause and its lift are refused wherever the session's marker
// is set, the Architect's value or any other, naming a terminal, with nothing
// written and the daemon not woken; with the marker empty the pause is
// written. A builder's pause and its lift look at no marker. The help of
// both says which form the marker refuses.
func TestTheProjectsPauseIsRefusedUnderAnySessionsMarker(t *testing.T) {
	p := home(t)
	withRecords(t, p)
	woken := recordWakes(t)
	records := p.Records("proj")
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")
	for _, value := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, value)
		for _, cmd := range [][]string{{"pause", "--reason", "from a session"}, {"unpause"}} {
			for project, word := range map[string]string{"": "<name>", "proj": "proj", "unregistered project": "'unregistered project'"} {
				args := cmd
				if project != "" {
					args = append(args, "--project", project)
				}
				_, err := saasy(t, args...)
				if err == nil {
					t.Fatalf("%s=%s: %v was accepted", config.EnvSession, value, args)
				}
				testutil.SaysEach(t, "the session refusal", err.Error(), "saasy "+cmd[0]+" --project "+word,
					"with no builder", "refused", config.EnvSession+" is set", "Run it", "from a terminal")
			}
		}
		if pause, _ := (ticket.Store{Dir: records}).ReadPause(); pause != nil {
			t.Errorf("%s=%s: the project was paused: %+v", config.EnvSession, value, pause)
		}
		if now := testutil.GitOut(t, records, "rev-parse", "HEAD"); now != head {
			t.Errorf("%s=%s: a refused command moved the records", config.EnvSession, value)
		}
		// A builder's form is not the project's pause, and the marker does
		// not refuse it.
		if _, err := saasy(t, "pause", "api"); err != nil {
			t.Errorf("%s=%s: a builder's pause: %v", config.EnvSession, value, err)
		}
		if _, err := saasy(t, "unpause", "api"); err != nil {
			t.Errorf("%s=%s: a builder's unpause: %v", config.EnvSession, value, err)
		}
	}
	if len(*woken) != 4 {
		t.Errorf("wakes: %v; want the builder's pause and unpause under each value alone", *woken)
	}
	t.Setenv(config.EnvSession, "")
	if _, err := saasy(t, "pause", "--reason", "the Chief's"); err != nil {
		t.Errorf("the project's pause with the marker empty: %v", err)
	}
	if pause, _ := (ticket.Store{Dir: records}).ReadPause(); pause == nil || pause.Reason != "the Chief's" {
		t.Errorf("the pause with the marker empty: %+v", pause)
	}

	out := &cli.Output{}
	for _, c := range []struct {
		name, long, act string
	}{
		{"pause", newPauseCmd(out).Long, "write"},
		{"unpause", newUnpauseCmd(out).Long, "removal"},
	} {
		help := strings.Join(strings.Fields(c.long), " ")
		for _, want := range []string{
			"names a terminal before it writes anything: with no builder, it is refused wherever " + config.EnvSession + " is set to any value but the empty one. That is the project's form alone.",
			"A builder's form looks at no " + config.EnvSession,
			"where the file system refuses the flag's " + c.act + ", the command says so, naming a terminal for the Architect's session and the folders' owner and mode for a terminal, the file system's error after it",
		} {
			if !strings.Contains(help, want) {
				t.Errorf("saasy %s's help lacks %q:\n%s", c.name, want, c.long)
			}
		}
	}
}

// flagsWords are the words a refusal of the pause flags in folder dir gives
// before the file system's error: what was refused, the command to run from a
// terminal in the Architect's session, and the folders to look at from a
// terminal.
func flagsWords(what, command, dir string) string {
	return what + ": the file system refused it. In the Architect's session the floor closes the pause flags, so run `saasy " + command + "` from a terminal; from a terminal, look at the owner and mode of " + dir + " and of the folders above it: "
}

// Where the file system refuses a builder's pause its write or its unpause
// its removal of the flag, as the floor refuses the Architect's session and
// a folder's owner or mode may at a terminal, each says so in saasy's own
// words, naming the command to run from a terminal for the session and the
// folders to look at for a terminal, the file system's error kept after the
// words; the flag is as it was, and the daemon is not woken. The refusal is
// played by the folder's mode, which root writes past.
func TestThePauseFlagsRefusedAreSaidClosedToTheSession(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a folder whatever its mode")
	}
	p := home(t)
	withRecords(t, p)
	woken := recordWakes(t)
	paused := p.Paused("proj")
	if err := os.MkdirAll(paused, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(paused, 0o755) })
	closed := func(name string, err error, what, command string) {
		t.Helper()
		words := flagsWords(what, command, paused)
		if err == nil || !errors.Is(err, fs.ErrPermission) || !strings.HasPrefix(err.Error(), words) || len(err.Error()) == len(words) {
			t.Errorf("%s: %v; want %q, then the file system's error", name, err, words)
		}
	}

	if err := os.Chmod(paused, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := saasy(t, "pause", "api", "--reason", "by hand")
	closed("a pause whose write is refused", err, "builder api's pause flag could not be written", "pause api")
	if err != nil && !strings.Contains(err.Error(), p.Pause("proj", "api")) {
		t.Errorf("the pause's refusal does not keep the file system's error: %v", err)
	}
	if err := os.Chmod(paused, 0o755); err != nil {
		t.Fatal(err)
	}
	if flag, err := ReadPause(p, "proj", "api"); flag != nil || err != nil {
		t.Errorf("the refused pause wrote the flag: %+v, %v", flag, err)
	}

	if err := SetPause(p, "proj", Pause{Builder: "api", By: "mayor", At: time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(paused, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err = saasy(t, "unpause", "api")
	closed("an unpause whose removal is refused", err, "builder api's pause flag could not be removed", "unpause api")
	if err != nil && !strings.Contains(err.Error(), "remove "+p.Pause("proj", "api")) {
		t.Errorf("the unpause's refusal does not keep the file system's error: %v", err)
	}

	if err := os.Chmod(paused, 0o755); err != nil {
		t.Fatal(err)
	}
	if flag, err := ReadPause(p, "proj", "api"); flag == nil || err != nil {
		t.Errorf("the refused unpause lifted the flag: %+v, %v", flag, err)
	}
	if len(*woken) != 0 {
		t.Errorf("a refused command woke %v", *woken)
	}
}

// Where the file system refuses saasy paused its read of the pause flags, as
// the floor refuses the Architect's session, it still shows the project's
// pause, then says in one line, in the builders' place, that their flags on
// this machine were not read, in saasy's words with the file system's error
// after them, and exits as serve status does when a part is not read; --json
// gives the same in builders_unread, with no builder listed. Its help says
// so. The refusal is played by the folder's mode, which root reads past.
func TestPausedShowsTheProjectsPauseWhereTheFlagsAreRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	p := home(t)
	withRecords(t, p)
	recordWakes(t)
	if _, err := saasy(t, "pause", "--reason", "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	if err := SetPause(p, "proj", Pause{Builder: "api", By: "mayor", At: time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	paused := p.Paused("proj")
	if err := os.Chmod(paused, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(paused, 0o755) })
	words := flagsWords("the builders' pause flags on this machine were not read", "paused", paused) + "reading the pause flag of api: lstat " + p.Pause("proj", "api") + ": "

	got, err := saasy(t, "paused")
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], "project proj") || !strings.HasSuffix(lines[0], ": the vendor is down") || !strings.HasPrefix(lines[1], "warning: "+words) || len(lines[1]) == len("warning: "+words) {
		t.Errorf("paused, the flags refused: %v\n%s\nwant the project's pause, then a line starting %q", err, got, "warning: "+words)
	}

	got, err = saasy(t, "paused", "--json")
	var report pausedReport
	if err != nil || json.Unmarshal([]byte(got), &report) != nil || report.Project == nil || report.Project.Reason != "the vendor is down" || report.Builders == nil || len(report.Builders) != 0 || !strings.HasPrefix(report.BuildersUnread, words) || len(report.BuildersUnread) == len(words) {
		t.Errorf("paused --json, the flags refused: %v\n%s", err, got)
	}

	help := strings.Join(strings.Fields(newPausedCmd(&cli.Output{}).Long), " ")
	if want := "Where the file system refuses its read of the pause flags, as the floor does in the Architect's session, it still shows the project's pause, then says in one line, in the builders' place, that their flags on this machine were not read"; !strings.Contains(help, want) {
		t.Errorf("paused's help lacks %q:\n%s", want, help)
	}
}

// An error of the pause flags that is no refusal of the file system's, here
// a file where the pause folder belongs, is passed on as it is by a
// builder's pause, its unpause, and paused, with no words of saasy's before
// it: the words are for the file system's refusal alone.
func TestAPauseFlagErrorThatIsNoRefusalIsPassedOnAsItIs(t *testing.T) {
	p := home(t)
	woken := recordWakes(t)
	paused, flag := p.Paused("proj"), p.Pause("proj", "api")
	if err := os.MkdirAll(filepath.Dir(paused), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paused, []byte("not a folder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"pause", "api", "--reason", "by hand"}, "mkdir " + paused + ": "},
		{[]string{"unpause", "api"}, "remove " + flag + ": "},
		{[]string{"paused"}, "reading the pause flag of api: lstat " + flag + ": "},
	} {
		_, err := saasy(t, c.args...)
		if err == nil || !errors.Is(err, syscall.ENOTDIR) || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%v with a file in the pause folder's place: %v; want the file system's error, starting %q", c.args, err, c.want)
		}
	}
	if len(*woken) != 0 {
		t.Errorf("a failed command woke %v", *woken)
	}
}

// pauseFrom pauses the project from another clone of remote, as another
// machine's `saasy pause --reason` leaves it: pause.json committed and pushed.
func pauseFrom(t *testing.T, remote, reason string) {
	t.Helper()
	clone := testutil.CloneOf(t, remote)
	raw, err := ticket.Encode(&ticket.ProjectPause{SchemaVersion: ticket.SchemaVersion, By: "mayor", Machine: "host-b", At: time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC), Reason: reason})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, ticket.PauseFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "add", ticket.PauseFile)
	testutil.Git(t, clone, "commit", "-q", "-m", "pause: "+reason)
	testutil.Git(t, clone, "push", "-q", "origin", "main")
}

// `saasy unpause <builder>` refuses a Builder the project's charter does not
// register, naming those it does: a flag on this machine under that name is
// left, and the daemon is not woken.
func TestUnpauseRefusesABuilderTheCharterDoesNotRegister(t *testing.T) {
	p := home(t)
	woken := recordWakes(t)
	if err := SetPause(p, "proj", Pause{Builder: "nobody", By: "mayor", At: time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if _, err := saasy(t, "unpause", "nobody"); err == nil || !strings.Contains(err.Error(), `"nobody" is not a registered builder of project proj (api)`) {
		t.Errorf("unpausing an unregistered builder: %v", err)
	}
	if flag, err := ReadPause(p, "proj", "nobody"); err != nil || flag == nil {
		t.Errorf("the refused unpause lifted the flag: %+v, %v", flag, err)
	}
	if len(*woken) != 0 {
		t.Errorf("the refused unpause woke %v", *woken)
	}
}

// `saasy pause <builder>` wakes the project's daemon on this machine, and
// `saasy unpause <builder>` wakes it where the Builder was paused, and not
// where it was not.
func TestABuildersPauseWakesTheDaemonAndItsUnpauseWhereItWasPaused(t *testing.T) {
	home(t)
	woken := recordWakes(t)
	if _, err := saasy(t, "pause", "api"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*woken, " ") != "proj" {
		t.Errorf("the builder's pause woke %v", *woken)
	}
	if _, err := saasy(t, "unpause", "api"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*woken, " ") != "proj proj" {
		t.Errorf("the builder's unpause woke %v", *woken)
	}
	if got, err := saasy(t, "unpause", "api"); err != nil || !strings.Contains(got, "was not paused") {
		t.Fatalf("a second unpause: %q, %v", got, err)
	}
	if len(*woken) != 2 {
		t.Errorf("the unpause of a builder not paused woke the daemon: %v", *woken)
	}
}

// A reason of exactly 500 characters is taken, by a Builder's pause and by
// the project's; the project's counts characters, so one of 500 characters of
// two bytes each is taken there too.
func TestAReasonOfFiveHundredCharactersIsTaken(t *testing.T) {
	p := home(t)
	withRecords(t, p)
	recordWakes(t)
	reason := strings.Repeat("x", 500)
	if _, err := saasy(t, "pause", "api", "--reason", reason); err != nil {
		t.Errorf("a builder's pause with 500 characters: %v", err)
	}
	if flag, err := ReadPause(p, "proj", "api"); err != nil || flag == nil || flag.Reason != reason {
		t.Errorf("the builder's flag: %+v, %v", flag, err)
	}
	for _, reason := range []string{reason, strings.Repeat("é", 500)} {
		if _, err := saasy(t, "pause", "--reason", reason); err != nil {
			t.Errorf("the project's pause with 500 characters of %d bytes: %v", len(reason)/500, err)
			continue
		}
		if pause, err := (ticket.Store{Dir: p.Records("proj")}).ReadPause(); err != nil || pause == nil || pause.Reason != reason {
			t.Errorf("the project's pause: %+v, %v", pause, err)
		}
		if _, err := saasy(t, "unpause"); err != nil {
			t.Fatal(err)
		}
	}
}

// The project's pause pulls first: with the project paused from another clone
// and not yet pulled here, `saasy pause --reason` is refused naming that
// pause, which stays as it was, and wakes nothing.
func TestAPauseIsRefusedForAPausePushedFromAnotherClone(t *testing.T) {
	p := home(t)
	remote := withRecords(t, p)
	woken := recordWakes(t)
	pauseFrom(t, remote, "the other machine's")
	if _, err := saasy(t, "pause", "--reason", "this machine's"); err == nil || !strings.Contains(err.Error(), "already paused by mayor@host-b") || !strings.Contains(err.Error(), "the other machine's") {
		t.Errorf("a pause over one pushed from another clone: %v", err)
	}
	if pause, err := (ticket.Store{Dir: p.Records("proj")}).ReadPause(); err != nil || pause == nil || pause.Reason != "the other machine's" {
		t.Errorf("the pause here after the refusal: %+v, %v", pause, err)
	}
	if len(*woken) != 0 {
		t.Errorf("the refused pause woke %v", *woken)
	}
}

// A pause, and an unpause, whose push fails, the records' remote away, are
// written and committed here with a warning, and the command ends well.
func TestAPauseAndAnUnpauseWhosePushFailsAreCommittedWithAWarning(t *testing.T) {
	p := home(t)
	remote := withRecords(t, p)
	recordWakes(t)
	records := p.Records("proj")
	away := remote + ".away"
	if err := os.Rename(remote, away); err != nil {
		t.Fatal(err)
	}
	got, warned, err := saasyBoth(t, "pause", "--reason", "origin is away")
	if err != nil || !strings.Contains(got, "paused project proj") || !strings.Contains(warned, "push failed, commit kept for the next sync") {
		t.Errorf("a pause whose push fails: %q, warned %q, %v", got, warned, err)
	}
	if pause, err := (ticket.Store{Dir: records}).ReadPause(); err != nil || pause == nil || pause.Reason != "origin is away" {
		t.Errorf("the pause written: %+v, %v", pause, err)
	}
	if log := testutil.GitOut(t, records, "log", "-1", "--format=%s"); log != "pause: origin is away" {
		t.Errorf("the pause's commit: %q", log)
	}
	got, warned, err = saasyBoth(t, "unpause")
	if err != nil || !strings.Contains(got, "unpaused project proj") || !strings.Contains(warned, "push failed, commit kept for the next sync") {
		t.Errorf("an unpause whose push fails: %q, warned %q, %v", got, warned, err)
	}
	if pause, err := (ticket.Store{Dir: records}).ReadPause(); err != nil || pause != nil {
		t.Errorf("the pause after the unpause: %+v, %v", pause, err)
	}
	if log := testutil.GitOut(t, records, "log", "-1", "--format=%s"); log != "unpause" {
		t.Errorf("the unpause's commit: %q", log)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records hold changes not committed:\n%s", status)
	}
	if err := os.Rename(away, remote); err != nil {
		t.Fatal(err)
	}
	if log := testutil.GitOut(t, remote, "log", "-1", "--format=%s"); log != "records" {
		t.Errorf("the remote's last commit: %q, want neither pushed", log)
	}
}

// `saasy paused` pulls first, so it shows a pause pushed from another clone
// with no pull by hand; with the project paused and no Builder paused, it
// prints the project's line, then that no builder is paused.
func TestPausedShowsAPausePushedFromAnotherClone(t *testing.T) {
	p := home(t)
	pauseFrom(t, withRecords(t, p), "the vendor is down")
	got, err := saasy(t, "paused")
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], "project proj") || !strings.Contains(lines[0], "paused by mayor@host-b") || !strings.HasSuffix(lines[0], ": the vendor is down") || lines[1] != "no builder is paused" {
		t.Errorf("paused, with the project paused from another clone:\n%s, %v", got, err)
	}
}
