//go:build integration

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The write a round makes in place of its claim, at the runs of its round and at
// the wait for the Chief's approval, by the real run.Driver (asDriver), names the
// pull request its ticket has: a person's merge on the host after it is seen, and
// the ticket's lane comes free.
func TestAMergeAfterAWriteInPlaceOfAClaimIsSeen(t *testing.T) {
	for name, past := range map[string]func(x *ticket.Ticket){
		"at the runs of the round": func(x *ticket.Ticket) { x.RoundRuns = 3 },
		"at the approval's wait":   func(x *ticket.Ticket) { x.Rounds = 3 },
	} {
		d, remote, _, _, tk := shadowProof(t, true)
		testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("b", "https://example.invalid/o/api", "plain")}, "b's remote on the stand-in host")
		must(t, os.WriteFile(filepath.Join(d.record, "origin"), []byte(remote), 0o644))
		text, err := os.ReadFile(d.p.Config())
		must(t, err)
		must(t, os.WriteFile(d.p.Config(), append(text, "\n[hosts.\"example.invalid\"]\nkind = \"github\"\nidentity = \"token\"\n"...), 0o644))
		d.opts.HostFor = func(string, config.Host) (codehost.Host, error) {
			return recordedHost{record: d.record, remote: remote, who: "poll"}, nil
		}
		change := func(to func(x *ticket.Ticket)) {
			must(t, d.mayor.Refresh(t.Context()))
			_, err := d.mayor.Update(t.Context(), tk.ID, "a test's change", func(x *ticket.Ticket) error { to(x); return nil })
			must(t, err)
		}
		at := func(status string) *ticket.Ticket {
			var got *ticket.Ticket
			d.await(name+", the ticket at "+status, func() bool {
				got, err = d.server.svc.Store.ReadTicket(tk.ID)
				return err == nil && got.Status == status && d.server.children.Count() == 0
			})
			return got
		}
		change(func(x *ticket.Ticket) { x.Shadow = "" })
		d.start()
		opened := d.server.svc.Store.LatestRun(at(ticket.StatusInReview).ID)
		change(func(x *ticket.Ticket) { x.Status = ticket.StatusReady; past(x) })
		d.tick()
		held := at(ticket.StatusBlocked)
		if rec := d.server.svc.Store.LatestRun(tk.ID); !held.HoldsLane || rec.RunID == opened.RunID || rec.SessionEnd != "" || rec.PRURL == "" || rec.PRURL != opened.PRURL {
			t.Errorf("%s: the ticket %+v, its latest record %+v", name, held, rec)
		}
		must(t, os.WriteFile(filepath.Join(d.record, "merged"), nil, 0o644))
		d.clock.Advance(pollEvery)
		d.tick()
		if got := at(ticket.StatusDone); got.HoldsLane {
			t.Errorf("%s, merged: %+v", name, got)
		}
		must(t, d.stop())
	}
}
