package daemon

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// fakeStore is a lease store in memory with the one property the real one
// has: a move lands only when the ref holds the expected value. down makes
// every call fail as a remote that does not answer would.
type fakeStore struct {
	mu    sync.Mutex
	ref   string
	blobs map[string][]byte
	down  error
	// fetchDown fails the fetch of the ref alone: the remote answered which
	// object the ref holds and then stopped answering.
	fetchDown error
	// answerLost makes the next move land and report this error, as a push
	// whose answer was lost does; once.
	answerLost error
	// moveErr fails every move with this error before anything moves, in
	// words that do not say "lost": a cut connection, or origin's refusal
	// in words this saasy does not know.
	moveErr error
	// readErr fails every read of what the ref points at with this error:
	// vcs's "not a lease commit", or the repository's own trouble.
	readErr error
	// staleReading makes every move a RefTakenError though the ref holds
	// what was expected: the client's check against a stale advertisement.
	staleReading bool
	// moves counts the moves that landed.
	moves int
	// local is the clone's own copy of the ref: what the last fetch or the
	// daemon's own landing left there. askDown fails the question to origin
	// alone, the clone still read.
	local   string
	askDown error
}

func (f *fakeStore) FetchedRef(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.local, nil
}

func (f *fakeStore) SetFetchedRef(_ context.Context, _, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.local = to
	return nil
}

func newFakeStore() *fakeStore { return &fakeStore{blobs: map[string][]byte{}} }

func (f *fakeStore) RefAtOrigin(_ context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return "", f.down
	}
	if f.askDown != nil {
		return "", f.askDown
	}
	return f.ref, nil
}

func (f *fakeStore) FetchRef(context.Context, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return f.down
	}
	if f.fetchDown == nil {
		f.local = f.ref
	}
	return f.fetchDown
}

func (f *fakeStore) WriteLeaseCommit(_ context.Context, content []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sum := sha1.Sum(content)
	id := hex.EncodeToString(sum[:])
	f.blobs[id] = content
	return id, nil
}

func (f *fakeStore) ReadLeaseCommit(_ context.Context, id string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return nil, f.down
	}
	if f.readErr != nil {
		return nil, f.readErr
	}
	raw, ok := f.blobs[id]
	if !ok {
		return nil, fmt.Errorf("no blob %s", id)
	}
	return raw, nil
}

func (f *fakeStore) MoveRefAtOrigin(_ context.Context, ref, to, expect string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return f.down
	}
	if f.moveErr != nil {
		return f.moveErr
	}
	if f.ref != expect || f.staleReading {
		return &vcs.RefTakenError{Ref: ref, Expected: expect}
	}
	f.ref = to
	f.moves++
	if f.answerLost != nil {
		err := f.answerLost
		f.answerLost = nil
		return err
	}
	return nil
}

// plant puts a lease blob at the ref, as another daemon would have.
func (f *fakeStore) plant(t *testing.T, b LeaseBlob) string {
	t.Helper()
	raw, err := b.encode()
	if err != nil {
		t.Fatal(err)
	}
	id, _ := f.WriteLeaseCommit(context.Background(), raw)
	f.mu.Lock()
	f.ref = id
	f.mu.Unlock()
	return id
}

// holder reads the blob at the ref.
func (f *fakeStore) holder(t *testing.T) *LeaseBlob {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ref == "" {
		return nil
	}
	b, err := decodeLease(f.blobs[f.ref])
	if err != nil {
		t.Fatal(err)
	}
	return &b
}

// clock is a fake clock.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *clock {
	return &clock{now: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newLease(store LeaseStore, machine string, c *clock) *Lease {
	return &Lease{Store: store, Machine: machine, PID: 4242, Version: "test", Now: c.Now}
}

func refused(t *testing.T, err error, part string) *LeaseRefusedError {
	t.Helper()
	var re *LeaseRefusedError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), part) {
		t.Fatalf("want a refusal that says %q, got: %v", part, err)
	}
	return re
}

// An absent lease is taken; another machine's, refused naming it and its
// expiry; this machine's, taken whether or not it ran out; another machine's
// that ran out, taken only with --take; something that is no lease, taken only
// with --take.
func TestTakeDecidesByHolderAndExpiry(t *testing.T) {
	ctx := context.Background()
	c := newClock()

	t.Run("absent", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		h := store.holder(t)
		if h == nil || h.Machine != "host-a" || h.Epoch != 1 || h.PID != 4242 || !h.TakenAt.Equal(c.Now()) || !h.ExpiresAt.Equal(c.Now().Add(LeaseFor)) || h.Saasy != "test" {
			t.Errorf("holder after a take of an absent lease: %+v", h)
		}
		if !l.Dispatching() || l.State() != LeaseHeld {
			t.Errorf("state after a take: %s", l.State())
		}
	})

	t.Run("another machine's, not run out", func(t *testing.T) {
		store := newFakeStore()
		if err := newLease(store, "host-a", c).Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		c2 := newClock()
		c2.Advance(LeaseFor - time.Minute)
		err := newLease(store, "host-b", c2).Take(ctx, false)
		re := refused(t, err, "held by host-a until")
		if re.Expired || re.Holder == nil || re.Holder.Machine != "host-a" {
			t.Errorf("refusal: %+v", re)
		}
		// With --take as well: the holder is still running.
		refused(t, newLease(store, "host-b", c2).Take(ctx, true), "held by host-a until")
		if store.holder(t).Machine != "host-a" {
			t.Error("the lease moved")
		}
	})

	t.Run("another machine's that ran out", func(t *testing.T) {
		store := newFakeStore()
		if err := newLease(store, "host-a", c).Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		c2 := newClock()
		c2.Advance(LeaseFor)
		re := refused(t, newLease(store, "host-b", c2).Take(ctx, false), "ran out at")
		if !re.Expired || !strings.Contains(re.Why, "--take") {
			t.Errorf("refusal: %+v", re)
		}
		if store.holder(t).Machine != "host-a" {
			t.Error("the lease moved without --take")
		}
		l := newLease(store, "host-b", c2)
		if err := l.Take(ctx, true); err != nil {
			t.Fatal(err)
		}
		if h := store.holder(t); h.Machine != "host-b" || h.Epoch != 2 {
			t.Errorf("holder after --take: %+v", h)
		}
	})

	t.Run("this machine's", func(t *testing.T) {
		for _, ranOut := range []bool{false, true} {
			store := newFakeStore()
			if err := newLease(store, "host-a", c).Take(ctx, false); err != nil {
				t.Fatal(err)
			}
			c2 := newClock()
			if ranOut {
				c2.Advance(LeaseFor + time.Hour)
			}
			l := newLease(store, "host-a", c2)
			l.PID = 99
			if err := l.Take(ctx, false); err != nil {
				t.Fatalf("ran out %v: %v", ranOut, err)
			}
			if h := store.holder(t); h.Machine != "host-a" || h.PID != 99 || h.Epoch != 2 {
				t.Errorf("ran out %v: holder after the take: %+v", ranOut, h)
			}
		}
	})

	t.Run("something that is no lease", func(t *testing.T) {
		store := newFakeStore()
		id, _ := store.WriteLeaseCommit(ctx, []byte("not json\n"))
		store.ref = id
		refused(t, newLease(store, "host-a", c).Take(ctx, false), "not a lease")
		if store.ref != id {
			t.Error("the ref moved without --take")
		}
		if err := newLease(store, "host-a", c).Take(ctx, true); err != nil {
			t.Fatal(err)
		}
		if h := store.holder(t); h == nil || h.Machine != "host-a" || h.Epoch != 1 {
			t.Errorf("holder after taking over a non-lease: %+v", h)
		}
		// A lease of another schema version is no lease either.
		store = newFakeStore()
		store.plant(t, LeaseBlob{SchemaVersion: 2, Machine: "x", PID: 1, Epoch: 1, TakenAt: c.Now(), ExpiresAt: c.Now()})
		refused(t, newLease(store, "host-a", c).Take(ctx, false), "schema_version 2")
		// Nor is a ref at something that is no lease commit (a blob left by
		// an older saasy, a commit of another shape):
		// refused without --take, taken over with it, and named by status.
		store = newFakeStore()
		id = store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "x", PID: 1, Epoch: 1, TakenAt: c.Now(), ExpiresAt: c.Now()})
		store.readErr = &vcs.NotLeaseCommitError{ID: id, Why: "it is a blob, not a commit"}
		refused(t, newLease(store, "host-a", c).Take(ctx, false), "is a blob, not a commit")
		if st, err := ReadLeaseStatus(ctx, store, c.Now()); err != nil || !st.Held || st.Holder != nil || !strings.Contains(st.Problem, "is a blob") {
			t.Errorf("status on a ref at a blob: %+v, %v", st, err)
		}
		l := newLease(store, "host-a", c)
		l.betweenReadAndPush = func() { store.readErr = nil }
		if err := l.Take(ctx, true); err != nil {
			t.Fatalf("taking over a ref at a blob: %v", err)
		}
		if h := store.holder(t); h == nil || h.Machine != "host-a" || h.Epoch != 1 {
			t.Errorf("holder after taking over a ref at a blob: %+v", h)
		}
		// The repository's own trouble with the object is not somebody's
		// lease, and --take does not take it.
		store = newFakeStore()
		store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "x", PID: 1, Epoch: 1, TakenAt: c.Now(), ExpiresAt: c.Now()})
		store.readErr = errors.New("the object read under the ID does not hash to that ID")
		if err := newLease(store, "host-a", c).Take(ctx, true); err == nil || errors.As(err, new(*LeaseRefusedError)) || !strings.Contains(err.Error(), "does not hash") {
			t.Errorf("an object that is not what its ID says, under --take: %v", err)
		}
	})

	t.Run("the remote does not answer", func(t *testing.T) {
		store := newFakeStore()
		store.down = errors.New("no route to host")
		err := newLease(store, "host-a", c).Take(ctx, false)
		if err == nil || !strings.Contains(err.Error(), "no route to host") {
			t.Errorf("want the remote's error, got: %v", err)
		}
		var re *LeaseRefusedError
		if errors.As(err, &re) {
			t.Error("a remote that does not answer is not a refusal by a holder")
		}
		// The remote said which object the ref holds and then stopped
		// answering: that is not "something that is no lease", and --take
		// does not take it over.
		store = newFakeStore()
		if err := newLease(store, "host-b", c).Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		store.fetchDown = errors.New("connection reset")
		err = newLease(store, "host-a", c).Take(ctx, true)
		if err == nil || !strings.Contains(err.Error(), "connection reset") || errors.As(err, &re) {
			t.Errorf("a fetch that fails under --take: %v", err)
		}
		if store.holder(t).Machine != "host-b" {
			t.Error("the lease was taken over on a fetch that failed")
		}
		if _, err := ReadLeaseStatus(ctx, store, c.Now()); err == nil || !strings.Contains(err.Error(), "connection reset") {
			t.Errorf("status on a fetch that fails: %v", err)
		}
	})
}

// The lease's push is the decision. Two daemons that read the lease absent
// both push; the one whose push lands holds it, and the other reads again and
// is refused naming the winner.
func TestTheTakeWhosePushLosesReadsAgain(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	loser := newLease(store, "host-b", c)
	winner := newLease(store, "host-a", c)
	loser.betweenReadAndPush = func() {
		loser.betweenReadAndPush = nil
		if err := winner.Take(ctx, false); err != nil {
			t.Errorf("the winner's take: %v", err)
		}
	}
	re := refused(t, loser.Take(ctx, false), "held by host-a until")
	if re.Holder == nil || re.Holder.Machine != "host-a" {
		t.Errorf("the refusal names %+v", re.Holder)
	}
	if h := store.holder(t); h.Machine != "host-a" || h.Epoch != 1 {
		t.Errorf("holder: %+v", h)
	}
	if store.moves != 1 {
		t.Errorf("%d moves landed, want 1", store.moves)
	}
	if loser.Dispatching() {
		t.Error("the loser dispatches")
	}

	// The same race on a lease that ran out, with --take: the loser's push
	// expected the old blob, and the winner's renewal moved it first.
	store = newFakeStore()
	old := newLease(store, "host-a", c)
	if err := old.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	later := newClock()
	later.Advance(LeaseFor + time.Minute)
	taker := newLease(store, "host-b", later)
	taker.betweenReadAndPush = func() {
		taker.betweenReadAndPush = nil
		// The holder was only slow: its clock has moved on too, and its
		// renewal writes an expiry past the taker's now.
		c.Advance(2 * time.Minute)
		if err := old.Renew(ctx); err != nil {
			t.Errorf("the holder's renewal: %v", err)
		}
	}
	// On the second reading the lease is fresh again, and refused.
	refused(t, taker.Take(ctx, true), "held by host-a until")
	if h := store.holder(t); h.Machine != "host-a" {
		t.Errorf("holder: %+v", h)
	}
}

// A take whose push fails in words that do not say "lost" asks origin. The
// ref moved under it: read again, and refused naming the holder. The take
// landed with its answer lost: taken. Origin still holds what was expected:
// the error it is.
func TestATakeThatFailsWithoutSayingLostAsksOrigin(t *testing.T) {
	ctx := context.Background()
	c := newClock()

	store := newFakeStore()
	l := newLease(store, "host-b", c)
	l.betweenReadAndPush = func() {
		l.betweenReadAndPush = nil
		store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-a", PID: 1, Epoch: 1, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
		store.moveErr = errors.New("remote: error: something this saasy does not know")
	}
	refused(t, l.Take(ctx, false), "held by host-a until")
	if l.Dispatching() {
		t.Error("the loser dispatches")
	}

	store = newFakeStore()
	l = newLease(store, "host-b", c)
	store.answerLost = errors.New("connection reset by peer")
	if err := l.Take(ctx, false); err != nil {
		t.Errorf("a take that landed with its answer lost: %v", err)
	}
	if h := store.holder(t); h == nil || h.Machine != "host-b" || !l.Dispatching() {
		t.Errorf("after the take: holder %+v, dispatching %v", h, l.Dispatching())
	}

	store = newFakeStore()
	l = newLease(store, "host-b", c)
	store.moveErr = errors.New("connection reset by peer")
	err := l.Take(ctx, false)
	var re *LeaseRefusedError
	if err == nil || errors.As(err, &re) || !strings.Contains(err.Error(), "connection reset") || store.ref != "" {
		t.Errorf("a take whose push failed and did not land: %v, ref %q", err, store.ref)
	}
}

// A take of the lease that loses every time gives up and says so.
func TestATakeThatKeepsLosingGivesUp(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	l := newLease(store, "host-b", c)
	losses := 0
	l.betweenReadAndPush = func() {
		// Between every read and push, the ref moves to a lease of this
		// very machine under a new value: each next reading says "take",
		// and each push expects the value before.
		losses++
		store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-b", PID: losses, Epoch: losses, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
	}
	err := l.Take(ctx, false)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d times in a row", takeAttempts)) {
		t.Errorf("want the take to give up after %d losses, got: %v", takeAttempts, err)
	}
	if losses != takeAttempts || store.moves != 0 || l.Dispatching() {
		t.Errorf("%d losses, %d moves landed, dispatching %v", losses, store.moves, l.Dispatching())
	}
}

// Due every RenewEvery, a renewal that lands moves the expiry out and keeps
// the epoch; one that is rejected means the lease was taken, the daemon stops
// dispatching, and Renew says so; one that gets no answer is tried again, and
// once the lease has run out with none landed nothing is dispatched until one
// does.
func TestRenewalLandsLosesOrWaits(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	l := newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	taken := l.Blob()
	if l.Due(c.Now()) || l.Due(c.Now().Add(RenewEvery-time.Second)) {
		t.Error("a renewal is due before RenewEvery has passed")
	}
	if !l.Due(c.Now().Add(RenewEvery)) {
		t.Error("a renewal is not due at RenewEvery")
	}

	// Lands.
	c.Advance(RenewEvery)
	if err := l.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if h := store.holder(t); h.Epoch != taken.Epoch || !h.TakenAt.Equal(taken.TakenAt) || !h.ExpiresAt.Equal(c.Now().Add(LeaseFor)) {
		t.Errorf("after a renewal: %+v", h)
	}
	if l.Due(c.Now()) || !l.Dispatching() {
		t.Error("after a renewal landed: due again, or not dispatching")
	}

	// No answer, lease not yet run out: still dispatching, tried again.
	c.Advance(RenewEvery)
	store.down = errors.New("no route to host")
	if err := l.Renew(ctx); err == nil || !strings.Contains(err.Error(), "no route to host") {
		t.Errorf("want the remote's error, got: %v", err)
	}
	if !l.Dispatching() || l.State() != LeaseHeld {
		t.Errorf("state with the remote down and the lease not run out: %s", l.State())
	}
	if !l.Due(c.Now()) {
		t.Error("a renewal that did not land is not due again")
	}

	// No answer, and the lease has run out: suspended.
	c.Advance(LeaseFor)
	if err := l.Renew(ctx); err == nil {
		t.Error("a renewal with the remote down landed")
	}
	if l.Dispatching() || l.State() != LeaseSuspended {
		t.Errorf("state with the remote down and the lease run out: %s", l.State())
	}
	if err := l.Renew(ctx); err == nil || l.State() != LeaseSuspended {
		t.Errorf("a second renewal with the remote down: %v, %s", err, l.State())
	}

	// The remote answers again: held again, same epoch.
	store.down = nil
	if err := l.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if !l.Dispatching() || l.State() != LeaseHeld || store.holder(t).Epoch != taken.Epoch {
		t.Errorf("after the remote came back: %s, epoch %d", l.State(), store.holder(t).Epoch)
	}

	// Taken by another while this one could not renew: the renewal is
	// rejected, the lease is lost, and the daemon is told.
	c.Advance(RenewEvery)
	other := newLease(store, "host-b", c)
	other.Now = func() time.Time { return c.Now().Add(LeaseFor) }
	if err := other.Take(ctx, true); err != nil {
		t.Fatal(err)
	}
	err := l.Renew(ctx)
	if !errors.Is(err, ErrLeaseLost) || !strings.Contains(err.Error(), "host-b") {
		t.Errorf("want ErrLeaseLost naming host-b, got: %v", err)
	}
	if l.Dispatching() || l.State() != LeaseLost {
		t.Errorf("state after a rejected renewal: %s", l.State())
	}
	if err := l.Renew(ctx); !errors.Is(err, ErrLeaseLost) {
		t.Errorf("a renewal after the lease was lost: %v", err)
	}
	// Releasing a lost lease leaves the new holder's alone.
	if err := l.Release(ctx); err != nil {
		t.Error(err)
	}
	if h := store.holder(t); h == nil || h.Machine != "host-b" {
		t.Errorf("the lost daemon's release moved the lease: %+v", h)
	}
}

// A push of the lease that did not report success is settled by what origin
// holds. The renewal's answer lost after it landed: adopted, held, and
// released by the new ID. A plain error while the ref holds another's: lost,
// not "no answer". A client-side loss while origin still holds this daemon's
// blob (a stale reading): not a loss.
func TestAFailedPushIsSettledByWhatOriginHolds(t *testing.T) {
	ctx := context.Background()
	c := newClock()

	t.Run("the renewal landed and its answer was lost", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		c.Advance(RenewEvery)
		store.answerLost = errors.New("connection reset by peer")
		if err := l.Renew(ctx); err != nil {
			t.Fatalf("a renewal whose answer was lost: %v", err)
		}
		if h := store.holder(t); !l.Dispatching() || l.State() != LeaseHeld || !h.ExpiresAt.Equal(c.Now().Add(LeaseFor)) {
			t.Errorf("after adopting: %s, holder %+v", l.State(), h)
		}
		// Released by the adopted ID.
		if err := l.Release(ctx); err != nil {
			t.Fatal(err)
		}
		if store.ref != "" {
			t.Errorf("after the release the ref holds %s", store.ref)
		}
	})

	t.Run("the release landed and its answer was lost", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		store.answerLost = errors.New("connection reset by peer")
		if err := l.Release(ctx); err != nil {
			t.Fatalf("a release whose answer was lost: %v", err)
		}
		if store.ref != "" || l.State() != LeaseNone {
			t.Errorf("after the release: ref %q, state %s", store.ref, l.State())
		}
	})

	t.Run("the renewal landed, its answer was lost, and origin was unreachable until a later tick", func(t *testing.T) {
		// The adopted blob is an earlier push's, so the daemon renews once
		// more from it instead of counting that push as made now.
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		c.Advance(RenewEvery)
		store.answerLost = errors.New("connection reset by peer")
		store.fetchDown = errors.New("no route to host")
		if err := l.Renew(ctx); err == nil || l.State() != LeaseHeld {
			t.Fatalf("a renewal that landed with origin then unreachable: %v, %s", err, l.State())
		}
		landedAt := c.Now()
		c.Advance(RenewEvery)
		store.fetchDown = nil
		if err := l.Renew(ctx); err != nil {
			t.Fatalf("the next renewal, which adopts and renews again: %v", err)
		}
		if h := store.holder(t); !h.ExpiresAt.Equal(c.Now().Add(LeaseFor)) || l.Due(c.Now()) || !l.Dispatching() {
			t.Errorf("after adopting and renewing: expires %s (landed at %s), due %v, dispatching %v", h.ExpiresAt, landedAt, l.Due(c.Now()), l.Dispatching())
		}
		// The same with the second push failing too: the adopted blob's
		// expiry is what counts, and the renewal is due again at once.
		c.Advance(RenewEvery)
		store.answerLost = errors.New("connection reset by peer")
		store.fetchDown = errors.New("no route to host")
		_ = l.Renew(ctx)
		adopted := c.Now()
		c.Advance(RenewEvery)
		store.fetchDown = nil
		store.moveErr = errors.New("connection reset by peer")
		if err := l.Renew(ctx); err == nil || l.State() != LeaseHeld {
			t.Fatalf("adopting with the renewal after it failing: %v, %s", err, l.State())
		}
		if h := store.holder(t); !h.ExpiresAt.Equal(adopted.Add(LeaseFor)) || !l.Due(c.Now()) || !l.Dispatching() {
			t.Errorf("after adopting without the renewal: expires %s, want %s; due %v; dispatching %v", h.ExpiresAt, adopted.Add(LeaseFor), l.Due(c.Now()), l.Dispatching())
		}
	})

	t.Run("a plain error while another holds the lease", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		// Another's lease lands, and this daemon's push fails with an error
		// that does not say "lost" (a loss at origin's own update, worded as
		// the remote words it, or a cut connection after the ref moved).
		other := store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-b", PID: 1, Epoch: 2, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
		store.moveErr = errors.New("remote: error: something this saasy does not know")
		c.Advance(RenewEvery)
		err := l.Renew(ctx)
		if !errors.Is(err, ErrLeaseLost) || !strings.Contains(err.Error(), "host-b") {
			t.Errorf("want lost naming host-b, got: %v", err)
		}
		if l.Dispatching() || store.ref != other {
			t.Errorf("after the loss: dispatching %v, ref moved %v", l.Dispatching(), store.ref != other)
		}
		if err := l.Release(ctx); err != nil || store.ref != other {
			t.Errorf("the release after a loss: %v, ref moved %v", err, store.ref != other)
		}
	})

	t.Run("a loss the client saw against a stale reading", func(t *testing.T) {
		// Origin still holds this daemon's blob: no loss, tried again next
		// tick, and the next one lands.
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		c.Advance(RenewEvery)
		store.staleReading = true
		err := l.Renew(ctx)
		if err == nil || errors.Is(err, ErrLeaseLost) || !strings.Contains(err.Error(), "stale reading") || l.State() != LeaseHeld {
			t.Errorf("a stale reading: %v, %s", err, l.State())
		}
		if !l.Due(c.Now()) {
			t.Error("not due again after a push that did not land")
		}
		store.staleReading = false
		if err := l.Renew(ctx); err != nil || !l.Dispatching() {
			t.Errorf("the next renewal: %v, dispatching %v", err, l.Dispatching())
		}
	})

	t.Run("the lease is gone", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		store.mu.Lock()
		store.ref = ""
		store.mu.Unlock()
		c.Advance(RenewEvery)
		if err := l.Renew(ctx); !errors.Is(err, ErrLeaseLost) {
			t.Errorf("a renewal with the ref gone: %v", err)
		}
	})

	t.Run("origin cannot be asked after a loss the client saw", func(t *testing.T) {
		store := newFakeStore()
		l := newLease(store, "host-a", c)
		if err := l.Take(ctx, false); err != nil {
			t.Fatal(err)
		}
		store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-b", PID: 1, Epoch: 2, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
		// The move sees the ref moved (a loss), and every read after fails.
		store.fetchDown = errors.New("no route to host")
		c.Advance(RenewEvery)
		if err := l.Renew(ctx); !errors.Is(err, ErrLeaseLost) {
			t.Errorf("a loss the client saw, origin unreachable after: %v", err)
		}
	})
}

// Past the lease's expiry nothing is dispatched, whether or not a renewal
// has been tried since.
func TestDispatchingStopsAtTheExpiryOnTheClock(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	l := newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	c.Advance(LeaseFor - time.Second)
	if !l.Dispatching() {
		t.Error("not dispatching a second before the expiry")
	}
	c.Advance(time.Second)
	if l.Dispatching() || l.State() != LeaseHeld {
		t.Errorf("at the expiry, with no renewal tried: dispatching %v, state %s", l.Dispatching(), l.State())
	}
	if err := l.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if !l.Dispatching() {
		t.Error("not dispatching after a renewal landed")
	}
}

// A machine's name is compared as a blob carries it, so a name with a
// character that does not print is still this machine's.
func TestThisMachineIsKnownWhateverItsNameHolds(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	name := "host-a\x00" + strings.Repeat("x", 100)
	l := newLease(store, name, c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	again := newLease(store, name, c)
	again.PID = 7
	if err := again.Take(ctx, false); err != nil {
		t.Errorf("this machine's own lease, under a name that is cleaned: %v", err)
	}
	if h := store.holder(t); h.PID != 7 || h.Epoch != 2 || len(h.Machine) != 80 {
		t.Errorf("holder: %+v", h)
	}
}

// A clean stop deletes the lease's ref, expecting the daemon's own blob; a ref
// that holds another's is left as it is.
func TestReleaseDeletesOnlyItsOwn(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	l := newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if store.ref != "" {
		t.Errorf("after a release the ref holds %s", store.ref)
	}
	if l.Dispatching() || l.State() != LeaseNone {
		t.Errorf("after a release: %s", l.State())
	}
	// Before any take, nothing is held either.
	if fresh := newLease(store, "host-a", c); fresh.Dispatching() || fresh.State() != LeaseNone || fresh.Renew(ctx) == nil {
		t.Error("a lease that was never taken is held, or renews")
	}
	// A second release does nothing.
	if err := l.Release(ctx); err != nil {
		t.Error(err)
	}

	// Another's lease in place of this daemon's: left alone.
	l = newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	id := store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-b", PID: 1, Epoch: 9, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
	if err := l.Release(ctx); err != nil {
		t.Error(err)
	}
	if store.ref != id {
		t.Errorf("the release moved another's lease: ref is %q", store.ref)
	}
}

// `saasy serve status` reads the lease: free, held, run out, or unreadable.
func TestStatusReadsTheLease(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newClock()
	st, err := ReadLeaseStatus(ctx, store, c.Now())
	if err != nil || st.Held {
		t.Errorf("status of an absent lease: %+v, %v", st, err)
	}
	l := newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	st, err = ReadLeaseStatus(ctx, store, c.Now().Add(time.Minute))
	if err != nil || !st.Held || st.Expired || st.Holder == nil || st.Holder.Machine != "host-a" {
		t.Errorf("status of a held lease: %+v, %v", st, err)
	}
	st, _ = ReadLeaseStatus(ctx, store, c.Now().Add(LeaseFor))
	if !st.Held || !st.Expired {
		t.Errorf("status of a lease that ran out: %+v", st)
	}
	id, _ := store.WriteLeaseCommit(ctx, []byte("{}"))
	store.ref = id
	st, err = ReadLeaseStatus(ctx, store, c.Now())
	if err != nil || !st.Held || st.Holder != nil || st.Problem == "" {
		t.Errorf("status of a ref that is no lease: %+v, %v", st, err)
	}
	// The JSON form carries the holder.
	raw, _ := json.Marshal(LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a"}})
	if !strings.Contains(string(raw), `"machine":"host-a"`) {
		t.Errorf("status JSON: %s", raw)
	}
}

// The daemon sets its clone's lease ref to every lease it lands and deletes it
// at its release; where origin answers and the fetch fails, the status reads
// origin's commit from the clone, says origin answered, and says when the
// lease was taken and last renewed; where origin does not answer it reads the
// clone's ref, and a clone with none says unknown; what it prints writes out
// git's text and a holder's field that shows as nothing.
func TestServeStatusShowsThisMachinesLeaseFromItsClone(t *testing.T) {
	ctx := t.Context()
	store, c := newFakeStore(), newClock()
	l := newLease(store, "host-a\xe3\x85\xa4\xef\xb8\x8f", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	if store.local != store.ref {
		t.Fatalf("the take left the clone's ref at %q, origin at %q", store.local, store.ref)
	}
	shown := func(st LeaseStatus) string {
		var b bytes.Buffer
		printStatus(&b, cli.Palette{}, st, c.Now())
		return b.String()
	}
	// Origin answers, the fetch fails, and the clone's own ref is gone:
	// origin's commit, which this machine wrote, is read from the clone.
	store.fetchDown, store.local = errors.New("refused\x1b[2J\nforged: line"), ""
	st, err := ReadLeaseStatusAsFetched(ctx, store, c.Now())
	taken := c.Now().UTC().Format(time.RFC3339)
	if err != nil || !st.Held || st.Holder == nil || st.Holder.PID != 4242 || !strings.HasPrefix(st.FetchWarning, "origin answered for the lease, and it could not be fetched") || !strings.HasSuffix(st.FetchWarning, "taken at "+taken+", last renewed at "+taken) {
		t.Fatalf("origin answered, the fetch failed: %+v, %v", st, err)
	}
	if out := shown(st); strings.ContainsAny(out, "\x1b\xe3\x85\xa4\xef\xb8\x8f") || !strings.Contains(out, "host-a,") || strings.Count(out, "\n") != 2 || !strings.Contains(out, `refused\u{001b}[2J\u{000a}forged: line`) {
		t.Errorf("status printed:\n%q", out)
	}
	// A renewal sets the clone's ref; origin silent, the ref is read.
	store.fetchDown = nil
	c.Advance(RenewEvery)
	if err := l.Renew(ctx); err != nil || store.local != store.ref {
		t.Fatalf("a renewal: %v, the clone's ref %q, origin's %q", err, store.local, store.ref)
	}
	store.askDown = errors.New("no route")
	st, err = ReadLeaseStatusAsFetched(ctx, store, c.Now())
	if renewed := c.Now().UTC().Format(time.RFC3339); err != nil || !st.Held || !strings.HasPrefix(st.FetchWarning, "origin did not answer for the lease (no route)") || !strings.HasSuffix(st.FetchWarning, "last renewed at "+renewed) {
		t.Errorf("origin silent, after a renewal: %+v, %v", st, err)
	}
	// Released, the ref is gone: unknown, not free.
	store.askDown = nil
	if err := l.Release(ctx); err != nil || store.local != "" {
		t.Fatalf("a release: %v, the clone's ref %q", err, store.local)
	}
	store.askDown = errors.New("no route")
	st, err = ReadLeaseStatusAsFetched(ctx, store, c.Now())
	if out := shown(st); err != nil || !st.Unknown || st.Held || !strings.Contains(out, "unknown this clone holds no lease") || strings.Contains(out, "free") {
		t.Errorf("a clone with no lease ref: %+v, %v\n%s", st, err, out)
	}
}

// serve status says the lease's times as it says a refused login's, in RFC
// 3339 and UTC, whatever zone the holder's clock wrote them in: since when
// it is held and until when, or since when an expired one was held.
func TestServeStatusSaysTheLeasesTimesInUTC(t *testing.T) {
	east := time.FixedZone("east", 5*3600+30*60)
	taken := time.Date(2026, 11, 14, 9, 30, 0, 0, east)
	holder := &LeaseBlob{Machine: "host-a", PID: 7, Epoch: 3, TakenAt: taken, ExpiresAt: taken.Add(LeaseFor), Saasy: "v1"}
	var out bytes.Buffer
	printStatus(&out, cli.Palette{}, LeaseStatus{Held: true, Holder: holder}, taken)
	if want := "held host-a, process 7, since 2026-11-14T04:00:00Z, until " + taken.Add(LeaseFor).UTC().Format(time.RFC3339) + " (epoch 3"; !strings.Contains(out.String(), want) {
		t.Errorf("a held lease: %q, want %q", out.String(), want)
	}
	out.Reset()
	printStatus(&out, cli.Palette{}, LeaseStatus{Held: true, Expired: true, Holder: holder}, taken.Add(LeaseFor+time.Hour))
	if want := "expired host-a, process 7, since 2026-11-14T04:00:00Z, ran out 1h0m0s ago"; !strings.Contains(out.String(), want) {
		t.Errorf("an expired lease: %q, want %q", out.String(), want)
	}
}

// What is read back of a lease blob is held to the shape written.
func TestLeaseBlobRoundTrip(t *testing.T) {
	c := newClock()
	b := LeaseBlob{SchemaVersion: 1, Machine: "host-a", PID: 7, Epoch: 3, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor), Saasy: "v1\x00\x1b[31m"}
	raw, err := b.encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeLease(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine != "host-a" || got.PID != 7 || got.Epoch != 3 || !got.TakenAt.Equal(b.TakenAt) || got.Saasy != "v1[31m" {
		t.Errorf("decoded: %+v", got)
	}
	for name, raw := range map[string]string{
		"not json":      "nope",
		"unknown field": `{"schema_version":1,"machine":"m","pid":1,"epoch":1,"taken_at":"2026-10-07T12:00:00Z","expires_at":"2026-10-07T12:30:00Z","extra":1}`,
		"no machine":    `{"schema_version":1,"pid":1,"epoch":1,"taken_at":"2026-10-07T12:00:00Z","expires_at":"2026-10-07T12:30:00Z"}`,
		"no times":      `{"schema_version":1,"machine":"m","pid":1,"epoch":1}`,
		"zero epoch":    `{"schema_version":1,"machine":"m","pid":1,"epoch":0,"taken_at":"2026-10-07T12:00:00Z","expires_at":"2026-10-07T12:30:00Z"}`,
	} {
		if _, err := decodeLease([]byte(raw)); err == nil {
			t.Errorf("%s was read as a lease", name)
		}
	}
}

// A lease is encoded as one line of JSON, ending in a line feed.
func TestALeaseIsEncodedAsOneLineOfJSON(t *testing.T) {
	c := newClock()
	raw, err := LeaseBlob{SchemaVersion: 1, Machine: "host-a", PID: 7, Epoch: 3, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor), Saasy: "v1"}.encode()
	if err != nil || !bytes.HasSuffix(raw, []byte("\n")) || bytes.Count(raw, []byte("\n")) != 1 || !json.Valid(raw) {
		t.Errorf("the lease's encoding: %q, %v", raw, err)
	}
}

// A take that loses its push twice and then wins holds the lease; one that
// loses three times in a row is refused, and says three.
func TestATakeGivesUpAtItsThirdLossInARow(t *testing.T) {
	c := newClock()
	for _, losses := range []int{2, 3} {
		store := newFakeStore()
		l := newLease(store, "host-b", c)
		lost := 0
		l.betweenReadAndPush = func() {
			// Another daemon of this machine's name moves the ref first.
			if lost < losses {
				lost++
				store.plant(t, LeaseBlob{SchemaVersion: 1, Machine: "host-b", PID: 100 + lost, Epoch: lost, TakenAt: c.Now(), ExpiresAt: c.Now().Add(LeaseFor)})
			}
		}
		err := l.Take(t.Context(), false)
		switch losses {
		case 2:
			if h := store.holder(t); err != nil || !l.Dispatching() || h == nil || h.PID != 4242 || store.moves != 1 {
				t.Errorf("a take that lost twice and then won: %v, holder %+v, %d moves", err, h, store.moves)
			}
		case 3:
			refused(t, err, "another daemon moved the lease first, 3 times in a row")
			if lost != 3 || store.moves != 0 || l.Dispatching() {
				t.Errorf("a take that lost three times: %d losses, %d moves, dispatching %v", lost, store.moves, l.Dispatching())
			}
		}
	}
}

// A renewal is not due ten minutes less a second after the last, and is due at
// ten minutes; one that lands runs the lease to thirty minutes after it, and
// the next is due ten minutes after it.
func TestARenewalIsDueEveryTenMinutesAndRunsTheLeaseThirty(t *testing.T) {
	store, c := newFakeStore(), newClock()
	l := newLease(store, "host-a", c)
	if err := l.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		last := c.Now()
		if l.Due(last.Add(10*time.Minute - time.Second)) {
			t.Errorf("a renewal is due ten minutes less a second after the last (%d)", i)
		}
		if !l.Due(last.Add(10 * time.Minute)) {
			t.Errorf("a renewal is not due ten minutes after the last (%d)", i)
		}
		c.Advance(10 * time.Minute)
		if err := l.Renew(t.Context()); err != nil {
			t.Fatal(err)
		}
		if h := store.holder(t); !h.ExpiresAt.Equal(c.Now().Add(30 * time.Minute)) {
			t.Errorf("a renewal at %s runs the lease to %s, want thirty minutes after it", c.Now(), h.ExpiresAt)
		}
	}
}

// While no renewal gets an answer, each of the daemon's ticks warns once that
// its renewal did not land and is tried again at the next tick, before the
// lease runs out and after the one line saying nothing is dispatched, which is
// the warning of the tick it runs out at.
func TestARenewalWithNoAnswerIsWarnedAtEachTick(t *testing.T) {
	ctx := t.Context()
	p, svc := recordsWithoutGit(t)
	// A machine's config, so that the poll has a hosts table to go by and
	// warns of none.
	if _, err := config.Init(p.Root); err != nil {
		t.Fatal(err)
	}
	s, c, logged := daemonOver(t, p, svc)
	store := newFakeStore()
	s.lease = newLease(store, "host-a", c)
	s.lease.Log = s.log
	if err := s.lease.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	end := s.lease.Blob().ExpiresAt
	store.down = errors.New("no route to host")
	// One of the daemon's own ticks, and what it said.
	tick := func() string {
		t.Helper()
		from := len(logged.String())
		if err := s.tick(ctx); err != nil {
			t.Fatal(err)
		}
		return logged.String()[from:]
	}
	const notLanded, nothing = "a renewal did not land; trying again next tick", "the lease ran out with no renewal landed; dispatching nothing until one lands"
	ticks := 0
	for c.Advance(RenewEvery); c.Now().Before(end); c.Advance(Tick) {
		ticks++
		if said := tick(); strings.Count(said, "level=WARN") != 1 || !strings.Contains(said, notLanded) {
			t.Errorf("a tick at %s, before the lease ran out, said:\n%s", c.Now(), said)
		}
	}
	if ticks < 2 {
		t.Fatalf("%d ticks before the lease ran out", ticks)
	}
	if said := tick(); strings.Count(said, "level=WARN") != 1 || !strings.Contains(said, nothing) {
		t.Errorf("the tick the lease ran out at said:\n%s", said)
	}
	for range 3 {
		c.Advance(Tick)
		if said := tick(); strings.Count(said, "level=WARN") != 1 || !strings.Contains(said, notLanded) {
			t.Errorf("a tick at %s, after the lease ran out, said:\n%s", c.Now(), said)
		}
	}
}

// deleteWatch is a lease store in memory that keeps what each delete of the
// ref expected, and the deadline of the context it was asked under; a move
// asked under a context that is done fails with the context's error.
type deleteWatch struct {
	*fakeStore
	expected  []string
	deadlines []time.Time
}

func (w *deleteWatch) MoveRefAtOrigin(ctx context.Context, ref, to, expect string) error {
	if to == "" {
		deadline, _ := ctx.Deadline()
		w.expected, w.deadlines = append(w.expected, expect), append(w.deadlines, deadline)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return w.fakeStore.MoveRefAtOrigin(ctx, ref, to, expect)
}

// The release adopts this daemon's own lease where origin holds it under an ID
// whose answer was lost, a renewal's that landed while its settle got no answer
// either: the delete that expected the ID the daemon knew is refused, and the
// one try again, expecting the ID origin holds, deletes it.
func TestTheReleaseAdoptsItsOwnLeaseUnderAnIDWhoseAnswerWasLost(t *testing.T) {
	ctx := t.Context()
	c := newClock()
	store := &deleteWatch{fakeStore: newFakeStore()}
	l := newLease(store, "host-a", c)
	if err := l.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	known := store.ref
	c.Advance(RenewEvery)
	store.answerLost = errors.New("connection reset by peer")
	store.fetchDown = errors.New("no route to host")
	if err := l.Renew(ctx); err == nil || l.State() != LeaseHeld {
		t.Fatalf("a renewal that landed with its settle unanswered: %v, %s", err, l.State())
	}
	landed := store.ref
	if landed == known || l.id != known {
		t.Fatalf("the renewal left origin at %s and the daemon knowing %s, from %s", landed, l.id, known)
	}
	store.fetchDown = nil
	if err := l.Release(ctx); err != nil {
		t.Fatalf("the release: %v", err)
	}
	if store.ref != "" || l.State() != LeaseNone {
		t.Errorf("after the release: ref %q, state %s", store.ref, l.State())
	}
	if want := []string{known, landed}; !slices.Equal(store.expected, want) {
		t.Errorf("the deletes expected %v, want the ID known then the ID landed, %v", store.expected, want)
	}
}

// The default tick, the one a daemon that is handed no ticks makes its ticker
// of, is a minute, as serve's help says.
func TestTheDefaultTickIsAMinuteAsServesHelpSays(t *testing.T) {
	if Tick != 60*time.Second {
		t.Errorf("the tick is %s, want a minute", Tick)
	}
	if help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " "); !strings.Contains(help, "Every minute, and at once when a saasy ticket command") {
		t.Errorf("serve's help does not say a tick comes every minute:\n%s", help)
	}
}
