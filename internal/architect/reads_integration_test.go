//go:build integration

package architect

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy architect` hands the session each read after the grants, one
// --add-dir each, by its real location, none twice; a read that is not there
// is warned of and left out, as a grant is; and a grant or a read whose real
// location holds a character a permission rule cannot carry is left out and
// warned of, naming the folder, the characters, and the mend, the session
// starting all the same.
func TestArchitectHandsTheReadsAfterTheGrants(t *testing.T) {
	w := newWorld(t, town)
	// The folders are made at the temp folder's real path: one reached
	// through a link adds where it leads to each warning.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	read, linked, gone := filepath.Join(base, "library"), filepath.Join(base, "library-link"), filepath.Join(base, "gone")
	odd, oddly := filepath.Join(base, "code (old)"), filepath.Join(base, "bibliothèque")
	for _, dir := range []string{read, odd, oddly} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(read, linked); err != nil {
		t.Fatal(err)
	}
	w.cfg.Projects["town"] = config.Project{ArchitectGrants: []string{w.grant, odd}, ArchitectReads: []string{linked, gone, oddly, read}}
	w.save()
	w.rewrite()
	said, err := w.start()
	if err != nil || w.handedTo == nil {
		t.Fatalf("a start with reads: %v\n%s", err, said)
	}
	want := append(append(append([]string{w.cfg.Pin.Claude.Path}, w.folders()...), "--add-dir", w.real(read)), "--model", testutil.ArchitectModel, "--effort", testutil.ArchitectEffort, "--permission-mode", "auto")
	if !slices.Equal(w.handedTo.argv, want) {
		t.Errorf("handed over with\n%q\nwant\n%q", w.handedTo.argv, want)
	}
	for _, arg := range w.handedTo.argv {
		if strings.Contains(arg, "(old)") || strings.Contains(arg, "bibliothèque") || arg == gone {
			t.Errorf("the session is handed %s", arg)
		}
	}
	for _, say := range []string{
		"warning: " + gone + " is not there, and the session is not handed it",
		"warning: the grant " + odd + " holds '(', ')', which a permission rule cannot carry as written: the Architect's session is not handed it. Move the folder to a plainer path, or take it out of the project's architect_grants in the machine's config",
		"warning: the read " + oddly + " holds 'è', which a permission rule cannot carry as written",
		"take it out of the project's architect_reads in the machine's config",
	} {
		if !strings.Contains(said, say) {
			t.Errorf("the start does not say %q:\n%s", say, said)
		}
	}
}

// Neither CLAUDE_CODE_TMPDIR nor CLAUDE_TMPDIR, which would move the session's
// temp folder out of /tmp, reaches the harness or tmux, in any of tmux's
// calls, set or set empty; the start names each it left out in one warning,
// and hands the rest of the environment through; given twice, each is left
// out whole and named once.
func TestArchitectHandsOverNoTempFolderVariable(t *testing.T) {
	w := newWorld(t, town)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SAASY_TEST_PASSED", "through")
	check := func(row string, env []string, said string) {
		t.Helper()
		for _, kv := range env {
			if name, _, _ := strings.Cut(kv, "="); name == "CLAUDE_CODE_TMPDIR" || name == "CLAUDE_TMPDIR" {
				t.Errorf("%s: %s is handed over", row, kv)
			}
		}
		if !slices.Contains(env, "SAASY_TEST_PASSED=through") {
			t.Errorf("%s: the rest of the environment is not handed over: %q", row, env)
		}
		if warning := "warning: CLAUDE_CODE_TMPDIR, CLAUDE_TMPDIR not handed over: the Architect's session's temp folder stays the harness's own under /tmp, where its floor closes every agent folder\n"; strings.Count(said, warning) != 1 {
			t.Errorf("%s: the warning:\n%s", row, said)
		}
	}
	for _, value := range []string{filepath.Join(t.TempDir(), "elsewhere"), ""} {
		t.Setenv("CLAUDE_CODE_TMPDIR", value)
		t.Setenv("CLAUDE_TMPDIR", value)
		for _, c := range []struct {
			row         string
			tmux, there bool
		}{{"the harness", false, false}, {"tmux attaching", true, true}, {"tmux making the session", true, false}} {
			w.cfg.ArchitectTmux, w.tmux, w.tmuxEnv = c.tmux, c.there, nil
			w.save()
			said, err := w.start()
			if err != nil || w.handedTo == nil {
				t.Fatalf("%s, %q: %v\n%s", c.row, value, err, said)
			}
			check(c.row+", "+value, w.handedTo.env, said)
			if c.tmux {
				check(c.row+", asked whether it has the session", w.tmuxEnv, said)
			}
		}
	}
	env, dropped := withoutTempDirs([]string{"CLAUDE_TMPDIR=/a", "PATH=/bin", "CLAUDE_CODE_TMPDIR=/b", "CLAUDE_TMPDIR=/c", "CLAUDE_CODE_TMPDIR_X=/d"})
	if !slices.Equal(env, []string{"PATH=/bin", "CLAUDE_CODE_TMPDIR_X=/d"}) || !slices.Equal(dropped, []string{"CLAUDE_CODE_TMPDIR", "CLAUDE_TMPDIR"}) {
		t.Errorf("given twice: %q handed, %q left out", env, dropped)
	}
}
