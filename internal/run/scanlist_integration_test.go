//go:build integration

package run

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The studio's decisions and code the scratch's studio is given are made up
// and built from parts at run time, so that no line of this file is one.
var (
	firstChoice  = "2026-01-31" + "-the-first-choice"
	secondChoice = "2026-02-01" + "-the-second-choice"
	listedCode   = "ZO" + "RK"
)

// decide writes a decision of the ID given into the scratch's studio, and
// undecide takes one out.
func (s *scratch) decide(id string) {
	s.t.Helper()
	writeStudio(s.t, s.p.Studio("proj"), "blueprints/decisions/"+id+".md", "# A choice\n")
}

func (s *scratch) undecide(id string) {
	s.t.Helper()
	if err := os.Remove(filepath.Join(s.p.Studio("proj"), "blueprints", "decisions", id+".md")); err != nil {
		s.t.Fatal(err)
	}
}

// leakScanOf is the leak scan's result on a run's record.
func leakScanOf(rec *ticket.RunRecord) (ticket.GateResult, bool) {
	for _, g := range rec.Gate {
		if g.Check == gate.CheckLeakScan {
			return g, true
		}
	}
	return ticket.GateResult{}, false
}

// writing is a session that commits text and leaves its summary.
func writing(t *testing.T, text string) func(runner.RunSpec) {
	return func(spec runner.RunSpec) {
		builderCommit(t, spec, "notes.md", text)
		if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": summaryMsg}); a.Error != "" {
			t.Fatalf("the summary comment was refused: %s", a.Error)
		}
	}
}

// A run reads the studio's list at its claim, as the studio's folder stands,
// writes its fingerprint and count on its record, and hands it to its gate,
// whose leak scan fails the work for one of its decision IDs; a gate judged
// again reads the list at its own start, refused there by one that cannot be
// read, and records that list, not its session run's: here the decision is
// gone from the studio, and the same commit passes. A living spec's code is
// in the list beside the decisions.
func TestARunsClaimAndAGateJudgedAgainEachReadTheStudiosList(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.decide(firstChoice)
	writeStudio(t, s.p.Studio("proj"), "blueprints/specs/alpha.md", "---\ncode: "+listedCode+"\n---\n# Alpha\n")
	tk := s.ticket(goodBody)
	s.session.work = writing(t, "as "+firstChoice+" says\n")
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StageGate {
		t.Fatalf("the run should fail at the gate: %+v, %v", first, err)
	}
	was := s.record(first.RunID)
	listed := scan.List{Decisions: []string{firstChoice}, Codes: []string{listedCode}}
	scanned, ok := leakScanOf(was)
	if was.ScanListDigest != listed.Fingerprint() || was.ScanListCount == nil || *was.ScanListCount != 2 || !ok || scanned.Passed || scanned.Mend != ticket.MendWork ||
		!strings.Contains(was.Failure.Reason, `notes.md:1: a decision ID, "`+firstChoice+`"`) {
		t.Fatalf("the run's list %q of %v, its leak scan %+v, its failure %+v", was.ScanListDigest, was.ScanListCount, scanned, was.Failure)
	}

	s.undecide(firstChoice)
	s.decide(secondChoice)
	retired := filepath.Join(s.p.Studio("proj"), "blueprints", "specs", "retired.toml")
	writeStudio(t, s.p.Studio("proj"), "blueprints/specs/retired.toml", "[[retired]\n")
	var refused *PreflightError
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); !errors.As(err, &refused) || refused.Problems[0].Where != "blueprints/specs/retired.toml" || len(s.svc.Store.RunsOf(tk.ID)) != 1 {
		t.Fatalf("a gate judged again on a list that cannot be read: %v", err)
	}
	if err := os.Remove(retired); err != nil {
		t.Fatal(err)
	}
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || again.Status != ticket.StatusInReview {
		t.Fatalf("GateAgain: %+v, %v", again, err)
	}
	rec := s.record(again.RunID)
	now := scan.List{Decisions: []string{secondChoice}, Codes: []string{listedCode}}
	if rec.ScanListDigest != now.Fingerprint() || rec.ScanListDigest == was.ScanListDigest || rec.ScanListCount == nil || *rec.ScanListCount != 2 {
		t.Errorf("the gate judged again's list %q of %v, want its own %q; its session run's %q", rec.ScanListDigest, rec.ScanListCount, now.Fingerprint(), was.ScanListDigest)
	}
}

// A list that cannot be read, here a living spec whose front matter names no
// code, refuses a run before its claim, naming the file: nothing is claimed,
// and no record is written.
func TestAStudioListThatCannotBeReadRefusesTheRunBeforeItsClaim(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	writeStudio(t, s.p.Studio("proj"), "blueprints/specs/alpha.md", "---\nlayer: framework\n---\n# Alpha\n")
	var refused *PreflightError
	_, err := s.driver.Run(t.Context(), tk.ID)
	if !errors.As(err, &refused) || len(refused.Problems) != 1 || refused.Problems[0].Where != "blueprints/specs/alpha.md" ||
		s.read(tk.ID).Status != ticket.StatusReady || len(s.svc.Store.RunsOf(tk.ID)) != 0 {
		t.Errorf("a run on a list that cannot be read: %v, the ticket %s", err, s.read(tk.ID).Status)
	}
}

// A shadow reads the studio's list at its start, as its real run did at its
// claim, records it, and hands it to its gate; one that cannot be read
// refuses the shadow before it starts.
func TestAShadowReadsTheStudiosListAtItsStart(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	if real.ScanListDigest != (scan.List{}).Fingerprint() || real.ScanListCount == nil || *real.ScanListCount != 0 {
		t.Fatalf("the real run's empty list: %q, %v", real.ScanListDigest, real.ScanListCount)
	}
	writeStudio(t, s.p.Studio("proj"), "blueprints/specs/retired.toml", "[[retired]\n")
	var refused *PreflightError
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); !errors.As(err, &refused) || refused.Problems[0].Where != "blueprints/specs/retired.toml" || len(s.svc.Store.ShadowsOf(tk.ID)) != 0 {
		t.Fatalf("a shadow on a list that cannot be read: %v", err)
	}
	writeStudio(t, s.p.Studio("proj"), "blueprints/specs/retired.toml", "[[retired]]\ncode = \""+listedCode+"\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n")
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "from "+listedCode+"-candidate-2\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	scanned, ok := leakScanOf(rec)
	if rec.ScanListDigest != (scan.List{Codes: []string{listedCode}}).Fingerprint() || rec.ScanListCount == nil || *rec.ScanListCount != 1 ||
		!ok || scanned.Passed || rec.Failure == nil || !strings.Contains(rec.Failure.Reason, `shadow.txt:1: a statement ID, "`+listedCode+`-candidate-2"`) || !rec.Pushed {
		t.Errorf("the shadow's list %q of %v, its leak scan %+v, its failure %+v", rec.ScanListDigest, rec.ScanListCount, scanned, rec.Failure)
	}
}
