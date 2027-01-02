//go:build integration

package publish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A first publication into an empty public repository publishes main as it
// stands, one commit by the bot with the public line for its message and the
// merge's tree; a later one goes on top of the last; two merges not yet
// published go out oldest first, one a run; then there is nothing to
// publish. Each run asks the bot once, each token for the public repository
// alone and with no Workflows, and writes its record.
func TestAPublicationIsOneCommitByTheBotOnThePublicMainHoldingTheMergesTree(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("an earlier merge, never published")
	f.write("main.go", "package main\n", "")
	first := f.merge("the first merge")

	published := func(merge, line, parent string) string {
		t.Helper()
		bots := f.pub.bots
		stdout, stderr, status := f.run("--kind", "changed", "--line", line, "--json")
		var rep Report
		if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Merge != merge || rep.Bot != botName {
			t.Fatalf("publishing %s: %d %+v\n%s%s", merge[:10], status, rep, stdout, stderr)
		}
		public := f.publicMain()
		if public != rep.Public || f.pub.bots != bots+1 {
			t.Errorf("the public main is %s, the report says %s; the bot asked %d times", public, rep.Public, f.pub.bots-bots)
		}
		if got, want := testutil.GitOut(t, f.public, "rev-parse", public+"^{tree}"), testutil.GitOut(t, f.work, "rev-parse", merge+"^{tree}"); got != want {
			t.Errorf("the public commit's tree is %s, the merge's %s", got, want)
		}
		if got := testutil.GitOut(t, f.public, "log", "-1", "--format=%an <%ae>|%cn <%ce>|%s|%P", public); got != botName+" <"+botEmail+">|"+botName+" <"+botEmail+">|"+line+"|"+parent {
			t.Errorf("the public commit: %s", got)
		}
		pubs := f.publications()
		last := pubs[slices.IndexFunc(pubs, func(p *ticket.Publication) bool { return p.Merge == merge })]
		if last.Public != public || last.Line != line || last.Kind != "changed" || last.Bot != botName || !last.At.Equal(time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)) {
			t.Errorf("the record: %+v", last)
		}
		return public
	}
	p1 := published(first, "Publish the code", "")
	f.write("main.go", "package main\n\nfunc main() {}\n", "")
	second := f.merge("the second merge")
	p2 := published(second, "Give main a body", p1)
	f.write("lib.go", "package main\n", "")
	third := f.merge("the third merge")
	f.remove("lib.go")
	fourth := f.merge("the fourth merge")
	p3 := published(third, "Add a library", p2)
	published(fourth, "Take the library out again", p3)
	if stdout, _, status := f.run("--kind", "changed", "--line", "Nothing new"); status != 0 || !strings.Contains(stdout, "nothing to publish") {
		t.Errorf("with every merge published: %d %s", status, stdout)
	}
	if n := len(f.publications()); n != 4 {
		t.Errorf("%d records, want 4", n)
	}
	for i, repo := range f.pub.asked {
		if repo != (codehost.Repo{Host: "github.com", Owner: "org", Name: "api-public"}) || f.pub.workflows[i] {
			t.Errorf("token %d asked for %+v, workflows %v", i, repo, f.pub.workflows[i])
		}
	}
}

// The copy is fetched from the public repository alone, so after
// publications neither it nor the public repository holds a commit of the
// private history, a blob only the private history held, or a private
// branch or tag; the copy's one ref is the public main. The push names main
// alone, never forced and with no tag.
func TestTheCopyNeverHoldsAnObjectOfThePrivateRepository(t *testing.T) {
	f := newFixture(t)
	f.write("notes.md", "a draft only the private history holds\n", "")
	draft := f.merge("a draft")
	f.write("notes.md", "the notes\n", "")
	f.merge("the notes")
	testutil.Git(t, f.work, "tag", "private-tag", draft)
	testutil.Git(t, f.work, "push", "-q", "origin", "private-tag", "main:refs/heads/private-branch")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the notes"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	f.write("notes.md", "the notes, again\n", "")
	f.merge("the notes again")
	f.calls()
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the notes again"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	draftBlob := testutil.GitOut(t, f.work, "rev-parse", draft+":notes.md")
	private := objects(t, f.private)
	for name, dir := range map[string]string{"the copy": f.p.Mirror("proj"), "the public repository": f.public} {
		held := objects(t, dir)
		for id := range held {
			if private[id] && testutil.GitOut(t, f.private, "cat-file", "-t", id) == "commit" {
				t.Errorf("%s holds the private commit %s", name, id)
			}
		}
		if held[draftBlob] || held[draft] {
			t.Errorf("%s holds the draft", name)
		}
	}
	if refs := testutil.GitOut(t, f.p.Mirror("proj"), "for-each-ref", "--format=%(refname)"); refs != "refs/remotes/origin/main" {
		t.Errorf("the copy's refs: %s", refs)
	}
	if refs := testutil.GitOut(t, f.public, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("the public repository's refs: %s", refs)
	}
	var pushes []string
	for _, c := range f.calls() {
		if strings.Contains(c.args, " push ") {
			pushes = append(pushes, c.args[strings.Index(c.args, " push ")+1:])
		}
	}
	if len(pushes) != 1 || pushes[0] != "push --quiet --no-recurse-submodules -- "+f.public+" "+f.publicMain()+":refs/heads/main" {
		t.Errorf("the pushes: %q", pushes)
	}
}

// Each side is reached with its own credential alone, on the local profile:
// the private repository's adapter is made with the Builder's host's secret
// and no publishing key, and its fetch carries its own header; the publishing
// App's adapter is made with its key alone, and the copy is made and fetched
// with the publishing App's token in the header, from its URL, and never from
// the private repository's, no other git of a run that reaches the public side
// holding that token or its header. The push is held as the fetch is: its
// header carries the token minted for it, and it holds no other secret. What
// git says, which names a token, is said with the token taken out, and so is a
// host's refusal that names a secret.
func TestEachSideIsReachedWithItsOwnCredentialAlone(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	const privHeader, pubHeader = "Authorization: Basic cHJpdmF0ZS1zaWRl", "Authorization: Basic cHVibGljLXNpZGU="
	f.priv.url, f.priv.header = "https://private.example.invalid/org/api.git", privHeader
	_, stderr, status := f.run("--kind", "changed", "--line", "Publish")
	if status != exitNotMade || !strings.Contains(stderr, "private.example.invalid") {
		t.Fatalf("a private host that does not resolve: %d %s", status, stderr)
	}
	if f.privSecrets.GitHub.Reveal() != builderToken || f.privSecrets.GitHubPublisherKey != "" || f.privSecrets.GitHubAppKey != "" {
		t.Errorf("the private side's adapter was made with %v", f.privSecrets.GitHub != "")
	}
	if f.pubSecrets.GitHubPublisherKey.Reveal() != strings.TrimSpace(publisherKey()) || f.pubSecrets.GitHub != "" {
		t.Error("the publishing App's adapter was made with another secret than its key")
	}
	reached := 0
	for _, c := range f.calls() {
		if strings.Contains(c.args, "private.example.invalid") {
			reached++
			if !slices.Contains(c.env, "GIT_CONFIG_VALUE_0="+privHeader) || !slices.Contains(c.env, "GIT_CONFIG_GLOBAL="+os.DevNull) {
				t.Errorf("%s reached the private side without its header on the local profile", c.args)
			}
		}
		if slices.ContainsFunc(c.env, func(kv string) bool { return strings.Contains(kv, pubHeader) || strings.Contains(kv, publicToken) }) {
			t.Errorf("%s holds the publishing App's credential", c.args)
		}
	}
	if reached == 0 {
		t.Error("no git reached the private side")
	}

	f.priv.url, f.priv.header = f.private, ""
	f.pub.url, f.pub.header = "https://public.example.invalid/org/api-public.git", pubHeader
	if _, stderr, status = f.run("--kind", "changed", "--line", "Publish"); status != exitNotMade || !strings.Contains(stderr, "public.example.invalid") {
		t.Fatalf("a public host that does not resolve: %d %s", status, stderr)
	}
	holdsPublic := func(c call, header string) bool {
		return slices.ContainsFunc(c.env, func(kv string) bool { return strings.Contains(kv, header) || strings.Contains(kv, publicToken) })
	}
	reached = 0
	for _, c := range f.calls() {
		inCopy := strings.Contains(c.args, "-C "+f.p.Mirror("proj")+" ")
		if inCopy && strings.Contains(c.args, f.private) {
			t.Errorf("the copy reached the private repository: %s", c.args)
		}
		if !strings.Contains(c.args, "public.example.invalid") {
			if holdsPublic(c, pubHeader) {
				t.Errorf("%s, which does not reach the public side, holds the publishing App's credential", c.args)
			}
			continue
		}
		reached++
		if !inCopy || !strings.Contains(c.args, " fetch ") || !slices.Contains(c.env, "GIT_CONFIG_VALUE_0="+pubHeader) || !slices.Contains(c.env, "GIT_CONFIG_GLOBAL="+os.DevNull) {
			t.Errorf("%s reached the public side otherwise than the copy's fetch with its header on the local profile", c.args)
		}
	}
	if reached == 0 {
		t.Error("no git reached the public side")
	}

	// git's own words, naming the token the App minted, and a host's refusal
	// naming the Builder's token.
	f.pub.url, f.pub.header = filepath.Join(t.TempDir(), publicToken), ""
	if _, stderr, _ = f.run("--kind", "changed", "--line", "Publish"); strings.Contains(stderr, publicToken) || !strings.Contains(stderr, "removed") {
		t.Errorf("git's words with the minted token in them: %s", stderr)
	}
	f.pub.url, f.priv.refuse = f.public, fmt.Errorf("GitHub refused %s", builderToken)
	if _, stderr, _ = f.run("--kind", "changed", "--line", "Publish"); strings.Contains(stderr, builderToken) || !strings.Contains(stderr, "GitHub refused [") {
		t.Errorf("a host's refusal with the Builder's token in it: %s", stderr)
	}

	// The push, its public side a host that does not resolve, its header made
	// of the token its own credential carries; the fetch before it from the
	// public repository's folder, with none.
	f.priv.refuse = nil
	pushHeader := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+publicToken))
	remotes := 0
	f.pub.remote = func(cred codehost.Credential) (string, string) {
		if remotes++; remotes == 1 {
			return f.public, ""
		}
		return "https://public.example.invalid/org/api-public.git", "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+cred.Token.Reveal()))
	}
	secrets := []string{builderToken, "BEGIN RSA PRIVATE KEY", "a-gitlab-token-of-the-fixture-00", "an-anthropic-api-key-of-the-fixture"}
	t.Setenv(run.EnvGitLabToken, secrets[2])
	t.Setenv(run.EnvAPIKey, secrets[3])
	f.calls()
	if _, stderr, status = f.run("--kind", "changed", "--line", "Publish"); status != exitNotMade || !strings.Contains(stderr, "public.example.invalid") || !strings.Contains(stderr, "nothing is recorded") || strings.Contains(stderr, publicToken) {
		t.Fatalf("a push to a public host that does not resolve: %d %s", status, stderr)
	}
	pushes := 0
	for _, c := range f.calls() {
		pushing := strings.Contains(c.args, " push ")
		if !pushing && holdsPublic(c, pushHeader) {
			t.Errorf("%s, which is not the push, holds the push's credential", c.args)
		}
		if !pushing {
			continue
		}
		pushes++
		if !strings.Contains(c.args, "-C "+f.p.Mirror("proj")+" ") || !strings.Contains(c.args, "public.example.invalid") || !slices.Contains(c.env, "GIT_CONFIG_VALUE_0="+pushHeader) || !slices.Contains(c.env, "GIT_CONFIG_GLOBAL="+os.DevNull) {
			t.Errorf("%s pushed otherwise than from the copy with its token's header on the local profile", c.args)
		}
		for _, kv := range c.env {
			name, _, _ := strings.Cut(kv, "=")
			if slices.Contains([]string{run.EnvGitHubPublisherKey, run.EnvGitHubToken, run.EnvGitHubAppKey, run.EnvGitLabToken, run.EnvAPIKey}, name) || slices.ContainsFunc(secrets, func(s string) bool { return strings.Contains(kv, s) }) {
				t.Errorf("the push holds %s", name)
			}
		}
	}
	if pushes != 1 || remotes != 2 {
		t.Errorf("%d pushes and %d credentials' remotes asked, want one push after one fetch", pushes, remotes)
	}
}

// No program the command starts (the charter's git, the records', the
// checkout's fetch, the copy's fetch and push) holds either key, the other
// secrets a run holds, or an account's secret: in token mode and in app mode,
// and where the committed charter names another host than its file, which
// the command refuses once the charter is opened, starting nothing more.
func TestNoProgramThePublicationStartsHoldsASecret(t *testing.T) {
	f := newFixture(t)
	p := f.p
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}}}
	cfg.Hosts["gitlab.com"] = config.Host{Kind: config.HostGitLab, Identity: config.IdentityToken}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	names := []string{run.EnvGitHubPublisherKey, run.EnvGitHubToken, run.EnvGitHubAppKey, run.EnvSetupToken, run.EnvAPIKey, run.EnvGitLabToken, "TEAM_CLAUDE_KEY"}
	check := func(mode string, wantStatus int) {
		t.Helper()
		t.Setenv(run.EnvSetupToken, "a-claude-login-token-of-the-fixture")
		t.Setenv(run.EnvAPIKey, "an-anthropic-api-key-of-the-fixture")
		t.Setenv(run.EnvGitLabToken, "a-gitlab-token-of-the-fixture-00")
		t.Setenv("TEAM_CLAUDE_KEY", "an-accounts-secret-of-the-fixture")
		if mode == config.IdentityApp {
			t.Setenv(run.EnvGitHubAppKey, publisherKey())
		}
		_, stderr, status := f.run("--kind", "changed", "--line", "Publish "+mode)
		if status != wantStatus {
			t.Fatalf("%s: %d %s", mode, status, stderr)
		}
		calls := f.calls()
		if len(calls) == 0 {
			t.Fatalf("%s: no git was started", mode)
		}
		for _, c := range calls {
			for _, kv := range c.env {
				name, _, _ := strings.Cut(kv, "=")
				if slices.Contains(names, name) || strings.Contains(kv, builderToken) || strings.Contains(kv, "BEGIN RSA PRIVATE KEY") {
					t.Errorf("%s: %s holds %s", mode, c.args, name)
				}
			}
		}
		for _, name := range names {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: saasy's own environment still holds %s", mode, name)
			}
		}
	}
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	check(config.IdentityToken, 0)
	f.write("README.md", "the code, again\n", "")
	f.merge("a second merge")
	cfg.Hosts[config.GitHubCom] = config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liBuildersApp001", PublisherAppClientID: "Iv23liPublisherApp01"}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	check(config.IdentityApp, 0)
	if f.privSecrets.GitHubAppKey == "" || f.privSecrets.GitHub != "" {
		t.Error("in app mode the private side's adapter was not made with the Builders' App's key alone")
	}

	// The committed charter's Builder on another host than its file's.
	testutil.CharterCommit(t, p.Charter("proj"), map[string]string{"charter.toml": charterText + testutil.CharterBuilder("api", "git@gitlab.com:org/api.git", "go")}, "the builder moves")
	file := filepath.Join(p.Charter("proj"), "charter.toml")
	text, _ := os.ReadFile(file)
	if err := os.WriteFile(file, []byte(strings.Replace(string(text), "gitlab.com", "github.com", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(run.EnvGitHubAppKey, publisherKey())
	_, stderr, _ := f.run("--kind", "changed", "--line", "Publish")
	if !strings.Contains(stderr, "on gitlab.com, and its charter.toml on disk said builder \"api\"'s, on github.com") {
		t.Errorf("a committed host that differs from the file's: %s", stderr)
	}
	check(config.IdentityApp, exitNotMade)
}

// A public side whose main is not where the last record left it stops the
// publication for the Chief, with nothing pushed or recorded; one whose main
// holds the merge's tree already gets the merge's record, and no push.
func TestThePublicSideIsHeldToTheLastRecord(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	stranger := testutil.CloneOf(t, f.public)
	if err := os.WriteFile(filepath.Join(stranger, "README.md"), []byte("someone else's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, stranger, "commit", "-q", "-am", "a hand change")
	testutil.Git(t, stranger, "push", "-q", "origin", "main")
	moved := f.publicMain()
	f.write("README.md", "the code, changed\n", "")
	merge := f.merge("a second merge")
	_, stderr, status := f.run("--kind", "changed", "--line", "Change the code")
	if status != exitNotMade || !strings.Contains(stderr, "someone else changed the public side") || f.publicMain() != moved || len(f.publications()) != 1 {
		t.Fatalf("a public side moved by hand: %d %s", status, stderr)
	}

	// The public side made to hold the merge's tree: its record, no push.
	if err := os.WriteFile(filepath.Join(stranger, "README.md"), []byte("the code, changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, stranger, "commit", "-q", "-am", "the merge's tree by hand")
	testutil.Git(t, stranger, "push", "-q", "origin", "main")
	holding := f.publicMain()
	stdout, stderr, status := f.run("--kind", "changed", "--line", "Change the code")
	pubs := f.publications()
	last := pubs[slices.IndexFunc(pubs, func(p *ticket.Publication) bool { return p.Merge == merge })]
	if status != 0 || !strings.Contains(stdout, "recorded") || f.publicMain() != holding || last.Public != holding || last.Bot != botName {
		t.Errorf("a public side holding the merge's tree: %d %s%s %+v", status, stdout, stderr, last)
	}
}

// The scan reads every file's bytes, a binary file's among them, every path,
// the private words with an encoded or escaped character written out, and
// the public line, by the allow-list the merge holds: a hit stops the
// publication with nothing committed in the copy and nothing pushed or
// recorded, and exits 1; a hit the allow-list passes publishes.
func TestTheScanStopsAPublicationWithNothingCommittedOrPushed(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	base := f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	id := "qa-" + "3f9a1c2"
	for _, c := range []struct {
		name, path, content, line, want string
	}{
		{"a word in a binary file", "logo.png", "\x89PNG\x00\x00zorblax\x00\xff", "Add a logo", "zorblax"},
		{"an ID in a path", "docs/" + id + ".md", "notes\n", "Add notes", id},
		{"a percent-encoded at sign", "contact.md", "mailto:a.person%40example.com\n", "Add a contact", "a.person@example.com"},
		{"an escaped at sign", "contact.go", "const to = \"a.person\\x40example.com\"\n", "Add a contact", "a.person@example.com"},
		{"a word in the public line", "fine.md", "fine\n", "Work for Zorblax", "Zorblax"},
	} {
		testutil.Git(t, f.work, "reset", "-q", "--hard", base)
		f.write(c.path, c.content, "")
		f.merge(c.name)
		before, public, records, bots := objects(t, f.p.Mirror("proj")), f.publicMain(), len(f.publications()), f.pub.bots
		stdout, _, status := f.run("--kind", "changed", "--line", c.line, "--json")
		var rep Report
		_ = json.Unmarshal([]byte(stdout), &rep)
		if status != 1 || rep.Outcome != Found || len(rep.Hits) != 1 || rep.Hits[0].Text != c.want {
			t.Errorf("%s: %d %s", c.name, status, stdout)
		}
		if after := objects(t, f.p.Mirror("proj")); len(after) != len(before) || f.publicMain() != public || len(f.publications()) != records || f.pub.bots != bots {
			t.Errorf("%s: the copy holds %d objects where it held %d, the public main moved, a record was written, or the bot was asked", c.name, len(after), len(before))
		}
	}

	// A problem with no hit beside it: an allow-list entry that excuses
	// nothing stops the publication all the same.
	testutil.Git(t, f.work, "reset", "-q", "--hard", base)
	f.write("notes.md", "the notes\n", "")
	f.write(".saasy/scan-allowed.toml", "[[entry]]\ntext = \"an-ordinary-word\"\nfile = \"notes.md\"\nwhy = \"kept\"\n", "")
	f.merge("an entry that excuses nothing")
	before, public, records, bots := objects(t, f.p.Mirror("proj")), f.publicMain(), len(f.publications()), f.pub.bots
	stdout, _, status := f.run("--kind", "changed", "--line", "Add notes", "--json")
	var rep Report
	_ = json.Unmarshal([]byte(stdout), &rep)
	if status != 1 || rep.Outcome != Found || len(rep.Hits) != 0 || len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], `entry for "an-ordinary-word" in notes.md matches nothing in the merge`) {
		t.Errorf("a problem with no hit: %d %s", status, stdout)
	}
	if after := objects(t, f.p.Mirror("proj")); len(after) != len(before) || f.publicMain() != public || len(f.publications()) != records || f.pub.bots != bots {
		t.Errorf("a problem with no hit: the copy holds %d objects where it held %d, the public main moved, a record was written, or the bot was asked", len(after), len(before))
	}
	testutil.Git(t, f.work, "reset", "-q", "--hard", base)
	f.write("contact.md", "mailto:a.person%40example.com\n", "")
	f.write(".saasy/scan-allowed.toml", "[[entry]]\ntext = \"a.person@example.com\"\nfile = \"contact.md\"\nwhy = \"the project's own address\"\n", "")
	f.merge("an allowed address")
	stdout, stderr, status := f.run("--kind", "changed", "--line", "Add the contact")
	if status != 0 || !strings.Contains(stdout, "published") || !strings.Contains(stdout, "2 passed by the allow-list") {
		t.Errorf("an allowed hit: %d %s%s", status, stdout, stderr)
	}
}

// The commit keeps every file as the merge holds it, an executable, a link,
// and a file the copy's ignore rules would skip; a deleted file is gone; a
// submodule is refused; and a commit whose tree is not the merge's is never
// pushed.
func TestTheCommitKeepsEveryFileAsTheMergeHoldsIt(t *testing.T) {
	f := newFixture(t)
	f.write("run.sh", "#!/bin/sh\necho run\n", "x")
	f.write("latest", "run.sh", "l")
	f.write(".gitignore", "*.log\n", "")
	f.write("kept.log", "a log the merge holds\n", "")
	f.write("old.txt", "going\n", "")
	f.merge("files of every kind")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish every kind of file"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	f.remove("old.txt")
	merge := f.merge("a file taken out")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Take a file out"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	public := f.publicMain()
	if got, want := testutil.GitOut(t, f.public, "ls-tree", "-r", public), testutil.GitOut(t, f.work, "ls-tree", "-r", merge); got != want {
		t.Errorf("the public tree:\n%s\nthe merge's:\n%s", got, want)
	}
	for _, want := range []string{"100755 blob", "120000 blob", "kept.log"} {
		if !strings.Contains(testutil.GitOut(t, f.public, "ls-tree", "-r", public), want) || strings.Contains(testutil.GitOut(t, f.public, "ls-tree", "-r", public), "old.txt") {
			t.Errorf("the public tree lacks %s, or holds the file taken out", want)
		}
	}

	// A commit whose tree is not the merge's.
	f.write("more.txt", "more\n", "")
	f.merge("one file more")
	was := laid
	laid = func(files []vcs.TreeFile) []vcs.TreeFile { return files[1:] }
	_, stderr, status := f.run("--kind", "changed", "--line", "One file more")
	laid = was
	if status != exitNotMade || !strings.Contains(stderr, "nothing is pushed") || f.publicMain() != public {
		t.Errorf("a tree that is not the merge's: %d %s", status, stderr)
	}
	if _, stderr, status := f.run("--kind", "changed", "--line", "One file more"); status != 0 {
		t.Fatalf("the merge's own tree: %d %s", status, stderr)
	}

	// A submodule.
	testutil.Git(t, f.work, "update-index", "--add", "--cacheinfo", "160000,"+merge+",vendored")
	testutil.Git(t, f.work, "commit", "-q", "-m", "a submodule")
	testutil.Git(t, f.work, "push", "-q", "origin", "main")
	if _, stderr, status := f.run("--kind", "changed", "--line", "One file more"); status != exitNotMade || !strings.Contains(stderr, "holds a submodule at vendored") {
		t.Errorf("a submodule: %d %s", status, stderr)
	}
}

// Workflows write is asked for the push alone, and only where the commit
// adds, changes, or removes a file under .github/workflows/ against the
// public side's latest commit.
func TestWorkflowsAreAskedOnlyForAPublicationThatTouchesAWorkflow(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("no workflow")
	for _, c := range []struct {
		name string
		edit func()
		want bool
	}{
		{"none", func() {}, false},
		{"one added", func() { f.write(".github/workflows/ci.yml", "on: push\n", "") }, true},
		{"one changed", func() { f.write(".github/workflows/ci.yml", "on: [push]\n", "") }, true},
		{"a file beside it", func() { f.write(".github/CODEOWNERS", "* @org\n", "") }, false},
		{"one removed", func() { f.remove(".github/workflows/ci.yml") }, true},
	} {
		c.edit()
		if c.name != "none" {
			f.merge(c.name)
		}
		f.pub.workflows = nil
		stdout, stderr, status := f.run("--kind", "changed", "--line", "Workflows: "+c.name, "--json")
		var rep Report
		if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Workflows != c.want || len(f.pub.workflows) != 2 || f.pub.workflows[0] || f.pub.workflows[1] != c.want {
			t.Errorf("%s: %d asked %v %s%s", c.name, status, f.pub.workflows, stdout, stderr)
		}
	}
}

// A push the public repository refuses records nothing, and exits 2.
func TestARefusedPushRecordsNothing(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	testutil.Git(t, f.public, "config", "receive.maxInputSize", "1")
	_, stderr, status := f.run("--kind", "changed", "--line", "Publish the code")
	if status != exitNotMade || !strings.Contains(stderr, "nothing is recorded") || f.publicMain() != "" || len(f.publications()) != 0 {
		t.Errorf("a refused push: %d %s", status, stderr)
	}
}

// --dry-run does every step but the push and the record, and says what it
// would publish and what the scan found; the public line is one line of at
// most 72 characters, never empty; the Architect's session is refused; the
// copy is held to the charter's remote and its folder to no link.
func TestTheDryRunTheLineTheSessionAndTheCopysPlace(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	stdout, stderr, status := f.run("--kind", "changed", "--line", "Publish the code", "--dry-run", "--json")
	var rep Report
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != WouldPublish || rep.Public == "" || f.publicMain() != "" || len(f.publications()) != 0 {
		t.Errorf("a dry run: %d %s%s", status, stdout, stderr)
	}
	f.write("NOTES.md", "zorblax\n", "")
	f.merge("a hit")
	if stdout, _, status := f.run("--kind", "changed", "--line", "Publish the code", "--dry-run"); status != 1 || !strings.Contains(stdout, "NOTES.md:1") || f.publicMain() != "" {
		t.Errorf("a dry run's hit: %d %s", status, stdout)
	}
	for name, line := range map[string]string{"empty": " ", "two lines": "one\ntwo", "past 72 characters": strings.Repeat("x", 73)} {
		if _, stderr, status := f.run("--kind", "changed", "--line", line); status != exitNotMade || !strings.Contains(stderr, "the public line") {
			t.Errorf("a line %s: %d %s", name, status, stderr)
		}
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish"); status != exitNotMade || !strings.Contains(stderr, "Architect's session") {
		t.Errorf("the Architect's session: %d %s", status, stderr)
	}
	t.Setenv(config.EnvSession, "")

	testutil.Git(t, f.p.Mirror("proj"), "config", "remote.origin.url", "https://github.com/org/elsewhere")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish"); status != exitNotMade || !strings.Contains(stderr, "the charter's [mirror] names "+publicRemote) {
		t.Errorf("a copy with another origin: %d %s", status, stderr)
	}
	if err := os.RemoveAll(f.p.Mirror("proj")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), f.p.Mirror("proj")); err != nil {
		t.Fatal(err)
	}
	// The floor refuses it too, at the charter's open; the copy's own
	// refusal is vcs's TestTheCopyIsMadeBySaasyAndNeverThroughALink.
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish"); status != exitNotMade || !strings.Contains(stderr, "mirror is a link") {
		t.Errorf("a copy's folder that is a link: %d %s", status, stderr)
	}
}

// saasy publish is refused wherever the session's marker is set to the
// Architect's value or another that is not empty, naming a terminal, before
// it starts any git: nothing is published or recorded, and no adapter is
// made with a secret. With the marker empty the publication is made. Its help
// says so.
func TestPublishIsRefusedUnderAnySessionsMarker(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	f.calls()
	for _, value := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, value)
		_, stderr, status := f.run("--kind", "changed", "--line", "Publish the code")
		if status != exitNotMade || !strings.Contains(stderr, config.EnvSession+" is set") || !strings.Contains(stderr, "run it from a terminal") {
			t.Errorf("%s=%s: %d %s", config.EnvSession, value, status, stderr)
		}
		if calls := f.calls(); len(calls) != 0 {
			t.Errorf("%s=%s: git was started: %v", config.EnvSession, value, calls)
		}
		if f.publicMain() != "" || len(f.publications()) != 0 || !reflect.DeepEqual(f.privSecrets, run.Secrets{}) || !reflect.DeepEqual(f.pubSecrets, run.Secrets{}) {
			t.Errorf("%s=%s: the refused command published, recorded, or made an adapter", config.EnvSession, value)
		}
		// The test's own look at the public main.
		f.calls()
	}
	t.Setenv(config.EnvSession, "")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 || f.publicMain() == "" || len(f.publications()) != 1 {
		t.Errorf("a publication with the marker empty: %d %s", status, stderr)
	}

	if help := strings.Join(strings.Fields(newCmd(&cli.Output{}, world{}).Long), " "); !strings.Contains(help, "refused wherever "+config.EnvSession+" is set to any value but the empty one") {
		t.Errorf("the help does not say the marker refuses it:\n%s", help)
	}
}

// ticketMerge is a merge's message ending with a ticket trailer for each id.
func ticketMerge(subject string, ids ...string) string {
	message := subject + "\n"
	for _, id := range ids {
		message += "\n" + vcs.TicketTrailer + ": " + id
	}
	return message
}

// A merge whose Saasy-Ticket trailer names its ticket is published with the
// ticket's public line, the commit's message, and the record keeps the
// ticket's kind; the dry run says the line, its kind, and the ticket it is
// from, in the report and in --json. A merge that names no ticket says the
// flags were its line's.
func TestAMergeNamingItsTicketIsPublishedWithTheTicketsLine(t *testing.T) {
	f := newFixture(t)
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added a café to the menu", Kind: "added"}, nil)
	f.write("README.md", "the code\n", "")
	merge := f.merge(ticketMerge("Merge pull request 7", "qa-1a2b3c4"))
	stdout, stderr, status := f.run("--dry-run")
	if status != 0 || !strings.Contains(stdout, "would publish") || !strings.Contains(stdout, "Added a café to the menu  (added, from ticket qa-1a2b3c4)") {
		t.Errorf("the dry run: %d %s%s", status, stdout, stderr)
	}
	var rep Report
	stdout, stderr, status = f.run("--json")
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Ticket != "qa-1a2b3c4" || rep.Kind != "added" || rep.Line != "Added a café to the menu" {
		t.Fatalf("publishing: %d %+v %s%s", status, rep, stdout, stderr)
	}
	if got := testutil.GitOut(t, f.public, "log", "-1", "--format=%B", f.publicMain()); got != "Added a café to the menu" {
		t.Errorf("the public commit's message: %q", got)
	}
	if pubs := f.publications(); len(pubs) != 1 || pubs[0].Merge != merge || pubs[0].Line != "Added a café to the menu" || pubs[0].Kind != "added" {
		t.Errorf("the record: %+v", pubs[0])
	}
	f.write("README.md", "the code, again\n", "")
	f.merge("a merge of the Architect's own")
	if stdout, stderr, status := f.run("--line", "Changed the code", "--kind", "changed", "--dry-run"); status != 0 || !strings.Contains(stdout, "Changed the code  (changed, from --line and --kind, the merge naming no ticket)") {
		t.Errorf("a dry run with the flags: %d %s%s", status, stdout, stderr)
	}
}

// A commit that saasy's own merge makes, its second author's trailer beside
// the ticket's and the trailer's words in its title, is published as its
// ticket's.
func TestAMergeThatSaasyMadeIsPublishedWithItsTicketsLine(t *testing.T) {
	f := newFixture(t)
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added a page", Kind: "added"}, nil)
	f.write("README.md", "the code\n", "")
	f.merge(ticketMerge(`Say "`+vcs.TicketTrailer+`: qa-0000000" in a title (#7)`, "qa-1a2b3c4") + "\nCo-authored-by: saasy builder <api@example.invalid>")
	if stdout, stderr, status := f.run("--dry-run"); status != 0 || !strings.Contains(stdout, "Added a page  (added, from ticket qa-1a2b3c4)") {
		t.Errorf("the dry run: %d %s%s", status, stdout, stderr)
	}
}

// The merge's ticket is held to the records and its trailers to one: each
// refusal names the merge and what was found, exits 2, and starts nothing on
// the public side, no record written. A ticket whose stored line was edited
// by hand past the line's rules is refused as one the records lack.
func TestAMergesTicketIsRefusedWithNothingStartedOnThePublicSide(t *testing.T) {
	f := newFixture(t)
	lined := ticket.PublicLine{Text: "Added the code", Kind: "added"}
	f.task("qa-1a2b3c4", "proj", "api", lined, nil)
	f.task("qa-5d6e7f8", "proj", "api", lined, nil)
	f.task("qa-0be1e55", "proj", "api", ticket.PublicLine{}, nil)
	f.task("qa-0717e25", "other", "api", lined, nil)
	f.task("qa-00c0de0", "proj", "web", lined, nil)
	f.task("qa-0ed17ed", "proj", "api", lined, func(raw []byte) []byte {
		return bytes.Replace(raw, []byte("Added the code"), []byte("Added the"+string(rune(0xa0))+"code"), 1)
	})
	for _, c := range []struct {
		name    string
		trailer []string
		flags   []string
		want    string
	}{
		{"two trailers", []string{"qa-1a2b3c4", "qa-5d6e7f8"}, nil, "carries 2 Saasy-Ticket trailers, `qa-1a2b3c4`, `qa-5d6e7f8`, and a merge names one ticket"},
		{"another prefix", []string{"zz-1a2b3c4"}, nil, "names `zz-1a2b3c4` in its Saasy-Ticket trailer, which is no ticket ID of project proj, whose prefix is qa"},
		{"no ticket ID", []string{"the ticket"}, nil, "names `the ticket` in its Saasy-Ticket trailer, which is no ticket ID"},
		{"a ticket the records lack", []string{"qa-0000001"}, nil, "names ticket qa-0000001, which the records of project proj lack"},
		{"a line edited past its rules", []string{"qa-0ed17ed"}, nil, "names ticket qa-0ed17ed, which the records of project proj lack"},
		{"another project's", []string{"qa-0717e25"}, nil, "names ticket qa-0717e25, which is project other's"},
		{"another repository's", []string{"qa-00c0de0"}, nil, "for builder web, whose repository is not the one the charter's [mirror] publishes, builder api's"},
		{"no line", []string{"qa-0be1e55"}, nil, "names ticket qa-0be1e55, which has no public line, the commit's message: `saasy ticket update qa-0be1e55 --public-line \"<sentence>\" --public-kind <kind>`"},
		{"--line beside the ticket's", []string{"qa-1a2b3c4"}, []string{"--line", "Changed the code", "--kind", "changed"}, "the public line is the ticket's: --line and --kind serve a merge that names no ticket. To change the line: `saasy ticket update qa-1a2b3c4"},
		{"--kind beside the ticket's", []string{"qa-1a2b3c4"}, []string{"--kind", "changed"}, "the public line is the ticket's"},
	} {
		f.write("README.md", c.name+"\n", "")
		merge := f.merge(ticketMerge(c.name, c.trailer...))
		f.calls()
		_, stderr, status := f.run(c.flags...)
		if status != exitNotMade || !strings.Contains(stderr, "the merge "+merge[:10]) || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: %d %s\nwant %q", c.name, status, stderr, c.want)
		}
		for _, call := range f.calls() {
			if strings.Contains(call.args, f.p.Mirror("proj")) || strings.Contains(call.args, f.public) {
				t.Errorf("%s: %s was started on the public side", c.name, call.args)
			}
		}
		if f.publicMain() != "" || len(f.publications()) != 0 {
			t.Errorf("%s: something was published or recorded", c.name)
		}
	}
}

// A merge that names no ticket takes --line and --kind, both: either alone,
// neither, an empty --line, an empty --kind, said so, and a kind of no name
// are refused, naming the flags, and both publish, the record keeping the
// kind given.
func TestAMergeNamingNoTicketTakesBothFlags(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge of the Architect's own")
	for name, c := range map[string]struct {
		flags []string
		want  string
	}{
		"--line alone":      {[]string{"--line", "Published the code"}, "names no ticket, carrying no Saasy-Ticket trailer, so its public line is given by --line and --kind, both"},
		"--kind alone":      {[]string{"--kind", "added"}, "given by --line and --kind, both"},
		"neither":           {nil, "given by --line and --kind, both"},
		"an empty --line":   {[]string{"--line", "", "--kind", "added"}, "--line: the public line is empty"},
		"a kind of no name": {[]string{"--line", "Published the code", "--kind", "feature"}, "--kind `feature` is not one of added, changed"},
		"an empty --kind":   {[]string{"--line", "Published the code", "--kind", ""}, "--kind is empty, and it is one of added, changed"},
		"an edge space":     {[]string{"--line", "Published the code ", "--kind", "added"}, "--line: the public line holds a space at character 19, its last"},
	} {
		if _, stderr, status := f.run(c.flags...); status != exitNotMade || !strings.Contains(stderr, c.want) || f.publicMain() != "" {
			t.Errorf("%s: %d %s\nwant %q", name, status, stderr, c.want)
		}
	}
	var rep Report
	stdout, stderr, status := f.run("--line", "Published the code", "--kind", "internal", "--json")
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Ticket != "" || rep.Kind != "internal" {
		t.Fatalf("both flags: %d %+v %s%s", status, rep, stdout, stderr)
	}
	if pubs := f.publications(); len(pubs) != 1 || pubs[0].Line != "Published the code" || pubs[0].Kind != "internal" {
		t.Errorf("the record: %+v", pubs)
	}
}

// Where main gains a --no-ff merge of a side branch after the last record, the
// next publication is the merge, the side branch's commit is never published,
// and the run after it has nothing to publish. The side commit and the merge
// are dated after the first merge, so that a walk of every parent by date
// would come to the side commit next.
func TestAMergeOfASideBranchIsPublishedAndTheSideCommitNever(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	first := f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	testutil.Git(t, f.work, "checkout", "-q", "-b", "side")
	f.write("side.go", "package main\n", "")
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-01T09:00:00Z")
	testutil.Git(t, f.work, "add", "-A")
	testutil.Git(t, f.work, "commit", "-q", "-m", "a commit on the side branch")
	side := testutil.GitOut(t, f.work, "rev-parse", "HEAD")
	testutil.Git(t, f.work, "checkout", "-q", "main")
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-02T09:00:00Z")
	testutil.Git(t, f.work, "merge", "-q", "--no-ff", "-m", "merge the side branch", "side")
	testutil.Git(t, f.work, "push", "-q", "origin", "main")
	merge := testutil.GitOut(t, f.work, "rev-parse", "HEAD")

	stdout, stderr, status := f.run("--kind", "changed", "--line", "Add the side", "--json")
	var rep Report
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Merge != merge {
		t.Fatalf("publishing after the merge of a side branch: %d %+v\n%s%s", status, rep, stdout, stderr)
	}
	if stdout, _, status := f.run("--kind", "changed", "--line", "Nothing new"); status != 0 || !strings.Contains(stdout, "nothing to publish") {
		t.Errorf("the run after it: %d %s", status, stdout)
	}
	var merges []string
	for _, p := range f.publications() {
		merges = append(merges, p.Merge)
	}
	if slices.Contains(merges, side) || !slices.Contains(merges, first) || !slices.Contains(merges, merge) || len(merges) != 2 {
		t.Errorf("the publications name %q; want the first merge and the merge of the side branch, and never %s", merges, side[:10])
	}
}

// A charter.toml with no [mirror] exits 2, saying it publishes nothing, with
// no git started and nothing recorded.
func TestACharterWithNoMirrorPublishesNothingAndStartsNoGit(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	file := filepath.Join(f.p.Charter("proj"), "charter.toml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mirror := "[mirror]\nremote = \"" + publicRemote + "\"\nbuilder = \"api\"\n"
	if !strings.Contains(string(text), mirror) {
		t.Fatalf("the fixture's charter.toml holds no [mirror] to take out:\n%s", text)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(text), mirror, "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	f.calls()
	_, stderr, status := f.run("--kind", "changed", "--line", "Publish the code")
	if status != exitNotMade || !strings.Contains(stderr, "the charter of project proj has no [mirror], so it publishes nothing") {
		t.Errorf("a charter.toml with no [mirror]: %d %s", status, stderr)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Errorf("git was started %d times, first %s", len(calls), calls[0].args)
	}
	if len(f.publications()) != 0 || f.publicMain() != "" {
		t.Error("something was published or recorded")
	}
}

// A tag on the public repository never reaches the copy, and a branch deleted
// on the public side is taken out of the copy's refs at the next fetch.
func TestTheCopyTakesNoTagAndDropsABranchThePublicSideDeleted(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	testutil.Git(t, f.public, "tag", "-a", "v1", "-m", "a release", "main")
	testutil.Git(t, f.public, "branch", "side", "main")
	tag := testutil.GitOut(t, f.public, "rev-parse", "refs/tags/v1")
	copyRefs := func() string { return testutil.GitOut(t, f.p.Mirror("proj"), "for-each-ref", "--format=%(refname)") }
	f.write("README.md", "the code, again\n", "")
	f.merge("a second merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Change the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	if refs := copyRefs(); refs != "refs/remotes/origin/main\nrefs/remotes/origin/side" {
		t.Errorf("the copy's refs, the public side holding a tag and a branch: %q", refs)
	}
	if objects(t, f.p.Mirror("proj"))[tag] {
		t.Error("the copy holds the public side's tag")
	}
	testutil.Git(t, f.public, "branch", "-D", "side")
	f.write("README.md", "the code, a third time\n", "")
	f.merge("a third merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Change the code again"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	if refs := copyRefs(); refs != "refs/remotes/origin/main" {
		t.Errorf("the copy's refs, the public side's branch deleted: %q", refs)
	}
}

// A copy whose own git config sets a key the held repository's check refuses,
// here core.fsmonitor, exits 2 before any fetch of the public side, and
// nothing more is recorded.
func TestACopyWithARefusedKeyIsNotFetched(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	config := filepath.Join(f.p.Mirror("proj"), ".git", "config")
	text, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, append(text, "[core]\n\tfsmonitor = true\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	f.write("README.md", "the code, again\n", "")
	f.merge("a second merge")
	public := f.publicMain()
	f.calls()
	_, stderr, status := f.run("--kind", "changed", "--line", "Change the code")
	if status != exitNotMade || !strings.Contains(stderr, "core.fsmonitor") {
		t.Errorf("a copy with core.fsmonitor in its config: %d %s", status, stderr)
	}
	for _, c := range f.calls() {
		if strings.Contains(c.args, "-C "+f.p.Mirror("proj")+" ") && strings.Contains(c.args, " fetch ") {
			t.Errorf("the copy was fetched: %s", c.args)
		}
	}
	if f.publicMain() != public || len(f.publications()) != 1 {
		t.Error("something more was published or recorded")
	}
}

// Records holding a publication that names no commit of main's first-parent
// history, main rewritten since, exit 2, saying nothing is published until the
// Chief has looked, and nothing is fetched, pushed, or recorded on the public
// side.
func TestRecordsNamingNoCommitOfMainPublishNothing(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	public := f.publicMain()
	testutil.Git(t, f.work, "checkout", "-q", "--orphan", "rewritten")
	f.write("README.md", "a history of its own\n", "")
	testutil.Git(t, f.work, "add", "-A")
	testutil.Git(t, f.work, "commit", "-q", "-m", "a history of its own")
	testutil.Git(t, f.work, "push", "-q", "-f", "origin", "rewritten:main")
	f.calls()
	_, stderr, status := f.run("--kind", "changed", "--line", "Publish the rewrite")
	if status != exitNotMade || !strings.Contains(stderr, "none names a commit of the base branch's first-parent history") || !strings.Contains(stderr, "Nothing is published until the Chief has looked") {
		t.Errorf("records naming no commit of main: %d %s", status, stderr)
	}
	for _, c := range f.calls() {
		if strings.Contains(c.args, f.p.Mirror("proj")) || strings.Contains(c.args, f.public) {
			t.Errorf("%s was started on the public side", c.args)
		}
	}
	if f.publicMain() != public || len(f.publications()) != 1 {
		t.Error("something more was published or recorded")
	}
}

// With no records, a public main that does not hold the merge's tree exits 2,
// saying someone else changed the public side, and nothing is pushed or
// recorded.
func TestAPublicMainWithNoRecordIsLeftForTheChief(t *testing.T) {
	f := newFixture(t)
	stranger := testutil.CloneOf(t, f.public)
	if err := os.WriteFile(filepath.Join(stranger, "README.md"), []byte("someone else's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, stranger, "add", "-A")
	testutil.Git(t, stranger, "commit", "-q", "-m", "a commit by hand")
	testutil.Git(t, stranger, "push", "-q", "origin", "HEAD:main")
	public := f.publicMain()
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	f.calls()
	_, stderr, status := f.run("--kind", "changed", "--line", "Publish the code")
	if status != exitNotMade || !strings.Contains(stderr, "someone else changed the public side") {
		t.Errorf("a public main with no record: %d %s", status, stderr)
	}
	for _, c := range f.calls() {
		if strings.Contains(c.args, " push ") {
			t.Errorf("a push was started: %s", c.args)
		}
	}
	if f.publicMain() != public || len(f.publications()) != 0 {
		t.Error("something was published or recorded")
	}
}

// A ticket's line is scanned as --line is: a hit in it stops the
// publication with nothing committed or pushed. A public side that holds the
// merge's tree already is recorded with the ticket's line and kind.
func TestATicketsLineIsScannedAndRecorded(t *testing.T) {
	f := newFixture(t)
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Worked for Zorblax", Kind: "changed"}, nil)
	f.task("qa-5d6e7f8", "proj", "api", ticket.PublicLine{Text: "Fixed the code", Kind: "fixed"}, nil)
	f.write("README.md", "the code\n", "")
	f.merge(ticketMerge("a merge", "qa-1a2b3c4"))
	stdout, _, status := f.run("--json")
	var rep Report
	_ = json.Unmarshal([]byte(stdout), &rep)
	if status != 1 || rep.Outcome != Found || len(rep.Hits) != 1 || rep.Hits[0].Text != "Zorblax" || rep.Hits[0].File != "" || rep.Ticket != "qa-1a2b3c4" {
		t.Errorf("a hit in the ticket's line: %d %s", status, stdout)
	}
	if held := objects(t, f.p.Mirror("proj")); len(held) != 0 || f.publicMain() != "" || len(f.publications()) != 0 {
		t.Errorf("a hit committed %d objects in the copy, or pushed or recorded something", len(held))
	}

	// The public side made to hold the next merge's tree by hand.
	f.write("README.md", "the code, fixed\n", "")
	merge := f.merge(ticketMerge("a fix", "qa-5d6e7f8"))
	stranger := testutil.CloneOf(t, f.public)
	if err := os.WriteFile(filepath.Join(stranger, "README.md"), []byte("the code, fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, stranger, "add", "-A")
	testutil.Git(t, stranger, "commit", "-q", "-m", "the merge's tree by hand")
	testutil.Git(t, stranger, "push", "-q", "origin", "main")
	stdout, stderr, status := f.run()
	pubs := f.publications()
	if status != 0 || !strings.Contains(stdout, "recorded") || !strings.Contains(stdout, "Fixed the code  (fixed, from ticket qa-5d6e7f8)") || len(pubs) != 1 || pubs[0].Merge != merge || pubs[0].Line != "Fixed the code" || pubs[0].Kind != "fixed" {
		t.Errorf("a public side holding the merge's tree: %d %s%s %+v", status, stdout, stderr, pubs)
	}
}

// A publication goes by the records of the public repository the charter's
// [mirror] names alone: two merges published to one, [mirror] pointed at
// another, empty, refuses the first's copy until it is moved away, then makes
// that repository's first publication, the branch as it stands, though the
// first holds its merge already, each repository's record of the merge a file
// of its own, and the first repository left as it was; then there is nothing
// to publish there.
func TestAPublicationGoesByTheRecordsOfTheMirrorsRemoteAlone(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	f.write("README.md", "the code, changed\n", "")
	second := f.merge("a second merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Change the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	first, firstMain := f.public, f.publicMain()

	const otherRemote = "https://github.com/org/api-release"
	file := filepath.Join(f.p.Charter("proj"), "charter.toml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(string(text), `remote = "`+publicRemote+`"`, `remote = "`+otherRemote+`"`, 1)
	if moved == string(text) {
		t.Fatalf("the fixture's charter.toml names no [mirror] remote to move:\n%s", text)
	}
	if err := os.WriteFile(file, []byte(moved), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.p.Charter("proj"), "commit", "-q", "-a", "-m", "the mirror moves")
	f.public = testutil.BareRemote(t)
	f.pub.url, f.pub.asked = f.public, nil
	if _, stderr, status := f.run("--kind", "changed", "--line", "Change the code"); status != exitNotMade || !strings.Contains(stderr, "the charter's [mirror] names "+otherRemote) || !strings.Contains(stderr, "Move it away") {
		t.Errorf("the copy of the first public repository: %d %s", status, stderr)
	}
	if err := os.Rename(f.p.Mirror("proj"), filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, status := f.run("--kind", "changed", "--line", "Change the code", "--json")
	var rep Report
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Merge != second || rep.Parent != "" || rep.Remote != otherRemote {
		t.Fatalf("the other repository's first publication: %d %+v\n%s%s", status, rep, stdout, stderr)
	}
	if got, want := testutil.GitOut(t, f.public, "rev-parse", "main^{tree}"), testutil.GitOut(t, f.work, "rev-parse", second+"^{tree}"); got != want || testutil.GitOut(t, f.public, "log", "-1", "--format=%P", "main") != "" {
		t.Errorf("the other repository's main holds the tree %s, the merge %s, or has a parent", got, want)
	}
	if testutil.GitOut(t, first, "rev-parse", "main") != firstMain {
		t.Error("the first public repository's main moved")
	}
	store := ticket.Store{Dir: f.p.Records("proj")}
	for _, remote := range []string{"github.com/org/api-public", "github.com/org/api-release"} {
		if _, err := os.Stat(store.PublicationPath(remote, second)); err != nil {
			t.Errorf("the record of the second merge's publication to %s: %v", remote, err)
		}
	}
	by := map[string]int{}
	for _, p := range f.publications() {
		by[p.Remote]++
	}
	if len(by) != 2 || by["github.com/org/api-public"] != 2 || by["github.com/org/api-release"] != 1 {
		t.Errorf("the records by public repository: %v", by)
	}
	if stdout, _, status := f.run("--kind", "changed", "--line", "Nothing new"); status != 0 || !strings.Contains(stdout, "nothing to publish") {
		t.Errorf("with the branch published to the other repository: %d %s", status, stdout)
	}
	for _, repo := range f.pub.asked {
		if repo != (codehost.Repo{Host: "github.com", Owner: "org", Name: "api-release"}) {
			t.Errorf("a token asked for %+v", repo)
		}
	}
}

// While the project's Architect records clone holds a commit the machine's
// records have not taken, a merge that names its ticket is refused before
// the ticket is read, naming the count and the daemon's next tick, with
// nothing started on the public side and nothing written in the clone; with
// no clone, or one level with the records, it goes on, and once the records
// take the commit the line it changed is the one published. A clone whose
// history the take refuses is said as the take says it.
func TestAMergesTicketWaitsForTheArchitectsWritesTheRecordsHaveNotTaken(t *testing.T) {
	f := newFixture(t)
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added the code", Kind: "added"}, nil)
	f.write("README.md", "the code\n", "")
	f.merge(ticketMerge("Merge pull request 7", "qa-1a2b3c4"))
	if stdout, stderr, status := f.run("--dry-run"); status != 0 || !strings.Contains(stdout, "Added the code  (added, from ticket qa-1a2b3c4)") {
		t.Fatalf("with no Architect's clone: %d %s%s", status, stdout, stderr)
	}
	records, clone := f.p.Records("proj"), f.p.ArchitectRecords("proj")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, clone); err != nil {
		t.Fatal(err)
	}
	if stdout, stderr, status := f.run("--dry-run"); status != 0 || !strings.Contains(stdout, "Added the code  (added, from ticket qa-1a2b3c4)") {
		t.Fatalf("with a clone level with the records: %d %s%s", status, stdout, stderr)
	}

	path := filepath.Join(clone, "tickets", "qa-1a2b3c4.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, []byte("Added the code"), []byte("Added the code, confirmed"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "commit", "-q", "-a", "-m", "the line confirmed")
	cloneRefs := testutil.GitOut(t, clone, "for-each-ref", "--format=%(refname) %(objectname)")
	f.calls()
	_, stderr, status := f.run()
	if status != exitNotMade || !strings.Contains(stderr, "the Architect's records clone at "+clone+" holds 1 commit(s) they have not taken") || !strings.Contains(stderr, "the daemon's next tick takes them") {
		t.Errorf("a clone one commit ahead: %d %s", status, stderr)
	}
	for _, c := range f.calls() {
		if strings.Contains(c.args, f.p.Mirror("proj")) || strings.Contains(c.args, f.public) {
			t.Errorf("%s was started on the public side", c.args)
		}
	}
	if f.publicMain() != "" || len(f.publications()) != 0 {
		t.Error("something was published or recorded")
	}
	if refs := testutil.GitOut(t, clone, "for-each-ref", "--format=%(refname) %(objectname)"); refs != cloneRefs || testutil.GitOut(t, clone, "status", "--porcelain") != "" {
		t.Errorf("the clone was written: its refs %s, were %s", refs, cloneRefs)
	}

	// The take, as the daemon's brings the clone's commit in.
	testutil.Git(t, records, "fetch", "-q", clone, "main")
	testutil.Git(t, records, "merge", "-q", "--ff-only", "FETCH_HEAD")
	var rep Report
	stdout, stderr, status := f.run("--json")
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Line != "Added the code, confirmed" {
		t.Fatalf("once the records took the clone's commit: %d %+v %s%s", status, rep, stdout, stderr)
	}

	// A clone of a history of its own.
	if err := os.RemoveAll(clone); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, filepath.Dir(clone), "init", "-q", "-b", "main", "--template=", clone)
	testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "a history of its own")
	f.write("README.md", "the code, again\n", "")
	f.merge(ticketMerge("Merge pull request 8", "qa-1a2b3c4"))
	if _, stderr, status := f.run(); status != exitNotMade || !strings.Contains(stderr, "the Architect's records at "+clone+" are refused") || !strings.Contains(stderr, "shares no history with the records") {
		t.Errorf("a clone the take refuses: %d %s", status, stderr)
	}
}

// The publishing App's key found only in the credentials folder, sealed, is
// read by the command's own read of the folder, its key opened once with the
// passphrase asked for, and the publishing App's adapter is made with it; and
// once read it is taken out of what the command says, a refusal that names it
// saying it by its name.
func TestAPublishingKeySealedInTheCredentialsFolderIsReadAndTakenOutOfWhatIsSaid(t *testing.T) {
	tm, work, was := credentials.TimeMachine, credentials.WorkFactor, opener
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor, opener = tm, work, was })
	f := newFixture(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	creds := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := creds.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(creds.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(creds.Dir, "secrets", run.EnvGitHubPublisherKey), []byte(publisherKey()), 0o600); err != nil {
		t.Fatal(err)
	}
	const pass = "the passphrase of the folder"
	if err := creds.Encrypt([]byte(pass), nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Read(f.p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CredentialsDir = creds.Dir
	if err := config.Save(f.p, cfg); err != nil {
		t.Fatal(err)
	}
	asked := 0
	opener = func() func(credentials.Folder) (*credentials.Key, error) {
		return func(c credentials.Folder) (*credentials.Key, error) { asked++; return c.OpenKey([]byte(pass)) }
	}
	f.folder, f.keyInFolder = folder, true

	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 || asked != 1 || f.pubSecrets.GitHubPublisherKey.Reveal() != strings.TrimSpace(publisherKey()) || f.publicMain() == "" {
		t.Fatalf("a key sealed in the folder: %d, asked %d, %s", status, asked, stderr)
	}
	key := f.pubSecrets.GitHubPublisherKey.Reveal()
	f.pub.refuse = fmt.Errorf("GitHub refused a token for the key %s", key)
	f.write("README.md", "the code, again\n", "")
	f.merge("a second merge")
	_, stderr, status := f.run("--kind", "changed", "--line", "Change the code")
	if status != exitNotMade || strings.Contains(stderr, "PRIVATE KEY") || !strings.Contains(stderr, "GitHub refused a token for the key [the publishing App's key ("+run.EnvGitHubPublisherKey+") removed]") {
		t.Errorf("a refusal naming the key read from the folder: %d %s", status, stderr)
	}
}

// excludesAll is a Time Machine that excludes every folder.
type excludesAll struct{}

func (excludesAll) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excludesAll) Exclude(string) error                           { return nil }
