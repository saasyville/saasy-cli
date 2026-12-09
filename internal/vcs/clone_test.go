//go:build integration

package vcs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

func TestCloneFromLocalRemote(t *testing.T) {
	testutil.RequireGit(t)
	src := testutil.GitRepoWithCommit(t)
	dst := filepath.Join(t.TempDir(), "clone")

	if err := Clone(context.Background(), src, dst); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "README.md")); err != nil {
		t.Fatalf("cloned file missing: %v", err)
	}
	out, err := exec.Command("git", "-C", dst, "config", "--get", "core.hooksPath").Output()
	if err == nil && len(out) > 0 {
		t.Errorf("clone-time -c must not persist into the clone's config, got hooksPath %q", out)
	}
}

func TestCloneReportsGitError(t *testing.T) {
	testutil.RequireGit(t)
	dst := filepath.Join(t.TempDir(), "clone")
	err := Clone(context.Background(), filepath.Join(t.TempDir(), "missing"), dst)
	if err == nil {
		t.Fatal("expected an error cloning a missing remote")
	}
}

func TestInitCreatesEmptyRepoOnMain(t *testing.T) {
	testutil.RequireGit(t)
	dir := filepath.Join(t.TempDir(), "repo")

	if err := Init(context.Background(), dir); err != nil {
		t.Fatalf("Init: %v", err)
	}
	out, err := exec.Command("git", "-C", dir, "symbolic-ref", "HEAD").Output()
	if err != nil {
		t.Fatalf("not a repository: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "refs/heads/main" {
		t.Errorf("HEAD = %q, want refs/heads/main", got)
	}
}
