package run

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	mergedTicket = "ex-3f9a1c2"
	mergedRunA   = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01"
	mergedRunB   = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f02"
	mergedTry    = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f0a"
)

// merged is a project whose ticket's runs a test writes, with stand-ins for
// the look at the base and the run on it: no git, no gate.
type merged struct {
	t     *testing.T
	f     *FailToPass
	tk    *ticket.Ticket
	look  gate.BaseLook
	unred error
	specs []gate.Spec
	onRun func(ctx context.Context, spec gate.Spec) (gate.BaseReport, error)
	onTip func(ctx context.Context, spec gate.Spec) (gate.MachineReport, error)
}

func (m *merged) MachineTest(ctx context.Context, spec gate.Spec) (gate.MachineReport, error) {
	m.specs = append(m.specs, spec)
	if err := os.WriteFile(filepath.Join(spec.RunDir, "output.log"), []byte("what the commands said\n"), 0o600); err != nil {
		m.t.Error(err)
	}
	return m.onTip(ctx, spec)
}

func (m *merged) RunOnBase(ctx context.Context, spec gate.Spec) (gate.BaseReport, error) {
	m.specs = append(m.specs, spec)
	if err := os.WriteFile(filepath.Join(spec.RunDir, "output.log"), []byte("what the commands said\n"), 0o600); err != nil {
		m.t.Error(err)
	}
	return m.onRun(ctx, spec)
}

func newMerged(t *testing.T) *merged {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	limits := config.Limits{MaxDiffLines: 700, CheckTimeout: config.Duration(20 * time.Minute)}
	api := config.Builder{Remote: "/srv/git/api.git", Policy: "go", Limits: limits}
	m := &merged{t: t, tk: &ticket.Ticket{ID: mergedTicket, To: "api"}, look: gate.BaseLook{Commands: 1}}
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		return baseReported(string(gate.BaseFailed), ""), nil
	}
	m.f = &FailToPass{
		Paths: p, Config: config.Default(), Records: ticket.Store{Dir: p.Records("proj")}, Machine: "host-a", Gate: m,
		Charter: &charter.Charter{Project: "proj", TicketPrefix: "qa", Builders: config.Builders{"api": api, "web": api}},
		newID:   func() (string, error) { return mergedTry, nil },
		lookOnBase: func(context.Context, gate.Repo, vcs.Collected) (gate.BaseLook, error) {
			return m.look, m.unred
		},
	}
	if err := os.MkdirAll(p.Checkout("proj", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

// baseReported is a run on the base's report of commands by how each ended and
// who mends it, in turns.
func baseReported(ends ...string) gate.BaseReport {
	rep := gate.BaseReport{LaidOver: []string{"a_test.go"}}
	for i := 0; i < len(ends); i += 2 {
		rep.Commands = append(rep.Commands, gate.BaseCommand{Line: "make test", End: gate.BaseEnd(ends[i]), Mend: ends[i+1]})
	}
	return rep
}

// ran writes a run of the ticket whose gate passed at the given minute, merged,
// to the records and to this machine's own copy; change edits each, and own
// says which is this machine's. A change that empties the run's ID writes that
// one nowhere.
func (m *merged) ran(id string, minute int, change func(rec *ticket.RunRecord, own bool)) {
	m.t.Helper()
	for _, own := range []bool{false, true} {
		rec := &ticket.RunRecord{
			RunID: id, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: mergedTicket, RunEntry: claude, Attempt: ticket.AttemptFirst,
			StartedAt: time.Date(2026, 12, 1, 9, minute, 0, 0, time.UTC), Machine: "host-a", Status: ticket.StatusInReview,
			BuilderPart: ticket.BuilderPart{Builder: "api", Branch: "agent/api/" + mergedTicket, BaseCommit: strings.Repeat("b", 40), VerifiedCommit: strings.Repeat("a", 40),
				Gate: []ticket.GateResult{{Check: "test", Passed: true}}},
		}
		if !own {
			rec.Status, rec.MergedCommit, rec.MergedHead = ticket.StatusDone, strings.Repeat("c", 40), rec.VerifiedCommit
		}
		if change != nil {
			change(rec, own)
		}
		switch {
		case rec.RunID == "":
		case own:
			(&attempt{rec: rec, dir: m.f.Paths.Run(id), warn: m.t.Errorf}).keep("")
		default:
			if err := m.f.Records.WriteRun(rec); err != nil {
				m.t.Fatal(err)
			}
		}
	}
}

// tree lists every path under the project's root.
func (m *merged) tree() (paths []string) {
	if err := filepath.WalkDir(m.f.Paths.Root, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		m.t.Fatal(err)
	}
	return paths
}

func (m *merged) plant(path, content string) {
	m.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		m.t.Fatal(err)
	}
}

func failedGate(rec *ticket.RunRecord, _ bool) { rec.Gate[0].Passed, rec.Gate[0].Mend = false, "work" }

// copyGone leaves this machine without its own copy of a run's record, whose
// gate the records say made the named check too, where one is named.
func copyGone(check string) func(rec *ticket.RunRecord, own bool) {
	return func(rec *ticket.RunRecord, own bool) {
		if own {
			rec.RunID = ""
		}
		if check != "" {
			rec.Gate = append(rec.Gate, ticket.GateResult{Check: check, Passed: true})
		}
	}
}

// elsewhere makes a run another machine's, with no copy of its record here.
func elsewhere(rec *ticket.RunRecord, own bool) {
	if rec.Machine = "host-b"; own {
		rec.RunID = ""
	}
}

// verifiedAt makes a run's verified commit the one of the digit c, whatever
// was merged; its record names no merge, which a later run's does.
func verifiedAt(c string) func(rec *ticket.RunRecord, own bool) {
	return func(rec *ticket.RunRecord, _ bool) {
		rec.VerifiedCommit = strings.Repeat(c, 40)
		if rec.MergedCommit != "" {
			rec.Status, rec.MergedCommit, rec.MergedHead = ticket.StatusInReview, "", ""
		}
	}
}

// headAt makes a run's record name the merge of the commit of the digit c, ""
// for one the records do not say, beside the run's own verified commit.
func headAt(c string) func(rec *ticket.RunRecord, own bool) {
	return func(rec *ticket.RunRecord, _ bool) {
		if rec.MergedCommit != "" {
			rec.MergedHead = strings.Repeat(c, 40)
		}
	}
}

// all makes each change in turn.
func all(changes ...func(rec *ticket.RunRecord, own bool)) func(rec *ticket.RunRecord, own bool) {
	return func(rec *ticket.RunRecord, own bool) {
		for _, change := range changes {
			change(rec, own)
		}
	}
}

func onBase(rec *ticket.RunRecord, _ bool) {
	rec.Gate = append(rec.Gate, ticket.GateResult{Check: "anti-cheat", Passed: true})
}

func neverEnded(rec *ticket.RunRecord, _ bool) { rec.Gate = []ticket.GateResult{} }

// A look answers each of its answers as a value, with the reason as another
// where it has one, writes nothing, and runs nothing.
func TestALookAnswersWhetherAMergedTicketsTestsNeedTheCheck(t *testing.T) {
	t.Parallel()
	unread := errors.New("git: the disk went away")
	one := func(change func(rec *ticket.RunRecord, own bool)) func(m *merged) {
		return func(m *merged) { m.ran(mergedRunA, 0, change) }
	}
	answers := func(look gate.BaseLook, err error) func(m *merged) {
		return func(m *merged) { m.ran(mergedRunA, 0, nil); m.look, m.unred = look, err }
	}
	for name, c := range map[string]struct {
		setup func(m *merged)
		want  FailToPassLook
	}{
		"no run at all":           {func(m *merged) {}, FailToPassLook{Answer: FailToPassNotMerged}},
		"no record names a merge": {one(verifiedAt("a")), FailToPassLook{Answer: FailToPassNotMerged}},
		"only the head": {one(func(rec *ticket.RunRecord, _ bool) { rec.MergedCommit = "" }),
			FailToPassLook{Answer: FailToPassDue, Commands: 1}},
		"only the merge commit": {one(headAt("")), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotMergedUnknown}},
		"the run's gate ran them on the base": {one(func(rec *ticket.RunRecord, _ bool) {
			rec.Gate = append(rec.Gate, ticket.GateResult{Check: "anti-cheat", Passed: true})
		}), FailToPassLook{Answer: FailToPassJudged}},
		"the run's gate ran a tier on the base": {one(func(rec *ticket.RunRecord, _ bool) {
			rec.Gate = append(rec.Gate, ticket.GateResult{Check: "anti-cheat-tier-2", Passed: true})
		}), FailToPassLook{Answer: FailToPassJudged}},
		"nothing to judge":        {answers(gate.BaseLook{Skip: gate.SkipOnlyTests}, nil), FailToPassLook{Answer: FailToPassSkip, Skip: gate.SkipOnlyTests}},
		"no run's gate passed":    {one(failedGate), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotUngatedMerged}},
		"a gate that never ran":   {one(neverEnded), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotUngatedMerged}},
		"another machine's run":   {one(elsewhere), FailToPassLook{Answer: FailToPassElsewhere}},
		"the run's own copy gone": {one(copyGone("")), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotCopyGone}},
		"the run's own copy gone, its gate's run on the base in the records":  {one(copyGone("anti-cheat")), FailToPassLook{Answer: FailToPassJudged}},
		"the run's own copy gone, its gate's tier on the base in the records": {one(copyGone("anti-cheat-tier-1")), FailToPassLook{Answer: FailToPassJudged}},
		"a verdict's file, with another run's record not readable": {func(m *merged) {
			m.ran(mergedRunA, 0, nil)
			m.plant(m.f.Records.RunPath(mergedRunB), "{")
			if err := aVerdict().write(m.f.Paths, "proj"); err != nil {
				m.t.Fatal(err)
			}
		}, FailToPassLook{Answer: FailToPassJudged}},
		"the commit no longer held": {answers(gate.BaseLook{}, &vcs.NotVerifiedError{Why: vcs.VerifiedAtAnother}), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotNotHeld}},
		"the checkout gone": {func(m *merged) {
			m.ran(mergedRunA, 0, nil)
			if err := os.RemoveAll(m.f.Paths.Checkouts("proj")); err != nil {
				m.t.Fatal(err)
			}
		}, FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotNotHeld}},
		"the builder left the charter":   {func(m *merged) { m.ran(mergedRunA, 0, nil); delete(m.f.Charter.Builders, "api") }, FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotNoBuilder}},
		"the base's settings not usable": {answers(gate.BaseLook{}, &gate.TestingRefusal{Why: gate.RefusedUnusable, Err: unread}), FailToPassLook{Answer: FailToPassCannotJudge, Cannot: CannotSettings}},
		"due":                            {answers(gate.BaseLook{Commands: 3}, nil), FailToPassLook{Answer: FailToPassDue, Commands: 3}},
		"a git read that failed":         {answers(gate.BaseLook{}, unread), FailToPassLook{Answer: FailToPassNotKnown, Err: unread}},
		"a run's record not readable": {func(m *merged) {
			m.ran(mergedRunA, 0, nil)
			m.plant(m.f.Records.RunPath(mergedRunB), "{")
		}, FailToPassLook{Answer: FailToPassDue, Commands: 1, Unread: []FailToPassUnread{{File: filepath.Join("runs", mergedRunB+".json")}}}},
		"the run's own copy not readable": {func(m *merged) {
			m.ran(mergedRunA, 0, nil)
			m.plant(filepath.Join(m.f.Paths.Run(mergedRunA), localRecordFile), "{")
		}, FailToPassLook{Answer: FailToPassNotKnown, Err: errors.New(mergedRunA)}},
		"the run's own copy another ticket's": {one(func(rec *ticket.RunRecord, own bool) {
			if own {
				rec.Ticket = "ex-0000001"
			}
		}), FailToPassLook{Answer: FailToPassNotKnown, Err: errors.New(mergedRunA)}},
		"a verdict's file not readable": {func(m *merged) {
			m.ran(mergedRunA, 0, nil)
			m.plant(m.f.Paths.FailToPassVerdict("proj", mergedTicket), "{}")
		}, FailToPassLook{Answer: FailToPassNotKnown, Err: errors.New(config.Paths{}.FailToPassVerdict("proj", mergedTicket))}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			c.setup(m)
			before := m.tree()
			got := m.f.Look(t.Context(), m.tk)
			if got.Answer != c.want.Answer || got.Skip != c.want.Skip || got.Cannot != c.want.Cannot || got.Commands != c.want.Commands || (got.Bound > 0) != (c.want.Answer == FailToPassDue) {
				t.Errorf("the look answers %+v, want %+v", got, c.want)
			}
			if (got.Err == nil) != (c.want.Err == nil) || got.Err != nil && !strings.Contains(got.Err.Error(), c.want.Err.Error()) {
				t.Errorf("the look's error is %v, want one that holds %v", got.Err, c.want.Err)
			}
			if !sameFiles(got.Unread, c.want.Unread) {
				t.Errorf("the look says it could not read %v, want %v", got.Unread, c.want.Unread)
			}
			if after := m.tree(); !slices.Equal(before, after) || len(m.specs) != 0 {
				t.Errorf("the look wrote or ran something: %d paths, then %d; %d runs", len(before), len(after), len(m.specs))
			}
		})
	}
}

// A ticket is judged by the real run on this machine that started last among
// those whose gate passed, by this machine's own copy of its record: never by
// one whose gate failed, another machine's, or a shadow, and never by an
// earlier run where that one's copy is gone.
func TestAMergedTicketIsJudgedByItsLastRunHereWhoseGatePassed(t *testing.T) {
	t.Parallel()
	shadow := func(rec *ticket.RunRecord, _ bool) {
		rec.Attempt, rec.ShadowOf, rec.Builder, rec.Branch = ticket.AttemptShadow, mergedRunA, "web", "shadow/web/"+mergedTicket
		rec.Status, rec.MergedCommit = ticket.StatusDone, ""
	}
	for name, c := range map[string]struct {
		setup func(m *merged)
		run   string
		why   FailToPassCannot
	}{
		"the later of two":                  {func(m *merged) { m.ran(mergedRunB, 9, nil); m.ran(mergedRunA, 5, nil) }, mergedRunB, ""},
		"not a later one whose gate failed": {func(m *merged) { m.ran(mergedRunA, 5, nil); m.ran(mergedRunB, 9, failedGate) }, mergedRunA, ""},
		"not a later one of another machine's": {func(m *merged) {
			m.ran(mergedRunA, 5, nil)
			m.ran(mergedRunB, 9, func(rec *ticket.RunRecord, own bool) {
				if rec.Machine = "host-b"; own {
					rec.RunID = ""
				}
			})
		}, mergedRunA, ""},
		"not a shadow": {func(m *merged) { m.ran(mergedRunA, 5, nil); m.ran(mergedRunB, 9, shadow) }, mergedRunA, ""},
		"not an earlier one where the last's copy is gone": {func(m *merged) {
			m.ran(mergedRunA, 5, nil)
			m.ran(mergedRunB, 9, copyGone(""))
		}, mergedRunB, CannotCopyGone},
		"one here under the machine's old name": {func(m *merged) {
			m.ran(mergedRunA, 5, func(rec *ticket.RunRecord, _ bool) { rec.Machine = "host-old" })
		}, mergedRunA, ""},
		"by this machine's own copy, not the records'": {func(m *merged) {
			m.ran(mergedRunA, 5, nil)
			// The records' word has it passed and last; the copy here does not.
			m.ran(mergedRunB, 9, func(rec *ticket.RunRecord, own bool) {
				if own {
					failedGate(rec, own)
				}
			})
		}, mergedRunA, ""},
		"not the last where an earlier one was merged": {func(m *merged) {
			m.ran(mergedRunA, 5, verifiedAt("a"))
			m.ran(mergedRunB, 9, all(func(rec *ticket.RunRecord, _ bool) { rec.VerifiedCommit = strings.Repeat("d", 40) }, headAt("a")))
		}, mergedRunA, CannotEarlierMerged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			c.setup(m)
			got := m.f.Look(t.Context(), m.tk)
			if got.run == nil || got.run.RunID != c.run || got.Cannot != c.why || (got.Answer == FailToPassDue) != (c.why == "") {
				t.Errorf("the look answers %q, %q, by %+v; want run %s", got.Answer, got.Cannot, got.run, c.run)
			}
		})
	}
}

func sameFiles(got, want []FailToPassUnread) bool {
	return slices.EqualFunc(got, want, func(a, b FailToPassUnread) bool { return a.File == b.File && a.Err != nil })
}

// The merged commit is the head the records give for the merge, compared with
// the commits of the ticket's runs. Where it is not the last one passed here,
// the look says which of the causes holds, asked in their order, or that
// another machine made it; and the gate asked whether it judged the tests on
// the base already is that of the run that made it.
func TestALookComparesTheMergedCommitWithTheRunsThatCouldHaveMadeIt(t *testing.T) {
	t.Parallel()
	other := func(rec *ticket.RunRecord, _ bool) { rec.VerifiedCommit = strings.Repeat("d", 40) }
	refused := func(rec *ticket.RunRecord, _ bool) {
		rec.Gate, rec.VerifiedCommit, rec.RefusedCommit = []ticket.GateResult{}, "", strings.Repeat("a", 40)
	}
	failedOnBase := func(mend string) func(rec *ticket.RunRecord, _ bool) {
		return func(rec *ticket.RunRecord, _ bool) {
			check := "anti-cheat"
			if len(rec.Gate) > 1 {
				check = "anti-cheat-tier-1"
			}
			rec.Gate = append(rec.Gate, ticket.GateResult{Check: check, Mend: mend})
		}
	}
	recordsSay := func(verified, head string) func(rec *ticket.RunRecord, own bool) {
		return func(rec *ticket.RunRecord, own bool) {
			if !own {
				rec.VerifiedCommit, rec.BaseCommit, rec.MergedHead = strings.Repeat(verified, 40), strings.Repeat("f", 40), strings.Repeat(head, 40)
			}
		}
	}
	for name, c := range map[string]struct {
		first, second func(rec *ticket.RunRecord, own bool)
		want          FailToPassAnswer
		why           FailToPassCannot
		run           string
	}{
		"the last one passed here":                            {verifiedAt("d"), nil, FailToPassDue, "", mergedRunB},
		"the last one passed, the merge named by a later run": {nil, all(failedGate, other, headAt("a")), FailToPassDue, "", mergedRunA},
		"not known": {verifiedAt("d"), headAt(""), FailToPassCannotJudge, CannotMergedUnknown, ""},
		"not known, the last passed gate's run on the base":     {verifiedAt("d"), all(onBase, headAt("")), FailToPassJudged, "", mergedRunB},
		"not known, an earlier gate's run on the base":          {all(onBase, verifiedAt("d")), headAt(""), FailToPassCannotJudge, CannotMergedUnknown, ""},
		"an earlier one passed here":                            {verifiedAt("a"), all(other, headAt("a")), FailToPassCannotJudge, CannotEarlierMerged, mergedRunA},
		"an earlier one, its gate's run on the base":            {all(onBase, verifiedAt("a")), all(other, headAt("a")), FailToPassJudged, "", mergedRunA},
		"an earlier one, the last gate's run on the base":       {verifiedAt("a"), all(onBase, other, headAt("a")), FailToPassCannotJudge, CannotEarlierMerged, mergedRunA},
		"one that failed here":                                  {verifiedAt("d"), failedGate, FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"one whose gate never ended here":                       {verifiedAt("d"), neverEnded, FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"one collected here and refused":                        {verifiedAt("d"), all(refused, headAt("a")), FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"a pass beside a failure on the base":                   {verifiedAt("d"), all(onBase, failedOnBase(ticket.MendWork)), FailToPassJudged, "", mergedRunB},
		"a work failure alone on the base":                      {verifiedAt("d"), failedOnBase(ticket.MendWork), FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"a failure with no mender on the base":                  {verifiedAt("d"), failedOnBase(""), FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"a work failure beside a time-out":                      {verifiedAt("d"), all(failedOnBase(ticket.MendWork), failedOnBase(ticket.MendChief)), FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"one that failed here, its run on the base the fault's": {verifiedAt("d"), failedOnBase(ticket.MendMachine), FailToPassCannotJudge, CannotUngatedMerged, mergedRunB},
		"one that failed, and passed when judged again":         {all(failedGate, verifiedAt("a")), nil, FailToPassDue, "", mergedRunB},
		"an earlier one passed, and failed by another run":      {verifiedAt("a"), all(failedGate, headAt("a")), FailToPassDue, "", mergedRunA},
		"another machine's":                                     {verifiedAt("d"), elsewhere, FailToPassElsewhere, "", ""},
		"another machine's, its gate's run on the base":         {verifiedAt("d"), all(onBase, elsewhere), FailToPassJudged, "", mergedRunB},
		"one that failed here and another machine passed":       {all(failedGate, verifiedAt("a")), elsewhere, FailToPassCannotJudge, CannotUngatedMerged, mergedRunA},
		"no run's": {verifiedAt("d"), headAt("e"), FailToPassCannotJudge, CannotNoRunMade, ""},
		"the last one passed, by this machine's own copy":     {verifiedAt("d"), recordsSay("e", "a"), FailToPassDue, "", mergedRunB},
		"the last one passed, by the records and not by ours": {verifiedAt("d"), recordsSay("e", "e"), FailToPassCannotJudge, CannotNoRunMade, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.ran(mergedRunA, 5, c.first)
			m.ran(mergedRunB, 9, c.second)
			got := m.f.Look(t.Context(), m.tk)
			run := ""
			if got.run != nil {
				run = got.run.RunID
			}
			if got.Answer != c.want || got.Cannot != c.why || run != c.run {
				t.Fatalf("the look answers %q, %q, %v by run %q; want %q, %q by %q", got.Answer, got.Cannot, got.Err, run, c.want, c.why, c.run)
			}
			checked := m.f.Check(t.Context(), m.tk)
			kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
			if verdict := c.want == FailToPassCannotJudge || c.want == FailToPassDue; err != nil || (kept != nil) != verdict || !verdict && checked.End != FailToPassNone {
				t.Fatalf("the check ended as %q, %v, and the file holds %+v, %v", checked.End, checked.Err, kept, err)
			}
			if kept != nil && (kept.Cannot != c.why || kept.Run != c.run) {
				t.Errorf("the file holds %+v", kept)
			}
			// The records' word is compared, and never run.
			for _, spec := range m.specs {
				if c := spec.Collected; c.Tip != strings.Repeat("a", 40) || c.Branch.Base != strings.Repeat("b", 40) {
					t.Errorf("the check ran %+v", c)
				}
			}
		})
	}
}

// Where the records do not say which commit was merged, a ticket is judged
// already if the gate of its last passed run judged the tests on the base,
// whatever machine made that run: by this machine's own copy of its record, or
// by the records where it has none. Otherwise its verdict is that the merged
// commit is not known, and nothing is run either way.
func TestATicketOfAnUnknownMergedCommitIsJudgedByItsLastPassedRunOfAnyMachine(t *testing.T) {
	t.Parallel()
	unsaid := func(changes ...func(rec *ticket.RunRecord, own bool)) func(rec *ticket.RunRecord, own bool) {
		return all(append(changes, headAt(""))...)
	}
	recordsAlone := func(rec *ticket.RunRecord, own bool) {
		if !own {
			onBase(rec, own)
		}
	}
	for name, c := range map[string]struct {
		first, second func(rec *ticket.RunRecord, own bool)
		judged        bool
		run           string
	}{
		"another machine's judged them":                         {verifiedAt("d"), unsaid(onBase, elsewhere), true, mergedRunB},
		"another machine's judged them, no run being here":      {all(verifiedAt("d"), elsewhere), unsaid(onBase, elsewhere), true, mergedRunB},
		"another machine's judged them, and a later one failed": {all(onBase, verifiedAt("d"), elsewhere), unsaid(failedGate), true, mergedRunA},
		"this machine's, its copy gone, judged them":            {verifiedAt("d"), unsaid(copyGone("anti-cheat")), true, mergedRunB},
		"another machine's judged none, after one here did":     {all(onBase, verifiedAt("d")), unsaid(elsewhere), false, ""},
		"another machine's judged them, and a later one none":   {all(onBase, verifiedAt("d"), elsewhere), unsaid(), false, ""},
		"another machine's judged them and failed":              {verifiedAt("d"), unsaid(onBase, failedGate, elsewhere), false, ""},
		"judged by the records, and not by this machine's copy": {verifiedAt("d"), unsaid(recordsAlone), false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.ran(mergedRunA, 5, c.first)
			m.ran(mergedRunB, 9, c.second)
			got := m.f.Look(t.Context(), m.tk)
			run := ""
			if got.run != nil {
				run = got.run.RunID
			}
			want, why := FailToPassJudged, FailToPassCannot("")
			if !c.judged {
				want, why = FailToPassCannotJudge, CannotMergedUnknown
			}
			if got.Answer != want || got.Cannot != why || run != c.run {
				t.Errorf("the look answers %q, %q, %v by run %q; want %q, %q by %q", got.Answer, got.Cannot, got.Err, run, want, why, c.run)
			}
			checked := m.f.Check(t.Context(), m.tk)
			if kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket); err != nil || (kept == nil) != c.judged || len(m.specs) != 0 {
				t.Errorf("the check ended as %q, ran %d, and the file holds %+v, %v", checked.End, len(m.specs), kept, err)
			}
		})
	}
}

func TestAnUnknownMergedCommitCannotUseAnOlderJudgementWhileARunIsUnread(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, all(headAt(""), onBase, elsewhere))
	m.plant(m.f.Records.RunPath(mergedRunB), "{")
	got := m.f.Look(t.Context(), m.tk)
	var missing *MissingRecordError
	if got.Answer != FailToPassNotKnown || !errors.As(got.Err, &missing) || missing.Unread != 1 {
		t.Errorf("with a later record unread got %q, %v", got.Answer, got.Err)
	}
	m.ran(mergedRunB, 1, headAt(""))
	if got := m.f.Look(t.Context(), m.tk); got.Answer != FailToPassCannotJudge || got.Cannot != CannotMergedUnknown {
		t.Errorf("with the later record read got %q, %q", got.Answer, got.Cannot)
	}
}

// A run's record that cannot be read leaves a ticket not known only where
// what was read does not hold its merge and a run here whose gate passed and
// which the answer goes by: it may be the one the ticket lacks.
func TestARecordThatCannotBeReadLeavesOnlyATicketItMayBeOfNotKnown(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(rec *ticket.RunRecord, own bool)
		want   FailToPassAnswer
		why    FailToPassCannot
	}{
		"the merged commit's own run read":                        {nil, FailToPassDue, ""},
		"the run's own copy gone":                                 {copyGone(""), FailToPassCannotJudge, CannotCopyGone},
		"the merged commit not said":                              {headAt(""), FailToPassCannotJudge, CannotMergedUnknown},
		"the merge not found":                                     {verifiedAt("a"), FailToPassNotKnown, ""},
		"only a run whose gate failed":                            {failedGate, FailToPassNotKnown, ""},
		"only another machine's run":                              {elsewhere, FailToPassNotKnown, ""},
		"no run that made the merged commit":                      {headAt("e"), FailToPassNotKnown, ""},
		"another machine's run that judged the tests on the base": {all(onBase, elsewhere), FailToPassJudged, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.ran(mergedRunA, 0, c.change)
			m.plant(m.f.Records.RunPath(mergedRunB), "{")
			got := m.f.Look(t.Context(), m.tk)
			var missing *MissingRecordError
			if got.Answer != c.want || got.Cannot != c.why || errors.As(got.Err, &missing) != (c.want == FailToPassNotKnown) {
				t.Errorf("the look answers %q, %q, %v; want %q, %q", got.Answer, got.Cannot, got.Err, c.want, c.why)
			}
			if !sameFiles(got.Unread, []FailToPassUnread{{File: filepath.Join("runs", mergedRunB+".json")}}) {
				t.Errorf("the look says it could not read %v", got.Unread)
			}
		})
	}
}

// stopsAfter is a context that ends once it was asked left times whether it
// has.
type stopsAfter struct {
	context.Context
	left *int
}

func (c stopsAfter) Err() error {
	if *c.left == 0 {
		return context.Canceled
	}
	*c.left--
	return nil
}

// A look whose context ends reads no further record: neither the records' nor
// this machine's own copies.
func TestALookStopsBetweenTwoReadsOnceItsContextEnds(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, nil)
	m.ran(mergedRunB, 1, nil)
	look := func(left int) FailToPassLook {
		return m.f.Look(stopsAfter{context.Background(), &left}, m.tk)
	}
	// ReadDir lists A before B, and the copies follow in that same order.
	paths := []string{
		m.f.Records.RunPath(mergedRunA), m.f.Records.RunPath(mergedRunB),
		filepath.Join(m.f.Paths.Run(mergedRunA), localRecordFile),
		filepath.Join(m.f.Paths.Run(mergedRunB), localRecordFile),
	}
	if got := look(len(paths)); got.Answer != FailToPassDue || got.Err != nil {
		t.Errorf("after all four reads the look answers %q, %v", got.Answer, got.Err)
	}
	for i, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// A read too far encounters bad JSON. Allow that one more read as
		// a control, so checking for a stop too early fails here too.
		m.plant(path, "{")
		if got := look(i); got.Answer != FailToPassNotKnown || !errors.Is(got.Err, context.Canceled) || len(got.Unread) != 0 {
			t.Errorf("stopped before %s, the look answers %q, %v, and could not read %v", path, got.Answer, got.Err, got.Unread)
		}
		// One of the records' is given beside the answer, and one of this
		// machine's own copies is the look's error.
		got := look(i + 1)
		err = got.Err
		if i < 2 {
			if err = nil; len(got.Unread) == 1 {
				err = got.Unread[0].Err
			}
		}
		var syntax *json.SyntaxError
		if got.Answer != FailToPassNotKnown || !errors.As(err, &syntax) {
			t.Errorf("allowed to read %s, the look answers %q, %v, and could not read %v", path, got.Answer, got.Err, got.Unread)
		}
		m.plant(path, string(raw))
	}
}

// Each way a run on the base ends is one end of the check: a verdict, kept in
// the ticket's file, or none, which writes no file. The try's folder goes once
// the verdict is met, and stays after any other end.
func TestEachEndOfACheckOfAMergedTicketsTests(t *testing.T) {
	t.Parallel()
	const failed, passed, late, unjudged, notRun = string(gate.BaseFailed), string(gate.BasePassed), string(gate.BaseTimedOut), string(gate.BaseUnjudged), string(gate.BaseNotRun)
	machine, work, chief := gate.MendMachine, gate.MendWork, gate.MendChief
	broken := errors.New("the sandbox is gone")
	type how struct{ stop, late bool }
	for name, c := range map[string]struct {
		rep  gate.BaseReport
		err  error
		how  how
		want FailToPassEnd
	}{
		"one failed":                             {baseReported(failed, ""), nil, how{}, FailToPassMet},
		"one failed beside one that passed":      {baseReported(passed, "", failed, ""), nil, how{}, FailToPassMet},
		"one failed beside a machine's cause":    {baseReported(failed, "", notRun, machine), nil, how{}, FailToPassMet},
		"one failed beside one timed out":        {baseReported(late, chief, failed, ""), nil, how{}, FailToPassMet},
		"one failed before the bound":            {baseReported(failed, "", unjudged, machine), nil, how{late: true}, FailToPassMet},
		"every one passed":                       {baseReported(passed, "", passed, ""), nil, how{}, FailToPassFinding},
		"every one passed before the bound":      {baseReported(passed, ""), nil, how{late: true}, FailToPassFinding},
		"one timed out":                          {baseReported(passed, "", late, chief), nil, how{}, FailToPassNotJudged},
		"one ended by a signal":                  {baseReported(unjudged, work, passed, ""), nil, how{}, FailToPassNotJudged},
		"a machine's cause":                      {baseReported(passed, "", unjudged, machine), nil, how{}, FailToPassMachine},
		"a machine's cause beside one timed out": {baseReported(late, chief, notRun, machine), nil, how{}, FailToPassMachine},
		"a run that could not begin":             {gate.BaseReport{}, broken, how{}, FailToPassMachine},
		"a run that began no command":            {gate.BaseReport{Verdict: gate.BaseNotJudged}, nil, how{}, FailToPassMachine},
		"the bound reached":                      {baseReported(passed, "", unjudged, machine), nil, how{late: true}, FailToPassBound},
		"stopped by its caller":                  {baseReported(unjudged, machine), nil, how{stop: true}, FailToPassCaller},
		"stopped after one failed":               {baseReported(failed, "", unjudged, machine), nil, how{stop: true}, FailToPassCaller},
		"stopped after every one passed":         {baseReported(passed, ""), nil, how{stop: true}, FailToPassCaller},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.ran(mergedRunA, 0, nil)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			if c.how.late {
				m.f.bound = func(int, time.Duration) time.Duration { return 200 * time.Millisecond }
			}
			m.onRun = func(run context.Context, _ gate.Spec) (gate.BaseReport, error) {
				if c.how.stop {
					stop()
				}
				if c.how.late {
					<-run.Done()
				}
				return c.rep, c.err
			}
			got := m.f.Check(ctx, m.tk)
			if got.End != c.want || !reflect.DeepEqual(got.Report, c.rep) || (got.Err != nil) != (c.err != nil || c.how.stop) {
				t.Errorf("the check ended as %q, %v; want %q", got.End, got.Err, c.want)
			}
			dir := m.f.Paths.FailToPassTry("proj", mergedTicket, mergedTry)
			_, gone := os.Lstat(dir)
			if met := c.want == FailToPassMet; met != errors.Is(gone, os.ErrNotExist) || met != (got.Folder == "") || !met && got.Folder != dir {
				t.Errorf("after %q the try's folder is said as %q, and is there: %v", got.End, got.Folder, gone == nil)
			}
			kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
			verdict := slices.Contains([]FailToPassEnd{FailToPassMet, FailToPassFinding, FailToPassNotJudged}, c.want)
			if err != nil || verdict != (kept != nil) || !reflect.DeepEqual(kept, got.Verdict) {
				t.Fatalf("the file holds %+v, %v; the check says %+v", kept, err, got.Verdict)
			}
			again := m.f.Look(t.Context(), m.tk).Answer
			if want := map[bool]FailToPassAnswer{true: FailToPassJudged, false: FailToPassDue}[verdict]; again != want {
				t.Errorf("a look after it answers %q, want %q", again, want)
			}
			if kept != nil && (kept.Verdict != c.want || len(kept.Commands) != len(c.rep.Commands) || kept.Folder != got.Folder || kept.Run != mergedRunA || kept.Builder != "api" ||
				kept.Base != strings.Repeat("b", 40) || kept.Verified != strings.Repeat("a", 40) || !slices.Equal(kept.LaidOver, []string{"a_test.go"})) {
				t.Errorf("the file holds %+v", kept)
			}
		})
	}
}

// A check begins with the look: it writes the verdict of a ticket with nothing
// to judge, or that cannot be judged, with nothing run and no folder made, and
// ends with none for one not merged, judged already, not known, or stopped.
func TestACheckOfATicketNotDueRunsNothing(t *testing.T) {
	t.Parallel()
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	merge := func(m *merged) { m.ran(mergedRunA, 0, nil) }
	for name, c := range map[string]struct {
		ctx    context.Context
		setup  func(m *merged)
		want   FailToPassEnd
		skip   gate.BaseSkip
		cannot FailToPassCannot
	}{
		"skipped":          {t.Context(), func(m *merged) { merge(m); m.look = gate.BaseLook{Skip: gate.SkipNoTestFile} }, FailToPassSkipped, gate.SkipNoTestFile, ""},
		"no run made it":   {t.Context(), func(m *merged) { m.ran(mergedRunA, 0, headAt("e")) }, FailToPassNotJudged, "", CannotNoRunMade},
		"no passed gate":   {t.Context(), func(m *merged) { m.ran(mergedRunA, 0, failedGate) }, FailToPassNotJudged, "", CannotUngatedMerged},
		"elsewhere":        {t.Context(), func(m *merged) { m.ran(mergedRunA, 0, elsewhere) }, FailToPassNone, "", ""},
		"no builder":       {t.Context(), func(m *merged) { merge(m); delete(m.f.Charter.Builders, "api") }, FailToPassNotJudged, "", CannotNoBuilder},
		"not held":         {t.Context(), func(m *merged) { merge(m); m.unred = &vcs.NotVerifiedError{Why: vcs.NotVerifiedYet} }, FailToPassNotJudged, "", CannotNotHeld},
		"not merged":       {t.Context(), func(m *merged) {}, FailToPassNone, "", ""},
		"not known":        {t.Context(), func(m *merged) { merge(m); m.unred = errors.New("unread") }, FailToPassMachine, "", ""},
		"stopped and due":  {stopped, merge, FailToPassCaller, "", ""},
		"stopped, skipped": {stopped, func(m *merged) { merge(m); m.look = gate.BaseLook{Skip: gate.SkipNoTestFile} }, FailToPassCaller, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			c.setup(m)
			got := m.f.Check(c.ctx, m.tk)
			kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
			if got.End != c.want || err != nil || (kept != nil) != (c.skip != "" || c.cannot != "") {
				t.Fatalf("the check ended as %q (%v) and the file holds %+v, %v; want %q", got.End, got.Err, kept, err, c.want)
			}
			if kept != nil && (kept.Verdict != c.want || kept.Skip != c.skip || kept.Cannot != c.cannot || (kept.Run == "") != (c.cannot == CannotNoRunMade)) {
				t.Errorf("the file holds %+v", kept)
			}
			if _, err := os.Lstat(filepath.Join(m.f.Paths.FailToPass("proj"), "tries")); !errors.Is(err, os.ErrNotExist) || len(m.specs) != 0 || got.Folder != "" {
				t.Errorf("the check made a folder (%v) or ran something: %d runs", err, len(m.specs))
			}
		})
	}
}

// A stop by the caller is the check's end wherever it comes before a verdict is
// written, a try that failed by it and a verdict about to be written among
// them; a verdict being written as it comes stands.
func TestACallersStopEndsACheckUntilItsVerdictIsWritten(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stopAt func(m *merged, stop func())
		want   FailToPassEnd
	}{
		"while the try is made": {func(m *merged, stop func()) {
			m.f.newID = func() (string, error) { stop(); return "", errors.New("interrupted") }
		}, FailToPassCaller},
		"while the verdict is written": {func(m *merged, stop func()) {
			asked := 0
			m.f.now = func() time.Time {
				if asked++; asked == 2 {
					stop()
				}
				return time.Now().UTC()
			}
		}, FailToPassMet},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.ran(mergedRunA, 0, nil)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			c.stopAt(m, stop)
			got := m.f.Check(ctx, m.tk)
			kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
			if ctx.Err() == nil || got.End != c.want || err != nil || (kept != nil) != (c.want == FailToPassMet) || errors.Is(got.Err, context.Canceled) != (c.want == FailToPassCaller) {
				t.Errorf("the check ended as %q, %v, and the file holds %+v, %v; want %q", got.End, got.Err, kept, err, c.want)
			}
		})
	}
	m := newMerged(t)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	got := m.f.keepVerdict(stopped, FailToPassChecked{}, aVerdict(), FailToPassFinding)
	if kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket); got.End != FailToPassCaller || got.Verdict != nil || kept != nil || err != nil {
		t.Errorf("stopped before its verdict was written, the check ended as %q, and the file holds %+v, %v", got.End, kept, err)
	}
}

// A check's own facts never keep its verdict from being written: a clock set
// back while it ran, and a test file whose name is no text. What the check then
// answers is what the file holds.
func TestAVerdictIsWrittenWhateverTheClockAndTheTestFilesNamesAre(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, nil)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	m.f.now = func() time.Time { at = at.Add(-time.Hour); return at }
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		rep := baseReported(string(gate.BasePassed), "")
		rep.LaidOver = []string{"caf\xe9_test.go"}
		return rep, nil
	}
	got := m.f.Check(t.Context(), m.tk)
	kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
	if got.End != FailToPassFinding || err != nil || kept == nil || !kept.EndedAt.Equal(kept.BeganAt) || !slices.Equal(kept.LaidOver, []string{"caf" + string(rune(0xfffd)) + "_test.go"}) || !reflect.DeepEqual(kept, got.Verdict) {
		t.Errorf("the check ended as %q, %v, with %+v, and the file holds %+v, %v", got.End, got.Err, got.Verdict, kept, err)
	}
}

// A met verdict stands though its try's folder could not be removed: the check
// says where the folder is, with a warning, and the file names none.
func TestAMetVerdictStandsWhereItsFolderCannotBeRemoved(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, nil)
	tries := filepath.Dir(m.f.Paths.FailToPassTries("proj", mergedTicket))
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		return baseReported(string(gate.BaseFailed), ""), os.Chmod(tries, 0o500)
	}
	t.Cleanup(func() { os.Chmod(tries, 0o700) })
	warned := 0
	m.f.Warn = func(string, ...any) { warned++ }
	got := m.f.Check(t.Context(), m.tk)
	kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
	if got.End != FailToPassMet || err != nil || kept == nil || kept.Folder != "" || got.Folder != m.f.Paths.FailToPassTry("proj", mergedTicket, mergedTry) || warned != 1 {
		t.Errorf("the check ended as %q, %v, its folder %q, warned %d times, and the file holds %+v, %v", got.End, got.Err, got.Folder, warned, kept, err)
	}
}

// The folder a check kept stays until the ticket's next try, which removes it
// and has one of its own; another ticket's is left alone.
func TestATrysFolderStaysUntilTheTicketsNextTry(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, nil)
	other := filepath.Join(m.f.Paths.FailToPassTry("proj", "ex-0000001", mergedRunB), "output.log")
	m.plant(other, "another ticket's\n")
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
	}
	first := m.f.Check(t.Context(), m.tk)
	if raw, err := os.ReadFile(filepath.Join(first.Folder, "output.log")); err != nil || len(raw) == 0 {
		t.Fatalf("the first try's folder %q was not kept: %v", first.Folder, err)
	}
	m.f.newID = func() (string, error) { return mergedRunB, nil }
	second := m.f.Check(t.Context(), m.tk)
	if _, err := os.Lstat(first.Folder); !errors.Is(err, os.ErrNotExist) || second.Folder != m.f.Paths.FailToPassTry("proj", mergedTicket, mergedRunB) {
		t.Errorf("after the second try, in %q, the first's folder answers %v", second.Folder, err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Errorf("another ticket's folder: %v", err)
	}
}

// A due ticket's tests are run on the run's own two commits, in the try's own
// folder, by the limits its record holds, or the ticket's over its Builder's
// where it holds none, and else as a gate of the Builder has it now. A branch
// another Builder opened is taken over by name, and no Origin is given, which
// would ask for a credential.
func TestACheckRunsTheTestsAsTheBuildersGateWouldNow(t *testing.T) {
	t.Parallel()
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newMerged(t)
	api := m.f.Charter.Builders["api"]
	api.AppleBuildTools = true
	m.f.Charter.Builders["api"] = api
	m.f.appleTools = func() (policy.AppleTools, error) { return policy.AppleTools{Temp: temp}, nil }
	m.ran(mergedRunA, 0, func(rec *ticket.RunRecord, _ bool) {
		rec.Branch = "agent/web/" + mergedTicket + "-opened-by-web"
		rec.Limits = &config.Limits{MaxDiffLines: 900, CheckTimeout: config.Duration(7 * time.Minute)}
	})
	m.tk.Limits = &config.Limits{CheckTimeout: config.Duration(11 * time.Minute)}
	got := m.f.Check(t.Context(), m.tk)
	if got.End != FailToPassMet || len(m.specs) != 1 {
		t.Fatalf("the check ended as %q, %v", got.End, got.Err)
	}
	spec := m.specs[0]
	repo := spec.Repo.(vcs.BuilderRepo)
	if spec.Collected.Branch.Base != strings.Repeat("b", 40) || spec.Collected.Tip != strings.Repeat("a", 40) || repo.TakesOver != spec.Collected.Branch.Name || repo.Builder != "api" || repo.Origin != nil {
		t.Errorf("judged %+v of %+v", spec.Collected, repo)
	}
	if spec.RunID != mergedTry || spec.RunDir != m.f.Paths.FailToPassTry("proj", mergedTicket, mergedTry) || spec.Root != m.f.Paths.Root {
		t.Errorf("the try %q ran in %q", spec.RunID, spec.RunDir)
	}
	if spec.Limits != (gate.Limits{MaxDiffLines: 900, CheckTimeout: 7 * time.Minute}) || spec.Preset.Name != "go" || spec.TicketPrefix != "qa" || spec.AuthorName != AuthorName("api") || spec.Cache != m.f.Paths.Cache("proj") {
		t.Errorf("the spec: %+v", spec)
	}
	opened := policy.AppleTools{Temp: temp}.Openings()
	if !slices.Equal(spec.Apple.Openings(), opened) || got.Verdict == nil || !slices.Equal(got.Verdict.AppleBuildTools, opened) {
		t.Errorf("opened for Apple's build tools %v, kept as %+v", spec.Apple.Openings(), got.Verdict)
	}

	m = newMerged(t)
	m.tk.Limits = &config.Limits{CheckTimeout: config.Duration(11 * time.Minute)}
	m.ran(mergedRunA, 0, nil)
	m.f.Check(t.Context(), m.tk)
	if spec := m.specs[0]; spec.Limits != (gate.Limits{MaxDiffLines: 700, CheckTimeout: 11 * time.Minute}) || spec.Repo.(vcs.BuilderRepo).TakesOver != "" || spec.Apple.On() {
		t.Errorf("with no limits on the record: %+v", spec.Limits)
	}
}

// The bound a look gives, with no check started, is the one the check holds
// itself to, and leaves the run on the base all the time its steps may take,
// each its own limit, however long the look before it took of its own.
func TestACheckIsBoundByItsCommandsAndTheirTimeLimit(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.look = gate.BaseLook{Commands: 3}
	m.ran(mergedRunA, 0, nil)
	bound := m.f.Look(t.Context(), m.tk).Bound
	steps := gate.BaseBound(3, 20*time.Minute)
	if len(m.specs) != 0 || bound < steps+lookLimit {
		t.Fatalf("the bound is %s, want room for the look's %s beside the steps' %s", bound, lookLimit, steps)
	}
	var until time.Time
	m.onRun = func(ctx context.Context, _ gate.Spec) (gate.BaseReport, error) {
		until, _ = ctx.Deadline()
		return baseReported(string(gate.BasePassed), ""), nil
	}
	started := time.Now()
	m.f.Check(t.Context(), m.tk)
	if left := until.Sub(started); left < bound || left > bound+time.Minute {
		t.Errorf("the check was held to %s, want %s", left, bound)
	}
}
