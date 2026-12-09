//go:build integration

package vcs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A clone whose git folder holds commondir, an alternates file, grafts,
// shallow, or a modules or worktrees folder, or that holds a repository
// nested in it, a .git folder or file in any letter case below its top, is
// refused at collect before anything of it is taken, no ref fetched from it
// and its upload-pack never asked, naming the path as data, with the kept
// clone's notice; and the sweep keeps such a clone without asking it, its
// warning saying the notice. The boundary's half is policy's test of this
// name, and a clean clone's collect TestCollectAcceptsACleanBranch.
func TestTheClonesGitFolderIsClosedByName(t *testing.T) {
	for _, c := range []struct {
		name, path string
		dir        bool
		named      string
	}{
		{"commondir", ".git/commondir", false, ".git/commondir"},
		{"alternates", ".git/objects/info/alternates", false, ".git/objects/info/alternates"},
		{"http-alternates", ".git/objects/info/http-alternates", false, ".git/objects/info/http-alternates"},
		{"grafts", ".git/info/grafts", false, ".git/info/grafts"},
		{"shallow", ".git/shallow", false, ".git/shallow"},
		{"a modules folder", ".git/modules/lib", true, ".git/modules"},
		{"a worktrees folder", ".git/worktrees/other", true, ".git/worktrees"},
		{"a nested repository", "vendor/lib/.git", true, "vendor/lib/.git"},
		{"a nested repository's git file", "sub/.git", false, "sub/.git"},
		{"a nested repository in other letters", "sub/.GiT", true, "sub/.GiT"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br := f.branch(t)
			f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
			planted := filepath.Join(f.repo.Clone, filepath.FromSlash(c.path))
			if c.dir {
				if err := os.MkdirAll(planted, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, planted, "gitdir: /elsewhere\n")
			}
			// A refusal before any git that names the commit refused would have
			// to fetch it: none is named, and nothing is fetched.
			asked := 0
			observe = func(cmd *exec.Cmd) {
				if strings.Contains(strings.Join(cmd.Args, " "), f.repo.Clone) {
					asked++
				}
			}
			t.Cleanup(func() { observe = nil })
			got, err := f.repo.Collect(t.Context(), br)
			var refusal *Refusal
			if !errors.Is(err, ErrGitFolder) || !errors.As(err, &refusal) || !strings.Contains(err.Error(), "it holds `"+c.named+"`") || !strings.Contains(err.Error(), KeptNotice) {
				t.Fatalf("Collect: %+v, %v", got, err)
			}
			if got.Tip != "" || got.Refused != "" || asked != 0 || hasRef(f.repo.Checkout, incomingRef+br.Name) {
				t.Errorf("something of the clone was taken: %+v, %d git calls named it", got, asked)
			}
		})
	}

	// The sweep: an earlier clone whose git folder holds commondir is kept,
	// its upload-pack never asked, and the warning says the clone's notice.
	f := newFixture(t)
	br := f.branch(t)
	earlier := f.repo.Clone
	write(t, filepath.Join(earlier, ".git", "commondir"), "/elsewhere\n")
	f.repo.Spare = func(run string) string {
		if _, err := f.repo.TipsOf(context.Background(), run, br.Name); err != nil {
			return "its clone could not be asked: " + err.Error()
		}
		return ""
	}
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	f.branch(t)
	if !exists(earlier) || !strings.Contains(logged.String(), KeptNotice) || !strings.Contains(logged.String(), ".git/commondir") {
		t.Errorf("the earlier clone kept %v; the sweep's warning:\n%s", exists(earlier), logged.String())
	}
}
