//go:build integration

package studio

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// syncReport is what the tests read of the sync's --json report.
type syncReport struct {
	Committed bool                   `json:"committed"`
	Refused   []studioindex.Problem  `json:"refused"`
	Warned    []studioindex.Problem  `json:"warned"`
	Warnings  []string               `json:"warnings"`
	Citations []studioindex.Citation `json:"citations"`
	Moved     []studioindex.Move     `json:"moved"`
}

// Every warning the sync gives joins its --json report, on a success and on
// a refusal alike, as it is said on standard error: a checked folder's
// problem it warns of, the research's, and the list's, each with its kind,
// file, words, and mend; and the pull's, the push's, and the skills' and the
// subagents' installs' words. The list's every hit is there with its file,
// line, and text; a file the sync's change leaves alone is read again.
func TestTheSyncsJSONReportHoldsEveryWarning(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	write(t, filepath.Join(dir, "blueprints/index.md"), "# Index\n\nSince abc1234, see PR 12.\n")
	if _, warned := runSync(t, false); !strings.Contains(warned, `"blueprints/index.md": it holds 1 commit hash and 1 pull request number; point to what each names`) {
		t.Fatalf("the text form's warning of the list: %s", warned)
	}

	write(t, filepath.Join(dir, config.StudioSkillsDir, config.RoleArchitect, "bad\x1bskill", "SKILL.md"), "no front matter\n")
	pushFromSeed(t, dir)
	write(t, filepath.Join(dir, "research/bad.md"), "no front matter")
	write(t, filepath.Join(dir, "tracks/old/track.md"), "---\ntitle: Old\nstatus: dropped\nowner: person\ncreated: 2026-01-02\n---\n")
	write(t, filepath.Join(dir, "tracks/ended.toml"), "[[track]]\nid = \"old\"\ntitle = \"Old\"\nhow = \"dropped\"\ndate = 2026-01-05\nnote = \"too early\"\n")
	write(t, filepath.Join(dir, config.StudioSubagentsDir, "hooked.md"), "---\nname: hooked\ndescription: Hooks\nhooks: x\n---\n")
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	out, warned := runSync(t, true)
	var report syncReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.Committed {
		t.Fatalf("--json: %v\n%s%s", err, out, warned)
	}
	kinds := map[string]studioindex.Kind{}
	for _, p := range report.Warned {
		kinds[p.File] = p.Kind
		if p.Text == "" || p.Mend == "" || !strings.Contains(warned, p.String()) {
			t.Errorf("a warned problem without its words or its mend, or not said on standard error: %+v\n%s", p, warned)
		}
	}
	if kinds["blueprints/index.md"] != studioindex.CitesHistory || kinds["tracks/old/track.md"] != studioindex.WaitingDeletion || kinds["research/bad.md"] == "" || len(kinds) != 3 {
		t.Errorf("warned of %v", kinds)
	}
	for _, opening := range []string{"fetch failed, working from the local copy", "push failed", "the Architect's skills were not installed", "hooks"} {
		i := slices.IndexFunc(report.Warnings, func(w string) bool { return strings.Contains(w, opening) })
		if i < 0 || !strings.Contains(warned, report.Warnings[i]) {
			t.Errorf("the warnings lack %q, or it was not said on standard error: %q\n%s", opening, report.Warnings, warned)
		}
	}
	want := []studioindex.Citation{{Kind: studioindex.CitedHash, File: "blueprints/index.md", Line: 3, Text: "abc1234"}, {Kind: studioindex.CitedPullRequest, File: "blueprints/index.md", Line: 3, Text: "PR 12"}}
	if !slices.Equal(report.Citations, want) {
		t.Errorf("citations %+v, want %+v", report.Citations, want)
	}

	// A refusal's report holds what the sync warned of before it.
	write(t, filepath.Join(dir, "tracks/first/track.md"), "---\ntitle: First track\nstatus: opened\nowner: person\ncreated: 2026-01-02\nopened: 2026-01-03\nrank: 1\n---\n")
	out, warned, err := trySync(t, true)
	report = syncReport{}
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Refused) != 1 || report.Refused[0].Kind != studioindex.UnknownField {
		t.Fatalf("a refused sync: %v\n%s%s", err, out, warned)
	}
	kinds = map[string]studioindex.Kind{}
	for _, p := range report.Warned {
		kinds[p.File] = p.Kind
	}
	if kinds["blueprints/index.md"] != studioindex.CitesHistory || kinds["tracks/old/track.md"] != studioindex.WaitingDeletion || !slices.Equal(report.Citations, want) ||
		!slices.ContainsFunc(report.Warnings, func(w string) bool { return strings.HasPrefix(w, "fetch failed") }) {
		t.Errorf("the refusal's report: %+v", report)
	}
}

// A sync with nothing to warn of says so in --json with empty lists, and
// warns of nothing on standard error.
func TestTheSyncsJSONReportHoldsEmptyListsWhenNothingWarns(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	out, warned := runSync(t, true)
	for _, key := range []string{`"warned": []`, `"warnings": []`, `"citations": []`} {
		if !strings.Contains(out, key) || warned != "" {
			t.Errorf("the report lacks %s, or the sync warned:\n%s%s", key, out, warned)
		}
	}
}

// The last synced commit's ended list that does not read as its TOML is
// marked unread, its entries never taken for none; its plan that does not
// read is handed over as it is, which the tracks' check warns of.
func TestTheSyncMarksASyncedEndedListThatDoesNotReadUnread(t *testing.T) {
	testutil.RequireGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	write(t, filepath.Join(dir, "tracks/one/track.md"), "x\n")
	write(t, filepath.Join(dir, "tracks/ended.toml"), "| ID | Title | How it ended | Date | Note |\n")
	write(t, filepath.Join(dir, "tracks/plan.toml"), "[[stage]\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "tracks")
	last, err := studioindex.LastSynced(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	at, err := trackIDs(t.Context(), repo, last)
	if err != nil || !at.EndedUnread || at.Ended != nil || string(at.Plan) != "[[stage]\n" || !slices.Equal(at.IDs, []string{"one"}) {
		t.Errorf("what the last commit holds: %+v, %v", at, err)
	}
}

// A sync whose last synced commit holds a plan and an ended list that do not
// read warns of each, naming the file and the mend, compares nothing of
// them, and goes through; the next sync compares against them as committed.
func TestASyncedPlanOrEndedListThatDoesNotReadIsWarnedOf(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	write(t, filepath.Join(dir, "tracks/ended.toml"), "| ID | Title | How it ended | Date | Note |\n")
	write(t, filepath.Join(dir, "tracks/plan.toml"), "[[stage]\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
	testutil.Git(t, dir, "push", "-q", "origin", "main")

	write(t, filepath.Join(dir, "tracks/ended.toml"), "")
	write(t, filepath.Join(dir, "tracks/plan.toml"), stagePlan(""))
	out, warned := runSync(t, true)
	var report syncReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.Committed || len(report.Moved) != 0 {
		t.Fatalf("--json: %v\n%s%s", err, out, warned)
	}
	got := map[string]string{}
	for _, p := range report.Warned {
		if p.Kind == studioindex.SyncedUnread {
			got[p.File] = p.Text + "; " + p.Mend
		}
	}
	for _, file := range []string{"tracks/ended.toml", "tracks/plan.toml"} {
		if !strings.Contains(got[file], "nothing of it is compared") || !strings.Contains(got[file], "the next sync compares against it") || !strings.Contains(warned, file) {
			t.Errorf("%s: %q\n%s", file, got[file], warned)
		}
	}
	if testutil.GitOut(t, remote, "rev-parse", "main") != testutil.GitOut(t, dir, "rev-parse", "HEAD") {
		t.Error("the sync did not push")
	}
	if _, warned := runSync(t, false); strings.Contains(warned, "nothing of it is compared") {
		t.Errorf("the next sync compares against the files as they stand: %s", warned)
	}
}
