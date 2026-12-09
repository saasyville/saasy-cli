//go:build integration

package vcs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The push and the fetches of a Builder's repository, the base's and a
// round's (FetchRound): with an Origin, each goes to the URL it gives, the
// credential asked for before the call, its header in the call's environment
// alone and on the local profile, so that no command line holds it (ps would
// not show it) and no file under the checkout, the clone, or the folders
// around them does; git reads it as the header of that URL. Origin's host is
// one that never resolves, so the calls fail after they started and nothing
// is sent. A credential that cannot be had starts no push.
func TestThePushCarriesTheCredentialInTheHeaderAndNowhereElse(t *testing.T) {
	const (
		addr   = "https://git.example.invalid/org/api.git"
		token  = "ghs_theRunsOwnInstallationToken01"
		header = "Authorization: Basic eC1hY2Nlc3MtdG9rZW46Z2hzX3RoZVJ1bnNPd25JbnN0YWxsYXRpb25Ub2tlbjAx"
	)
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	collected, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	f.repo.Origin = func(context.Context) (Reach, error) { asked++; return Reach{URL: addr, Header: header}, nil }
	var started []*exec.Cmd
	observe = func(cmd *exec.Cmd) { started = append(started, cmd) }
	t.Cleanup(func() { observe = nil })

	if _, err := f.repo.Base(t.Context()); err == nil || !strings.Contains(err.Error(), "git.example.invalid") {
		t.Errorf("Base from a host that does not resolve: %v", err)
	}
	if err := f.repo.Push(t.Context(), collected); err == nil || !strings.Contains(err.Error(), "pushing "+br.Name+" to "+f.remote) {
		t.Errorf("Push to a host that does not resolve: %v", err)
	}
	// A round's first call fetches the ticket's branch from origin.
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, collected.Tip); err == nil || !strings.Contains(err.Error(), "git.example.invalid") {
		t.Errorf("FetchRound from a host that does not resolve: %v", err)
	}
	if asked != 3 {
		t.Errorf("the credential was asked for %d times, want once before each fetch and once before the push", asked)
	}
	var reached []string
	for _, cmd := range started {
		args := strings.Join(cmd.Args, " ")
		if strings.Contains(args, token) || strings.Contains(args, header) || strings.Contains(args, "eC1hY2Nl") {
			t.Errorf("a command line holds the credential: %s", args)
		}
		if !slices.Contains(cmd.Args, addr) {
			continue
		}
		reached = append(reached, cmd.Args[slices.Index(cmd.Args, f.repo.Checkout)+1])
		for _, want := range []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=http.https://git.example.invalid/.extraHeader", "GIT_CONFIG_VALUE_0=" + header,
			"GIT_CONFIG_KEY_1=http.followRedirects", "GIT_CONFIG_VALUE_1=initial", "GIT_CONFIG_GLOBAL=" + os.DevNull} {
			if !slices.Contains(cmd.Env, want) {
				t.Errorf("%s ran without %s in its environment", args, want)
			}
		}
		if slices.Contains(cmd.Args, "origin") {
			t.Errorf("%s names the configured remote", args)
		}
	}
	if !slices.Equal(reached, []string{"fetch", "push", "fetch"}) {
		t.Errorf("the calls that reached the URL: %q, want the base's fetch, the push, and the round's fetch", reached)
	}
	// git reads the header as the one for the URL's host, and the redirects
	// it follows as the initial request's alone, from the environment alone.
	env, _ := headerEnv(addr, header)
	got, err := (call{profile: local, dir: f.repo.Checkout, env: env}).run(t.Context(), "config", "--get-urlmatch", "http.extraheader", addr)
	if err != nil || strings.TrimSpace(got) != header {
		t.Errorf("git reads the header for %s as %q, %v", addr, got, err)
	}
	got, err = (call{profile: local, dir: f.repo.Checkout, env: env}).run(t.Context(), "config", "--get-urlmatch", "http.followredirects", addr)
	if err != nil || strings.TrimSpace(got) != "initial" {
		t.Errorf("git reads http.followRedirects for %s as %q, %v", addr, got, err)
	}
	root := filepath.Dir(filepath.Dir(f.repo.Checkout))
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if raw, _ := os.ReadFile(path); strings.Contains(string(raw), token) || strings.Contains(string(raw), "eC1hY2Nl") {
				t.Errorf("%s holds the credential", path)
			}
		}
		return nil
	})
	if raw, err := os.ReadFile(filepath.Join(f.repo.Checkout, ".git", "config")); err != nil || !strings.Contains(string(raw), "url = "+f.remote) {
		t.Errorf("the checkout's origin is not the configured remote: %s, %v", raw, err)
	}

	started = nil
	f.repo.Origin = func(context.Context) (Reach, error) { return Reach{}, errors.New("the mint failed") }
	if err := f.repo.Push(t.Context(), collected); err == nil || !strings.Contains(err.Error(), "no credential to reach "+f.remote+" with: the mint failed") {
		t.Errorf("a credential that cannot be had: %v", err)
	}
	for _, cmd := range started {
		if slices.Contains(cmd.Args, "push") {
			t.Errorf("a push was started with no credential: %s", strings.Join(cmd.Args, " "))
		}
	}
	if hasRef(f.remote, "refs/heads/"+br.Name) {
		t.Error("the branch is on origin")
	}
}

// Against a real bare remote, a round's push is leased on the commit it
// continued, so a branch origin holds there is moved forward to the round's
// tip; one deleted at origin since is refused with the lease's error and
// origin holds no branch after it; one moved at origin to another commit is
// refused and origin keeps that commit; and a new run's branch, with no
// From, is pushed as before.
func TestARoundsPushIsLeasedOnTheCommitItContinued(t *testing.T) {
	round := func(t *testing.T) (fixture, Collected, string) {
		f := newFixture(t)
		br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
		r := f.continued(t, br, earlier)
		f.builderCommit(t, "round.txt", "answer the review", trailer(fixtureTicket))
		got, err := f.repo.Collect(t.Context(), r)
		if err != nil || got.Branch.From != earlier {
			t.Fatalf("Collect = %+v, %v", got, err)
		}
		return f, got, earlier
	}
	for _, c := range []struct {
		name   string
		person func(t *testing.T, f fixture, name string) string
	}{
		{"at the commit it continued", nil},
		{"deleted at origin since", func(t *testing.T, f fixture, name string) string {
			testutil.Git(t, f.seed, "push", "-q", "origin", "--delete", name)
			return ""
		}},
		{"moved at origin since", func(t *testing.T, f fixture, name string) string {
			testutil.Git(t, f.seed, "push", "-q", "-f", "origin", "HEAD:refs/heads/"+name)
			return rev(t, f.seed, "HEAD")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, got, earlier := round(t)
			name := got.Branch.Name
			if c.person == nil {
				if err := f.repo.Push(t.Context(), got); err != nil || rev(t, f.remote, "refs/heads/"+name) != got.Tip || rev(t, f.remote, "refs/heads/"+name+"^") != earlier {
					t.Errorf("the push: %v", err)
				}
				return
			}
			left := c.person(t, f, name)
			err := f.repo.Push(t.Context(), got)
			var leased *LeaseRefusedError
			if !errors.As(err, &leased) || leased.Branch != name || leased.From != earlier || !strings.Contains(err.Error(), "the commit the round continued") {
				t.Errorf("the push: %v", err)
			}
			switch on := hasRef(f.remote, "refs/heads/"+name); {
			case left == "" && on:
				t.Error("origin holds the branch the push was refused for")
			case left != "" && (!on || rev(t, f.remote, "refs/heads/"+name) != left):
				t.Errorf("origin no longer holds the branch at %s, where a person moved it", left)
			}
		})
	}
	t.Run("a new run's", func(t *testing.T) {
		f := newFixture(t)
		br := f.branch(t)
		tip := f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
		got, err := f.repo.Collect(t.Context(), br)
		if err != nil || got.Branch.From != "" {
			t.Fatalf("Collect = %+v, %v", got, err)
		}
		if err := f.repo.Push(t.Context(), got); err != nil || rev(t, f.remote, "refs/heads/"+br.Name) != tip {
			t.Errorf("the push: %v", err)
		}
	})
}
