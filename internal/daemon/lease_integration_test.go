//go:build integration

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// recordsRemote is a bare remote whose main holds one commit, standing in
// for the project's records repo on GitHub.
func recordsRemote(t *testing.T) string {
	t.Helper()
	testutil.RequireGit(t)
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
	return remote
}

// machineClone is one machine's held clone of the records, guarded.
func machineClone(t *testing.T, remote, machine string) *vcs.Repo {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "records")
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r := &vcs.Repo{Dir: dir, Name: "mayor", Email: "mayor@" + machine, Timeout: 30 * time.Second, Held: true, Origin: remote}
	if err := r.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

// Two clones of one bare remote race for the lease and one wins; the loser is
// refused naming the winner; a renewal that loses stops the loser; a clean
// stop releases, and the other takes; an expired lease is taken only with
// --take.
func TestTwoClonesRaceForTheLeaseAndOneWins(t *testing.T) {
	remote := recordsRemote(t)
	ctx := context.Background()
	here, other := machineClone(t, remote, "host-a"), machineClone(t, remote, "host-b")
	cHere, cOther := newClock(), newClock()
	lHere := &Lease{Store: here, Machine: "host-a", PID: 1, Version: "t", Now: cHere.Now}
	lOther := &Lease{Store: other, Machine: "host-b", PID: 2, Version: "t", Now: cOther.Now}

	// The race: both read the ref absent; this machine's push lands first;
	// the other machine's is rejected, it reads again, and is refused naming
	// this one.
	lOther.betweenReadAndPush = func() {
		lOther.betweenReadAndPush = nil
		if err := lHere.Take(ctx, false); err != nil {
			t.Errorf("this machine's take: %v", err)
		}
	}
	re := refused(t, lOther.Take(ctx, false), "held by host-a until")
	if re.Holder == nil || re.Holder.Machine != "host-a" || re.Holder.PID != 1 || re.Expired {
		t.Errorf("the refusal: %+v", re.Holder)
	}
	st, err := ReadLeaseStatus(ctx, other, cOther.Now())
	if err != nil || !st.Held || st.Holder.Machine != "host-a" || st.Expired {
		t.Errorf("status from the other machine: %+v, %v", st, err)
	}

	// This machine renews; the other machine, past expiry on its clock, is
	// refused without --take and takes with it; this machine's next renewal
	// then loses and it stops dispatching.
	cHere.Advance(RenewEvery)
	if err := lHere.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	cOther.Advance(RenewEvery + LeaseFor)
	refused(t, lOther.Take(ctx, false), "--take")
	if err := lOther.Take(ctx, true); err != nil {
		t.Fatal(err)
	}
	if lOther.Blob().Epoch != 2 {
		t.Errorf("the other machine's epoch is %d, want 2", lOther.Blob().Epoch)
	}
	cHere.Advance(RenewEvery)
	if err := lHere.Renew(ctx); !errors.Is(err, ErrLeaseLost) || !strings.Contains(err.Error(), "host-b") {
		t.Errorf("this machine's renewal after the takeover: %v", err)
	}
	if lHere.Dispatching() || !lOther.Dispatching() {
		t.Error("after the takeover this machine dispatches, or the other machine does not")
	}
	// This machine's stop leaves the other machine's lease alone.
	if err := lHere.Release(ctx); err != nil {
		t.Error(err)
	}
	if st, _ := ReadLeaseStatus(ctx, here, cHere.Now()); !st.Held || st.Holder.Machine != "host-b" {
		t.Errorf("after this machine's release: %+v", st)
	}

	// The other machine's clean stop releases; this machine takes. A released
	// lease is gone, so the new one replaces none and starts the count again.
	if err := lOther.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadLeaseStatus(ctx, here, cHere.Now()); st.Held {
		t.Errorf("after the other machine's release: %+v", st)
	}
	lHere = &Lease{Store: here, Machine: "host-a", PID: 3, Version: "t", Now: cHere.Now}
	if err := lHere.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	if lHere.Blob().Epoch != 1 {
		t.Errorf("this machine's epoch is %d, want 1", lHere.Blob().Epoch)
	}
	// main was never touched, and the lease ref is on no branch.
	if got := testutil.GitOut(t, here.Dir, "ls-remote", "--heads", remote); strings.Count(got, "refs/heads/") != 1 {
		t.Errorf("origin's branches: %q", got)
	}
	if got := testutil.GitOut(t, here.Dir, "rev-list", "--count", "origin/main"); got != "1" {
		t.Errorf("origin/main has %s commits", got)
	}
}

// Read from a session as from a terminal, `saasy serve status` fetches the
// lease before it reads it, and where the fetch fails, as from the Architect's
// session, whose sandbox may refuse the network, it warns, naming the fetch,
// and prints the lease as this machine's records last fetched it; a clone that
// never fetched it says none is held, warned the same.
func TestServeStatusWarnsWhenItCannotFetch(t *testing.T) {
	remote := recordsRemote(t)
	ctx := t.Context()
	if err := (&Lease{Store: machineClone(t, remote, "host-a"), Machine: "host-a", PID: 7, Version: "t", Now: newClock().Now}).Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	// This machine's records, as the command opens them, and a second
	// machine's that has never read the lease.
	clone := func() config.Paths {
		p := config.Paths{Root: t.TempDir()}
		if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := vcs.Clone(ctx, remote, p.Records("town")); err != nil {
			t.Fatal(err)
		}
		return p
	}
	here, never := clone(), clone()
	proj := config.Project{RecordsRemote: remote}
	if st, err := readStatus(ctx, here, "town", proj); err != nil || st.FetchWarning != "" || st.Holder == nil || st.Holder.Machine != "host-a" {
		t.Fatalf("status with origin there: %+v, %v", st, err)
	}

	if err := os.Rename(remote, remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	// The warning's words: whether origin answered, and when the lease shown
	// was taken and last renewed.
	st, err := readStatus(ctx, here, "town", proj)
	if err != nil || !strings.HasPrefix(st.FetchWarning, "origin did not answer for the lease (") || !strings.Contains(st.FetchWarning, "so it is shown as this clone holds it: taken at ") || st.Holder == nil || st.Holder.Machine != "host-a" || st.Holder.PID != 7 {
		t.Fatalf("status with origin gone: %+v, %v", st, err)
	}
	var shown bytes.Buffer
	printStatus(&shown, cli.Palette{}, st, time.Now())
	if lines := strings.Split(shown.String(), "\n"); len(lines) != 3 || !strings.HasPrefix(lines[0], "warning: origin did not answer") || !strings.Contains(lines[1], "host-a, process 7") {
		t.Errorf("status printed:\n%s", shown.String())
	}
	if raw, err := json.Marshal(st); err != nil || !strings.Contains(string(raw), `"fetch_warning":"origin did not answer`) {
		t.Errorf("--json: %s, %v", raw, err)
	}
	if st, err := readStatus(ctx, never, "town", proj); err != nil || st.FetchWarning == "" || st.Held || !st.Unknown {
		t.Errorf("status from a clone that never fetched the lease: %+v, %v", st, err)
	}

	// The daemon's own clone, read as from the session, after a take of an
	// empty ref, which fetches nothing, and after a renewal: its lease each
	// time, as it landed.
	remote = recordsRemote(t)
	own, clk := config.Paths{Root: t.TempDir()}, newClock()
	if err := os.MkdirAll(own.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(ctx, remote, own.Records("town")); err != nil {
		t.Fatal(err)
	}
	proj = config.Project{RecordsRemote: remote}
	daemon := &Lease{Store: &vcs.Repo{Dir: own.Records("town"), Name: "mayor", Email: "mayor@host-a", Timeout: 30 * time.Second, Held: true, Origin: remote}, Machine: "host-a", PID: 8, Version: "t", Now: clk.Now}
	asFromTheSession := func(name string, until time.Time) {
		t.Helper()
		if err := os.Rename(remote, remote+"-gone"); err != nil {
			t.Fatal(err)
		}
		defer os.Rename(remote+"-gone", remote)
		if st, err := readStatus(ctx, own, "town", proj); err != nil || st.Holder == nil || st.Holder.PID != 8 || !st.Holder.ExpiresAt.Equal(until) {
			t.Errorf("the daemon's own clone %s: %+v, %v", name, st, err)
		}
	}
	if err := daemon.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	asFromTheSession("after a take of an empty ref", clk.Now().Add(LeaseFor))
	clk.Advance(RenewEvery)
	if err := daemon.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	asFromTheSession("after a renewal", clk.Now().Add(LeaseFor))
}

// The lease serve takes is the actor's commit, SAASY_ACTOR's, at
// <actor>@<machine>, its author and its committer both. serve starts with the
// session's marker empty, since any value refuses it.
func TestTheLeaseIsCommittedByTheActor(t *testing.T) {
	t.Setenv(config.EnvSession, "")
	t.Setenv("SAASY_ACTOR", "example")
	d := newDispatcher(t, []string{"b"}, 1)
	d.start()
	got := testutil.GitOut(t, d.remote, "log", "-1", "--format=%an <%ae>|%cn <%ce>", LeaseRef)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if want := "example <example@host-a>|example <example@host-a>"; got != want {
		t.Errorf("the lease's commit is by %q, want %q", got, want)
	}
}

// A records repo with no remote has one machine, and its lease is the local
// ref, taken and released the same way.
func TestALocalOnlyRecordsRepoHasALocalLease(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	r := &vcs.Repo{Dir: dir, Name: "mayor", Email: "mayor@host-a", Held: true}
	if err := r.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := newClock()
	l := &Lease{Store: r, Machine: "host-a", PID: 1, Version: "t", Now: c.Now}
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, dir, "rev-parse", LeaseRef); got == "" {
		t.Error("no local lease ref")
	}
	if st, err := ReadLeaseStatus(ctx, r, c.Now()); err != nil || !st.Held || st.Holder.Machine != "host-a" {
		t.Errorf("status: %+v, %v", st, err)
	}
	c.Advance(RenewEvery)
	if err := l.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadLeaseStatus(ctx, r, c.Now()); st.Held {
		t.Errorf("after the release: %+v", st)
	}
}
