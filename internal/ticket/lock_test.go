package ticket

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Writers of one records repo take turns: a run, its broker, and a command in
// another terminal each read a ticket, change it, and write it, and none
// writes over another's change.
func TestWritesToTheRecordsTakeTurns(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	created := mustCreate(t, svc, Ticket{Title: "shared"})

	// Each writer is a service of its own, as each process has: they share
	// the records folder and the index, nothing else.
	const writers = 12
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := *svc
			own.Actor = fmt.Sprintf("writer-%d", i)
			own.Now = func() time.Time { return time.Now() }
			if _, err := own.Comment(t.Context(), created.ID, fmt.Sprintf("comment %d", i)); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a writer failed: %v", err)
	}
	final, err := svc.Store.ReadTicket(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Comments) != writers || final.Version != created.Version+writers {
		t.Errorf("%d comments and version %d after %d writers; a change was written over", len(final.Comments), final.Version, writers)
	}
}

// A write that cannot have the records within its wait says who holds them
// and writes nothing; a cancelled one stops waiting.
func TestAWriteDoesNotWaitForeverForTheRecords(t *testing.T) {
	svc := newTestService(t, "p")
	created := mustCreate(t, svc, Ticket{Title: "held"})
	release, err := svc.lock(t.Context())
	if err != nil {
		t.Fatalf("lock: %v", err)
	}
	old := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = old })

	if _, err := svc.Comment(t.Context(), created.ID, "blocked"); err == nil || !strings.Contains(err.Error(), "held by another saasy process") {
		t.Errorf("a write while the records are held: %v", err)
	}
	if got, _ := svc.Store.ReadTicket(created.ID); len(got.Comments) != 0 {
		t.Error("a write that did not get the records must write nothing")
	}
	release()
	if _, err := svc.Comment(t.Context(), created.ID, "free again"); err != nil {
		t.Errorf("a write after the records were freed: %v", err)
	}
}

// The records lock is beside the records folder a service writes, never in
// it: the machine's at config.Paths.RecordsLock, and the Architect's session's
// beside its records clone, in the Architect's folder.
func TestTheArchitectsRecordsLockIsBesideItsRecordsClone(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	for dir, want := range map[string]string{
		p.Records("town"):          p.RecordsLock("town"),
		p.ArchitectRecords("town"): filepath.Join(p.Architect("town"), "records.lock"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		svc := &Service{Project: "town", Store: Store{Dir: dir}}
		release, err := svc.lock(t.Context())
		if err != nil {
			t.Fatalf("lock of %s: %v", dir, err)
		}
		release()
		if info, err := os.Lstat(want); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the lock of %s is not at %s: %v", dir, want, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("the lock of %s left %v in the folder (%v)", dir, entries, err)
		}
	}
}

// The records lock is waited for 2 minutes, looked at every 50 ms, a file
// <records>.lock of mode 0600; a link at its place refuses the write, which
// writes nothing, and leaves what the link leads to as it was; and
// doctor-state's rebuild takes no lock, and runs while another holds it.
func TestTheRecordsLockIsAPlainFileBesideTheRecordsWaitedForTwoMinutes(t *testing.T) {
	t.Parallel()
	if lockWait != 2*time.Minute || lockPoll != 50*time.Millisecond {
		t.Errorf("the lock is waited for %s, looked at every %s", lockWait, lockPoll)
	}
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "held"})
	info, err := os.Lstat(svc.Store.Dir + ".lock")
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("the lock file: %v, %v", info, err)
	}
	release, err := svc.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	rep, err := svc.Doctor(t.Context())
	release()
	if err != nil || rep.Tickets != 1 {
		t.Errorf("doctor-state while the lock is held: %+v, %v", rep, err)
	}

	linked := newTestService(t, "p")
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("not a lock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, linked.Store.Dir+".lock"); err != nil {
		t.Fatal(err)
	}
	rows := indexRows(t, linked)
	if _, err := linked.Create(t.Context(), Ticket{To: "b", Title: tk.Title}); err == nil || !strings.Contains(err.Error(), "opening the records lock") {
		t.Errorf("a write with a link at the lock's place: %v", err)
	}
	if got := mustRead(t, target); string(got) != "not a lock\n" {
		t.Errorf("the link's target: %q", got)
	}
	if info, err := os.Lstat(target); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the link's target's mode: %v, %v", info, err)
	}
	if entries, err := os.ReadDir(linked.Store.Tickets()); err != nil || len(entries) != 0 {
		t.Errorf("the refused write wrote %v (%v)", entries, err)
	}
	if got := indexRows(t, linked); got != rows {
		t.Errorf("the refused write wrote the index's rows: %s", got)
	}
}
