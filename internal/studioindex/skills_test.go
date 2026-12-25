package studioindex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

const (
	architectPlan = "skills/architect/plan/SKILL.md"
	builderPlan   = "skills/builder/plan/SKILL.md"
	sharedPlan    = "skills/shared/plan/SKILL.md"
)

// sizedSkill is a valid skill named plan of n bytes.
func sizedSkill(n int) string {
	head := skillHeader("plan")
	return head + strings.Repeat("a", n-len(head))
}

// studioWith is a studio holding files, each path mapped to its text.
func studioWith(t *testing.T, files map[string]string) string {
	t.Helper()
	studio := t.TempDir()
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, name), text)
	}
	return studio
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// holdTo holds problems to the files and kinds wanted, in their order.
func holdTo(t *testing.T, problems []Problem, want ...Problem) {
	t.Helper()
	same := func(got, want Problem) bool { return got.File == want.File && got.Kind == want.Kind }
	if !slices.EqualFunc(problems, want, same) {
		t.Fatalf("found %+v, want %+v", problems, want)
	}
}

// Every cause the skill package gives has a kind, the facts of its words, and
// a mend of its own, told by the role where what a person can do differs.
func TestEveryCauseOfARefusedSkillHasItsKindFactsAndMend(t *testing.T) {
	file := func(at, text string) *skill.Refusal {
		_, _, why := skill.CheckFile(at, []byte(text))
		return why
	}
	names := skill.Names{}
	names.Add(architectPlan, "plan")
	twice := names.Add(sharedPlan, "plan")
	type row struct {
		folder            string
		why               *skill.Refusal
		kind              Kind
		text, mend, never []string
	}
	rows := map[skill.Cause][]row{
		skill.TooLarge: {
			{"architect", skill.CheckSize(16385), PastLimit, []string{"16385", "16384", "bytes"}, []string{"shorten", "two skills", "files beside it"}, nil},
			{"builder", skill.CheckSize(16385), PastLimit, []string{"16385"}, []string{"shorten", "two skills"}, []string{"beside"}},
			{"shared", skill.CheckSize(16385), PastLimit, []string{"16385"}, []string{"shorten", "two skills"}, []string{"beside"}},
		},
		skill.BadForm: {{"builder", file(builderPlan, skillHeader(strings.Repeat("a", 65))), NotPlain,
			[]string{strings.Repeat("a", 65), "lowercase"}, []string{"name", "lower-case letters, digits, and dashes", "starting with a letter", "64 characters", "one-line description", "shell blocks"}, nil}},
		skill.WrongFolder: {{"builder", file(builderPlan, skillHeader("read")), Shape, []string{`"read"`, `"plan"`}, []string{"name", "folder", "match"}, nil}},
		skill.LinkedDir:   {{"", skill.CheckFolder(fs.ModeSymlink, false), Link, []string{"link", "skills directory"}, []string{"plain folder"}, []string{"plain file"}}},
		skill.LinkedSkill: {{"", skill.CheckFolder(fs.ModeSymlink, true), Link, []string{"link"}, []string{"plain folder", "plain file", "README.md"}, nil}},
		skill.LinkedFile:  {{"", skill.CheckPlain(fs.ModeSymlink), Link, []string{"link", "SKILL.md"}, []string{"plain file"}, []string{"folder"}}},
		skill.NotAFile:    {{"", skill.CheckPlain(fs.ModeDir), Unreadable, []string{"not a regular file"}, []string{"SKILL.md", "plain file"}, []string{"link"}}},
		skill.Duplicate: {
			{"architect", twice, NameTaken, []string{`"plan"`, architectPlan, sharedPlan}, []string{"rename", "folder", "architect"}, []string{"builder"}},
			{"builder", twice, NameTaken, []string{`"plan"`}, []string{"rename", "builder"}, []string{"architect"}},
			{"shared", twice, NameTaken, []string{`"plan"`}, []string{"rename", "architect", "builder"}, nil},
		},
	}
	mends := map[string]skill.Cause{}
	for cause := range skill.Causes {
		if len(rows[cause]) == 0 {
			t.Errorf("cause %d has no row", cause)
		}
		for _, tc := range rows[cause] {
			if tc.why == nil || tc.why.Cause != cause {
				t.Fatalf("cause %d: the refusal is %+v", cause, tc.why)
			}
			p := skillProblem(tc.folder, tc.why)
			if p.Kind != tc.kind {
				t.Errorf("cause %d: kind %s, want %s", cause, p.Kind, tc.kind)
			}
			testutil.SaysEach(t, "the words of "+p.Text, p.Text, tc.text...)
			testutil.SaysEach(t, "the mend of "+p.Text, p.Mend, append(tc.mend, "sync again")...)
			for _, never := range tc.never {
				if strings.Contains(p.Mend, never) {
					t.Errorf("cause %d in %q: the mend says %q: %s", cause, tc.folder, never, p.Mend)
				}
			}
			if other, taken := mends[p.Mend]; taken && other != cause {
				t.Errorf("causes %d and %d have one mend: %s", other, cause, p.Mend)
			}
			mends[p.Mend] = cause
		}
	}
}

func TestASkillFileThatIsNoPlainFileIsRefused(t *testing.T) {
	for row, put := range map[string]func(string) error{
		"a folder": func(at string) error { return os.Mkdir(at, 0o755) },
		"a pipe":   func(at string) error { return syscall.Mkfifo(at, 0o644) },
	} {
		t.Run(row, func(t *testing.T) {
			studio := studioWith(t, map[string]string{"skills/builder/plan/template.md": "beside"})
			if err := put(filepath.Join(studio, builderPlan)); err != nil {
				t.Fatal(err)
			}
			res := Limits(studio, Change{Paths: []string{builderPlan}}, builtinBudgets)
			holdTo(t, res.Problems, Problem{File: builderPlan, Kind: Unreadable})
			testutil.SaysEach(t, row, res.Problems[0].Mend, "plain file")
		})
	}
}

// git lists the files in a folder and never the folder, and the file that was
// there as removed: a SKILL.md made a folder is one problem all the same, at
// the SKILL.md. One the last synced commit holds is left alone, its files
// judged by their tier, also where a commit or a staging since had changed it.
func TestASkillFileMadeAFolderIsRefusedOnceAtTheSkillFile(t *testing.T) {
	studio := studioWith(t, map[string]string{builderPlan + "/notes.md": "notes", builderPlan + "/more.md": lines(501)})
	below := []string{builderPlan + "/more.md", builderPlan + "/notes.md"}
	for row, paths := range map[string][]string{
		"a new folder":                    below,
		"a folder in place of the file":   append([]string{builderPlan}, below...),
		"the file listed after the files": append(slices.Clone(below), builderPlan),
	} {
		res := Limits(studio, Change{Paths: paths}, builtinBudgets)
		t.Run(row, func(t *testing.T) { holdTo(t, res.Problems, Problem{File: builderPlan, Kind: Unreadable}) })
	}
	held := Change{Paths: append([]string{builderPlan}, below...), Held: map[string]string{builderPlan: "0"}, Folders: map[string]bool{builderPlan: true}}
	res := Limits(studio, held, builtinBudgets)
	holdTo(t, res.Problems, Problem{File: below[0], Kind: PastLimit})
}

func TestASkillIsCheckedWhereTheBudgetsCannotBeRead(t *testing.T) {
	studio := studioWith(t, map[string]string{architectPlan: "no front matter", builderPlan: "nor here", "skills/builder/read/SKILL.md": skillHeader("read")})
	broken := func() (templates.Budgets, error) { return templates.Budgets{}, errors.New("the charter does not open") }
	res := Limits(studio, Change{Paths: []string{architectPlan, builderPlan, "skills/builder/read/SKILL.md"}}, broken)
	holdTo(t, res.Problems, Problem{File: architectPlan, Kind: Unreadable}, Problem{File: architectPlan, Kind: NotPlain}, Problem{File: builderPlan, Kind: NotPlain})
	testutil.SaysEach(t, "the budgets", res.Problems[0].Text, "the charter does not open")
}

func TestASkillInABadFormAndPastItsTierIsTwoProblems(t *testing.T) {
	studio := studioWith(t, map[string]string{builderPlan: lines(501)})
	res := Limits(studio, Change{Paths: []string{builderPlan}}, builtinBudgets)
	holdTo(t, res.Problems, Problem{File: builderPlan, Kind: NotPlain}, Problem{File: builderPlan, Kind: PastLimit})
	testutil.SaysEach(t, "the tier", res.Problems[1].Text, "501 lines", "skills tier")
}

func TestASyncedSkillIsJudgedByItsBytesOnlyOnceTheyChange(t *testing.T) {
	studio := studioWith(t, map[string]string{builderPlan: sizedSkill(16385)})
	change := Change{Paths: []string{builderPlan}, Held: map[string]string{builderPlan: blobID([]byte(sizedSkill(16384)))}}
	res := Limits(studio, change, builtinBudgets)
	holdTo(t, res.Problems, Problem{File: builderPlan, Kind: PastLimit})
	testutil.SaysEach(t, "a byte past", res.Problems[0].Text, "16385", "16384")

	change.Held[builderPlan] = blobID([]byte(sizedSkill(16385)))
	if res := Limits(studio, change, builtinBudgets); len(res.Problems) != 0 || len(res.Read) != 0 {
		t.Errorf("the synced bytes put back: %+v, read %v", res.Problems, res.Read)
	}
}

// Of the skills of one name, each pair that some role is handed together is a
// problem; a skill that does not parse, or that the change takes out, has no
// name to take.
func TestASkillsNameIsHeldToTheValidSkillsBesideIt(t *testing.T) {
	plan := skillHeader("plan")
	for _, tc := range []struct {
		row   string
		files map[string]string
		paths []string
		want  [][2]string
	}{
		{"a peer that does not parse", map[string]string{builderPlan: plan, sharedPlan: "no front matter"}, []string{builderPlan}, nil},
		{"a peer whose name is not its folder's", map[string]string{builderPlan: plan, sharedPlan: skillHeader("read")}, []string{builderPlan}, nil},
		{"a peer the change removes", map[string]string{builderPlan: plan}, []string{builderPlan, sharedPlan}, nil},
		{"three, all changed", map[string]string{architectPlan: plan, builderPlan: plan, sharedPlan: plan}, []string{architectPlan, builderPlan, sharedPlan},
			[][2]string{{architectPlan, sharedPlan}, {builderPlan, sharedPlan}}},
		{"three, the shared one changed", map[string]string{architectPlan: plan, builderPlan: plan, sharedPlan: plan}, []string{sharedPlan},
			[][2]string{{sharedPlan, architectPlan}, {sharedPlan, builderPlan}}},
	} {
		t.Run(tc.row, func(t *testing.T) {
			res := Limits(studioWith(t, tc.files), Change{Paths: tc.paths}, builtinBudgets)
			var want []Problem
			for _, pair := range tc.want {
				want = append(want, Problem{File: pair[0], Kind: NameTaken})
			}
			holdTo(t, res.Problems, want...)
			for i, pair := range tc.want {
				testutil.SaysEach(t, tc.row, res.Problems[i].Text, pair[0], pair[1])
			}
		})
	}
}

// Where a link or a plain file stands for a folder, the files git lists as
// removed from it are gone, whatever a lookup through the link would find.
// What stands there is judged as itself.
func TestAPathBelowWhatIsNoFolderAnyMoreIsNotJudged(t *testing.T) {
	const long = 401
	for _, tc := range []struct {
		row, at, gone string
		link          bool
		want          []Problem
	}{
		{"a file for a skill's folder", "skills/builder/plan", builderPlan, false, nil},
		{"a file for another folder", "blueprints/gotchas", "blueprints/gotchas/deep/git.md", false, nil},
		{"a link for another folder", "blueprints/gotchas", "blueprints/gotchas/git.md", true, nil},
		{"a link for a skill's folder", "skills/builder/plan", "skills/builder/plan/git.md", true, []Problem{{File: "skills/builder/plan", Kind: Link}}},
	} {
		t.Run(tc.row, func(t *testing.T) {
			studio := studioWith(t, map[string]string{"elsewhere/git.md": lines(2 * long)})
			if at := filepath.Join(studio, tc.at); tc.link {
				target, err := filepath.Rel(filepath.Dir(tc.at), "elsewhere")
				if err != nil {
					t.Fatal(err)
				}
				symlink(t, target, at)
			} else {
				writeEntry(t, at, "a plain file")
			}
			for _, paths := range [][]string{{tc.at, tc.gone}, {tc.gone, tc.at}} {
				holdTo(t, Limits(studio, Change{Paths: paths}, builtinBudgets).Problems, tc.want...)
			}
		})
	}
	t.Run("a folder that cannot be opened", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root opens every folder")
		}
		studio := studioWith(t, map[string]string{"blueprints/gotchas/git.md": "notes"})
		closed := filepath.Join(studio, "blueprints/gotchas")
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
		res := Limits(studio, Change{Paths: []string{"blueprints/gotchas/git.md"}}, builtinBudgets)
		holdTo(t, res.Problems, Problem{File: "blueprints/gotchas/git.md", Kind: Unreadable})
	})
}

// A path in other letters than the loader's is a skill where the disk leads
// both to one file, named in the problem and compared with the synced commit
// in git's letters.
func TestASkillInOtherLettersIsJudgedWhereTheDiskFoldsThem(t *testing.T) {
	testutil.RequireFoldingDisk(t)
	for _, file := range []string{"skills/builder/plan/skill.md", "skills/Builder/plan/SKILL.md", "Skills/shared/plan/Skill.md"} {
		t.Run(file, func(t *testing.T) {
			studio := studioWith(t, map[string]string{file: "no front matter"})
			res := Limits(studio, Change{Paths: []string{file}}, builtinBudgets)
			holdTo(t, res.Problems, Problem{File: file, Kind: NotPlain})
			if len(res.Read) != 1 || res.Read[0].Path != file {
				t.Errorf("read %+v", res.Read)
			}
			held := map[string]string{file: blobID([]byte("no front matter"))}
			holdTo(t, Limits(studio, Change{Paths: []string{file}, Held: held}, builtinBudgets).Problems)

			writeEntry(t, filepath.Join(studio, file), skillHeader("plan")+lines(501))
			res = Limits(studio, Change{Paths: []string{file}}, func() (templates.Budgets, error) {
				return templates.ParseBudgets([]byte("[[tier]]\nname = \"all\"\nlines = 500\npaths = [\"**/*.md\"]\n"))
			})
			holdTo(t, res.Problems, Problem{File: file, Kind: PastLimit})
			testutil.SaysEach(t, file, res.Problems[0].Mend, config.SizeMend(builderPlan, false))
		})
	}
	for _, link := range []string{"Skills", "skills/Shared", "skills/Builder/plan", "skills/builder/plan/skill.md"} {
		t.Run("a link at "+link, func(t *testing.T) {
			studio := t.TempDir()
			symlink(t, "missing", filepath.Join(studio, link))
			holdTo(t, Limits(studio, Change{Paths: []string{link}}, builtinBudgets).Problems, Problem{File: link, Kind: Link})
		})
	}
}

func TestAPathInOtherLettersIsNoSkillWhereTheLoadersPathIsAnotherFile(t *testing.T) {
	// A file in other letters beside none in the loader's is what a disk that
	// minds letter case holds. No folder handed to a role is named so, so it
	// is no skill on any disk.
	const file = "skills/builders/plan/skill.md"
	studio := studioWith(t, map[string]string{file: "no front matter"})
	holdTo(t, Limits(studio, Change{Paths: []string{file}}, builtinBudgets).Problems)
	if _, err := os.Lstat(filepath.Join(studio, "SKILLS")); err == nil {
		t.Skip("the disk folds letter case, so its other rows cannot be played")
	}
	for _, file := range []string{"skills/builder/plan/skill.md", "skills/Builder/plan/SKILL.md"} {
		studio := studioWith(t, map[string]string{file: "no front matter"})
		holdTo(t, Limits(studio, Change{Paths: []string{file}}, builtinBudgets).Problems)
	}
}

// The loader holds a skill's name to its folder's as the disk lists it.
func TestASkillIsHeldToItsFoldersNameAsTheDiskGivesIt(t *testing.T) {
	testutil.RequireFoldingDisk(t)
	const other = "skills/shared/Plan/SKILL.md"
	studio := studioWith(t, map[string]string{builderPlan: skillHeader("plan"), other: skillHeader("plan")})
	if _, err := skill.Load([]string{filepath.Join(studio, "skills/builder"), filepath.Join(studio, "skills/shared")}); err == nil || !strings.Contains(err.Error(), `"Plan"`) {
		t.Fatalf("the loader does not refuse the folder: %v", err)
	}
	holdTo(t, Limits(studio, Change{Paths: []string{builderPlan}}, builtinBudgets).Problems)

	// Changed itself, it is refused for its folder, in whichever letters git
	// keeps it.
	for _, file := range []string{other, sharedPlan} {
		res := Limits(studio, Change{Paths: []string{file}}, builtinBudgets)
		holdTo(t, res.Problems, Problem{File: file, Kind: Shape})
		testutil.SaysEach(t, file, res.Problems[0].Text, `"plan"`, `"Plan"`)
	}
}

// The staging is held to the bytes of a skill read for its name alone, which
// is no file the change holds: staged with others it is refused, and not
// staged at all, as one ignored or deleted is, it refuses nothing.
func TestASkillReadForItsNameIsHeldToTheStaging(t *testing.T) {
	const bad = "no front matter"
	plan := skillHeader("plan")
	setup := func(t *testing.T, peer string) (string, Result, map[string]string) {
		studio := studioWith(t, map[string]string{builderPlan: plan, architectPlan: plan, sharedPlan: peer})
		res := Limits(studio, Change{Paths: []string{architectPlan, builderPlan}}, builtinBudgets)
		holdTo(t, res.Problems)
		return studio, res, map[string]string{architectPlan: blobID([]byte(plan)), builderPlan: blobID([]byte(plan)), sharedPlan: blobID([]byte(peer))}
	}
	t.Run("staged as read", func(t *testing.T) {
		studio, res, staged := setup(t, bad)
		holdTo(t, res.Compare(studio, staged))
	})
	t.Run("mended since", func(t *testing.T) {
		studio, res, staged := setup(t, bad)
		writeEntry(t, filepath.Join(studio, sharedPlan), plan)
		staged[sharedPlan] = blobID([]byte(plan))
		holdTo(t, res.Compare(studio, staged), Problem{File: sharedPlan, Kind: ChangedSince})
	})
	t.Run("staged otherwise than it stands", func(t *testing.T) {
		studio, res, staged := setup(t, bad)
		staged[sharedPlan] = blobID([]byte(plan))
		holdTo(t, res.Compare(studio, staged), Problem{File: sharedPlan, Kind: StagedOtherwise})
	})
	t.Run("not staged", func(t *testing.T) {
		studio, res, staged := setup(t, bad)
		delete(staged, sharedPlan)
		holdTo(t, res.Compare(studio, staged))
		writeEntry(t, filepath.Join(studio, sharedPlan), plan)
		holdTo(t, res.Compare(studio, staged))
	})
	t.Run("a link until the check", func(t *testing.T) {
		studio := studioWith(t, map[string]string{builderPlan: plan})
		symlink(t, "missing", filepath.Join(studio, sharedPlan))
		res := Limits(studio, Change{Paths: []string{builderPlan}}, builtinBudgets)
		holdTo(t, res.Problems)
		staged := map[string]string{builderPlan: blobID([]byte(plan)), sharedPlan: ""}
		holdTo(t, res.Compare(studio, staged))
		if err := os.Remove(filepath.Join(studio, sharedPlan)); err != nil {
			t.Fatal(err)
		}
		writeEntry(t, filepath.Join(studio, sharedPlan), plan)
		staged[sharedPlan] = blobID([]byte(plan))
		holdTo(t, res.Compare(studio, staged), Problem{File: sharedPlan, Kind: ChangedSince})
	})
	t.Run("too large to be read, and left so", func(t *testing.T) {
		studio, res, staged := setup(t, strings.Repeat("a", maxEntry+1))
		holdTo(t, res.Compare(studio, staged))
	})
	t.Run("in the letters git keeps", func(t *testing.T) {
		testutil.RequireFoldingDisk(t)
		studio, res, staged := setup(t, bad)
		delete(staged, sharedPlan)
		writeEntry(t, filepath.Join(studio, sharedPlan), plan)
		const kept = "skills/Shared/plan/skill.md"
		staged[kept] = blobID([]byte(plan))
		holdTo(t, res.Compare(studio, staged), Problem{File: kept, Kind: ChangedSince})
	})
}
