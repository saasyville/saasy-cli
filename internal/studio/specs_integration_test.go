//go:build integration

package studio

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// syncedSpec is a living spec of the code EXA whose last-number is the one
// given, statements EXA-1 and EXA-2, the second's test owed to a backlog
// ticket.
func syncedSpec(last string) string {
	return "---\ncode: EXA\nlast-number: " + last + "\nlayer: framework\nkeeps-guarantee: yes\n---\n\n" +
		"# Starting a session\n\nThe runner starts a session.\n\n- [Scope](#scope)\n\n" +
		"## What failure looks like here\n\nA run that never starts.\n\n## Scope\n\nIn: the start.\n\n" +
		"## Behaviours\n\n- **EXA-1** A run starts one session.\n  - Test: `internal/run` `TestARunStartsOneSession`\n\n" +
		"## Invariants\n\n- **EXA-2** No session outlives its run.\n  - Test: none, tw-0a1b2c3\n\n" +
		"## Interfaces\n\n## Failure handling\n\n## Decisions\n\n## Open questions\n"
}

// A sync of a studio holding a living spec beside its old specs reads the
// spec template from the project's charter, warns of the test a backlog
// ticket owes, and writes and commits the specs' index, the old specs neither
// listed nor judged; the next sync holds the spec to origin's last commit,
// refusing a lowered last-number with nothing committed or pushed, and
// passes once it is put back.
func TestSyncWritesTheSpecsIndexAndHoldsTheSpecsToOriginsCommit(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	root, rootErr := config.Root()
	if rootErr != nil {
		t.Fatal(rootErr)
	}
	testutil.Charter(t, config.Paths{Root: root}.Charter("town"), testutil.CharterHead("tw"))
	old := "S-" + "001-old"
	write(t, filepath.Join(dir, "blueprints/specs", old, "index.md"), "# Old\n")
	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), syncedSpec("2"))
	out, warned, err := trySync(t, true)
	var report struct {
		Indexes []string `json:"indexes_written"`
	}
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || !slices.Equal(report.Indexes, []string{"blueprints/specs/index.md"}) ||
		!strings.Contains(warned, "the statement EXA-2 has no test yet: its Test: line names the backlog ticket tw-0a1b2c3") {
		t.Fatalf("the sync of a living spec: %v\n%s%s", err, out, warned)
	}
	index := testutil.GitOut(t, remote, "show", "main:blueprints/specs/index.md")
	if !strings.Contains(index, "| [runner](./runner.md) | Starting a session | EXA | framework |") || strings.Contains(index, old) {
		t.Errorf("the specs' index pushed:\n%s", index)
	}
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), strings.Replace(syncedSpec("1"), "- **EXA-2** No session outlives its run.\n  - Test: none, tw-0a1b2c3\n", "", 1))
	out, warned, err = trySync(t, true)
	var refused struct {
		Refused []studioindex.Problem `json:"refused"`
	}
	if err == nil || json.Unmarshal([]byte(out), &refused) != nil || len(refused.Refused) != 1 || refused.Refused[0].Kind != studioindex.NumberReused ||
		refused.Refused[0].Text != "its last-number 1 is lower than 2 at the last synced commit" {
		t.Fatalf("a last-number lowered since origin's commit: %v\n%s%s", err, out, warned)
	}
	if testutil.GitOut(t, remote, "rev-parse", "main") != pushed || testutil.GitOut(t, dir, "rev-parse", "HEAD") != pushed {
		t.Error("the refused sync committed or pushed")
	}
	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), syncedSpec("2"))
	if out, warned := runSync(t, false); !strings.Contains(out, "nothing to commit") || strings.Count(warned, "has no test yet") != 1 {
		t.Errorf("the spec put back:\n%s%s", out, warned)
	}
}

// A living spec written between the sync's check and its commit is refused
// once staged, as every file a check judges is: nothing is committed or
// pushed, and the next sync checks it as it stands.
func TestTheSyncRefusesALivingSpecWrittenBetweenItsCheckAndItsCommit(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, config.Paths{Root: root}.Charter("town"), testutil.CharterHead("tw"))
	spec := filepath.Join(dir, "blueprints/specs/runner.md")
	write(t, spec, syncedSpec("2"))
	runSync(t, false)
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	write(t, spec, syncedSpec("2")+"\nAn open item.\n")
	afterCheck = func() { write(t, spec, syncedSpec("2")+"\nWritten after the check.\n") }
	t.Cleanup(func() { afterCheck = func() {} })
	out, warned, err := trySync(t, false)
	afterCheck = func() {}
	if err == nil || !strings.Contains(out, "refused blueprints/specs/runner.md: it was changed since the check") {
		t.Fatalf("a living spec written after the check: %v\n%s%s", err, out, warned)
	}
	if testutil.GitOut(t, remote, "rev-parse", "main") != pushed || testutil.GitOut(t, dir, "rev-parse", "HEAD") != pushed {
		t.Error("the refused sync committed or pushed")
	}
	runSync(t, false)
	if got := testutil.GitOut(t, remote, "show", "main:blueprints/specs/runner.md"); !strings.HasSuffix(got, "Written after the check.") {
		t.Errorf("the next sync pushed:\n%s", got)
	}
}

// What the sync compares the living specs with is the last commit's, read
// from the specs' folder alone: each living spec's name, code, last-number,
// and statement IDs, none of its index, of an old spec, or of a file
// uncommitted, and the codes its retired codes' list holds; none in a
// repository with no commit.
func TestTheSyncReadsTheLastCommitsLivingSpecs(t *testing.T) {
	testutil.RequireGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	at := func() studioindex.SpecsAt {
		t.Helper()
		last, err := studioindex.LastSynced(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		held, err := syncedSpecs(t.Context(), repo, last)
		if err != nil {
			t.Fatal(err)
		}
		return held
	}
	if got := at(); got.Specs != nil || got.Retired != nil {
		t.Errorf("a repository with no commit: %+v", got)
	}
	old := "S-" + "001"
	retired := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"runner\"]\n"
	for file, text := range map[string]string{
		"blueprints/specs/runner.md": syncedSpec("2"), "blueprints/specs/index.md": "- **EXA-9** x\n",
		"blueprints/specs/" + old + ".1-old.md": "- **EXA-8** x\n", "blueprints/specs/" + old + "-old/index.md": "- **EXA-7** x\n", "blueprints/specs/retired.toml": retired,
	} {
		write(t, filepath.Join(dir, file), text)
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "specs")
	write(t, filepath.Join(dir, "blueprints/specs/later.md"), syncedSpec("2"))
	write(t, filepath.Join(dir, "blueprints/specs/retired.toml"), "")
	got := at()
	if len(got.Specs) != 1 || got.Specs[0].Name != "runner" || got.Specs[0].Code != "EXA" || got.Specs[0].LastNumber != 2 || !slices.Equal(got.Specs[0].IDs, []string{"EXA-1", "EXA-2"}) {
		t.Errorf("the last commit's living specs: %+v", got.Specs)
	}
	if !slices.Equal(got.Retired, []string{"EXC"}) {
		t.Errorf("the last commit's retired codes: %q", got.Retired)
	}
}

// A code the last synced commit's retired codes' list holds stays retired:
// the sync refuses the list once its entry is taken off, committing and
// pushing nothing, and passes once it is put back.
func TestTheSyncHoldsARetiredCodeToOriginsList(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, config.Paths{Root: root}.Charter("town"), testutil.CharterHead("tw"))
	retired := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"runner\"]\n"
	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), syncedSpec("2"))
	write(t, filepath.Join(dir, "blueprints/specs/retired.toml"), retired)
	runSync(t, false)
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	write(t, filepath.Join(dir, "blueprints/specs/retired.toml"), "")
	out, warned, err := trySync(t, true)
	var refused struct {
		Refused []studioindex.Problem `json:"refused"`
	}
	if err == nil || json.Unmarshal([]byte(out), &refused) != nil || len(refused.Refused) != 1 || refused.Refused[0].Kind != studioindex.Removed ||
		refused.Refused[0].Text != `the last synced commit lists the retired code "EXC", and the list lacks it` {
		t.Fatalf("a retired code taken off origin's list: %v\n%s%s", err, out, warned)
	}
	if testutil.GitOut(t, remote, "rev-parse", "main") != pushed {
		t.Error("the refused sync pushed")
	}
	write(t, filepath.Join(dir, "blueprints/specs/retired.toml"), retired)
	if out, warned := runSync(t, false); !strings.Contains(out, "nothing to commit") {
		t.Errorf("the list put back:\n%s%s", out, warned)
	}
}
