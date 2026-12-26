package gate

import (
	"context"
	"errors"
	"slices"
)

// MachineVerdict is what a machine test says of the machine: whether the
// repo's tests, known to pass at a commit, pass there on it now.
type MachineVerdict string

const (
	// MachinePassed says every test command ran to its end and passed.
	MachinePassed MachineVerdict = "passed"
	// MachineFailed says at least one ran to its end and exited with a failure,
	// whatever the others did.
	MachineFailed MachineVerdict = "failed"
	// MachineNotJudged says none failed and not every one passed: one could not
	// be judged or was never run, the settings could not be read or used, or
	// they name no test command.
	MachineNotJudged MachineVerdict = "not judged"
)

// MachineReport is what a machine test found, its commands, results, notes,
// and folder as BaseReport's are.
type MachineReport struct {
	Verdict  MachineVerdict
	Commands []BaseCommand
	Results  []Result
	Notes    []string
	Dir      string
}

// MachineTest runs the test commands of the base commit's settings, the test
// command and then each tier, on the branch's verified commit, each in a stage
// and a boundary of its own, and nothing else of a gate: no check from the
// diff, no lint, typecheck, or contract check. It tells a machine that can no
// longer run the repo's tests from a branch whose tests prove nothing. Its spec
// is Run's, with a run directory no gate ran in, and no gate goes by it. The
// error is Run's: the run could not begin.
func (g *Gate) MachineTest(ctx context.Context, spec Spec) (out MachineReport, err error) {
	var rep Report
	r, err := g.begin(spec, &rep)
	if err != nil {
		return MachineReport{}, err
	}
	// Deferred for what RunOnBase defers it for.
	defer func() {
		r.close()
		out.Results, out.Notes, out.Dir = rep.Results, rep.Notes, rep.Dir
	}()
	return r.onTip(ctx), nil
}

// onTip is MachineTest's work, as onBase is RunOnBase's.
func (r *run) onTip(ctx context.Context) MachineReport {
	base := r.spec.Collected.Branch.Base
	s, err := ReadTesting(ctx, r.spec.Repo, base)
	if err != nil {
		r.fail(CheckGateFile, settingsMender(err), "%s at the base commit %s could not be read or used, so no test command was run: %v", s.File, shortID(base), err)
		return MachineReport{Verdict: MachineNotJudged}
	}
	if s.Testing.Test == "" {
		r.add(Result{Check: CheckTest, Skipped: true, Detail: "not run: " + SkipNoTestCommand.words()}, "")
		return MachineReport{Verdict: MachineNotJudged}
	}
	out := MachineReport{Verdict: MachinePassed}
	for _, cmd := range s.Testing.testCommands() {
		ended := r.runOnTip(ctx, cmd)
		out.Commands = append(out.Commands, ended)
		switch {
		case ended.End == BaseFailed:
			out.Verdict = MachineFailed
		case ended.End != BasePassed && out.Verdict == MachinePassed:
			out.Verdict = MachineNotJudged
		}
	}
	return out
}

// settingsMender is who can mend settings at the base commit that a run on the
// base or a machine test could not go by: the Chief, a file that cannot be
// used, and the machine, one that could not be read.
func settingsMender(err error) string {
	var refused *TestingRefusal
	if errors.As(err, &refused) && (refused.Why == RefusedUnusable || refused.Why == RefusedGateOnly) {
		return MendChief
	}
	return MendMachine
}

// runOnTip runs one command on the verified commit, in a stage of its own.
func (r *run) runOnTip(ctx context.Context, cmd Command) BaseCommand {
	st, ok := r.stage(ctx, cmd.Check, r.spec.Collected.Tip, nil)
	if !ok {
		return r.notRun(cmd.Line)
	}
	check := &CommandCheck{Label: cmd.Check, Line: cmd.Line, stage: st}
	r.tell(Progress{Check: cmd.Check, Started: true, Line: cmd.Line})
	res, oc := check.exec(ctx, st.checkout, cmd.Check)
	r.add(res, "")
	r.remove(st)
	return commandEnded(cmd.Line, endOn(oc), res.Mend)
}

// notRun is a command whose stage was not set up or not proven: the stage's
// boundary check, the last result added, says who can mend it.
func (r *run) notRun(line string) BaseCommand {
	return commandEnded(line, BaseNotRun, r.rep.Results[len(r.rep.Results)-1].Mend)
}

// commandEnded is how a command ended, with who can mend an end that is
// neither a failure nor a pass.
func commandEnded(line string, end BaseEnd, mend string) BaseCommand {
	if end == BaseFailed || end == BasePassed {
		mend = ""
	}
	return BaseCommand{Line: line, End: end, Mend: mend}
}

// Mender is who can mend how a test command ended, as a value to decide by
// (BaseCommand.Mender).
type Mender string

const (
	// MenderNone is a command that failed or passed: its end needs no mending.
	MenderNone    Mender = ""
	MenderWork    Mender = MendWork
	MenderChief   Mender = MendChief
	MenderMachine Mender = MendMachine
)

// Mender is who can mend the command's end.
func (c BaseCommand) Mender() Mender { return Mender(c.Mend) }

// menders are who can mend each end, as CommandCheck.exec and run.stage mark
// it. An end that is not here is none of a command's.
var menders = map[BaseEnd][]Mender{
	BaseFailed:   {MenderNone},
	BasePassed:   {MenderNone},
	BaseTimedOut: {MenderChief},
	// A signal is the work's, and every other cause the machine's.
	BaseUnjudged: {MenderWork, MenderMachine},
	BaseNotRun:   {MenderMachine},
}

// MendedBy tells whether m can stand beside the end e of a command: false for
// a pair no run gives.
func (e BaseEnd) MendedBy(m Mender) bool { return slices.Contains(menders[e], m) }
