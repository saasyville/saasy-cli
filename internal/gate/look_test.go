package gate

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The look answers as the run on the base then does, by the same skip and the
// same number of commands, and makes no checkout, folder, or process.
func TestTheLookOnTheBaseAnswersAsTheRunThereDoes(t *testing.T) {
	noTest := with(map[string]string{File: "lint = \"sh lint.sh\"\n"})
	for name, c := range map[string]struct {
		base   map[string]string
		change func(tip map[string]string)
		want   BaseLook
	}{
		"one test command":          {repoBase(), good, BaseLook{Commands: 1}},
		"a test command and a tier": {tieredBase(), good, BaseLook{Commands: 2}},
		"no test command":           {noTest, good, BaseLook{Skip: SkipNoTestCommand}},
		"no settings":               {map[string]string{"greeting.txt": "hello\n"}, good, BaseLook{Skip: SkipNoTestCommand}},
		"no test file":              {repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" }, BaseLook{Skip: SkipNoTestFile}},
		"a test file only deleted":  {repoBase(), func(tip map[string]string) { delete(tip, "regression/bug_test.sh") }, BaseLook{Skip: SkipNoTestFile}},
		"test files and notes alone": {repoBase(), func(tip map[string]string) {
			tip["more_test.sh"] = "true\n"
			tip[".saasy/blueprints/note.md"] = "a note\n"
		}, BaseLook{Skip: SkipOnlyTests}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			got, err := LookOnBase(t.Context(), f.repo, f.spec.Collected)
			if err != nil || got != c.want {
				t.Errorf("the look answers %+v, %v; want %+v", got, err, c.want)
			}
			if _, err := os.Lstat(f.spec.RunDir); !errors.Is(err, os.ErrNotExist) || len(f.repo.snapshots) != 0 || f.calls("srt-calls") != 0 {
				t.Errorf("the look left a run directory (%v), made checkouts %v, or started a process", err, f.repo.snapshots)
			}
			ran, err := f.gate.RunOnBase(t.Context(), f.spec)
			if err != nil || ran.Skip != c.want.Skip || len(ran.Commands) != c.want.Commands || (ran.Verdict == BaseSkipped) != (c.want.Skip != "") {
				t.Errorf("the run answers %q, skipped for %q, with %d commands, %v; the look said %+v", ran.Verdict, ran.Skip, len(ran.Commands), err, c.want)
			}
			if c.want.Skip != "" && !strings.Contains(ran.Results[0].Detail, skipFacts[c.want.Skip]) {
				t.Errorf("the skip is said as %q, want it to hold %q", ran.Results[0].Detail, skipFacts[c.want.Skip])
			}
		})
	}
}

// skipFacts is the fact each skip's words carry.
var skipFacts = map[BaseSkip]string{SkipNoTestCommand: "no test command", SkipNoTestFile: "no test file", SkipOnlyTests: "nothing else"}

// Each skip has words of its own beside its value.
func TestEachSkipOnTheBaseIsSaidInItsOwnWords(t *testing.T) {
	for skip, fact := range skipFacts {
		if words := skip.words(); words == string(skip) || !strings.Contains(words, fact) {
			t.Errorf("%q is said as %q, want it to hold %q", skip, words, fact)
		}
	}
}

// What the look could not read keeps its type: a commit no longer held as
// verified, settings that cannot be used, and a read that failed.
func TestTheLookOnTheBaseKeepsTheTypeOfWhatItCouldNotRead(t *testing.T) {
	unread := errors.New("git cat-file: the disk went away")
	look := func(base map[string]string, set func(r *fakeRepo)) error {
		f := newFixture(t, base, good)
		set(f.repo)
		got, err := LookOnBase(t.Context(), f.repo, f.spec.Collected)
		if err == nil || got != (BaseLook{}) {
			t.Errorf("want an error alone, got %+v, %v", got, err)
		}
		return err
	}
	var gone *vcs.NotVerifiedError
	if err := look(repoBase(), func(r *fakeRepo) { r.changesErr = &vcs.NotVerifiedError{Why: vcs.NotVerifiedYet} }); !errors.As(err, &gone) {
		t.Errorf("a commit no longer held is answered %v", err)
	}
	var refused *TestingRefusal
	if err := look(with(map[string]string{File: "test = 3\n"}), func(*fakeRepo) {}); !errors.As(err, &refused) || refused.Why != RefusedUnusable || !strings.Contains(err.Error(), File) {
		t.Errorf("settings that cannot be used are answered %v", err)
	}
	if err := look(gateBase(), func(r *fakeRepo) { r.fileErrAt = map[string]error{File: unread} }); !errors.Is(err, unread) || errors.As(err, new(*TestingRefusal)) || errors.As(err, &gone) {
		t.Errorf("a read that failed is answered %v", err)
	}
}

// A check is a run on the base's by its whole name alone.
func TestTheChecksOfARunOnTheBaseAreKnownByName(t *testing.T) {
	for name, want := range map[string]bool{
		"anti-cheat": true, "anti-cheat-tier-1": true, "anti-cheat-tier-12": true,
		"anti-cheat-tier-0": false, "anti-cheat-tier-01": false, "anti-cheat-tier-": false, "anti-cheat-tier-x": false,
		"boundary-anti-cheat": false, "test": false, "test-tier-1": false, "": false,
	} {
		if OnBase(name) != want {
			t.Errorf("OnBase(%q) = %v", name, !want)
		}
	}
}

// The bound holds every limit a stage's steps are held to, for each command,
// and time beside them: the checkout and the command each a check's limit, the
// boundary check, the developer tools' lookup, and the wait after each.
func TestTheBoundOfARunOnTheBaseHoldsEveryStepsOwnLimit(t *testing.T) {
	const check = 45 * time.Minute
	wait := (&stage{}).command(t.Context(), "true").WaitDelay
	// git's wait is internal/vcs's, and the lookup's internal/runner's.
	held := check + 10*time.Second + (30+5)*time.Second + proofTimeout + wait + check + wait + sweepWait
	for commands := 1; commands <= 4; commands++ {
		if got, least := BaseBound(commands, check), time.Duration(commands)*(held+time.Minute); got < least {
			t.Errorf("%d commands are bound to %s, under the %s their steps may take", commands, got, least)
		}
	}
	if one, two := BaseBound(1, check), BaseBound(2, check); two-one < held || BaseBound(1, 2*check)-one != 2*check {
		t.Errorf("the bound does not grow by a stage's limits: %s, %s", one, two)
	}
}
