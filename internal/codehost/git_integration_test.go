//go:build integration

package codehost

import (
	"context"
	"encoding/base64"
	"io/fs"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The whole path by hand: a run in app mode asks who it is, the rule, and a
// token minted for its repository; fetches the base into the daemon's
// checkout, makes the clone, pushes the branch, and opens its pull request,
// every call to the repository with the token of the moment in its header, on
// a machine with no SSH key, no credential helper, and no stored login: the
// home directory is an empty folder, and the configured remote, an ssh one, is
// never reached. The repository is a bare one served over smart HTTP by git's
// own http-backend, through net/http/cgi, on a port of this machine, refusing
// every request without the token's header. A Builder session's boundary lets
// no port be bound, so there the test says so and skips: it is run from a
// terminal.
func TestAnAppRunReachesItsRepositoryWithNoLoginOfTheUsers(t *testing.T) {
	testutil.RequireGit(t)
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no port of this machine can be bound here (%v), as inside a Builder session's boundary: run this test from a terminal", err)
	}
	g, w, host := newAppWorld(t)
	w.answers = map[string]string{
		"/repos/saasyville/example/rules/branches/main": "HTTP/2.0 200 OK\r\n\r\n" + `[{"type":"pull_request","parameters":{"required_approving_review_count":1}},{"type":"non_fast_forward"}]`,
		"/repos/saasyville/example/pulls":               "HTTP/2.0 201 Created\r\n\r\n" + `{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`,
	}
	srv := t.TempDir()
	bare := filepath.Join(srv, "saasyville", "example.git")
	testutil.Git(t, srv, "init", "-q", "--bare", "-b", "main", bare)
	testutil.Git(t, bare, "config", "http.receivepack", "true")
	// Every push starts receive-pack here, which reads this repository's own
	// config alone, as BareRemote's does.
	testutil.NoHousekeeping(t, bare)
	seed := testutil.CloneOf(t, bare)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hall\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "README.md")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + srv, "GIT_HTTP_EXPORT_ALL=1"}, InheritEnv: []string{"PATH"}}
	var mu sync.Mutex
	var headers []string
	server := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("Authorization"))
		mu.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			rw.Header().Set("WWW-Authenticate", `Basic realm="hall"`)
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(rw, r)
	})}
	go server.Serve(port)
	t.Cleanup(func() { server.Close() })
	g.Git = "http://" + port.Addr().String()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	ctx := t.Context()
	if _, err := g.Identity(ctx, hall); err != nil {
		t.Fatal(err)
	}
	if rule, err := g.CheckRule(ctx, hall, "main"); err != nil || rule.State != RuleHeld {
		t.Fatalf("the rule: %+v, %v", rule, err)
	}
	work := t.TempDir()
	repo := vcs.BuilderRepo{
		Builder: "example", Remote: "git@github.com:saasyville/example.git",
		Checkout: filepath.Join(work, "checkouts", "example"),
		Clone:    filepath.Join(work, "builders", "example", "00000000-0000-4000-8000-000000000001"),
		Origin: func(ctx context.Context) (vcs.Reach, error) {
			cred, err := g.Credential(ctx, hall)
			if err != nil {
				return vcs.Reach{}, err
			}
			url, header, err := g.GitRemote(hall, cred)
			return vcs.Reach{URL: url, Header: header.Reveal(), Minted: cred.Minted}, err
		},
	}
	base, err := repo.Base(ctx)
	if err != nil {
		t.Fatalf("Base: %v", err)
	}
	br, err := repo.BranchAt(ctx, "ex-3f9a1c2", "Add a thing", base)
	if err != nil {
		t.Fatalf("BranchAt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo.Clone, "thing.txt"), []byte("the thing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, repo.Clone, "add", "thing.txt")
	testutil.Git(t, repo.Clone, "commit", "-q", "-m", "add thing.txt", "-m", vcs.TicketTrailer+": ex-3f9a1c2")
	collected, err := repo.Collect(ctx, br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if err := repo.Push(ctx, collected); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got := testutil.GitOut(t, bare, "rev-parse", "refs/heads/"+br.Name); got != collected.Tip {
		t.Errorf("the repository holds %s at %q, want %s", br.Name, got, collected.Tip)
	}
	cred, err := g.Credential(ctx, hall)
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := g.OpenPR(ctx, cred, PullRequest{Repo: hall, Head: br.Name, Base: "main", Title: "Add a thing (ex-3f9a1c2)", Body: "b"}); err != nil || opened.Number != 41 {
		t.Fatalf("OpenPR: %+v, %v", opened, err)
	}

	token := w.tokens()[0]
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
	if len(w.tokens()) != 1 || len(headers) == 0 {
		t.Fatalf("minted %d tokens; the repository was asked %d times", len(w.tokens()), len(headers))
	}
	for i, h := range headers {
		if h != want {
			t.Errorf("request %d to the repository carried %q, want the minted token's header", i, h)
		}
	}
	for _, a := range host.asked() {
		if a.Path == "/repos/saasyville/example/pulls" && a.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("the pull request was opened with %q", a.Header.Get("Authorization"))
		}
	}
	filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if raw, _ := os.ReadFile(path); strings.Contains(string(raw), token) || strings.Contains(string(raw), want[len("Basic "):]) {
				t.Errorf("%s holds the token", path)
			}
		}
		return nil
	})
	if remote := testutil.GitOut(t, repo.Checkout, "config", "--get", "remote.origin.url"); remote != repo.Remote {
		t.Errorf("the checkout's origin is %q, want the configured remote by name", remote)
	}
}
