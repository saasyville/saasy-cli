//go:build integration

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The first real builder run could not commit: git stops when the sandbox
// refuses it the user's global config, and a sandboxed command may read
// nothing under the home directory. A test cannot make the sandbox's
// refusal, so a config file git cannot parse stands in for it: either way
// git dies if it opens the file. Without GitEnv it does; with it git never
// looks, and a commit goes through under the identity the run was given.
func TestGitEnvCommitsWithoutTheUsersConfig(t *testing.T) {
	testutil.RequireGit(t)
	repo := testutil.GitRepoWithCommit(t)
	home := t.TempDir()
	config := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(config, []byte("this is not a git config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git := func(env map[string]string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
		cmd.Dir = repo
		base := BaseEnv()
		base["HOME"] = home
		for k, v := range env {
			base[k] = v
		}
		cmd.Env = EnvList(base)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := git(nil, "status", "--short")
	if err == nil || !strings.Contains(out, config) {
		t.Fatalf("control: without GitEnv git should stop at the user's config, got %v:\n%s", err, out)
	}
	t.Logf("expected to fail (git without GitEnv): %s", strings.TrimSpace(out))

	env := GitEnv()
	env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = "saasy runner test", "saasy runner test"
	env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = "runner-test@example.invalid", "runner-test@example.invalid"
	for _, args := range [][]string{
		{"status", "--short"},
		{"add", "hello.txt"},
		{"commit", "-q", "-m", "add hello", "-m", "Saasy-Ticket: ex-3f9a1c2"},
	} {
		if out, err := git(env, args...); err != nil {
			t.Fatalf("git %s with GitEnv: %v\n%s", strings.Join(args, " "), err, out)
		} else if strings.Contains(out, "warning:") {
			t.Errorf("git %s with GitEnv should be quiet, got:\n%s", strings.Join(args, " "), out)
		}
	}
	// The last line: inside a sandbox macOS's git stand-in prints a lookup
	// error ahead of git's own output.
	if out, err := git(env, "log", "-1", "--format=%an <%ae>"); err != nil || !strings.HasSuffix(strings.TrimSpace(out), "\nsaasy runner test <runner-test@example.invalid>") && strings.TrimSpace(out) != "saasy runner test <runner-test@example.invalid>" {
		t.Errorf("author = %q, %v", strings.TrimSpace(out), err)
	}
}
