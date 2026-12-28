//go:build integration

package ticket

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// saasy records migrate rewrites every version 1 file of the records at the
// version this binary writes, SchemaVersion, in one commit, pushed, under the
// records lock, and counts each kind; run again it rewrites nothing; and it is
// refused, writing nothing, while the project is not paused, while a run goes
// on this machine, and where a file is of a version it does not know. The
// command's refusals from a session and of a held run lock are the run
// package's test of this name.
func TestRecordsMigrateRewritesEveryFileOnce(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warned []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warned)
	refresh(t, svc)
	ctx := t.Context()
	none := func() error { return nil }
	plant := func(name, from string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("testdata", "v1", from))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(svc.Store.Dir, name)
		if err := writeAtomic(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	files := []string{
		plant("tickets/ex-3f9a1c2.json", "ticket.json"),
		plant("runs/0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10.json", "run-round.json"),
		plant("runs/0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e09.json", "run-first.json"),
	}
	if err := svc.commit(ctx, "version 1's records", files...); err != nil {
		t.Fatal(err)
	}
	head := func() string { return testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD") }
	before := head()
	// Its words name the version it writes, from SchemaVersion, and say a
	// file of version 2 to the one before it is left as it is.
	if _, err := svc.Migrate(ctx, none); err == nil || !strings.Contains(err.Error(), "is not paused") || !strings.Contains(err.Error(), fmt.Sprintf("version 1 files are rewritten as version %d", SchemaVersion)) || !strings.Contains(err.Error(), fmt.Sprintf("a saasy that reads version %d", SchemaVersion)) || !strings.Contains(err.Error(), fmt.Sprintf("a file of version 2 to %d is left as it is", SchemaVersion-1)) || head() != before {
		t.Errorf("unpaused: %v", err)
	} else {
		testutil.SaysEach(t, "the refusal", err.Error(), "`saasy unpause --project p`", `saasy pause --reason "records migrate" --project p`)
	}
	pause := filepath.Join(svc.Store.Dir, PauseFile)
	if err := os.WriteFile(pause, []byte(`{"schema_version": 1, "by": "mayor", "machine": "host-a", "at": "2026-10-28T09:00:00Z", "reason": "records migrate"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.commit(ctx, "pause: records migrate", pause); err != nil {
		t.Fatal(err)
	}
	before = head()
	if _, err := svc.Migrate(ctx, func() error { return errors.New("a run of builder api goes on this machine") }); err == nil || !strings.Contains(err.Error(), "a run of builder api") || head() != before {
		t.Errorf("with a run going: %v", err)
	}
	later := filepath.Join(svc.Store.Tickets(), "ex-1234567.json")
	// The version after this binary's, 7 since the rounds by the ticket made
	// version 6 its.
	if err := os.WriteFile(later, []byte(fmt.Sprintf(`{"id": "ex-1234567", "schema_version": %d}`, SchemaVersion+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Migrate(ctx, none); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("tickets/ex-1234567.json: schema_version %d is not one this binary reads", SchemaVersion+1)) || head() != before {
		t.Errorf("with a file of version %d: %v", SchemaVersion+1, err)
	}
	for _, path := range files {
		if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `"schema_version": 1`) {
			t.Errorf("a refused migration rewrote %s", path)
		}
	}
	if err := os.Remove(later); err != nil {
		t.Fatal(err)
	}
	// A migration whose commit fails puts every file back as it was: another
	// git process holds the index, as a killed commit leaves it.
	was := map[string][]byte{}
	for _, path := range append(files, pause) {
		was[path], _ = os.ReadFile(path)
	}
	lock := filepath.Join(svc.Store.Dir, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Migrate(ctx, none); err == nil || !strings.Contains(err.Error(), "every file is as it was") || head() != before {
		t.Errorf("a migration whose commit fails: %v", err)
	}
	for path, raw := range was {
		if now, _ := os.ReadFile(path); string(now) != string(raw) {
			t.Errorf("a migration whose commit failed left %s rewritten:\n%s", path, now)
		}
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	// A version 2 file is read as version 3, nothing changed but its number,
	// the levels' and the roster's fields absent, and so on to the current
	// version, with no rewrite pass.
	two := filepath.Join(svc.Store.Tickets(), "ex-7654321.json")
	v1, _ := os.ReadFile(files[0])
	v2 := strings.NewReplacer(`"schema_version": 1`, `"schema_version": 2`, `"id": "ex-3f9a1c2"`, `"id": "ex-7654321"`, `"builder": `, `"to": `).Replace(string(v1))
	if _, err := ValidateTicketJSON([]byte(v2)); err != nil {
		t.Fatalf("the version 2 ticket planted: %v", err)
	}
	if err := writeAtomic(two, []byte(v2)); err != nil {
		t.Fatal(err)
	}
	if err := svc.commit(ctx, "a version 2 ticket", two); err != nil {
		t.Fatal(err)
	}
	before = head()
	got, err := svc.Migrate(ctx, none)
	if raw, _ := os.ReadFile(two); string(raw) != v2 {
		t.Errorf("the migration rewrote a version 2 ticket:\n%s", raw)
	}
	if err != nil || got != (Migrated{Tickets: 1, Runs: 2, Pauses: 1}) {
		t.Fatalf("the migration: %+v, %v", got, err)
	}
	if log := testutil.GitOut(t, svc.Store.Dir, "log", "--format=%s", before+"..HEAD"); log != fmt.Sprintf("records migrate: version 1 to %d (1 tickets, 2 runs, 1 pauses)", SchemaVersion) {
		t.Errorf("the migration's commits: %q", log)
	}
	if n, err := svc.Repo.Unpushed(ctx); err != nil || n != 0 {
		t.Errorf("the migration is not pushed: %d, %v", n, err)
	}
	for _, path := range append(files, pause) {
		raw, _ := os.ReadFile(path)
		if v, err := VersionOf(raw); err != nil || v != SchemaVersion {
			t.Errorf("%s after the migration: version %d, %v", path, v, err)
		}
	}
	if rec, err := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"); err != nil || rec.Attempt != AttemptRound || rec.Round != 2 || rec.SessionEnd != SessionServer {
		t.Errorf("a record as migrated: %+v, %v", rec, err)
	}

	before = head()
	if again, err := svc.Migrate(ctx, none); err != nil || again.Total() != 0 || head() != before {
		t.Errorf("run again: %+v, %v", again, err)
	}
}
