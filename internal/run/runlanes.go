package run

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What a run does with the lane of its ticket's repository and with its place on
// the machine.

func (d *Driver) laneFor(svc *ticket.Service, t *ticket.Ticket) error {
	return lanes.For(d.Paths, svc, d.Charter, t, lockWait)
}

// placesWait is lanes.PlacesWait. Tests shorten it.
var placesWait = lanes.PlacesWait

// holdPlace has the run hold its place under its own process: the one the
// daemon took for it, or for a run that a person starts one of its own, taken
// whatever the number of those held. One that cannot be had or written refuses
// the run.
func (d *Driver) holdPlace(ticket string) (err error) {
	says := lanes.PlaceHolder{Project: d.Project, Ticket: ticket, PID: os.Getpid(), Since: time.Now()}
	if d.Place == nil {
		d.Place, err = lanes.TakePlace(d.Paths, placesWait, says, nil)
	} else {
		err = d.Place.Names(d.Paths, placesWait, says)
	}
	if err != nil {
		return placeRefused(err)
	}
	return nil
}

func placeRefused(err error) error {
	var fault lanes.PlaceFault
	errors.As(err, &fault)
	return &NotNowError{cli.WithHint(fault.Code, fmt.Errorf("the run has no machine Builder lane, by which the daemons here count the runs that go: %w. Nothing was claimed", err), "; ", fault.Hint)}
}

// placeToTheEnd keeps the command's place reachable once the run has returned:
// Go closes a file that the program no longer reaches, and its lock goes with
// it, though the process still goes.
var placeToTheEnd atomic.Pointer[lanes.Place]
