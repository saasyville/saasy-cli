package vcs

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestAFailedFetchStripsLoginsFromEveryURLAndKeepsTheSSHGitUser(t *testing.T) {
	t.Parallel()
	const login = "made-up-user:made-up-password"
	git := &gitError{
		Args: []string{"fetch", "--", "https://" + login + "@host-a:8443/path@rev"},
		Stderr: "warning: try again\nfatal: 'ssh://git@host-b/a' git@host-c:b " +
			"https://only-user@host-d/c ssh://" + login + "@host-e/d " +
			"other+git://user:long" + strings.Repeat("x", 3000) + "@host-f/e\n",
	}
	for _, err := range []error{git, fmt.Errorf("asking https://%s@host-g for a ref: %w", login, git)} {
		got := failedFetch(err)
		if !errors.Is(got.FetchErr, git) {
			t.Fatal("the fetch lost the git error")
		}
		for _, said := range []string{git.Error(), got.FetchErr.Error(), got.Warning} {
			for _, secret := range []string{"made-up", "only-user", "user:long", "xxxx"} {
				if strings.Contains(said, secret) {
					t.Errorf("the fetch names %q", secret)
				}
			}
			for _, want := range []string{"https://host-a:8443/path@rev", "ssh://git@host-b/a", "git@host-c:b", "https://host-d/c", "ssh://host-e/d", "other+git://host-f/e"} {
				if !strings.Contains(said, want) {
					t.Errorf("the fetch left out %q", want)
				}
			}
		}
	}
}

// What a remote is, a URL or a folder, is told by how it is written. The disk
// is never asked.
func TestARemoteIsAURLOrAnAbsolutePath(t *testing.T) {
	for _, remote := range []string{
		"",
		"git@github.com:saasyville/example.git",
		"github.com:saasyville/example.git",
		"git@host:/srv/git/charter.git",
		"https://github.com/saasyville/example.git",
		"ssh://git@github.com/saasyville/example.git",
		"file:///srv/git/charter.git",
		"/srv/git/charter.git",
	} {
		if err := CheckRemote(remote); err != nil {
			t.Errorf("CheckRemote(%q) = %v", remote, err)
		}
	}
	for remote, part := range map[string]string{
		"charter.git":             "neither a URL",
		"town/charter.git":        "neither a URL",
		"./charter.git":           "neither a URL",
		"../charter.git":          "neither a URL",
		"/srv/git/../charter.git": "not written plainly",
		"/srv/git/charter.git/":   "not written plainly",
		"--upload-pack=evil":      "not a git URL",
		"-oProxyCommand=evil:x":   "not a git URL",
		"git@host:town/a b.git":   "not a git URL",
		"git@host:town/a\n.git":   "not a git URL",
		"ext::sh -c evil":         "not a git URL",
		"ext::evil":               "neither a URL",
		"fd::7":                   "neither a URL",
		"evil://host/charter.git": "neither a URL",
	} {
		if err := CheckRemote(remote); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("CheckRemote(%q) = %v; want an error containing %q", remote, err, part)
		}
	}
}

// A call that reaches a remote reads the global config for a URL, and not for
// a folder, told apart by the remote's text as CheckRemote tells them. A
// file:// URL is a URL.
func TestAFoldersRemoteProfileIsLocalAndAURLsIsNetwork(t *testing.T) {
	for remote, want := range map[string]profile{
		"/srv/git/charter.git":                        local,
		"/Users/mayor/.saasy/projects/town/records":   local,
		"git@github.com:saasyville/example.git":       network,
		"github.com:saasyville/example.git":           network,
		"git@host:/srv/git/charter.git":               network,
		"https://github.com/saasyville/example.git":   network,
		"ssh://git@github.com/saasyville/example.git": network,
		"file:///srv/git/charter.git":                 network,
	} {
		if got := remoteProfile(remote); got != want {
			t.Errorf("remoteProfile(%q) = %d, want %d", remote, got, want)
		}
	}
}

func TestATypedRelativeRemoteIsMadeAbsoluteOnce(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for typed, want := range map[string]string{
		"./charter.git":                 filepath.Join(here, "charter.git"),
		"../charter.git":                filepath.Join(filepath.Dir(here), "charter.git"),
		"git@host:town/charter.git":     "git@host:town/charter.git",
		"https://host/town/charter.git": "https://host/town/charter.git",
		"/srv/git/charter.git":          "/srv/git/charter.git",
		"":                              "",
	} {
		if got, err := NormalizeRemote(typed); err != nil || got != want {
			t.Errorf("NormalizeRemote(%q) = %q, %v; want %q", typed, got, err, want)
		}
	}
	// A bare name is no folder: it is refused, with the way to write one.
	if _, err := NormalizeRemote("charter.git"); err == nil || !strings.Contains(err.Error(), "./ in front") {
		t.Errorf("NormalizeRemote of a bare name = %v", err)
	}
}

// The line of git's standard error that a message keeps is the reason, not a
// warning or a hint that came before it.
func TestGitErrorKeepsTheReason(t *testing.T) {
	for stderr, want := range map[string]string{
		"fatal: not a git repository\n":                                     "fatal: not a git repository",
		"warning: something old\nhint: do this\nfatal: the reason\nmore\n":  "fatal: the reason",
		"hint: do this\nerror: the reason\nfatal: and then\n":               "error: the reason",
		"warning: only this\n":                                              "warning: only this",
		"hint: first\nssh: connect to host example.invalid\nfatal: later\n": "ssh: connect to host example.invalid",
		"hint: first\nssh: connect to host example.invalid\n":               "ssh: connect to host example.invalid",
		"": "",
	} {
		if got := firstLine(stderr); got != want {
			t.Errorf("firstLine(%q) = %q; want %q", stderr, got, want)
		}
	}
}
