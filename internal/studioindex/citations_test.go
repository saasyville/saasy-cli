package studioindex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A line's commit hashes and pull request numbers, each form of each, and
// the words that are neither: a run's ID, a fingerprint, a ticket's ID of
// any prefix, a UUID, a web address, hexadecimal with no digit or no letter,
// a # after a letter or a digit, and a word too long or too short.
func TestALinesHashesAndPullRequestNumbersAreFoundByTheirForms(t *testing.T) {
	sixtyFour := strings.Repeat("0a1b2c3d", 8)
	for _, c := range []struct {
		name, line string
		want       []cited
	}{
		{"a short hash", "fixed in abc1234.", []cited{{CitedHash, "abc1234"}}},
		{"a hash in capitals", "fixed in ABC1234", []cited{{CitedHash, "ABC1234"}}},
		{"a whole hash", "commit 0123456789abcdef0123456789abcdef01234567 landed", []cited{{CitedHash, "0123456789abcdef0123456789abcdef01234567"}}},
		{"a SHA-256 hash", "object " + sixtyFour, []cited{{CitedHash, sixtyFour}}},
		{"41 characters", "x " + strings.Repeat("a1", 20) + "b", nil},
		{"9 characters", "abc123456 and 1234567890a", []cited{{CitedHash, "abc123456"}, {CitedHash, "1234567890a"}}},
		{"a run's ID, 8 characters", "run 0a1b2c3d", nil},
		{"a fingerprint, 12 characters", "fingerprint 0a1b2c3d4e5f", nil},
		{"6 characters", "abc123", nil},
		{"no digit", "a deadbee faced", nil},
		{"no letter", "1234567 and 12345678901", nil},
		{"a letter past f", "abc123g", nil},
		{"a ticket's ID", "ex-0a1b2c3, ab-1a2b3c4, and town9-abcdef1", nil},
		{"a word and a hyphen before a hash", "Abc-0a1b2c3 and abc-0A1B2C3", []cited{{CitedHash, "0a1b2c3"}, {CitedHash, "0A1B2C3"}}},
		{"a hash in a snake-case name", "fix_abc1234", []cited{{CitedHash, "abc1234"}}},
		{"a UUID", "run 0a1b2c3d-1234-5abc-8def-0123456789ab ended", nil},
		{"a web address", "see https://example.com/o/r/commit/abc1234 and https://example.com/o/r/pull/151", nil},
		{"a word after an address", "https://example.com/x abc1234", []cited{{CitedHash, "abc1234"}}},
		{"pull request", "pull request 151 and Pull Requests #12", []cited{{CitedPullRequest, "pull request 151"}, {CitedPullRequest, "Pull Requests #12"}}},
		{"PR", "PR 7, PR #8, PR#9, and PR10", []cited{{CitedPullRequest, "PR 7"}, {CitedPullRequest, "PR #8"}, {CitedPullRequest, "PR#9"}, {CitedPullRequest, "PR10"}}},
		{"a # alone", "#151 and (#152)", []cited{{CitedPullRequest, "#151"}, {CitedPullRequest, "#152"}}},
		{"a # after a letter or a digit", "C#12, a#3, and 1#4", nil},
		{"a # before more than a number", "#12abc and #x1", nil},
		{"pull request with no number", "a pull request, PR review, pull request number", nil},
		{"both", "PR 3 reverted abc1234", []cited{{CitedPullRequest, "PR 3"}, {CitedHash, "abc1234"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := citesIn(c.line); !slices.Equal(got, c.want) {
				t.Errorf("%q: found %v, want %v", c.line, got, c.want)
			}
		})
	}
}

func TestTheCitationListSkipsFilesInPlaceOfFolders(t *testing.T) {
	studio := t.TempDir()
	for _, name := range []string{"workflows", "blueprints/domain"} {
		writeEntry(t, filepath.Join(studio, name), "Since abc1234, PR 12.\n")
	}
	if got := Citations(studio, Change{}); len(got.Hits) != 0 || len(got.Problems) != 0 {
		t.Errorf("files in place of folders: %+v", got)
	}
}

// The list reads the new layout's current text: blueprints/index.md, the
// domain, each living spec, the gotchas and their parts, the tracks, the
// rules, the criteria, the skills, the workflows, and the subagents. It reads
// Markdown text and code spans but skips link addresses. Other files are
// plain lines. It skips the project's and the tracks' handoffs, the criteria's
// old folder, the research, the results, a file the sync writes, a copy a pull
// kept, an old spec, and a link. Each file with citations gets one warning
// with its two counts.
func TestTheListReadsTheStudiosCurrentText(t *testing.T) {
	studio := t.TempDir()
	const cites = "Since abc1234, PR 12.\n"
	files := map[string]string{
		"blueprints/index.md":                  "# Index\n\n" + cites,
		"blueprints/domain/glossary.md":        "Word: [abc1234](https://example.com/commit/def5678).\n",
		"blueprints/domain/layers/handbook.md": "Not in `code abc1234` either.\n",
		"blueprints/specs/runner.md":           "---\ncode: RUNNER\n---\n# Runner\n\n" + cites,
		"blueprints/specs/index.md":            cites,
		"blueprints/specs/S-" + "001/notes.md": cites,
		"blueprints/specs/S-" + "002.md":       cites,
		"blueprints/specs/retired.toml":        "# PR 12\n",
		"blueprints/specs/nested/deeper.md":    cites,
		"blueprints/criteria/tiers.md":         cites,
		"criteria/tiers.md":                    cites,
		"criteria/marks/levels.md":             cites,
		"blueprints/gotchas.md":                cites,
		"blueprints/gotchas/git.md":            cites,
		"handoff.md":                           cites,
		"tracks/plan.toml":                     "[[stage]]\ntitle = \"After PR 12\"\n",
		"tracks/ended.toml":                    "note = \"reverted abc1234\"\n",
		"tracks/one/track.md":                  "---\ntitle: One\n---\n" + cites,
		"tracks/one/handoff.md":                cites,
		"tracks/one/notes/handoff.md":          cites,
		"tracks/index.md":                      cites,
		"tracks/plan.md":                       cites,
		"rules/project.md":                     "- **Look back** (`look-back`): as `abc1234` was.\n",
		"rules/roles.toml":                     "# Since PR 12.\n",
		"skills/builder/x/SKILL.md":            "Run `git show abc1234`.\n",
		"skills/builder/x/run.js":              "// see #12\n",
		"workflows/release.md":                 cites,
		"subagents/reader.md":                  cites,
		"research/report.md":                   cites,
		"results/marks.md":                     cites,
		"blueprints/knowledge/old.md":          cites,
		"blueprints/index.md.remote":           cites,
		"skills/builder/x/image.bin":           "abc1234 \xff\xfe",
		"blueprints/decisions/index.md":        cites,
	}
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, name), text)
	}
	if err := os.Symlink("../research/report.md", filepath.Join(studio, "blueprints/domain/linked.md")); err != nil {
		t.Fatal(err)
	}
	res := Citations(studio, Change{})
	type at struct {
		file string
		line int
		kind string
	}
	var got []at
	for _, h := range res.Hits {
		got = append(got, at{h.File, h.Line, h.Kind})
	}
	want := []at{
		{"blueprints/domain/glossary.md", 1, CitedHash},
		{"blueprints/domain/layers/handbook.md", 1, CitedHash},
		{"blueprints/gotchas.md", 1, CitedHash}, {"blueprints/gotchas.md", 1, CitedPullRequest},
		{"blueprints/gotchas/git.md", 1, CitedHash}, {"blueprints/gotchas/git.md", 1, CitedPullRequest},
		{"blueprints/index.md", 3, CitedHash}, {"blueprints/index.md", 3, CitedPullRequest},
		{"blueprints/specs/runner.md", 6, CitedHash}, {"blueprints/specs/runner.md", 6, CitedPullRequest},
		{"criteria/marks/levels.md", 1, CitedHash}, {"criteria/marks/levels.md", 1, CitedPullRequest},
		{"criteria/tiers.md", 1, CitedHash}, {"criteria/tiers.md", 1, CitedPullRequest},
		{"rules/project.md", 1, CitedHash},
		{"rules/roles.toml", 1, CitedPullRequest},
		{"skills/builder/x/SKILL.md", 1, CitedHash},
		{"skills/builder/x/run.js", 1, CitedPullRequest},
		{"subagents/reader.md", 1, CitedHash}, {"subagents/reader.md", 1, CitedPullRequest},
		{"tracks/ended.toml", 1, CitedHash},
		{"tracks/one/notes/handoff.md", 1, CitedHash}, {"tracks/one/notes/handoff.md", 1, CitedPullRequest},
		{"tracks/one/track.md", 4, CitedHash}, {"tracks/one/track.md", 4, CitedPullRequest},
		{"tracks/plan.toml", 2, CitedPullRequest},
		{"workflows/release.md", 1, CitedHash}, {"workflows/release.md", 1, CitedPullRequest},
	}
	if !slices.Equal(got, want) {
		t.Errorf("hits %v;\nwant %v", got, want)
	}
	var warned []string
	for _, p := range res.Problems {
		if p.Kind != CitesHistory || p.Mend == "" {
			t.Errorf("a problem of another kind or with no mend: %+v", p)
		}
		warned = append(warned, p.File)
	}
	if want := slices.Compact(func() []string {
		var files []string
		for _, w := range want {
			files = append(files, w.file)
		}
		return files
	}()); !slices.Equal(warned, want) {
		t.Errorf("warned of %v, want %v", warned, want)
	}
	for _, p := range res.Problems {
		switch p.File {
		case "blueprints/index.md":
			if p.Text != "it holds 1 commit hash and 1 pull request number" {
				t.Errorf("the counts: %q", p.Text)
			}
		case "skills/builder/x/SKILL.md":
			if p.Text != "it holds 1 commit hash and 0 pull request numbers" {
				t.Errorf("the counts: %q", p.Text)
			}
		}
	}
	if res.Hits[0].Text != "abc1234" {
		t.Errorf("a hit's text: %+v", res.Hits[0])
	}
}

// The gotchas' folder of parts is read by its own name, however the
// gotchas' file is named: a split that moves the file into the folder, as
// its index.md, leaves every part read, and the file listed once.
func TestTheListReadsTheGotchasPartsHoweverTheirFileIsNamed(t *testing.T) {
	defer func(was string) { gotchasFile = was }(gotchasFile)
	gotchasFile = filepath.ToSlash(filepath.Join(gotchasDir, "index.md"))
	studio := t.TempDir()
	for _, name := range []string{"index.md", "git.md"} {
		writeEntry(t, filepath.Join(studio, gotchasDir, name), "Since abc1234.\n")
	}
	var got []string
	for _, h := range Citations(studio, Change{}).Hits {
		got = append(got, h.File)
	}
	if want := []string{"blueprints/gotchas/git.md", "blueprints/gotchas/index.md"}; !slices.Equal(got, want) {
		t.Errorf("hits in %v, want %v", got, want)
	}
}

// A decision's title, its first heading, is read at every sync; its body only
// in the sync that adds it, a path the last synced commit does not hold, and
// every decision's where there is no such commit. The decisions' index is
// the sync's and never read.
func TestADecisionsBodyIsReadOnlyInTheSyncThatAddsIt(t *testing.T) {
	studio := t.TempDir()
	const (
		old    = "blueprints/decisions/2026-01-02-example-old.md"
		added  = "blueprints/decisions/2026-01-03-example-added.md"
		edited = "blueprints/decisions/2026-01-04-example-edited.md"
	)
	decision := "---\nstatus: intact\nlayer: framework\n---\n# A choice after PR 4\n\nReverted abc1234.\n"
	for _, name := range []string{old, added, edited} {
		writeEntry(t, filepath.Join(studio, name), decision)
	}
	writeEntry(t, filepath.Join(studio, "blueprints/decisions/index.md"), "| PR 5 |\n")
	lines := func(change Change) map[string][]int {
		got := map[string][]int{}
		for _, h := range Citations(studio, change).Hits {
			got[h.File] = append(got[h.File], h.Line)
		}
		return got
	}
	later := Change{Paths: []string{added, edited}, Held: map[string]string{old: "1", edited: "2", "blueprints/decisions/index.md": "3"}}
	got := lines(later)
	if !slices.Equal(got[old], []int{5}) || !slices.Equal(got[edited], []int{5}) || !slices.Equal(got[added], []int{5, 7}) || len(got) != 3 {
		t.Errorf("a later sync's hits by file and line: %v", got)
	}
	first := Change{Paths: []string{old, added, edited}}
	got = lines(first)
	for _, name := range []string{old, added, edited} {
		if !slices.Equal(got[name], []int{5, 7}) {
			t.Errorf("the first sync's hits of %s: %v", name, got[name])
		}
	}
}
