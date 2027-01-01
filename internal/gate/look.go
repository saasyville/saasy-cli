package gate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// BaseSkip is why there is nothing to judge on the base.
type BaseSkip string

const (
	// SkipNoTestCommand is a repo whose settings name no test command.
	SkipNoTestCommand BaseSkip = "no test command"
	// SkipNoTestFile is a branch that adds or changes no test file.
	SkipNoTestFile BaseSkip = "no test file"
	// SkipOnlyTests is a branch that changes test files and nothing else but
	// notes in saasy's own folder.
	SkipOnlyTests BaseSkip = "only test files"
)

// words is the skip as a result's detail says it.
func (s BaseSkip) words() string {
	switch s {
	case SkipNoTestCommand:
		return "the repo names no test command"
	case SkipNoTestFile:
		return "the branch adds or changes no test file"
	case SkipOnlyTests:
		return "the branch changes test files and nothing else but notes in saasy's own folder, so there is no change for them to be tests of"
	}
	return string(s)
}

// basePlan is what a run on the base does: skip it, or run cmds, each with
// tests, the test files the branch adds or changes, laid over the base.
type basePlan struct {
	skip  BaseSkip
	tests []string
	cmds  []Command
}

// planOnBase plans a run on the base from the settings there and the branch's
// changes. It needs a test command, test files the branch adds or changes, and
// a change beside them for the tests to be about.
func planOnBase(t Testing, changes []vcs.Change) basePlan {
	if t.Test == "" {
		return basePlan{skip: SkipNoTestCommand}
	}
	var tests []string
	onlyTests := true
	for _, ch := range changes {
		switch {
		case t.testFiles.match(ch.Path):
			if ch.Status != "D" {
				tests = append(tests, ch.Path)
			}
		case strings.HasPrefix(ch.Path, saasyFolder+"/") && strings.HasSuffix(ch.Path, ".md"):
			// saasy's own folder in the repo holds knowledge, in Markdown: a
			// ticket that adds tests and writes down what it learned has still
			// changed nothing for the tests to be about. Anything else put
			// there, a script say, is a change like any other.
		default:
			onlyTests = false
		}
	}
	switch {
	case len(tests) == 0:
		return basePlan{skip: SkipNoTestFile}
	case onlyTests:
		return basePlan{skip: SkipOnlyTests}
	}
	cmds := t.testCommands()
	cmds[0].Check = CheckAntiCheat
	for i := 1; i < len(cmds); i++ {
		cmds[i].Check = baseTier(i)
	}
	return basePlan{tests: tests, cmds: cmds}
}

// baseTier names the check of test tier n's run on the base.
func baseTier(n int) string { return fmt.Sprintf("%s-tier-%d", CheckAntiCheat, n) }

// OnBase tells whether a check's name is a run on the base's: CheckAntiCheat,
// or a tier's. A gate that ran the base beside the branch, as an older run's
// record may hold, has such a result.
func OnBase(check string) bool {
	if check == CheckAntiCheat {
		return true
	}
	n, err := strconv.Atoi(strings.TrimPrefix(check, CheckAntiCheat+"-tier-"))
	return err == nil && n >= 1 && baseTier(n) == check
}

// BaseLook is what a run on the base would do: skip it for the reason Skip, or
// run as many test commands as Commands counts.
type BaseLook struct {
	Skip     BaseSkip
	Commands int
}

// LookOnBase tells what RunOnBase would do with a collected branch, by the
// same plan, and runs none of it: it reads the branch's changes and the
// settings at the base, and writes nothing. The error is the read's own: a
// *vcs.NotVerifiedError, a *TestingRefusal, or a read that failed.
func LookOnBase(ctx context.Context, repo Repo, c vcs.Collected) (BaseLook, error) {
	changes, err := repo.Changes(ctx, c)
	if err != nil {
		return BaseLook{}, err
	}
	s, err := ReadTesting(ctx, repo, c.Branch.Base)
	if err != nil {
		return BaseLook{}, fmt.Errorf("%s at the base commit %s: %w", s.File, shortID(c.Branch.Base), err)
	}
	p := planOnBase(s.Testing, changes)
	return BaseLook{Skip: p.skip, Commands: len(p.cmds)}, nil
}

// What a stage takes beside its checkout and its command, which are each held
// to the time limit of one check, and its boundary check, held to
// proofTimeout.
const (
	// stageWaits is every wait a stopped step is given before it is killed, in
	// one stage: git's, the developer tools' lookup's, the boundary check's,
	// the command's, and the sweep after it.
	stageWaits = 10*time.Second + 5*time.Second + 2*commandWait + sweepWait
	// toolLookup is the limit runner.DeveloperBin holds itself to.
	toolLookup = 30 * time.Second
	// unheld is for what has no limit of its own: a stage's folders made and
	// deleted, and, once a run, the branch's changes and the settings read.
	unheld = 2 * time.Minute
)

// BaseBound is a time that a run on the base of that many test commands ends
// inside where each of its steps keeps its own limit, checkTimeout being the
// time limit of one check. RunOnBase does not hold itself to it: a caller
// gives it a context that ends there.
func BaseBound(commands int, checkTimeout time.Duration) time.Duration {
	return unheld + time.Duration(commands)*stageBound(checkTimeout)
}

// stageBound is a time that one command's stage ends inside where each of its
// steps keeps its own limit.
func stageBound(checkTimeout time.Duration) time.Duration {
	return 2*checkTimeout + proofTimeout + toolLookup + stageWaits + unheld
}
