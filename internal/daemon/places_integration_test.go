//go:build integration

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The machine's limit on its runs, and its number of CI lanes, as a whole daemon
// goes by them, tick by tick.

// A daemon that has just started says no change of the number of CI lanes, the
// config's or the default, and says one made since at the next tick, once.
func TestADaemonSaysAChangeOfTheCILanesAndNoneAtItsStart(t *testing.T) {
	for name, number := range map[string]int{"two named": 2, "none named": 0} {
		t.Run(name, func(t *testing.T) {
			d := newDispatcher(t, []string{"b"}, 1)
			was := config.Daemon{MaxCILanesPerMachine: number}.CILanes()
			setCILanes(t, d.p, number)
			d.opts.CILanes = was
			d.start()
			d.tick()
			if log := d.logged.String(); said(log, "changed", "max_ci_lanes_per_machine=") != 0 {
				t.Errorf("a daemon that has just started says a change:\n%s", log)
			}
			setCILanes(t, d.p, 5)
			d.tick()
			d.tick()
			if log := d.logged.String(); said(log, "changed", "max_ci_lanes_per_machine=5", fmt.Sprintf("was=%d", was)) != 1 || said(log, "changed", "max_ci_lanes_per_machine=") != 1 {
				t.Errorf("the change is not said once:\n%s", log)
			}
			if err := d.stop(); err != nil {
				t.Errorf("serve ended with: %v", err)
			}
		})
	}
}

// The number is read again at each tick of a daemon that goes: with room for
// one of two tickets, a raised one starts the other at the next tick, and a
// lowered one stops neither, each change said once.
func TestTheNumberOfRunsChangesWithNoRestart(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 1)
	first, second := d.file("b", "goes first", false, ticket.PriorityHigh), d.file("c", "waits for a place", false, ticket.PriorityNormal)
	for _, tk := range []*ticket.Ticket{first, second} {
		d.mode(tk.ID, "claim")
	}
	d.start()
	d.await("the first ticket's start", func() bool { return d.started(first.ID) })
	d.tick()
	if d.started(second.ID) || d.server.children.Count() != 1 {
		t.Fatalf("a second run beside the one there is room for\n%s", d.logged.String())
	}
	setCap(t, d.p, 2)
	d.tick()
	d.await("the second's start at the tick after the number was raised", func() bool { return d.started(second.ID) })
	setCap(t, d.p, 1)
	d.tick()
	d.tick()
	for _, tk := range []*ticket.Ticket{first, second} {
		if _, err := os.Lstat(filepath.Join(d.record, "term-"+tk.ID)); !os.IsNotExist(err) {
			t.Errorf("the lowered number stopped the run of %s: %v", tk.Title, err)
		}
	}
	log := d.logged.String()
	if d.server.children.Count() != 2 || len(placesHeld(t, d.p)) != 2 || said(log, "changed", "max_builder_lanes_per_machine=2", "was=1") != 1 || said(log, "changed", "max_builder_lanes_per_machine=1", "was=2") != 1 {
		t.Errorf("under the lowered number: %d runs, places held %+v\n%s", d.server.children.Count(), placesHeld(t, d.p), log)
	}
	d.finish(first.ID)
	d.finish(second.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
