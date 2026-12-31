// Package entries is what the daemon keeps of itself in the project's records,
// off every branch: its lease, which origin holds, and its status note, which
// this machine alone does. It is a package of its own since commands that the
// daemon's package builds on read them too.
package entries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The lease as it is written and read, and whether one process holds it.

// LeaseRef is the ref the lease lives under, off every branch.
const LeaseRef = "refs/saasy/lease"

// SyncTimeout bounds one fetch or push of the lease: as a records sync has
// (ticket/cmd.go), since the lease lives in the same repository and a remote
// that does not answer is given up on, to be asked again.
const SyncTimeout = 90 * time.Second

// LeaseSchemaVersion is the shape of the lease this binary writes and reads.
const LeaseSchemaVersion = 1

// cleanMax bounds a field of the lease as it is printed.
const cleanMax = 80

// Lease is what the lease ref points at.
type Lease struct {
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
func (l Lease) Expired(now time.Time) bool { return !now.Before(l.ExpiresAt) }

// NotALeaseError is a ref that points at something that is not a lease
// blob. It is told apart from a blob that could not be fetched or read: the
// first is taken over with --take, the second is a remote that did not
// answer, and is tried again.
type NotALeaseError struct{ Why string }

func (e *NotALeaseError) Error() string { return e.Why }

// DecodeLease reads a lease blob. A blob that is not one is a
// NotALeaseError; the ref is then somebody's, and is not taken over by
// accident.
func DecodeLease(raw []byte) (Lease, error) {
	var l Lease
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return l, &NotALeaseError{Why: "the lease blob is not one this saasy reads: " + err.Error()}
	}
	switch {
	case l.SchemaVersion != LeaseSchemaVersion:
		return l, &NotALeaseError{Why: fmt.Sprintf("the lease blob has schema_version %d; this saasy reads %d", l.SchemaVersion, LeaseSchemaVersion)}
	case l.Machine == "" || l.PID <= 0 || l.Epoch <= 0 || l.TakenAt.IsZero() || l.ExpiresAt.IsZero():
		return l, &NotALeaseError{Why: "the lease blob lacks its holder, epoch, or times"}
	}
	l.Machine = Clean(l.Machine)
	l.Saasy = Clean(l.Saasy)
	return l, nil
}

// Records is the project's records clone here, as a held repository.
func Records(p config.Paths, project string, proj config.Project) *vcs.Repo {
	actor, machine := config.Actor(), config.Machine()
	return &vcs.Repo{
		Dir: p.Records(project), Name: actor, Email: actor + "@" + machine, Timeout: SyncTimeout,
		Held: true, Origin: proj.RecordsRemote,
	}
}

// LeaseCommits reads what a commit of the lease ref holds, and LeaseReader what
// this clone's own lease ref does too: vcs.Repo.
type LeaseCommits interface {
	ReadLeaseCommit(ctx context.Context, id string) ([]byte, error)
}

type LeaseReader interface {
	LeaseCommits
	FetchedRef(ctx context.Context, ref string) (string, error)
}

// LeaseAt reads the lease that the commit id holds. A NotALeaseError is of a
// commit that holds none, and any other error is the repository's, an object
// missing or not what its ID says.
func LeaseAt(ctx context.Context, s LeaseCommits, id string) (*Lease, error) {
	raw, err := s.ReadLeaseCommit(ctx, id)
	var none *vcs.NotLeaseCommitError
	switch {
	case errors.As(err, &none):
		return nil, &NotALeaseError{Why: err.Error()}
	case err != nil:
		return nil, fmt.Errorf("reading the lease: %w", err)
	}
	l, err := DecodeLease(raw)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// LeaseHere is the lease as this clone holds it, with nothing asked of origin,
// and the commit its ref is on, "" where the clone holds none. The daemon sets
// that ref to each lease it lands. The errors are LeaseAt's.
func LeaseHere(ctx context.Context, s LeaseReader) (id string, l *Lease, err error) {
	if id, err = s.FetchedRef(ctx, LeaseRef); err != nil || id == "" {
		return "", nil, err
	}
	l, err = LeaseAt(ctx, s, id)
	return id, l, err
}

// Clean keeps a field as it is printed: runes that show (cli.Unseen),
// bounded.
func Clean(s string) string {
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if !cli.Unseen(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) > cleanMax {
		runes = runes[:cleanMax]
	}
	return string(runes)
}

// LeaseNotHeld is why a lease is not held by one process, "" where it is.
type LeaseNotHeld string

const (
	LeaseNone         LeaseNotHeld = "nobody holds the project's lease"
	LeaseUnreadable   LeaseNotHeld = "what stands in the place of the project's lease is none"
	LeaseRunOut       LeaseNotHeld = "the project's lease ran out"
	LeaseOtherMachine LeaseNotHeld = "another machine holds the project's lease"
	LeaseOtherProcess LeaseNotHeld = "another process holds the project's lease"
)

// NotHeldBy is why the process pid of machine does not hold the lease: held is
// whether its ref points at anything, holder the lease there, nil where that is
// none, and expired whether it has run out.
func NotHeldBy(held bool, holder *Lease, expired bool, machine string, pid int) LeaseNotHeld {
	switch {
	case !held:
		return LeaseNone
	case holder == nil:
		return LeaseUnreadable
	case expired:
		return LeaseRunOut
	case holder.Machine != machine:
		return LeaseOtherMachine
	case holder.PID != pid:
		return LeaseOtherProcess
	}
	return ""
}
