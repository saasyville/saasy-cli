package credentialscmd

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/run"
)

// `saasy credentials list` lists the reviewer App's key from the credentials
// folder alone: where the folder holds it, as found there, and else as read
// by saasy serve alone, whatever this command's environment holds, which its
// start takes out unread; never its value.
func TestCredentialsListNamesTheReviewersKeyFromTheFolderAlone(t *testing.T) {
	_, folder := machine(t, nil)
	t.Setenv(run.EnvGitHubReviewerKey, "the-reviewers-key-in-the-environment")
	said, err := saasy(t, "credentials", "list")
	if err != nil || !strings.Contains(said, "SAASY_GITHUB_REVIEWER_KEY    not in the credentials folder; its variable and _FILE are read by saasy serve alone\n") || strings.Contains(said, "the-reviewers-key") {
		t.Errorf("the key not in the folder: %v\n%s", err, said)
	}
	putSecrets(t, folder, map[string]string{run.EnvGitHubReviewerKey: "the-reviewers-key-in-the-folder"})
	said, err = saasy(t, "credentials", "list")
	if err != nil || !strings.Contains(said, "SAASY_GITHUB_REVIEWER_KEY    the credentials folder\n") || strings.Contains(said, "the-reviewers-key") {
		t.Errorf("the key in the folder: %v\n%s", err, said)
	}
}
