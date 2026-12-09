//go:build integration

package charter

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// command runs one saasy command line of this package's against the
// machine's root, as from a terminal, and returns its standard error.
func (m *machine) command(args ...string) (string, error) {
	m.t.Helper()
	m.t.Setenv(config.EnvHome, m.p.Root)
	m.t.Setenv(config.EnvSession, "")
	var stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &stderr})
	root.SetArgs(args)
	root.SetContext(m.t.Context())
	err := root.Execute()
	return stderr.String(), err
}

// A Builder's harness is read from harness, with the values a Builder's vendor
// had; a charter.toml that writes vendor is refused naming harness and how to
// change it, at every open of a commit that holds one; `charter apply` of a
// draft whose charter.toml writes harness applies over such a commit, since it
// checks the charter the draft makes; and `charter init` from a config of the
// shape before the charter, which writes vendor, writes harness. That a run's
// record names its entry's harness, and holds no vendor field, is run's
// TestTheHarnessIsNamedHarness.
//
// The Architect's harness is read from [architect]'s harness, beside its
// model, effort, and mode, each held to a Builder's rules for the harness
// and each refusal with the value written out: codex, whose floor is not
// built, a harness saasy does not know, a model or an effort the harness
// does not take, a mode it does not have, and bypassPermissions. Left out,
// the harness is claudecode and the mode auto; charter.toml's header says
// so. The model and the effort are required, naming the Architect's roster
// entry: each row writes both but the one it is about, and [architect] left
// out is refused.
func TestTheHarnessIsNamedHarness(t *testing.T) {
	full, err := Parse([]byte(top + "[architect]\nharness = \"claudecode\"\nmodel = \"claude-opus-5-5\"\neffort = \"xhigh\"\nmode = \"plan\"\n"))
	if err != nil || full.Architect.SessionHarness() != config.VendorClaudeCode || full.Architect.Model != "claude-opus-5-5" || full.Architect.Effort != "xhigh" || full.Architect.SessionMode() != "plan" {
		t.Errorf("[architect]'s four keys: %+v, %v", full, err)
	}
	bare, err := Parse([]byte(base))
	if err != nil || bare.Architect.SessionHarness() != config.VendorClaudeCode || bare.Architect.SessionMode() != "auto" {
		t.Errorf("[architect]'s harness and mode left out: %+v, %v", bare, err)
	}
	_, err = Parse([]byte(top))
	wantErr(t, err, "[architect] needs model and effort")
	for text, want := range map[string]string{
		`harness = "codex"`:           `[architect] harness "codex": saasy has not built the Architect's floor for codex yet, so no session can be started in it`,
		`harness = "Claude\u001b[2J"`: `[architect] harness "Claude\x1b[2J" is not one saasy knows; it is "claudecode" or "codex"`,
		`model = "-opus"`:             `[architect] model "-opus" is not a model ID`,
		`effort = "ultracode"`:        `[architect] effort "ultracode" is not one claudecode accepts; use one of low, medium, high, xhigh, max`,
		`mode = "yolo"`:               `[architect] mode "yolo" is not one of the modes default, manual, acceptEdits, plan, auto, dontAsk`,
		`mode = "bypassPermissions"`:  `[architect] mode "bypassPermissions" is closed by the floor`,
	} {
		for key, value := range map[string]string{"model": `"claude-opus-5-5"`, "effort": `"xhigh"`} {
			if !strings.HasPrefix(text, key+" =") {
				text += "\n" + key + " = " + value
			}
		}
		_, err := Parse([]byte(top + "[architect]\n" + text + "\n"))
		wantErr(t, err, want)
		if strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%s: the refusal prints the value raw: %q", text, err)
		}
	}

	// A codex Builder names its account.
	codex := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`).Replace(api)
	if c, err := Parse([]byte(base + codex)); err != nil || c.Builders["api"].Harness != config.VendorCodex {
		t.Errorf("a Builder's harness: %+v, %v", c, err)
	}
	withVendor := base + strings.Replace(api, "harness =", "vendor =", 1)
	_, err = Parse([]byte(withVendor))
	wantErr(t, err, `builder "api" writes vendor`, "harness", "saasy charter apply", "saasy charter sync")
	encoded, err := (&Contents{SchemaVersion: SchemaVersion, TicketPrefix: "tw"}).Encode()
	if err != nil || !strings.Contains(string(encoded), `harness = "claudecode" | "codex"`) || strings.Contains(string(encoded), "vendor =") {
		t.Errorf("charter.toml's header does not name harness: %v\n%s", err, encoded)
	}
	_, architect, _ := strings.Cut(string(encoded), "# [architect]")
	for _, says := range []string{`harness = "claudecode"       # the session's harness, claudecode when`, "codex has no floor yet", `model = "claude-opus-5-5"`, `effort = "xhigh"`, "name the Architect's roster entry", `mode = "auto"                # the mode it starts in, auto when left`, "bypassPermissions is refused", "`saasy architect` starts the session"} {
		if !strings.Contains(architect, says) {
			t.Errorf("charter.toml's header does not say %q of [architect]:\n%s", says, architect)
		}
	}

	// A commit as a saasy before the rename wrote it: every open refuses it.
	m, _ := seeded(t, base+api)
	m.write(File, withVendor)
	m.commit("as a saasy before the rename wrote it")
	m.git("push", "-q", "origin", "HEAD:main")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, `builder "api" writes vendor`, "harness")
	// A draft that writes harness applies over it.
	m.draft(File, base+api)
	res, err, shown := m.apply("yes\n", true)
	if err != nil || !res.Pushed || !slices.Equal(res.Applied, []string{File}) {
		t.Fatalf("a draft that writes harness over a commit that writes vendor: %+v, %v\n%s", res, err, shown)
	}
	if ch := m.open(); ch.Builders["api"].Harness != config.VendorClaudeCode {
		t.Errorf("after the apply: %+v", ch.Builders)
	}

	// charter init from a config that writes vendor.
	remote := testutil.BareRemote(t)
	p := before(t, "")
	if _, err := Init(t.Context(), p, InitOptions{Remote: remote}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	text := readFile(t, filepath.Join(p.Charter("town"), File))
	if strings.Count(text, "harness = \"claudecode\"\n") != 2 || strings.Contains(text, "vendor =") {
		t.Errorf("charter init wrote:\n%s", text)
	}
}

// `saasy charter sync`, run from a terminal, moves the machine's config from
// its old place into its own folder by a rename and says so in one line, once
// it has written its workspace, whose settings close the folder: a move is
// held while they do not; `charter status` reads it where it is and moves
// nothing. The config package holds the rest (the test of this name there),
// and serve's start the daemon's.
func TestTheConfigMovesIntoItsOwnFolder(t *testing.T) {
	m, _ := seeded(t, base+api)
	was := readFile(t, m.p.Config())
	if err := os.Rename(m.p.Config(), m.p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	// The workspace as a saasy before the folder left it: no settings that
	// close it, so no move.
	if err := os.Remove(filepath.Join(m.p.Workspace("town"), ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if said, err := config.Move(m.p, policy.ClosesConfigDir); err != nil || !strings.HasPrefix(said, "the machine's config stays at its old place") {
		t.Fatalf("a move before the workspace closes the folder: %q, %v", said, err)
	}
	// charter init names the config where it read it.
	p := before(t, "/elsewhere/one.git")
	if err := os.Rename(p.Config(), p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(t.Context(), p, InitOptions{Remote: "/elsewhere/two.git"}); err == nil || !strings.Contains(err.Error(), " in "+p.OldConfig()+", and --remote") {
		t.Errorf("charter init's remote refusal: %v", err)
	}
	if said, err := m.command("charter", "status"); err != nil || strings.Contains(said, "moved") {
		t.Fatalf("charter status: %v, %q", err, said)
	}
	if _, err := os.Lstat(m.p.OldConfig()); err != nil {
		t.Fatalf("charter status moved the config: %v", err)
	}
	said, err := m.command("charter", "sync")
	if err != nil {
		t.Fatalf("charter sync: %v", err)
	}
	if want := "moved the machine's config from " + m.p.OldConfig() + " into its own folder, " + m.p.ConfigDir(); strings.Count(said, "moved") != 1 || !strings.Contains(said, want+"\n") {
		t.Errorf("charter sync said %q, want one line %q", said, want)
	}
	if _, err := os.Lstat(m.p.OldConfig()); err == nil || readFile(t, m.p.Config()) != was {
		t.Errorf("the config was not moved whole: the old place %v", err)
	}
}

// `saasy charter sync`, run from a terminal, writes a config in its folder
// whose accounts table has the shape before this one again in the new shape,
// every account kept, and says so in a line of its own; `charter status`
// reads it as the new and writes nothing. The config package holds the rest
// (the test of this name there), and serve's start the daemon's.
func TestTheAccountsMoveToTheNewShapeAtServesStartAndCharterSync(t *testing.T) {
	m, _ := seeded(t, base+api)
	old := readFile(t, m.p.Config()) + "\n[accounts.claude]\nserver = \"anthropic\"\nkind = \"subscription\"\n[accounts.plan]\nserver = \"openai\"\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"
	if err := os.WriteFile(m.p.Config(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err := m.command("charter", "status"); err != nil || strings.Contains(said, "wrote the machine's config") || readFile(t, m.p.Config()) != old {
		t.Fatalf("charter status: %v, %q", err, said)
	}
	said, err := m.command("charter", "sync")
	if want := "wrote the machine's config, " + m.p.Config() + ", again with its accounts table in its new shape, [accounts.<server>.<name>]"; err != nil || !strings.Contains(said, want+", every account keeping its name, kind, and secret\n") {
		t.Errorf("charter sync said %q, %v; want the line %q", said, err, want)
	}
	text := readFile(t, m.p.Config())
	cfg, err := config.Read(m.p)
	if err != nil || strings.Contains(text, "server =") || !strings.Contains(text, "[accounts.anthropic.claude]") || cfg.Accounts[config.ServerOpenAI]["plan"].Secret != "OPENAI_API_KEY" || cfg.Accounts[config.ServerAnthropic]["claude"].Kind != config.AccountSubscription {
		t.Errorf("the config after the move: %v\n%s", err, text)
	}
}

// An error from walking the charter's folder is written out as every
// problem is. `charter status` over a clone that holds a folder it cannot
// read, named with an escape sequence and a newline, prints neither raw, in
// the report as it is printed; `sync` and `apply` refuse with it written
// out too.
func TestAWalkErrorOfTheChartersFolderPrintsNoRawText(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	m, _ := seeded(t, base+api)
	shut := filepath.Join(m.c.Dir, "x\x1b[2J\nproblem: none")
	if err := os.Mkdir(shut, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o755) })
	var shown bytes.Buffer
	printStatus(&shown, cli.Palette{}, m.c.Status(t.Context()))
	const written = `x\u{001b}[2J\u{000a}problem: none`
	if strings.ContainsRune(shown.String(), 0x1b) || strings.Contains(shown.String(), "\nproblem: none") || !strings.Contains(shown.String(), written) {
		t.Errorf("charter status printed the walk's error raw:\n%s", shown.String())
	}
	_, syncErr := m.c.Sync(t.Context(), SyncOptions{})
	_, applyErr, _ := m.apply("yes\n", true)
	for name, err := range map[string]error{"sync": syncErr, "apply": applyErr} {
		if err == nil || strings.ContainsAny(err.Error(), "\x1b\n") || !strings.Contains(err.Error(), written) {
			t.Errorf("%s: want the walk's error written out, got %q", name, err)
		}
	}
}
