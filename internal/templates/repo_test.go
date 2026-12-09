package templates

import (
	"strings"
	"testing"
)

// The code repo's own decision log the leak scan reads is the folder the
// scaffold writes under RepoDir.
func TestTheRepositorysDecisionsFolderIsTheScaffolds(t *testing.T) {
	inside, ok := strings.CutPrefix(RepoDecisionsDir, RepoDir+"/")
	if !ok {
		t.Fatalf("%s is not under %s", RepoDecisionsDir, RepoDir)
	}
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasPrefix(name, repoTree+inside+"/") {
			return
		}
	}
	t.Errorf("the scaffold writes nothing under %s", RepoDecisionsDir)
}
