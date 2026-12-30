package ticket

// When a person can park a task in the backlog, and what comes first where they
// cannot.

// ParkingWait is what comes before a person's parking of a task.
type ParkingWait string

const (
	// ParkNow is of a task that a person's move to the backlog takes as it is.
	ParkNow      ParkingWait = "nothing"
	ParkAfterRun ParkingWait = "its run"
	// ParkAfterPull is told by the status alone: the task may have no pull
	// request open.
	ParkAfterPull     ParkingWait = "its pull request"
	ParkAfterApproval ParkingWait = "an approval"
	ParkedOrClosed    ParkingWait = "parked or closed"
)

// Parking says what comes before a person's parking of the task, threshold the
// rounds of its Builder that start on their own: ParkNow is exactly where
// Service.SetStatus takes it to the backlog, so that no hint names a parking
// that is refused.
func (t *Ticket) Parking(threshold int) ParkingWait {
	switch {
	case t.WaitsForApproval(threshold):
		return ParkAfterApproval
	case contains(parkedFrom, t.Status):
		return ParkNow
	case t.KeepsNoLane():
		return ParkedOrClosed
	case t.Status == StatusInReview, t.Status == StatusChangesRequested:
		return ParkAfterPull
	}
	return ParkAfterRun
}
