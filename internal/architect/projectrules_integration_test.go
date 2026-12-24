//go:build integration

package architect

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// `saasy architect` holds the workspace to the project's rules of the commit
// this machine last synced the studio at. A studio whose last commit holds
// rules, on a machine that keeps no such commit, is refused, saying to run
// `saasy studio sync`, with nothing started. Once the commit is kept, a
// workspace written without its rules is refused as one that is not the
// charter's, the file written again starts, and a rule edited since, or
// committed and not synced, stops no start.
func TestArchitectGoesByTheRulesOfTheCommitLastSynced(t *testing.T) {
	w := newWorld(t, town)
	studio := vcs.Repo{Dir: w.p.Studio("town"), Held: true}
	write := func(words string) {
		t.Helper()
		for name, text := range map[string]string{
			config.StudioRulesFile:     "- **Merge small** (`merge-small`). " + words + "\n",
			config.StudioRuleRolesFile: "[[rule]]\nid = \"merge-small\"\nroles = [\"architect\"]\n",
		} {
			path := filepath.Join(studio.Dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	commit := func() string {
		t.Helper()
		testutil.Git(t, studio.Dir, "add", "-A")
		testutil.Git(t, studio.Dir, "commit", "-q", "-m", "the rules")
		return testutil.GitOut(t, studio.Dir, "rev-parse", "HEAD")
	}
	starts := func(row string) {
		t.Helper()
		if _, err := w.start(); err != nil || w.handedTo == nil {
			t.Errorf("%s: not started: %v", row, err)
		}
	}
	testutil.Git(t, studio.Dir, "init", "-q", "-b", "main", "--template=")
	write("Its first words.")
	starts("rules no commit holds")

	first := commit()
	w.refusedWith("rules of a commit, and none kept here", false, "`saasy studio sync`", "Nothing was started")

	if err := studio.KeepCommit(t.Context(), studioindex.SyncedRef, first); err != nil {
		t.Fatal(err)
	}
	agents := filepath.Join(w.p.Workspace("town"), "AGENTS.md")
	w.refusedWith("a workspace without the rules of the commit kept", false, agents, "not what the charter's commit gives", "Nothing was started")
	w.rewrite()
	starts("the workspace written with them")

	write("Its second words.")
	starts("a rule edited and not committed")
	commit()
	starts("a rule committed and not synced")
}
