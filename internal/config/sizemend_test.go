package config

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The project's rules past their size limit are cut to what each asks and why,
// or lose the steps of one kind of work to its skill, with the table of a rule
// that goes whole. They are read from one file, so no folder
// is offered, as it is for a file of the same path in a code repository's
// .saasy folder, which holds no rules.
func TestTheSizeMendOfTheProjectsRulesIsNoFolder(t *testing.T) {
	const file = "rules/project.md"
	mend := SizeMend(file, false)
	testutil.SaysEach(t, "the mend of the project's rules", mend, "what to do", "why", "skill", "table", "rules/roles.toml")
	if strings.Contains(mend, "folder") {
		t.Errorf("the mend of the project's rules offers a folder, which nothing reads rules from: %s", mend)
	}
	testutil.SaysEach(t, "the mend of the same path in a code repository", SizeMend(file, true), "split it", "folder", "project/", "index.md")
}

// A file past its size limit is mended by its kind: the studio's index kept
// to pointers, the plan shrunk by its tracks, a living spec split into two
// areas, track work moved out of the project's handoff, a track's file
// cut to what is current, a decision written as two or
// its status line cut to pointers, a skill's SKILL.md and its other files
// split beside them, and the gotchas, a criteria or domain file, an old
// spec, and a path of no kind split into a folder of the same name. A code
// repository's .saasy folder takes its own kinds' mends, and the folder split
// for every other path, a track's or a skill's among them.
func TestTheSizeMendIsByKindOfFile(t *testing.T) {
	mend := SizeMend("handoff.md", false)
	testutil.SaysEach(t, "the project's handoff", mend, "move what belongs to a track", "into that track's handoff", "cut the rest to what is current")
	if strings.Contains(mend, "folder") {
		t.Errorf("the project's handoff must stay one file: %s", mend)
	}
	const (
		index     = "move detail into the files it points to, keeping it a page of pointers"
		decision  = "if it is new, write it as two decisions; if its status line grew it, cut that line to short pointers naming the decisions that revise it, keeping who decided, the layer, and what it rests on, each entry with no decision of its own first written as one"
		board     = "shrink it by ending, dropping, or merging tracks"
		living    = "split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in blueprints/specs/retired.toml, and where it does not, write the spec as two areas, each numbering its own"
		track     = "cut it to what is current: move settled text with no code behind it into the decisions or the living specs, and keep a spec change waiting for its code in the track until its ticket takes it"
		skill     = "move detail into files beside it that it names"
		skillPart = "split it into parts beside it"
	)
	folder := func(name string) string {
		return "split it into a folder of the same name beside it, " + name + "/, holding its index.md and its parts"
	}
	for _, c := range []struct {
		file string
		repo bool
		want string
	}{
		{"blueprints/index.md", false, index},
		{"tracks/plan.toml", false, board},
		{"tracks/plan.md", false, "shrink tracks/plan.toml, which it is written from, by ending, dropping, or merging tracks"},
		{"blueprints/specs/runner.md", false, living},
		{"blueprints/specs/S-" + "002-thing.md", false, folder("S-" + "002-thing")},
		{"tracks/first/steps.md", false, track},
		{"tracks/first/track.md", false, track},
		{"tracks/first/handoff.md", false, track},
		{"blueprints/decisions/2026-01-02-a.md", false, decision},
		{"blueprints/gotchas.md", false, folder("gotchas")},
		{"blueprints/gotchas/git.md", false, folder("git")},
		{"criteria/tiers.md", false, folder("tiers")},
		{"criteria/marks/levels.md", false, folder("levels")},
		{"blueprints/domain/glossary.md", false, folder("glossary")},
		{"skills/builder/testing/SKILL.md", false, skill},
		{"skills/builder/testing/examples.md", false, skillPart},
		{"blueprints/notes/kept.md", false, folder("kept")},

		{"blueprints/index.md", true, index},
		{"blueprints/decisions/2026-01-02-a.md", true, decision},
		{"blueprints/gotchas.md", true, folder("gotchas")},
		{"blueprints/specs/runner.md", true, "split it into two specs by part"},
		{"blueprints/architecture.md", true, "move a part into a spec of its own in the specs folder beside it"},
		{"blueprints/contracts.md", true, "move each part's contracts into that part's spec in the specs folder beside it"},
		{"tracks/first/steps.md", true, folder("steps")},
		{"handoff.md", true, folder("handoff")},
		{"skills/builder/testing/SKILL.md", true, folder("SKILL")},
		{"blueprints/notes/kept.md", true, folder("kept")},
	} {
		if got := SizeMend(c.file, c.repo); got != c.want {
			t.Errorf("%s (repo %v): %q, want %q", c.file, c.repo, got, c.want)
		}
	}
}

// An old spec's name is an S-number's, a file's or a folder's, and a living
// spec's is none: the one test the sync, preflight, and the size mend take.
func TestAnOldSpecIsNamedByItsSNumber(t *testing.T) {
	for name, old := range map[string]bool{
		"S-" + "001": true, "S-" + "002-thing.md": true, "S-" + "1.md": true,
		"runner.md": false, "S-.md": false, "S-x.md": false, "s-" + "001.md": false, "S": false, "index.md": false,
	} {
		if got := OldSpecName(name); got != old {
			t.Errorf("%s: an old spec's name %v, want %v", name, got, old)
		}
	}
}
