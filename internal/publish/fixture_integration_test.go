//go:build integration

package publish

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The made-up secrets and tokens of the fixture, each long enough to be
// searched for, and the publishing App's bot.
const (
	builderToken = "ghp_theBuildersOwnTokenOfTheFixture01"
	privateToken = "ghs_aPrivateTokenTheHostMintedFixture"
	publicToken  = "ghs_aPublicTokenThePublisherMintedFix"
	botName      = "pub-app[bot]"
	botEmail     = "4242+pub-app[bot]@users.noreply.github.com"
	publicRemote = "https://github.com/org/api-public"
)

// publisherKey is a made-up RSA key in PEM, made once a test binary.
var publisherKey = sync.OnceValue(func() string {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
})

// fakeHost stands in for the private repository's host: its credential, and
// git's address of the repository, a folder or a URL with its header.
type fakeHost struct {
	url, header string
	refuse      error
}

func (h *fakeHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	return codehost.Credential{Token: privateToken}, h.refuse
}

func (h *fakeHost) GitRemote(codehost.Repo, codehost.Credential) (string, runner.Secret, error) {
	return h.url, runner.Secret(h.header), nil
}

// fakePublisher stands in for the publishing App: what each token was asked
// for, and how often its bot was. remote, where set, is where git reaches the
// public repository with each credential, in place of url and header; refuse,
// where set, refuses every token; bot, where set, is its bot's name in place
// of botName.
type fakePublisher struct {
	url, header string
	remote      func(cred codehost.Credential) (url, header string)
	refuse      error
	asked       []codehost.Repo
	workflows   []bool
	bots        int
	bot         string
}

func (p *fakePublisher) PublicationCredential(_ context.Context, repo codehost.Repo, workflows bool) (codehost.Credential, error) {
	p.asked, p.workflows = append(p.asked, repo), append(p.workflows, workflows)
	return codehost.Credential{Token: publicToken}, p.refuse
}

func (p *fakePublisher) GitRemote(_ codehost.Repo, cred codehost.Credential) (string, runner.Secret, error) {
	if p.remote != nil {
		url, header := p.remote(cred)
		return url, runner.Secret(header), nil
	}
	return p.url, runner.Secret(p.header), nil
}

func (p *fakePublisher) AppBot(context.Context) (codehost.Bot, error) {
	p.bots++
	if p.bot != "" {
		return codehost.Bot{Name: p.bot, Email: botEmail}, nil
	}
	return codehost.Bot{Name: botName, Email: botEmail}, nil
}

// fixture is a project whose charter publishes builder api's repository to
// a public one: both bare repositories on this machine, the private one's
// merges made in work, and every git saasy starts logged by a stand-in git
// that writes down its arguments and environment before it runs the real one.
type fixture struct {
	t               *testing.T
	p               config.Paths
	private, public string
	work            string
	priv            *fakeHost
	pub             *fakePublisher
	// privSecrets and pubSecrets are what each side's adapter was made with.
	privSecrets, pubSecrets run.Secrets
	log                     string
	// folder is the world's read of the credentials folder, none where nil;
	// keyInFolder leaves the publishing App's key out of the environment.
	folder      func(ctx context.Context, p config.Paths, cfg *config.Config, secrets *run.Secrets, sources []run.Source) error
	keyInFolder bool
	// printTo is standard output in place of the one run gives back.
	printTo io.Writer
}

const charterText = "schema_version = 1\nticket_prefix = \"qa\"\nprivate_words = [\"zorblax\", \"a.person@example.com\"]\n\n[mirror]\nremote = \"" + publicRemote + "\"\nbuilder = \"api\"\n"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	testutil.RequireGit(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, log: filepath.Join(t.TempDir(), "git-calls")}
	bin := t.TempDir()
	stand := "#!/bin/sh\nprintf 'ARGS %s\\n' \"$*\" >> '" + f.log + "'\nenv >> '" + f.log + "'\necho ---- >> '" + f.log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stand), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	f.p = config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects = map[string]config.Project{"proj": {}}
	cfg.Hosts = map[string]config.Host{config.GitHubCom: {Kind: config.HostGitHub, Identity: config.IdentityToken, PublisherAppClientID: "Iv23liPublisherApp01"}}
	if err := config.Save(f.p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, f.p.Charter("proj"), charterText+testutil.CharterBuilder("api", "git@github.com:org/api.git", "go")+testutil.CharterBuilder("web", "git@github.com:org/web.git", "go"))
	if err := os.MkdirAll(f.p.Studio("proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	records := f.p.Records("proj")
	testutil.Git(t, filepath.Dir(records), "init", "-q", "-b", "main", "--template=", records)
	testutil.Git(t, records, "commit", "-q", "--allow-empty", "-m", "records")

	f.private, f.public = testutil.BareRemote(t), testutil.BareRemote(t)
	f.work = testutil.CloneOf(t, f.private)
	f.priv = &fakeHost{url: f.private}
	f.pub = &fakePublisher{url: f.public}
	return f
}

// write puts a file in the work clone: mode "x" an executable, "l" a link
// to content, "" a plain file; remove takes one out.
func (f *fixture) write(path, content, mode string) {
	f.t.Helper()
	full := filepath.Join(f.work, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatal(err)
	}
	_ = os.Remove(full)
	var err error
	switch mode {
	case "l":
		err = os.Symlink(content, full)
	case "x":
		err = os.WriteFile(full, []byte(content), 0o755)
	default:
		err = os.WriteFile(full, []byte(content), 0o644)
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) remove(path string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.work, filepath.FromSlash(path))); err != nil {
		f.t.Fatal(err)
	}
}

// merge commits everything in the work clone, ignored files too, as one
// commit on main, pushes it to the private repository's main, wherever that
// was, and returns it.
func (f *fixture) merge(message string) string {
	f.t.Helper()
	testutil.Git(f.t, f.work, "add", "-A", "-f")
	testutil.Git(f.t, f.work, "commit", "-q", "--allow-empty", "-m", message)
	testutil.Git(f.t, f.work, "push", "-q", "-f", "origin", "main")
	return testutil.GitOut(f.t, f.work, "rev-parse", "HEAD")
}

// task writes a task of project's for builder to into the records, with the
// public line given, and commits it; edit, where set, changes its bytes
// first, as a hand edit would, past what a write checks.
func (f *fixture) task(id, project, to string, line ticket.PublicLine, edit func([]byte) []byte) {
	f.t.Helper()
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	tk := &ticket.Ticket{
		ID: id, SchemaVersion: ticket.SchemaVersion, Project: project, To: to, Type: ticket.TypeTask, Status: ticket.StatusInReview,
		Priority: ticket.PriorityNormal, Title: "a task", Level: 3, PublicLine: line, Version: 1, Author: "chief", Machine: "m", CreatedAt: at, UpdatedAt: at,
	}
	store := ticket.Store{Dir: f.p.Records("proj")}
	if err := store.Ensure(); err != nil {
		f.t.Fatal(err)
	}
	if err := store.WriteTicket(tk); err != nil {
		f.t.Fatal(err)
	}
	if edit != nil {
		raw, err := os.ReadFile(store.TicketPath(id))
		if err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(store.TicketPath(id), edit(raw), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	testutil.Git(f.t, f.p.Records("proj"), "add", "-A")
	testutil.Git(f.t, f.p.Records("proj"), "commit", "-q", "-m", "ticket "+id)
}

// world is the command's world over the fixture's hosts, each side's
// adapter kept with the secrets it was made with.
func (f *fixture) world() world {
	return world{
		machine: machine,
		folder:  f.folder,
		private: func(_ string, _ config.Host, s run.Secrets) (gitHost, error) { f.privSecrets = s; return f.priv, nil },
		public:  func(_ config.Host, s run.Secrets) (publisher, error) { f.pubSecrets = s; return f.pub, nil },
		now:     func() time.Time { return time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC) },
	}
}

// run runs saasy publish with the given flags, its secrets set in the
// environment first as a terminal would hold them, and returns what it
// printed and its exit status, as main exits. The root takes the accounts'
// secrets the config names out first, as saasy's own root does for every
// command but one that reads them itself.
func (f *fixture) run(args ...string) (stdout, stderr string, status int) {
	f.t.Helper()
	f.t.Setenv(run.EnvGitHubToken, builderToken)
	f.t.Setenv(run.EnvGitHubPublisherKey, publisherKey())
	if f.keyInFolder {
		f.t.Setenv(run.EnvGitHubPublisherKey, "")
	}
	var o, e bytes.Buffer
	out := &cli.Output{Stdout: &o, Stderr: &e}
	if f.printTo != nil {
		out.Stdout = f.printTo
	}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	root.PersistentPreRunE = func(*cobra.Command, []string) error {
		_, cfg, err := machine()
		if err != nil {
			return err
		}
		return run.ScrubAccounts(cfg.AccountSecrets())
	}
	root.AddCommand(newCmd(out, f.world()))
	root.SetArgs(append([]string{"publish"}, args...))
	root.SetContext(f.t.Context())
	if err := root.Execute(); err != nil {
		status = cli.Fail(out, err)
	}
	return o.String(), e.String(), status
}

// publications are the records' publications, of every public repository, in
// the order of their files' paths.
func (f *fixture) publications() []*ticket.Publication {
	f.t.Helper()
	pubs, err := ticket.Store{Dir: f.p.Records("proj")}.ReadPublications()
	if err != nil {
		f.t.Fatal(err)
	}
	return pubs
}

// publicMain is the public repository's main, "" where it has none.
func (f *fixture) publicMain() string {
	f.t.Helper()
	out, err := exec.Command("git", "-C", f.public, "rev-parse", "--verify", "--quiet", "refs/heads/main").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// call is one git the command started, as the stand-in logged it.
type call struct {
	args string
	env  []string
}

// calls are the git processes started since the last ask, and the log is
// emptied.
func (f *fixture) calls() []call {
	f.t.Helper()
	raw, _ := os.ReadFile(f.log)
	_ = os.Remove(f.log)
	var out []call
	for _, block := range strings.Split(string(raw), "----\n") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		if len(lines) == 0 || !strings.HasPrefix(lines[0], "ARGS ") {
			continue
		}
		out = append(out, call{args: strings.TrimPrefix(lines[0], "ARGS "), env: lines[1:]})
	}
	return out
}

// objects are the IDs of every object a repository holds.
func objects(t *testing.T, dir string) map[string]bool {
	t.Helper()
	out := testutil.GitOut(t, dir, "cat-file", "--batch-all-objects", "--batch-check=%(objectname)")
	set := map[string]bool{}
	for _, id := range strings.Fields(out) {
		set[id] = true
	}
	return set
}
