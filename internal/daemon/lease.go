package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The daemon lease: one per project, at the records remote, the ref
// LeaseRef pointing at a blob that says which machine serves the project
// and until when. Taking, renewing, and releasing it are each a push that
// expects the ref's last-seen value, so of two daemons that decide on the
// same reading one wins and the other is told.

// LeaseRef is the ref the lease lives under, off every branch.
const LeaseRef = "refs/saasy/lease"

// LeaseSchemaVersion is the shape of the blob this binary writes and reads.
const LeaseSchemaVersion = 1

// The three times of the lease, constants until a need shows: how often the
// daemon looks (Tick), how often it renews (RenewEvery), and how long a
// lease it writes (LeaseFor).
const (
	Tick       = time.Minute
	RenewEvery = 10 * time.Minute
	LeaseFor   = 30 * time.Minute
)

// takeAttempts bounds how many times a take reads the ref again after its
// push lost: each loss means another daemon is at the same moment, and
// after a few the Chief should look.
const takeAttempts = 3

// LeaseBlob is what the lease ref points at.
type LeaseBlob struct {
	SchemaVersion int `json:"schema_version"`
	// Machine is the holder's hostname, PID its daemon's process ID.
	Machine string `json:"machine"`
	PID     int    `json:"pid"`
	// Epoch is one more than the lease this one replaced, 1 for a lease
	// that replaced none (the ref was absent, as after a clean release); a
	// renewal keeps it. It is not unique on its own: a lease is told from
	// another by its machine, its taken_at, and its epoch together.
	Epoch int `json:"epoch"`
	// TakenAt is when this holder took the lease; ExpiresAt is when the last
	// renewal runs out, on the holder's clock.
	TakenAt   time.Time `json:"taken_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// Saasy is the holder's saasy version.
	Saasy string `json:"saasy"`
}

// Expired reports whether the lease has run out at now.
func (b LeaseBlob) Expired(now time.Time) bool { return !now.Before(b.ExpiresAt) }

// Same reports whether two blobs are the same lease, renewed or not: the
// same machine, process, epoch, and start.
func (b LeaseBlob) Same(o LeaseBlob) bool {
	return b.Machine == o.Machine && b.PID == o.PID && b.Epoch == o.Epoch && b.TakenAt.Equal(o.TakenAt)
}

// String names the holder for a message.
func (b LeaseBlob) String() string {
	return fmt.Sprintf("%s (process %d, epoch %d, since %s, until %s)", b.Machine, b.PID, b.Epoch, b.TakenAt.UTC().Format(time.RFC3339), b.ExpiresAt.UTC().Format(time.RFC3339))
}

// encode is the blob's bytes, one line of JSON.
func (b LeaseBlob) encode() ([]byte, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// NotALeaseError is a ref that points at something that is not a lease
// blob. It is told apart from a blob that could not be fetched or read: the
// first is taken over with --take, the second is a remote that did not
// answer, and is tried again.
type NotALeaseError struct{ Why string }

func (e *NotALeaseError) Error() string { return e.Why }

func isNotALease(err error) bool {
	var nl *NotALeaseError
	return errors.As(err, &nl)
}

// decodeLease reads a lease blob. A blob that is not one is a
// NotALeaseError; the ref is then somebody's, and is not taken over by
// accident.
func decodeLease(raw []byte) (LeaseBlob, error) {
	var b LeaseBlob
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, &NotALeaseError{Why: "the lease blob is not one this saasy reads: " + err.Error()}
	}
	switch {
	case b.SchemaVersion != LeaseSchemaVersion:
		return b, &NotALeaseError{Why: fmt.Sprintf("the lease blob has schema_version %d; this saasy reads %d", b.SchemaVersion, LeaseSchemaVersion)}
	case b.Machine == "" || b.PID <= 0 || b.Epoch <= 0 || b.TakenAt.IsZero() || b.ExpiresAt.IsZero():
		return b, &NotALeaseError{Why: "the lease blob lacks its holder, epoch, or times"}
	}
	b.Machine = clean(b.Machine)
	b.Saasy = clean(b.Saasy)
	return b, nil
}

// clean keeps a field as it is printed: runes that show (cli.Unseen),
// bounded.
func clean(s string) string {
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if !cli.Unseen(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes)
}

// LeaseStore is what the lease needs of the records repository: vcs.Repo.
type LeaseStore interface {
	RefAtOrigin(ctx context.Context, ref string) (string, error)
	FetchRef(ctx context.Context, ref string) error
	WriteLeaseCommit(ctx context.Context, content []byte) (string, error)
	ReadLeaseCommit(ctx context.Context, id string) ([]byte, error)
	MoveRefAtOrigin(ctx context.Context, ref, to, expect string) error
}

// isRefTaken reports whether err says another push landed first
// (vcs.RefTakenError).
func isRefTaken(err error) bool {
	var taken *vcs.RefTakenError
	return errors.As(err, &taken)
}

// LeaseState is where the daemon stands with its lease.
type LeaseState int

const (
	// LeaseNone: nothing taken yet, or released.
	LeaseNone LeaseState = iota
	// LeaseHeld: the last renewal landed and the lease has not run out. The
	// daemon dispatches.
	LeaseHeld
	// LeaseSuspended: no renewal has landed since the lease ran out, and
	// none was rejected either (no answer from the remote). The daemon
	// keeps renewing and dispatches nothing until one lands.
	LeaseSuspended
	// LeaseLost: a renewal was rejected, so another daemon holds the lease.
	// The daemon stops.
	LeaseLost
)

func (s LeaseState) String() string {
	switch s {
	case LeaseNone:
		return "none"
	case LeaseHeld:
		return "held"
	case LeaseSuspended:
		return "suspended"
	case LeaseLost:
	}
	return "lost"
}

// ErrLeaseLost is returned by Renew when another daemon holds the lease.
var ErrLeaseLost = errors.New("the lease is held by another daemon")

// LeaseRefusedError is a take that did not go through, with the holder when
// there is one.
type LeaseRefusedError struct {
	Holder *LeaseBlob
	// Expired says the holder's lease had run out on this machine's clock.
	Expired bool
	// Why is the reason in a sentence.
	Why string
}

func (e *LeaseRefusedError) Error() string { return e.Why }

// Lease is one daemon's hold on the project's lease.
type Lease struct {
	Store LeaseStore
	// Machine and PID identify this daemon in the blob; Version is saasy's.
	// Machine is the hostname: two machines with one name, or two config
	// roots on one machine, each take the other's live lease over as their
	// own (the push still leaves one holder, and the other's renewal loses).
	Machine string
	PID     int
	Version string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	Log *slog.Logger

	// betweenReadAndPush runs after a take has read the ref and before it
	// pushes: a seam for the race test, nil otherwise.
	betweenReadAndPush func()

	// mu guards the state below: the tick writes it, and anything on
	// another goroutine, as a test's, reads it through the methods.
	mu sync.Mutex
	// What this daemon holds: its blob, the blob's ID at origin, when the
	// last renewal landed, and where it stands.
	blob      LeaseBlob
	id        string
	renewedAt time.Time
	state     LeaseState
	// suspendedSaid keeps the suspension from being logged every tick.
	suspendedSaid bool
}

func (l *Lease) now() time.Time {
	if l.Now != nil {
		return l.Now().UTC()
	}
	return time.Now().UTC()
}

func (l *Lease) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

// remember sets the clone's own lease ref to the lease this daemon landed at
// origin, "" at its release, where the store keeps one (FetchedLeaseStore):
// it moves only at a fetch otherwise, so `saasy serve status` read from the
// clone, as from the Architect's session, would show an earlier lease, or
// none. A failure is logged: the lease is origin's.
func (l *Lease) remember(ctx context.Context, id string) {
	if s, ok := l.Store.(FetchedLeaseStore); ok {
		if err := s.SetFetchedRef(ctx, LeaseRef, id); err != nil {
			l.log().Warn("this clone's lease ref was not set to the lease", "error", err.Error())
		}
	}
}

// machine is this daemon's machine as a blob carries it: cleaned the same
// way a blob read back is, so that a lease of this machine is known as such.
func (l *Lease) machine() string { return clean(l.Machine) }

// Blob is the lease as this daemon last wrote it.
func (l *Lease) Blob() LeaseBlob {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.blob
}

// State is where the daemon stands with its lease.
func (l *Lease) State() LeaseState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// Dispatching reports whether the daemon may start a run now: it holds the
// lease, and the lease has not run out on this clock. Past the expiry it is
// false at once, whether or not a renewal has been tried since.
func (l *Lease) Dispatching() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state == LeaseHeld && !l.blob.Expired(l.now())
}

// Due reports whether a renewal is due at now.
func (l *Lease) Due(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !now.Before(l.renewedAt.Add(RenewEvery))
}

// read fetches the lease ref and reads its blob: the ID origin holds, and
// the blob when the ref is there, nil when it is not. A ref that points at
// something that is not a lease is returned with its ID and a
// NotALeaseError, so the caller can still name it in an expectation; any
// other error is the remote's, and the ID is not returned with it.
func (l *Lease) read(ctx context.Context) (id string, blob *LeaseBlob, err error) {
	if id, err = l.ask(ctx); err != nil || id == "" {
		return "", nil, err
	}
	return l.readAt(ctx, id)
}

// ask asks origin which commit the lease ref is on, "" for none, and fetches
// it: an error is the remote's.
func (l *Lease) ask(ctx context.Context) (string, error) {
	id, err := l.Store.RefAtOrigin(ctx, LeaseRef)
	if err != nil || id == "" {
		return "", err
	}
	if err := l.Store.FetchRef(ctx, LeaseRef); err != nil {
		return "", fmt.Errorf("fetching the lease: %w", err)
	}
	return id, nil
}

// readAt reads the lease the commit id holds, as read does once the commit
// is in the repository.
func (l *Lease) readAt(ctx context.Context, id string) (string, *LeaseBlob, error) {
	raw, err := l.Store.ReadLeaseCommit(ctx, id)
	if err != nil {
		// Somebody's ref at something that is no lease commit: named as
		// such, with its ID, so that --take can take it over. Anything else
		// (an object missing, or not what its ID says) is the repository's.
		var notLease *vcs.NotLeaseCommitError
		if errors.As(err, &notLease) {
			return id, nil, &NotALeaseError{Why: err.Error()}
		}
		return "", nil, fmt.Errorf("reading the lease: %w", err)
	}
	b, err := decodeLease(raw)
	if err != nil {
		return id, nil, err
	}
	return id, &b, nil
}

// Take takes the lease, or refuses. Absent: taken. Held by this machine, run
// out or not: taken, since the serve lock says no daemon of this project
// runs here, so what holds it is a daemon that died. Another machine's, run
// out on this clock: taken with take, refused without, since a holder that
// has only lost its network is still running its children. Another
// machine's, not run out: refused. A ref that points at something that is
// no lease is taken only with take.
//
// The push is the decision: the new blob is pushed expecting the ID that
// was read, and a push that loses reads the ref again and decides again, a
// bounded number of times.
func (l *Lease) Take(ctx context.Context, take bool) error {
	for attempt := 1; ; attempt++ {
		id, holder, err := l.read(ctx)
		if err != nil && !isNotALease(err) {
			return fmt.Errorf("reading the lease: %w", err)
		}
		now := l.now()
		epoch := 1
		switch {
		case id == "":
			// Nobody's.
		case holder == nil:
			// Not a lease (err says what it is).
			if !take {
				return &LeaseRefusedError{Why: fmt.Sprintf("%s at the records remote points at something that is not a lease (%v); `saasy serve --take` takes it over", LeaseRef, err)}
			}
			l.log().Warn("the lease ref held something that is not a lease; taking it over", "error", err.Error())
		case holder.Machine == l.machine():
			epoch = holder.Epoch + 1
			l.log().Info("taking over this machine's own lease", "holder", holder.String())
		case holder.Expired(now):
			epoch = holder.Epoch + 1
			if !take {
				return &LeaseRefusedError{Holder: holder, Expired: true, Why: fmt.Sprintf("the lease is held by %s, and ran out at %s on this machine's clock; a holder that has only lost its network is still running its children, so it is not taken by itself. When that machine's daemon is stopped, `saasy serve --take` takes the lease over", holder.Machine, holder.ExpiresAt.UTC().Format(time.RFC3339))}
			}
			l.log().Warn("taking over a lease that ran out", "holder", holder.String())
		default:
			return &LeaseRefusedError{Holder: holder, Why: fmt.Sprintf("the lease is held by %s until %s; stop that daemon first, and this one takes the lease when it starts again", holder.Machine, holder.ExpiresAt.UTC().Format(time.RFC3339))}
		}
		if l.betweenReadAndPush != nil {
			l.betweenReadAndPush()
		}
		blob := LeaseBlob{SchemaVersion: LeaseSchemaVersion, Machine: l.machine(), PID: l.PID, Epoch: epoch, TakenAt: now, ExpiresAt: now.Add(LeaseFor), Saasy: l.Version}
		newID, err := l.push(ctx, blob, id)
		taken := func() {
			l.mu.Lock()
			l.blob, l.id, l.renewedAt, l.state = blob, newID, now, LeaseHeld
			l.mu.Unlock()
			l.remember(ctx, newID)
			l.log().Info("lease taken", "epoch", epoch, "until", blob.ExpiresAt.Format(time.RFC3339))
		}
		if err == nil {
			taken()
			return nil
		}
		// A push that failed without saying "lost" may have lost at
		// origin's update in words this saasy does not know, or landed with
		// its answer lost: origin is asked, when it can be.
		if !isRefTaken(err) && ctx.Err() == nil && newID != "" {
			switch got, _, rerr := l.read(ctx); {
			case rerr != nil && !isNotALease(rerr):
				return fmt.Errorf("taking the lease: %w", err)
			case got == newID:
				l.log().Warn("the take landed though its answer was lost", "error", err.Error())
				taken()
				return nil
			case got != id:
				err = &vcs.RefTakenError{Ref: LeaseRef, Expected: id}
			}
		}
		switch {
		case isRefTaken(err) && attempt < takeAttempts:
			l.log().Info("another daemon moved the lease first; reading it again", "attempt", attempt)
			continue
		case isRefTaken(err):
			return &LeaseRefusedError{Why: fmt.Sprintf("another daemon moved the lease first, %d times in a row; look at `saasy serve status` before trying again", attempt)}
		}
		return fmt.Errorf("taking the lease: %w", err)
	}
}

// push writes the blob and moves the ref to it, expecting expect. The new
// blob's ID is returned with a move that failed too, so the caller can ask
// origin whether it landed.
func (l *Lease) push(ctx context.Context, blob LeaseBlob, expect string) (string, error) {
	raw, err := blob.encode()
	if err != nil {
		return "", err
	}
	id, err := l.Store.WriteLeaseCommit(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("writing the lease blob: %w", err)
	}
	if err := l.Store.MoveRefAtOrigin(ctx, LeaseRef, id, expect); err != nil {
		return id, err
	}
	return id, nil
}

// afterFailedPush is what origin holds after a push of this daemon's did
// not report success: the push's own message does not carry the decision,
// since a loss at origin's update and a lost answer both come back as an
// error, and a push whose answer was lost may have landed. Origin is asked.
type afterFailedPush int

const (
	// pushNoAnswer: origin could not be asked; nothing is known.
	pushNoAnswer afterFailedPush = iota
	// pushNotLanded: origin still holds what the push expected.
	pushNotLanded
	// pushLanded: origin holds this daemon's lease under a new ID, which
	// the push wrote and whose answer was lost; the lease is adopted.
	pushLanded
	// pushLost: origin holds another's lease, or none.
	pushLost
)

// settle asks origin what the ref holds after a failed push, and adopts
// this daemon's own lease when it is there under a new ID. id is what
// origin holds ("" for nothing), holder the lease it is when it is one.
func (l *Lease) settle(ctx context.Context) (outcome afterFailedPush, id string, holder *LeaseBlob) {
	id, holder, err := l.read(ctx)
	switch {
	case err != nil && !isNotALease(err):
		return pushNoAnswer, "", nil
	case id == l.id:
		return pushNotLanded, id, holder
	case holder != nil && holder.Same(l.blob):
		l.adopt(*holder, id)
		l.remember(ctx, id)
		return pushLanded, id, holder
	}
	return pushLost, id, holder
}

// adopt takes origin's blob for this daemon's: a push of this daemon's
// landed and its answer was lost. The renewal it counts from is the one
// that wrote the blob, not now: the blob's expiry is what origin holds.
func (l *Lease) adopt(blob LeaseBlob, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.blob, l.id, l.renewedAt = blob, id, blob.ExpiresAt.Add(-LeaseFor)
}

// Renew pushes a new blob with the expiry moved out, expecting this daemon's
// own. Landed: held again, whatever the state was. Lost, by the push's own
// word or by what origin holds after a push that failed: the lease was
// taken, the state is lost, and ErrLeaseLost is returned; the daemon stops.
// No answer: the error is returned and the state stays, or becomes
// suspended once the lease has run out; the next tick tries again. A push
// that landed and whose answer was lost is found at origin and adopted.
func (l *Lease) Renew(ctx context.Context) error {
	switch l.State() {
	case LeaseLost:
		return ErrLeaseLost
	case LeaseNone:
		return errors.New("no lease to renew: none was taken")
	case LeaseHeld, LeaseSuspended:
	}
	now := l.now()
	renewal := func() LeaseBlob {
		blob := l.blob
		blob.ExpiresAt = now.Add(LeaseFor)
		blob.Saasy = l.Version
		return blob
	}
	blob := renewal()
	newID, err := l.push(ctx, blob, l.id)
	landed := func(blob LeaseBlob, id string) {
		l.mu.Lock()
		if l.state == LeaseSuspended {
			l.log().Info("a renewal landed; dispatching again", "until", blob.ExpiresAt.Format(time.RFC3339))
		}
		l.blob, l.id, l.renewedAt, l.state, l.suspendedSaid = blob, id, now, LeaseHeld, false
		l.mu.Unlock()
		l.remember(ctx, id)
	}
	lost := func(holder *LeaseBlob) error {
		l.mu.Lock()
		l.state = LeaseLost
		l.mu.Unlock()
		who := "another daemon"
		if holder != nil {
			who = holder.String()
		}
		l.log().Error("the lease was taken; stopping dispatch", "holder", who)
		return fmt.Errorf("%w: %s", ErrLeaseLost, who)
	}
	if err == nil {
		landed(blob, newID)
		return nil
	}
	// The push did not report success. Unless the daemon is stopping, ask
	// origin: the push's message says "lost" for a loss the client saw, and
	// an error for one origin saw and for no answer alike.
	if ctx.Err() == nil {
		switch outcome, _, holder := l.settle(ctx); outcome {
		case pushLanded:
			// The adopted blob is an earlier push's, with that push's
			// expiry: renewed once more from it, so that the lease does not
			// lapse for want of a renewal that was counted as made.
			l.log().Warn("a renewal landed though its answer was lost; the lease is adopted as origin holds it", "error", err.Error())
			blob = renewal()
			if newID, rerr := l.push(ctx, blob, l.id); rerr == nil {
				landed(blob, newID)
				return nil
			} else if isRefTaken(rerr) {
				if outcome, _, holder := l.settle(ctx); outcome == pushLost {
					return lost(holder)
				}
			} else {
				err = rerr
			}
		case pushLost:
			return lost(holder)
		case pushNoAnswer:
			if isRefTaken(err) {
				// The client saw a loss and origin cannot be asked for the
				// winner: the loss stands.
				return lost(nil)
			}
		case pushNotLanded:
			if isRefTaken(err) {
				// A loss the client saw against a stale advertisement; origin
				// holds this daemon's blob still, so it was no loss: tried
				// again next tick.
				err = fmt.Errorf("the push was refused against a stale reading, and origin still holds this daemon's lease: %w", err)
			}
		}
	} else if isRefTaken(err) {
		return lost(nil)
	}
	l.mu.Lock()
	if l.blob.Expired(now) && l.state == LeaseHeld {
		l.state = LeaseSuspended
	}
	sayOnce := l.state == LeaseSuspended && !l.suspendedSaid
	if sayOnce {
		l.suspendedSaid = true
	}
	l.mu.Unlock()
	if sayOnce {
		l.log().Warn("the lease ran out with no renewal landed; dispatching nothing until one lands", "error", err.Error())
	} else {
		l.log().Warn("a renewal did not land; trying again next tick", "error", err.Error())
	}
	return fmt.Errorf("renewing the lease: %w", err)
}

// Release deletes the ref, expecting this daemon's own blob. A ref that
// holds another's is left as it is. A ref that holds this daemon's lease
// under an ID the daemon did not get the answer for is adopted and deleted.
func (l *Lease) Release(ctx context.Context) error {
	if l.State() == LeaseLost || l.State() == LeaseNone {
		return nil
	}
	released := func() {
		l.mu.Lock()
		l.id, l.state = "", LeaseNone
		l.mu.Unlock()
		l.remember(ctx, "")
		l.log().Info("lease released")
	}
	err := l.Store.MoveRefAtOrigin(ctx, LeaseRef, "", l.id)
	if err == nil {
		released()
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("releasing the lease: %w", err)
	}
	switch outcome, id, _ := l.settle(ctx); outcome {
	case pushLanded:
		// Adopted: the one retry, with the ID origin holds.
		if rerr := l.Store.MoveRefAtOrigin(ctx, LeaseRef, "", l.id); rerr != nil {
			return fmt.Errorf("releasing the lease: %w", rerr)
		}
		released()
		return nil
	case pushLost:
		if id == "" {
			// Gone: the delete landed and its answer was lost.
			released()
			return nil
		}
		l.log().Warn("the lease was not released: another daemon holds it now")
		l.mu.Lock()
		l.state = LeaseLost
		l.mu.Unlock()
		return nil
	case pushNotLanded:
		if isRefTaken(err) {
			err = fmt.Errorf("the delete was refused against a stale reading, and origin still holds this daemon's lease: %w", err)
		}
	case pushNoAnswer:
	}
	return fmt.Errorf("releasing the lease: %w", err)
}

// LeaseStatus is what `saasy serve status` says.
type LeaseStatus struct {
	// Held is false when nobody holds the lease.
	Held   bool       `json:"held"`
	Holder *LeaseBlob `json:"holder,omitempty"`
	// Expired is judged on this machine's clock.
	Expired bool `json:"expired"`
	// Problem is what kept the ref from being read as a lease, when the ref
	// is there and is no lease.
	Problem string `json:"problem,omitempty"`
	// FetchWarning is set when origin could not be asked for the lease or
	// the lease fetched from it; the rest is then the lease as this clone
	// holds it (ReadLeaseStatusAsFetched).
	FetchWarning string `json:"fetch_warning,omitempty"`
	// Unknown is set when origin could not be read and the clone holds no
	// lease: whether one is held is not known here.
	Unknown bool `json:"unknown,omitempty"`
}

// ReadLeaseStatus reads the lease as any machine may, and changes nothing.
func ReadLeaseStatus(ctx context.Context, store LeaseStore, now time.Time) (LeaseStatus, error) {
	l := &Lease{Store: store, Now: func() time.Time { return now }}
	id, holder, err := l.read(ctx)
	return leaseStatus(id, holder, err, now)
}

// FetchedLeaseStore is a lease store that keeps its own copy of the lease
// ref, which a fetch moves and the daemon sets to every lease it lands: a
// records clone (vcs.Repo).
type FetchedLeaseStore interface {
	LeaseStore
	FetchedRef(ctx context.Context, ref string) (string, error)
	SetFetchedRef(ctx context.Context, ref, to string) error
}

// ReadLeaseStatusAsFetched is ReadLeaseStatus for `saasy serve status`: where
// origin cannot be asked for the lease or the lease fetched from it, as from
// the Architect's session, whose sandbox may refuse the network, it warns as
// `studio status` does, saying whether origin answered, and reads the lease
// from this clone, as a session can: the commit origin named, where the clone
// holds it (this machine's daemon wrote it), else the clone's own ref, which
// this machine's daemon sets to every lease it lands and a fetch moves; with
// neither, the lease is unknown. The warning says when the lease shown was
// taken and last renewed. Any other error is still one.
func ReadLeaseStatusAsFetched(ctx context.Context, store FetchedLeaseStore, now time.Time) (LeaseStatus, error) {
	l := &Lease{Store: store, Now: func() time.Time { return now }}
	id, err := store.RefAtOrigin(ctx, LeaseRef)
	answered := err == nil
	if answered && id != "" {
		if ferr := store.FetchRef(ctx, LeaseRef); ferr != nil {
			err = fmt.Errorf("fetching the lease: %w", ferr)
		}
	}
	if err == nil {
		var holder *LeaseBlob
		if id != "" {
			id, holder, err = l.readAt(ctx, id)
		}
		return leaseStatus(id, holder, err, now)
	}
	warning := "origin did not answer for the lease (" + err.Error() + "), so it is shown as this clone holds it"
	var holder *LeaseBlob
	if answered {
		warning = "origin answered for the lease, and it could not be fetched (" + err.Error() + "), so it is shown as this clone holds it"
		id, holder, err = l.readAt(ctx, id)
	}
	if !answered || err != nil && !isNotALease(err) {
		if id, err = store.FetchedRef(ctx, LeaseRef); err != nil {
			return LeaseStatus{}, err
		}
		if id == "" {
			return LeaseStatus{Unknown: true, FetchWarning: warning + ", which holds none"}, nil
		}
		id, holder, err = l.readAt(ctx, id)
	}
	st, err := leaseStatus(id, holder, err, now)
	if holder != nil {
		warning += fmt.Sprintf(": taken at %s, last renewed at %s", holder.TakenAt.UTC().Format(time.RFC3339), holder.ExpiresAt.Add(-LeaseFor).UTC().Format(time.RFC3339))
	}
	st.FetchWarning = warning
	return st, err
}

// ReadLeaseStatusHere is the lease as this clone holds it, for a reader that
// asks origin nothing and writes nothing. It is this machine's daemon's own as
// that last landed it, and another machine's as last fetched.
func ReadLeaseStatusHere(ctx context.Context, store FetchedLeaseStore, now time.Time) (LeaseStatus, error) {
	id, err := store.FetchedRef(ctx, LeaseRef)
	if err != nil || id == "" {
		return LeaseStatus{}, err
	}
	id, holder, err := (&Lease{Store: store}).readAt(ctx, id)
	return leaseStatus(id, holder, err, now)
}

// heldBy reports whether the lease is held, and not run out, by the process pid
// of the machine: only then is what a daemon wrote the running one's.
func (st LeaseStatus) heldBy(machine string, pid int) bool {
	return st.notHeldBy(machine, pid) == ""
}

// leaseNotHeld is why a lease is not held by one process, "" where it is.
type leaseNotHeld string

const (
	leaseNone         leaseNotHeld = "nobody holds the project's lease"
	leaseUnreadable   leaseNotHeld = "what stands in the place of the project's lease is none"
	leaseRunOut       leaseNotHeld = "the project's lease ran out"
	leaseOtherMachine leaseNotHeld = "another machine holds the project's lease"
	leaseOtherProcess leaseNotHeld = "another process holds the project's lease"
)

func (st LeaseStatus) notHeldBy(machine string, pid int) leaseNotHeld {
	switch h := st.Holder; {
	case !st.Held:
		return leaseNone
	case h == nil:
		return leaseUnreadable
	case st.Expired:
		return leaseRunOut
	case h.Machine != machine:
		return leaseOtherMachine
	case h.PID != pid:
		return leaseOtherProcess
	}
	return ""
}

// leaseStatus is what a read of the lease says, as `saasy serve status` has
// it.
func leaseStatus(id string, holder *LeaseBlob, err error, now time.Time) (LeaseStatus, error) {
	switch {
	case err != nil && !isNotALease(err):
		return LeaseStatus{}, err
	case id == "":
		return LeaseStatus{}, nil
	case holder == nil:
		return LeaseStatus{Held: true, Problem: err.Error()}, nil
	}
	return LeaseStatus{Held: true, Holder: holder, Expired: holder.Expired(now.UTC())}, nil
}
