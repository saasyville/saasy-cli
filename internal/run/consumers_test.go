package run

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// contractGate passes, its report naming the files the branch changed under
// its Builder's contract paths.
type contractGate struct{ files []string }

func (g contractGate) Run(context.Context, gate.Spec) (gate.Report, error) {
	return gate.Report{Passed: true, ContractFiles: g.files}, nil
}

// consumersCharter registers api, the producer, on the repository a round's
// pull request is held to, whose contract web consumes, and web and web-ops
// on one repository of their own.
const consumersCharter = "schema_version = 1\nticket_prefix = \"sv\"\nthreat_level = 5\narchitect = { model = \"claude-opus-5-5\", effort = \"xhigh\" }\n" +
	"[builders.api]\nremote = \"" + githubRemote + "\"\nharness = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\naccount = \"claude\"\n" +
	"contract_paths = [\"proto\"]\ncontract_check = \"make contract\"\nconsumers = [\"web\"]\n" +
	"[builders.web]\nremote = \"git@github.com:org/web.git\"\nharness = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\naccount = \"claude\"\n" +
	"[builders.web-ops]\nremote = \"git@github.com:org/web.git\"\nharness = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\naccount = \"claude\"\n"

// contractRound is keptWorld's round of api, its service knowing builders and
// its table naming consumers, judged by a gate that passes a change to
// proto/user.proto. open says whether the host answers the round's pull
// request open, which the round keeps, or closed, in whose place it opens
// one. The service's clock ticks a second at each ask, and what the run warns
// of is kept in warned.
func contractRound(t *testing.T, builders, consumers []string, open bool) (*ticket.Service, *attempt, judged, *Driver, *[]string) {
	t.Helper()
	host := &pullHost{movedHost: movedHost{head: atOrigin}}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	if !open {
		host.pull.State = codehost.PullClosed
	}
	base, tick := time.Now().UTC().Add(time.Hour), 0
	a.own.Builders, a.own.Now = builders, func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) }
	j.builder.Consumers = consumers
	warned := &[]string{}
	j.warn = func(format string, args ...any) { *warned = append(*warned, fmt.Sprintf(format, args...)) }
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: contractGate{files: []string{"proto/user.proto"}}, Project: "proj"}
	return svc, a, j, d, warned
}

// ofNotes are the warnings of warned that say a note: the round's clone, which
// the fixture leaves nameless, is warned of beside them.
func ofNotes(warned []string) []string {
	var out []string
	for _, w := range warned {
		if strings.Contains(w, "note") {
			out = append(out, w)
		}
	}
	return out
}

// addressedTo are the tickets the records hold addressed to builder.
func addressedTo(t *testing.T, svc *ticket.Service, builder string) []*ticket.Ticket {
	t.Helper()
	tickets, _, _, err := svc.Store.Scan()
	if err != nil {
		t.Fatal(err)
	}
	var out []*ticket.Ticket
	for _, tk := range tickets {
		if tk.To == builder {
			out = append(out, tk)
		}
	}
	return out
}

// The consumers' notes are written by saasy with the run, for a pull request
// the run kept and for one it opened, once its ticket is at in_review: each
// note comes after the ticket's last write, its move to in_review.
func TestTheConsumersNotesAreSaasysWithTheRunOnceTheTicketIsInReview(t *testing.T) {
	t.Parallel()
	for _, open := range []bool{true, false} {
		svc, a, j, d, warned := contractRound(t, []string{"api", "web"}, []string{"web"}, open)
		res, err := d.judge(a, j, j.ticket, "")
		got, rerr := svc.Store.ReadTicket(a.rec.Ticket)
		if err != nil || res.Status != ticket.StatusInReview || rerr != nil || got.Status != ticket.StatusInReview || len(ofNotes(*warned)) != 0 {
			t.Fatalf("kept %v: %+v, %v; the ticket %+v, %v; warned %q", open, res, err, got, rerr, *warned)
		}
		notes := addressedTo(t, svc, "web")
		if len(notes) != 1 {
			t.Fatalf("kept %v: the notes to web: %+v", open, notes)
		}
		n := notes[0]
		if n.Type != ticket.TypeNote || n.Author != config.ActorSaasy || n.Run != boundRun || !n.CreatedAt.After(got.UpdatedAt) || !strings.Contains(n.Body, "Pull request: "+res.PRURL+"\n") {
			t.Errorf("kept %v: the note %+v; the ticket was last written at %s, its move to in_review", open, n, got.UpdatedAt)
		}
	}
}

// A consumer is a Builder: the one the producer's table names is sent its
// note, and the Builder beside it on its repository none.
func TestAConsumerOnARepositoryOfTwoBuildersIsSentItsNoteAlone(t *testing.T) {
	t.Parallel()
	c, err := charter.Parse([]byte(consumersCharter))
	if err != nil {
		t.Fatal(err)
	}
	if on := c.Builders.OnRepository("web"); !slices.Equal(on, []string{"web", "web-ops"}) {
		t.Fatalf("web's repository holds %q", on)
	}
	svc, a, j, d, _ := contractRound(t, c.Builders.Names(), c.Builders["api"].Consumers, true)
	if res, err := d.judge(a, j, j.ticket, ""); err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("the round: %+v, %v", res, err)
	}
	if web, ops := addressedTo(t, svc, "web"), addressedTo(t, svc, "web-ops"); len(web) != 1 || len(ops) != 0 {
		t.Errorf("the notes: %d to web, %d to web-ops", len(web), len(ops))
	}
}

// A contract change tells its consumer by its note alone: after the run, the
// consumer's tickets hold the one note, open, and no task, the records no run
// of it, and nothing pauses it.
func TestAContractChangeFilesItsConsumerNoTaskAndStartsItNoRun(t *testing.T) {
	t.Parallel()
	svc, a, j, d, _ := contractRound(t, []string{"api", "web"}, []string{"web"}, false)
	if res, err := d.judge(a, j, j.ticket, ""); err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("the run: %+v, %v", res, err)
	}
	held := addressedTo(t, svc, "web")
	if len(held) != 1 || held[0].Type != ticket.TypeNote || held[0].Status != ticket.StatusOpen {
		t.Errorf("web's tickets: %+v", held)
	}
	_, runs, _, err := svc.Store.Scan()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Builder != "api" {
			t.Errorf("a run of %s: %+v", r.Builder, r)
		}
	}
	if pause, err := ReadPause(d.Paths, d.Project, "web"); err != nil || pause != nil {
		t.Errorf("web's pause: %+v, %v", pause, err)
	}
}

// A run whose notes fail says the failures in one warning and keeps its
// outcome: the ticket and its record at in_review, the note that could be
// filed filed.
func TestARunWhoseNotesFailSaysThemInOneWarningAndKeepsItsOutcome(t *testing.T) {
	t.Parallel()
	svc, a, j, d, warned := contractRound(t, []string{"api", "web"}, []string{"ghost", "web", "spectre"}, true)
	res, err := d.judge(a, j, j.ticket, "")
	got, rerr := svc.Store.ReadTicket(a.rec.Ticket)
	rec, recErr := svc.Store.ReadRun(boundRun)
	if err != nil || res.Status != ticket.StatusInReview || rerr != nil || got.Status != ticket.StatusInReview || recErr != nil || rec.Status != ticket.StatusInReview || rec.PRURL != res.PRURL {
		t.Fatalf("a run whose notes failed: %+v, %v; the ticket %+v, %v; the record %+v, %v", res, err, got, rerr, rec, recErr)
	}
	said := ofNotes(*warned)
	if len(said) != 1 || !strings.HasPrefix(said[0], "a note to a consumer of api's contract was not filed: ") || !strings.Contains(said[0], "the contract note to ghost was not filed") || !strings.Contains(said[0], "the contract note to spectre was not filed") {
		t.Errorf("the run warned %q", *warned)
	}
	if notes := addressedTo(t, svc, "web"); len(notes) != 1 {
		t.Errorf("web's note beside the failed ones: %+v", notes)
	}
}
