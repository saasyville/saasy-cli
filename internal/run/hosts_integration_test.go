//go:build integration

package run

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The hosts table: a run whose Builder's remote is on a host the
// machine's table does not name, or on one whose kind is not built yet, is
// refused before the claim, by hand or as the daemon starts it, and so is one
// that lacks the secret a host of the table needs, or holds an App's key that
// does not parse. Nothing is
// claimed, recorded, or started, and the ticket stays ready. The Driver's
// host is the real one; the remote is never reached, since the host is found
// before the base is fetched.
func TestAHostTheRunCannotServeIsRefusedBeforeTheClaim(t *testing.T) {
	t.Parallel()
	github := config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken}
	app := config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"}
	gitlab := config.Host{Kind: config.HostGitLab, Identity: config.IdentityToken}
	for _, c := range []struct {
		name, remote string
		hosts        map[string]config.Host
		secrets      Secrets
		unattended   bool
		want         string
	}{
		{"a host a config with no table does not name", "git@gitlab.com:org/api.git", nil, Secrets{Login: testLogin, GitHub: testGitHub}, false,
			"builder api: the remote git@gitlab.com:org/api.git is on gitlab.com, which the hosts table of this machine's config does not name (it names github.com)"},
		{"the same, as the daemon starts it", "git@gitlab.com:org/api.git", nil, Secrets{Login: testLogin, GitHub: testGitHub}, true,
			"which the hosts table of this machine's config does not name"},
		{"a gitlab host", "git@gitlab.com:org/api.git", map[string]config.Host{"gitlab.com": gitlab}, Secrets{Login: testLogin, GitLab: testGitLab}, false,
			"a gitlab host in the hosts table: the GitLab adapter is not built yet"},
		{"a github host in app mode, its key no RSA key", "git@github.com:org/api.git", map[string]config.Host{"github.com": app}, Secrets{Login: testLogin, GitHubAppKey: runner.Secret(testKey())}, true,
			EnvGitHubAppKey + ", or the file " + EnvGitHubAppKeyFile + " names, holds a PEM block that does not parse as an RSA private key"},
		{"app mode with no key", "git@github.com:org/api.git", map[string]config.Host{"github.com": app}, Secrets{Login: testLogin, GitHub: testGitHub}, false,
			EnvGitHubAppKey + " is not set: host github.com is a github host in app mode"},
		{"another host of the table with no token", "git@github.com:org/api.git", map[string]config.Host{"github.com": github, "gitlab.com": gitlab}, Secrets{Login: testLogin, GitHub: testGitHub}, false,
			EnvGitLabToken + " is not set: host gitlab.com is a gitlab host in token mode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", c.remote, "plain")}, "the builder's remote on a code host")
			tk := s.ticket(goodBody)
			s.driver.Config.Hosts = c.hosts
			s.driver.Secrets = c.secrets
			s.driver.Host = CodeHost("test")
			s.driver.Unattended = c.unattended
			announced := false
			s.driver.Announce = func(string) { announced = true }
			res, err := s.driver.Run(s.ctx, tk.ID)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal holding %q, got %v", c.want, err)
			}
			if res.Status != "" || res.RunID != "" || announced {
				t.Errorf("a refused run has no status, no run, and says no run ID: %+v", res)
			}
			if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(got.Comments) != 0 {
				t.Errorf("the ticket of a refused run stays ready and untouched: %s, %+v", got.Status, got.Comments)
			}
			if len(s.runs()) != 0 || len(s.transitions()) != 0 || s.session.launched != 0 || len(s.clones()) != 0 {
				t.Errorf("a refused run records, starts, and clones nothing: runs %v, commits %q, clones %v", s.runs(), s.transitions(), s.clones())
			}
		})
	}
}

// The stages ask per stage: the checks before the
// claim and the pull request each ask the host for a credential, and the run
// keeps none across the session, so a session that ran past its token's hour
// opens its pull request on a token of the next. Each token the run is
// handed is held as its secrets are: a branch that holds one is not pushed,
// and a failure that repeats one is recorded without it. The host is asked
// who the run is, and whether it sees the repository, before the first git
// call that carries the credential, in a run and in a gate-again, so that a
// credential the host refuses is refused in the host's words and not in
// git's.
func TestEachStageAsksForItsOwnCredential(t *testing.T) {
	t.Parallel()
	const first, next = "ghs_installationTokenOfHour00", "ghs_installationTokenOfHour01"
	const name = "the installation token minted for this run"
	anHour := func(s *scratch) func(runner.RunSpec) {
		work := goodWork(t)
		return func(spec runner.RunSpec) { work(spec); s.host.hour++ }
	}
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.work = anHour(s)
	if res, err := s.driver.Run(s.ctx, tk.ID); err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("an hour-long session: %+v, %v", res, err)
	}
	// The checkout's clone, the base's fetch, and the search for the ticket's
	// branches after the host's checks, the push before the pull request.
	if want := []string{"Identity", "CheckAccess " + first, "CheckRule " + first, "git " + first, "git " + first, "git " + first, "git " + next, "OpenPR " + next}; !slices.Equal(s.host.given, want) {
		t.Errorf("the calls were made in the order %q, want %q", s.host.given, want)
	}
	// Each git call that reached the repository was handed a credential of
	// its own moment: the checkout's clone, the fetch, and the search for the
	// ticket's branches before the session, the push after it, on the token
	// the pull request was opened with.
	if want := []string{first, first, first, next}; !slices.Equal(s.host.gitAsked, want) {
		t.Errorf("git's calls were handed %q, want %q", s.host.gitAsked, want)
	}

	// A gate-again: the host's checks, then the search for the ticket's
	// branches on origin, which finds the branch the first run pushed before
	// its gate failed, so no push, and the pull request.
	s, tk, _ = failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	s.host.given = nil
	if res, err := s.driver.GateAgain(s.ctx, tk.ID); err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("a gate-again: %+v, %v", res, err)
	}
	if want := []string{"Identity", "CheckAccess " + first, "CheckRule " + first, "git " + first, "OpenPR " + first}; !slices.Equal(s.host.given, want) {
		t.Errorf("a gate-again's calls were made in the order %q, want %q", s.host.given, want)
	}

	s = newScratch(t, nil)
	tk = s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "notes.txt", "token: "+first+"\n") }
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "failed at "+StageScan) || !strings.Contains(err.Error(), "holds "+name+" (as written) in the file `notes.txt`") || strings.Contains(err.Error(), first) {
		t.Errorf("a branch that holds the token: %v", err)
	}
	if s.onRemote(res.Branch) {
		t.Errorf("a branch that holds the token was pushed")
	}

	s = newScratch(t, nil)
	tk = s.ticket(goodBody)
	s.session.work = anHour(s)
	s.host.openErr = errors.New("GitHub answered 401 to " + next)
	res, err = s.driver.Run(s.ctx, tk.ID)
	rec, rerr := s.svc.Store.ReadRun(res.RunID)
	if err == nil || rerr != nil || rec.Failure == nil || strings.Contains(err.Error(), next) || strings.Contains(rec.Failure.Reason, next) || !strings.Contains(rec.Failure.Reason, "["+name+" removed]") {
		t.Errorf("a failure that repeats the pull request's token: %v; recorded %+v, %v", err, rec.Failure, rerr)
	}
}

// Finish asks the host for the stage's credential before the push,
// which carries it: a credential that cannot be
// had leaves nothing pushed and opens nothing.
func TestAPushIsNotMadeWithoutTheStagesCredential(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	work := goodWork(t)
	s.session.work = func(spec runner.RunSpec) { work(spec); s.host.ended = true }
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || res.Failure == nil || res.Failure.Stage != StagePush || !strings.Contains(err.Error(), "GitHub answered 503. Nothing was pushed") {
		t.Fatalf("want a failure at %s, got %+v, %v", StagePush, res.Failure, err)
	}
	if s.onRemote(res.Branch) || len(s.host.opened) != 0 {
		t.Errorf("a stage with no credential pushed or opened: on origin %v, opened %d", s.onRemote(res.Branch), len(s.host.opened))
	}
}

// The hint after a pull request the host refused: the failure says that a
// ticket set to in_review by hand is not
// polled until its run's record names the pull request, and the way out, in
// the error and in the record alike: the daemon's poll leaves such a ticket
// alone (ticket.LatestPull).
func TestAFailedPullRequestSaysAHandMoveIsNotPolled(t *testing.T) {
	t.Parallel()
	const hint = "a ticket set to in_review by hand is not polled until its run's record names the pull request (pr_url), so set it done or failed by hand once the pull request is settled, or mend the record"
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || !strings.Contains(err.Error(), hint) || !strings.Contains(res.Failure.Reason, hint) {
		t.Fatalf("want a failure at %s with the hint, got %+v, %v", StagePR, res.Failure, err)
	}
}

// A rule not held or not confirmed, the weaker mode, is warned of by a run
// typed by hand, naming the host, the mode, and the lines, and the run goes
// on, its record holding the answer, its ticket's comment at in_review one
// line naming the host, the mode, the state, and what was read, and its pull
// request's body one line saying the rule was not enforced; a daemon's run is
// refused before its claim unless the Builder's charter entry allows it, the
// refusal naming the key, the host, and the lines; a rule held is said in the
// progress alone.
func TestTheWeakerModeIsSaidAndGatedByTheCharter(t *testing.T) {
	t.Parallel()
	const weaker = "github.com did not enforce, against the run's identity in token mode, a rule that keeps it from merging into main without a person's approval"
	for _, c := range []struct {
		name, state string
		unattended  bool
		allowed     bool
		refused     bool
	}{
		{"not held, by hand", codehost.RuleNotHeld, false, false, false},
		{"not confirmed, by the daemon, not allowed", codehost.RuleNotConfirmed, true, false, true},
		{"not held, by the daemon, allowed", codehost.RuleNotHeld, true, true, false},
		{"held, by the daemon", codehost.RuleHeld, true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			if c.allowed {
				s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + "unattended_in_weaker_mode = true\n"}, "the weaker mode allowed")
			}
			tk := s.ticket(goodBody)
			s.host.state, s.host.warnings = c.state, []string{"main of org/api was not found to refuse a force push"}
			s.driver.Unattended = c.unattended
			var said []string
			s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
			lines := "the stand-in host says " + c.state + "; main of org/api was not found to refuse a force push"
			res, err := s.driver.Run(s.ctx, tk.ID)
			if c.refused {
				for _, want := range []string{"was not claimed: the weaker mode: " + weaker + " (not confirmed): " + lines, "unattended_in_weaker_mode = true under [builders.api] in charter.toml"} {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("want a refusal holding %q, got %v", want, err)
					}
				}
				if res.Status != "" || len(s.runs()) != 0 || s.session.launched != 0 || s.read(tk.ID).Status != ticket.StatusReady {
					t.Errorf("a refused run claimed or started something: %+v", res)
				}
				return
			}
			if err != nil || res.Status != ticket.StatusInReview {
				t.Fatalf("Run: %+v, %v", res, err)
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || rec.Rule == nil || rec.Rule.State != c.state || strings.Join(rec.Rule.Lines, "; ") != lines {
				t.Fatalf("the record's rule: %+v, %v", rec.Rule, err)
			}
			got := s.read(tk.ID)
			comment := got.Comments[len(got.Comments)-1].Text
			body := s.host.opened[0].Body
			progress := strings.Join(said, "\n")
			if c.state == codehost.RuleHeld {
				if len(res.Warnings) != 0 || strings.Contains(comment, "weaker") || strings.Contains(body, "weaker") || !strings.Contains(progress, "github.com holds the rule that keeps mayor from merging into main without a person's approval: "+lines) {
					t.Errorf("a rule held is said in the progress alone: warnings %q, comment %q, progress %q", res.Warnings, comment, progress)
				}
				return
			}
			if len(res.Warnings) != 1 || res.Warnings[0] != "the weaker mode: "+weaker+" (not held): "+lines {
				t.Errorf("the warnings: %q", res.Warnings)
			}
			if !strings.HasSuffix(comment, "\nIn the weaker mode: "+weaker+" (not held): "+lines+".") {
				t.Errorf("the comment at in_review: %q", comment)
			}
			if !strings.Contains(body, "- weaker mode: `"+weaker+" (not held)`\n") {
				t.Errorf("the pull request's body lacks the line:\n%s", body)
			}
			if strings.Contains(progress, "holds the rule") {
				t.Errorf("the progress says the rule holds: %s", progress)
			}
		})
	}
}

// A run holds every secret it was started with, whatever its
// Builder's host needs, and its branch is searched for each before the push.
// A GitLab token, or one line of the App's key, in a commit fails the run at
// the scan, with the secret named and its value nowhere.
func TestTheRunsScanSearchesForEverySecretItHolds(t *testing.T) {
	t.Parallel()
	key := appKey()
	line := bodyLines(key)[5]
	for _, c := range []struct{ name, content, want string }{
		{"the GitLab token", "GITLAB_TOKEN=" + testGitLab + "\n", "holds the GitLab token (" + EnvGitLabToken + ") (as written) in the file `notes.txt`"},
		{"a line of the App's key", "key: " + line + "\n", "holds the GitHub App's key (" + EnvGitHubAppKey + ") (a line of its PEM body) in the file `notes.txt`"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			// The login is the Builder's account's secret.
			s.driver.Secrets = Secrets{Accounts: map[string]runner.Secret{EnvAPIKey: testLogin}, GitHub: testGitHub, GitHubAppKey: runner.Secret(key), GitLab: testGitLab}
			tk := s.ticket(goodBody)
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "notes.txt", c.content) }
			res, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || !strings.Contains(err.Error(), "failed at "+StageScan) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a failure at %s holding %q, got %v", StageScan, c.want, err)
			}
			rec, rerr := s.svc.Store.ReadRun(res.RunID)
			if rerr != nil || rec.Failure == nil {
				t.Fatalf("the run record: %+v, %v", rec, rerr)
			}
			for _, secret := range []string{testGitLab, line} {
				if strings.Contains(err.Error(), secret) || strings.Contains(rec.Failure.Reason, secret) {
					t.Errorf("the failure repeats a secret: %v", err)
				}
			}
			if res.Status != ticket.StatusFailed || s.onRemote(res.Branch) || len(s.host.opened) != 0 {
				t.Errorf("a branch that holds a secret is not pushed: %+v, on origin %v", res, s.onRemote(res.Branch))
			}
		})
	}
}
