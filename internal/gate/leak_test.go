package gate

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/scan"
)

// A decision number built from parts, so that no line of this file is one:
// the scan reads every later change of it too.
var aDecision = "D-" + "130"

// allowing is an allow-list of one entry.
func allowing(text, file string) string {
	return fmt.Sprintf("[[entry]]\ntext = %q\nfile = %q\nwhy = \"kept\"\n", text, file)
}

// The gate's leak scan reads the lines the branch adds alone, by the
// allow-list the base commit holds: a hit is the work's and the commands
// still run after it; the allow-list touched, stale, or unusable is the
// Chief's and ends the run; lines or a list that cannot be read are the
// machine's. Where the scan fails more than one way, the Chief's failure is
// the one marked over the machine's, and the machine's over the work's.
func TestTheGatesLeakScanJudgesTheBranchsAddedLinesAlone(t *testing.T) {
	withHit := func(base map[string]string) map[string]string {
		base["notes.txt"] = "kept " + aDecision + "\nplain\n"
		return base
	}
	unreadList := func(f *fixture) {
		f.repo.fileErrAt = map[string]error{scan.AllowFile: errors.New("git cat-file: bad object")}
	}
	for _, c := range []struct {
		name   string
		base   map[string]string
		change func(tip map[string]string)
		words  []string
		// setup, when set, changes the fixture before the gate runs.
		setup func(f *fixture)
		// mend is "" for a pass; find, what the check's sentence names; and
		// out, what its output file names besides, find where it is "".
		mend, find, out string
	}{
		{name: "a hit in an added line", base: repoBase(), change: func(tip map[string]string) {
			tip["greeting.txt"] = "hello\nas " + aDecision + " says\n"
		}, mend: MendWork, find: `greeting.txt:2: a decision number, "` + aDecision + `"`},
		{name: "a ticket ID of the project's prefix", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// see qa-3f9a1c2\n"
		}, mend: MendWork, find: `new.go:1: a ticket ID, "qa-3f9a1c2"`},
		{name: "a private word in another letter case", base: repoBase(), words: []string{"zorblax"}, change: func(tip map[string]string) {
			tip["new.go"] = "// built on Zorblax\n"
		}, mend: MendWork, find: `new.go:1: a private word, "Zorblax"`},
		{name: "a hit under .saasy/", base: repoBase(), change: func(tip map[string]string) {
			tip[".saasy/blueprints/notes.md"] = "From " + aDecision + ".\n"
		}, mend: MendWork, find: `.saasy/blueprints/notes.md:1: a decision number`},
		{name: "a hit in an unchanged line", base: withHit(repoBase()), change: func(tip map[string]string) {
			tip["notes.txt"] = "kept " + aDecision + "\nplain, and edited\n"
		}},
		{name: "a deleted line", base: withHit(repoBase()), change: func(tip map[string]string) {
			tip["notes.txt"] = "plain\n"
		}},
		{name: "a binary file", base: repoBase(), change: func(tip map[string]string) {
			tip["logo.bin"] = "\x00" + aDecision + "\n"
		}},
		{name: "an ex- ticket ID", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// see ex-3f9a1c2\n"
		}},
		{name: "a hit the base's allow-list names in its file", base: func() map[string]string {
			b := repoBase()
			b[scan.AllowFile] = allowing(aDecision, "new.go")
			return b
		}(), change: func(tip map[string]string) { tip["new.go"] = "// " + aDecision + "\n" }},
		{name: "a hit the base's allow-list names in another file", base: func() map[string]string {
			b := withHit(repoBase())
			b[scan.AllowFile] = allowing(aDecision, "notes.txt")
			return b
		}(), change: func(tip map[string]string) { tip["new.go"] = "// " + aDecision + "\n" }, mend: MendWork, find: "new.go:1"},
		{name: "a hit the branch's own allow-list names", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// " + aDecision + "\n"
			tip[scan.AllowFile] = allowing(aDecision, "new.go")
		}, mend: MendChief, find: "the branch changes the allow-list, " + scan.AllowFile + " (added)"},
		{name: "a hit the branch's own allow-list names is still a hit", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// " + aDecision + "\n"
			tip[scan.AllowFile] = allowing(aDecision, "new.go")
		}, mend: MendChief, find: "the branch changes the allow-list", out: "\nnew.go:1: a decision number"},
		{name: "a branch that deletes the allow-list", base: func() map[string]string {
			b := withHit(repoBase())
			b[scan.AllowFile] = allowing(aDecision, "notes.txt")
			return b
		}(), change: func(tip map[string]string) { delete(tip, scan.AllowFile) }, mend: MendChief, find: "(deleted)"},
		{name: "an entry that matches nothing at the branch's commit", base: func() map[string]string {
			b := withHit(repoBase())
			b[scan.AllowFile] = allowing(aDecision, "notes.txt")
			return b
		}(), change: func(tip map[string]string) { tip["notes.txt"] = "plain\n" }, mend: MendChief, find: "matches nothing at the branch's commit"},
		{name: "an allow-list at the base that cannot be read", base: func() map[string]string {
			b := repoBase()
			b[scan.AllowFile] = "[[entry]]\ntext = \"x\"\n"
			return b
		}(), change: func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" }, mend: MendChief, find: "cannot be used"},
		{name: "an entry whose text is in its file and no hit there", base: func() map[string]string {
			b := withHit(repoBase())
			b[scan.AllowFile] = allowing(aDecision, "notes.txt") + allowing("plain", "notes.txt")
			return b
		}(), change: func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" }, mend: MendChief, find: `the allow-list's entry for "plain" in notes.txt matches nothing at the branch's commit`},
		{name: "an allow-list at the base whose read failed", base: repoBase(), setup: unreadList, change: func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
		}, mend: MendMachine, find: "the allow-list " + scan.AllowFile + " could not be read from the base commit"},
		{name: "the Chief's failure over the machine's", base: repoBase(), setup: func(f *fixture) { f.repo.linesErr = errors.New("git died") }, change: func(tip map[string]string) {
			tip[scan.AllowFile] = allowing(aDecision, "new.go")
		}, mend: MendChief, find: "the branch changes the allow-list", out: "problem: the lines the branch adds could not be read: git died"},
		{name: "the machine's failure over the work's", base: repoBase(), setup: unreadList, change: func(tip map[string]string) {
			tip["greeting.txt"] = "hello\nas " + aDecision + " says\n"
		}, mend: MendMachine, find: "could not be read from the base commit", out: `greeting.txt:2: a decision number, "` + aDecision + `"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			f.spec.PrivateWords, f.spec.OldIDForms = c.words, true
			if c.setup != nil {
				c.setup(f)
			}
			rep := f.run(t)
			res := result(t, rep, CheckLeakScan)
			out := c.out
			if out == "" {
				out = c.find
			}
			if res.Mend != c.mend || res.Passed != (c.mend == "") || rep.Passed != (c.mend == "") || !strings.Contains(res.Detail, c.find) || !strings.Contains(output(t, res), out) {
				t.Fatalf("want mend %q, the sentence naming %q and the output file %q:%s\n%s", c.mend, c.find, out, describe(rep), output(t, res))
			}
			// The commands run after a hit, so the round sees every failure at
			// once, and after no other failure of the scan.
			ran := has(rep, CheckTest) && has(rep, CheckLint)
			if ran != (c.mend == "" || c.mend == MendWork) {
				t.Errorf("the commands ran: %v:%s", ran, describe(rep))
			}
			if c.mend == MendWork && !result(t, rep, CheckTest).Passed {
				t.Errorf("the test command after a hit:%s", describe(rep))
			}
		})
	}
}

// What the scan could not read is the machine's to mend, gated again, and
// ends the run.
func TestTheLeakScanThatCannotReadTheLinesIsTheMachines(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	f.repo.linesErr = errors.New("git died")
	rep := f.run(t)
	if res := result(t, rep, CheckLeakScan); res.Passed || res.Mend != MendMachine || !strings.Contains(res.Detail, "git died") || has(rep, CheckTest) {
		t.Errorf("an unread diff:%s", describe(rep))
	}
}
