package run

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// The made-up client IDs of the two Apps of the publisher's rows.
const (
	testBuildersApp  = "Iv23liBuildersApp0001"
	testPublisherApp = "Iv23liPublishingApp001"
)

// publisherGone fails the test when either of the publishing key's
// variables is still in saasy's own environment.
func publisherGone(t *testing.T, when string) {
	t.Helper()
	for _, name := range []string{EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s: %s is still in saasy's own environment", when, name)
		}
	}
}

// The publishing App's key is read as the Builders' App's is: by value, from
// the file its _FILE variable names, or from the credentials folder's file of
// its name, the first found winning, never from both variables; both are
// taken out of saasy's own environment whatever they held, a refused one too.
// It is judged by the form the Builders' App's key is judged by, each
// refusal naming the publisher's own variables and holding nothing of the
// key, and a command that publishes is refused where the host names no
// publishing App or the key is not found. The Builder's host here is in token
// mode, its token set each time.
func TestThePublishingKeyIsReadAndCheckedAsTheBuildersAppsKeyIs(t *testing.T) {
	key := appKey()
	host := config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: testBuildersApp, PublisherAppClientID: testPublisherApp}
	builders := config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken}
	set := func(value, file string) {
		t.Setenv(EnvGitHubPublisherKey, value)
		t.Setenv(EnvGitHubPublisherKeyFile, file)
		t.Setenv(EnvGitHubToken, testGitHub)
	}
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file := write("publisher.pem", key+"\n", 0o600)

	// Each place, and where the key was found.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", EnvGitHubPublisherKey), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, value, file, from string
	}{
		{"by value", key + "\n", "", FromEnvironment},
		{"from its file", "", file, EnvGitHubPublisherKeyFile},
		{"from the credentials folder", "", "", FromFolder},
	} {
		set(c.value, c.file)
		s, sources, err := PublisherFromEnv(builders)
		if err == nil {
			err = s.FromFolder(&folder, sources, nil)
		}
		if err != nil || s.GitHubPublisherKey.Reveal() != key || !slices.Equal(sources, []Source{{EnvGitHubPublisherKey, c.from}, {EnvGitHubToken, FromEnvironment}}) {
			t.Errorf("%s: %v, %v", c.name, sources, err)
		}
		if s.GitHubAppKey != "" || s.GitLab != "" || s.Login != "" || len(s.Accounts) != 0 {
			t.Errorf("%s: the publisher's read holds a secret its Builder's host does not need", c.name)
		}
		if err := s.CheckPublisher("github.com", host, "github.com", builders); err != nil {
			t.Errorf("%s: the key read is refused: %v", c.name, err)
		}
		publisherGone(t, c.name)
	}
	// In PKCS#8, and for a host in token mode: the publishing App is the
	// entry's whatever its identity.
	token := config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken, PublisherAppClientID: testPublisherApp}
	if err := (Secrets{GitHubPublisherKey: pkcs8(t, rsaKey()), GitHub: testGitHub}).CheckPublisher("github.com", token, "github.com", builders); err != nil {
		t.Errorf("a key in PKCS#8 on a host in token mode: %v", err)
	}
	// The variables win over the folder's file, as every secret's do.
	other := write("other.pem", strings.Replace(key, "\n", "\n\n", 1), 0o600)
	set("", other)
	if s, sources, err := PublisherFromEnv(builders); err != nil || s.FromFolder(&folder, sources, nil) != nil || s.GitHubPublisherKey.Reveal() == key {
		t.Errorf("the folder's file won over the _FILE variable: %v", err)
	}

	// The file's refusals, each the Builders' App's key's with the
	// publisher's names.
	link := filepath.Join(dir, "link.pem")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	twice := write("twice.pem", key, 0o600)
	if err := os.Link(twice, filepath.Join(dir, "second-name.pem")); err != nil {
		t.Fatal(err)
	}
	open := write("open.pem", key, 0o600)
	if err := os.Chmod(open, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ value, file, want string }{
		"both the value and the file":          {key, file, EnvGitHubPublisherKey + " and " + EnvGitHubPublisherKeyFile + " are both set: the publishing App's private key is read from one of them"},
		"a link":                               {"", link, "a link is refused"},
		"a file of two names":                  {"", twice, "a file with one name is read"},
		"a file over 16 KiB":                   {"", write("big.pem", strings.Repeat("k", maxKeyFile+1), 0o600), "over the 16384 allowed"},
		"an empty file":                        {"", write("empty.pem", " \n", 0o600), EnvGitHubPublisherKeyFile + " names " + strconv.Quote(filepath.Join(dir, "empty.pem")) + ", which saasy reads once at start as the publishing App's private key: a plain file of at most 16 KiB, its owner's alone; the file itself may not be a link and must have one name, and it is empty"},
		"a relative path":                      {"", "publisher.pem", EnvGitHubPublisherKeyFile + " does not look like a path: its value, 13 characters, is not an absolute path free of control characters, and is not repeated here in case it is a secret. It names the file that holds the publishing App's private key: give its absolute path"},
		"a file that is not there":             {"", filepath.Join(dir, "none.pem"), "cannot be opened as a plain file"},
		"a folder":                             {"", dir, "not a regular file"},
		"a file its group and others may read": {"", open, "its mode is 0644, which opens it to its group or others"},
		"the key in the file's variable":       {"", key, "It holds a line break, as a PEM key does, so it looks like the key itself: set " + EnvGitHubPublisherKey + " to the key instead, and leave " + EnvGitHubPublisherKeyFile + " unset"},
		"a path with a line break at its end":  {"", file + "\n", fmt.Sprintf("%s is %q, an absolute path with a line break at its end", EnvGitHubPublisherKeyFile, file+"\n")},
		"the key on one line in the variable":  {"", strings.ReplaceAll(key, "\n", ""), "It holds -----BEGIN, as a PEM key does, so it looks like the key itself"},
		"a path with a control character":      {"", filepath.Join(dir, "pub\x1b.pem"), EnvGitHubPublisherKeyFile + " does not look like a path"},
		"a path with a space, said in quotes":  {"", filepath.Join(dir, "my key.pem"), fmt.Sprintf("%s names %q, which saasy reads once", EnvGitHubPublisherKeyFile, filepath.Join(dir, "my key.pem"))},
	} {
		set(c.value, c.file)
		_, _, err := PublisherFromEnv(builders)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
		if err != nil && (strings.Contains(err.Error(), bodyLines(key)[0]) || strings.Contains(err.Error(), EnvGitHubAppKey+" ")) {
			t.Errorf("%s: the refusal holds the key, or names the Builders' variable: %v", name, err)
		}
		publisherGone(t, name)
	}
	// The Builders' App's key is never the publisher's: set under its own
	// name alone, the publisher's read finds no publishing key, leaves the
	// App's key unread where the Builder's host is in token mode, and takes
	// every variable out, so nothing a command that publishes starts holds
	// one.
	t.Setenv(EnvGitHubAppKey, key)
	set("", "")
	if s, sources, err := PublisherFromEnv(builders); err != nil || s.GitHubPublisherKey != "" || s.GitHubAppKey != "" || s.GitHub.Reveal() != testGitHub || sources[0].From != FromNowhere {
		t.Errorf("the Builders' App's key alone: %v, %v", sources, err)
	}
	for _, name := range EnvNames {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("a command that publishes leaves %s in saasy's own environment", name)
		}
	}

	// The key's form, and a command's refusals.
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(key))
	block.Headers = map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-128-CBC,00112233445566778899AABBCCDDEEFF"}
	encrypted := runner.Secret(strings.TrimSpace(string(pem.EncodeToMemory(block))))
	named := EnvGitHubPublisherKey + ", or the file " + EnvGitHubPublisherKeyFile + " names, "
	for name, c := range map[string]struct {
		host config.Host
		key  runner.Secret
		want string
	}{
		"not PEM":                       {host, runner.Secret(testGitHub), named + "does not hold a PEM private key and nothing else"},
		"a key and more":                {host, runner.Secret(key + "\n" + key), named + "does not hold a PEM private key and nothing else"},
		"encrypted with a passphrase":   {host, encrypted, named + "holds a PEM key with headers, as one encrypted with a passphrase does"},
		"line breaks written as \\n":    {host, runner.Secret(strings.ReplaceAll(key, "\n", `\n`)), named + `has its line breaks written as \n`},
		"a PEM block that is no key":    {host, runner.Secret(testKey()), named + "holds a PEM block that does not parse as an RSA private key"},
		"an elliptic curve key":         {host, pkcs8(t, ec), named + "holds a PEM block that does not parse as an RSA private key"},
		"no key":                        {host, "", EnvGitHubPublisherKey + " is not set: the publishing App " + testPublisherApp + " of host github.com needs its private key, PEM. Set " + EnvGitHubPublisherKey + " to it under your secrets manager, " + EnvGitHubPublisherKeyFile + " to the absolute path of the file that holds it, or keep it in the credentials folder as secrets/" + EnvGitHubPublisherKey},
		"a host with no publishing App": {config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: testBuildersApp}, runner.Secret(key), "host github.com names no publishing App in this machine's config: set publisher_app_client_id on its [hosts.\"github.com\"] table to the client ID of a GitHub App of its own, registered with Contents write and Metadata read, and Workflows write where the code holds workflow files, and installed on the repositories it publishes to and on no Builder's"},
		"a gitlab host":                 {config.Host{Kind: config.HostGitLab, Identity: config.IdentityToken}, runner.Secret(key), "a publishing App is a GitHub App: a gitlab host has none"},
	} {
		err := Secrets{GitHubPublisherKey: c.key, GitHub: testGitHub}.CheckPublisher("github.com", c.host, "github.com", builders)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
			continue
		}
		if strings.Contains(err.Error(), bodyLines(key)[0]) || strings.Contains(err.Error(), testGitHub) {
			t.Errorf("%s: the refusal holds the key: %v", name, err)
		}
	}
	noApp := host
	noApp.PublisherAppClientID = ""
	for name, c := range map[string]struct {
		host                config.Host
		message, join, hint string
	}{
		"no key":                        {host, EnvGitHubPublisherKey + " is not set", ". ", "Set " + EnvGitHubPublisherKey + " to it"},
		"a host with no publishing App": {noApp, "names no publishing App", ": ", "set publisher_app_client_id on its [hosts."},
	} {
		err := Secrets{GitHub: testGitHub}.CheckPublisher("github.com", c.host, "github.com", builders)
		v := cli.ValuesUnder("", err)
		if !strings.Contains(v.Message, c.message) || !strings.HasPrefix(v.Hint, c.hint) || v.Message+c.join+v.Hint != err.Error() {
			t.Errorf("%s: %+v of %q, want what to set as the hint", name, v, err)
		}
	}
	// Check judges it by its form as every secret held, the Builders' App's
	// key beside it judged by its own names.
	if err := (Secrets{GitHubAppKey: runner.Secret(key), GitHubPublisherKey: runner.Secret(testGitHub)}).Check(nil); err == nil || !strings.HasPrefix(err.Error(), named) {
		t.Errorf("Check of a publishing key that is not one: %v", err)
	}
	if err := (Secrets{GitHubAppKey: runner.Secret(testGitHub), GitHubPublisherKey: runner.Secret(key)}).Check(nil); err == nil || !strings.HasPrefix(err.Error(), EnvGitHubAppKey+", or the file "+EnvGitHubAppKeyFile+" names, ") {
		t.Errorf("Check of a Builders' key that is not one: %v", err)
	}
	// A sealed folder the command could not open says so, as a run's does.
	sealed := Secrets{GitHub: testGitHub, closed: []string{EnvGitHubPublisherKey}}
	if err := sealed.CheckPublisher("github.com", host, "github.com", builders); err == nil || !strings.Contains(err.Error(), "is not set (the credentials folder holds it sealed, and is closed") {
		t.Errorf("a key sealed in a closed folder: %v", err)
	} else {
		const opens = "started on a terminal, saasy asks for the folder's passphrase and opens it"
		v := cli.ValuesUnder("", err)
		ways, ok := strings.CutPrefix(v.Hint, opens+". Or set ")
		if !ok || !strings.HasPrefix(ways, EnvGitHubPublisherKey+" to it") || strings.Contains(v.Message, "terminal") {
			t.Errorf("a key sealed in a closed folder: %+v, want the way to open the folder in the hint alone", v)
		}
		if whole := strings.Replace(v.Message, "is closed)", "is closed: "+opens+")", 1) + ". Set " + ways; whole != err.Error() {
			t.Errorf("a key sealed in a closed folder: the message and the hint are %q, and the sentence %q", whole, err)
		}
	}
	// Held, it is taken out of a line logged, and searched for as every key.
	line := Secrets{GitHubPublisherKey: runner.Secret(key)}.Redact("said " + bodyLines(key)[2] + " and " + key)
	if strings.Contains(line, bodyLines(key)[2]) || !strings.Contains(line, "[the publishing App's key ("+EnvGitHubPublisherKey+") removed]") {
		t.Errorf("a line holding the publishing key: %s", line)
	}
}

// startedHolds names the variables of EnvNames, and their _FILE variables,
// that a program started now finds in its environment, inherited from
// saasy's own: the test binary started as envRole.
func startedHolds(t *testing.T) []string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(envRole, "1")
	out, err := exec.Command(self).Output()
	if err != nil || !strings.Contains(string(out), "\n"+envRole+"\n") {
		t.Fatalf("the started program named no environment: %v", err)
	}
	var held []string
	for _, name := range strings.Split(string(out), "\n") {
		if slices.Contains(EnvNames, strings.TrimSuffix(name, fileSuffix)) {
			held = append(held, name)
		}
	}
	return held
}

// A command that publishes reads the publishing App's key and the secret its
// Builder's host needs in its mode, the Builders' App's key in app mode, the
// token in token mode, or a gitlab host's token, in one read, each from its
// variable, from the file an App's key's _FILE variable names, or from the
// credentials folder, and nothing else: no other host's secret and not the
// Claude login, set in the environment and the folder alike. Each missing one is
// refused by its own variables, and both forms of one key set by its two.
// After the read, refused or not, no variable of EnvNames is left in saasy's
// own environment, and none reaches a program it starts.
func TestACommandThatPublishesReadsBothKeysInOneRead(t *testing.T) {
	pub := appKey()
	apps := strings.TrimSpace(string(pkcs8(t, rsaKey())))
	app := config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: testBuildersApp, PublisherAppClientID: testPublisherApp}
	token := config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken, PublisherAppClientID: testPublisherApp}
	gitlab := config.Host{Kind: config.HostGitLab, Identity: config.IdentityToken}
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	pubFile, appFile := write("publisher.pem", pub), write("app.pem", apps)
	for _, c := range []struct {
		name string
		host config.Host
		// env and folder hold the secrets of the row by name; every row sets
		// the secrets its host does not need too, in both.
		env, folder        map[string]string
		pub, app, tok, lab string
		from               []Source
		// read is the read's refusal, check the command's after the folder.
		read, check string
	}{
		{name: "app mode, both from the environment", host: app,
			env: map[string]string{EnvGitHubPublisherKey: pub, EnvGitHubAppKey: apps}, pub: pub, app: apps,
			from: []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitHubAppKey, FromEnvironment}}},
		{name: "app mode, both from their files", host: app,
			env: map[string]string{EnvGitHubPublisherKeyFile: pubFile, EnvGitHubAppKeyFile: appFile}, pub: pub, app: apps,
			from: []Source{{EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile}, {EnvGitHubAppKey, EnvGitHubAppKeyFile}}},
		{name: "token mode, the publishing key and a token", host: token,
			env: map[string]string{EnvGitHubPublisherKey: pub, EnvGitHubToken: testGitHub}, pub: pub, tok: testGitHub,
			from: []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitHubToken, FromEnvironment}}},
		{name: "a gitlab host, the publishing key and its token", host: gitlab,
			env: map[string]string{EnvGitHubPublisherKey: pub, EnvGitLabToken: testGitLab}, pub: pub, lab: testGitLab,
			from: []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitLabToken, FromEnvironment}}},
		{name: "the publishing key from the environment, the App's key from the folder", host: app,
			env: map[string]string{EnvGitHubPublisherKey: pub}, folder: map[string]string{EnvGitHubAppKey: apps}, pub: pub, app: apps,
			from: []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitHubAppKey, FromFolder}}},
		{name: "the publishing key from the folder, the token from the environment", host: token,
			env: map[string]string{EnvGitHubToken: testGitHub}, folder: map[string]string{EnvGitHubPublisherKey: pub}, pub: pub, tok: testGitHub,
			from: []Source{{EnvGitHubPublisherKey, FromFolder}, {EnvGitHubToken, FromEnvironment}}},
		{name: "the publishing key missing", host: app,
			env: map[string]string{EnvGitHubAppKey: apps}, app: apps,
			from:  []Source{{EnvGitHubPublisherKey, FromNowhere}, {EnvGitHubAppKey, FromEnvironment}},
			check: EnvGitHubPublisherKey + " is not set: the publishing App " + testPublisherApp + " of host github.com needs its private key, PEM. Set " + EnvGitHubPublisherKey + " to it"},
		{name: "the App's key missing", host: app,
			env: map[string]string{EnvGitHubPublisherKey: pub}, pub: pub,
			from:  []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitHubAppKey, FromNowhere}},
			check: EnvGitHubAppKey + " is not set: host github.com is a github host in app mode by this machine's config, which needs the GitHub App's private key, PEM. Set " + EnvGitHubAppKey + " to it under your secrets manager, or " + EnvGitHubAppKeyFile + " to the absolute path"},
		{name: "the token missing", host: token,
			env: map[string]string{EnvGitHubPublisherKey: pub}, pub: pub,
			from:  []Source{{EnvGitHubPublisherKey, FromEnvironment}, {EnvGitHubToken, FromNowhere}},
			check: EnvGitHubToken + " is not set: host github.com is a github host in token mode by this machine's config"},
		{name: "both forms of the publishing key", host: token,
			env:  map[string]string{EnvGitHubPublisherKey: pub, EnvGitHubPublisherKeyFile: pubFile, EnvGitHubToken: testGitHub},
			read: EnvGitHubPublisherKey + " and " + EnvGitHubPublisherKeyFile + " are both set: the publishing App's private key is read from one of them"},
		{name: "both forms of the App's key", host: app,
			env:  map[string]string{EnvGitHubPublisherKey: pub, EnvGitHubAppKey: apps, EnvGitHubAppKeyFile: appFile},
			read: EnvGitHubAppKey + " and " + EnvGitHubAppKeyFile + " are both set: the GitHub App's private key is read from one of them"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// What the row's host does not need, in the environment and the
			// folder alike.
			others := map[string]string{EnvSetupToken: testLogin, EnvAPIKey: testLogin, EnvGitHubToken: testGitHub, EnvGitHubAppKey: apps, EnvGitLabToken: testGitLab}
			delete(others, Secrets{}.Lacks(c.host))
			for _, name := range EnvNames {
				t.Setenv(name, others[name]+c.env[name])
				t.Setenv(name+fileSuffix, c.env[name+fileSuffix])
			}
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
			if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, kept := range []map[string]string{others, c.folder} {
				for name, value := range kept {
					if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", name), []byte(value+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}

			s, sources, err := PublisherFromEnv(c.host)
			if err == nil {
				err = s.FromFolder(&folder, sources, nil)
			}
			switch {
			case c.read != "" && (err == nil || !strings.Contains(err.Error(), c.read)):
				t.Errorf("the read: %v, want %q", err, c.read)
			case c.read == "" && err != nil:
				t.Errorf("the read: %v", err)
			case c.read == "":
				if !slices.Equal(sources, c.from) {
					t.Errorf("sources %v, want %v", sources, c.from)
				}
				if s.GitHubPublisherKey.Reveal() != c.pub || s.GitHubAppKey.Reveal() != c.app || s.GitHub.Reveal() != c.tok || s.GitLab.Reveal() != c.lab {
					t.Errorf("the publishing key and the host's secret read are not the row's, or another host secret was read")
				}
				if s.Login != "" || len(s.Accounts) != 0 {
					t.Errorf("the read holds a secret no command that publishes needs")
				}
				// The public repository is on github.com, whatever the Builder's
				// host.
				published, builders := c.host, "github.com"
				if c.host.Kind == config.HostGitLab {
					published, builders = token, "gitlab.com"
				}
				err := s.CheckPublisher("github.com", published, builders, c.host)
				if c.check == "" && err != nil || c.check != "" && (err == nil || !strings.Contains(err.Error(), c.check)) {
					t.Errorf("the check: %v, want %q", err, c.check)
				}
			}
			if err != nil && (strings.Contains(err.Error(), bodyLines(pub)[0]) || strings.Contains(err.Error(), bodyLines(apps)[0])) {
				t.Errorf("the refusal holds a key: %v", err)
			}
			for _, name := range EnvNames {
				for _, v := range []string{name, name + fileSuffix} {
					if _, set := os.LookupEnv(v); set {
						t.Errorf("%s is left in saasy's own environment", v)
					}
				}
			}
			if held := startedHolds(t); len(held) != 0 {
				t.Errorf("a program started after the read holds %v", held)
			}
		})
	}
}

// A run and the daemon never read the publishing App's key, wherever it is
// set: their read of the environment takes both its variables out unread,
// which would refuse it were it read with both set; their sources never name
// it, so the credentials folder's file of its name is never opened for them;
// and the daemon's hand-over of a run's secrets has no place for it, a pipe
// that names it being refused. The daemon's half, its own start and its
// child's environment, is daemon's test of this name; the start of every
// command that runs, cmd/saasy's
// TestEveryCommandThatRunsHasThePublishingKeyTakenOutButOneThatPublishes.
func TestARunAndTheDaemonNeverReadThePublishingKey(t *testing.T) {
	was := noCoreDumps
	t.Cleanup(func() { noCoreDumps = was })
	noCoreDumps = func() error { return nil }
	key := appKey()
	setAll := func() {
		t.Setenv(EnvAPIKey, testLogin)
		t.Setenv(EnvGitHubToken, testGitHub)
		t.Setenv(EnvGitHubAppKey, "")
		t.Setenv(EnvGitHubAppKeyFile, "")
		t.Setenv(EnvGitLabToken, "")
		// Both set: a read of them would be refused.
		t.Setenv(EnvGitHubPublisherKey, key)
		t.Setenv(EnvGitHubPublisherKeyFile, "not a path")
	}

	// By hand: the run's own read, and serve's, which is the same.
	setAll()
	sources := SecretSources()
	s, err := SecretsFromEnv()
	if err != nil || s.GitHubPublisherKey != "" || s.GitHub.Reveal() != testGitHub {
		t.Fatalf("SecretsFromEnv with the publishing key set: %v", err)
	}
	publisherGone(t, "SecretsFromEnv")
	if slices.ContainsFunc(sources, func(src Source) bool { return src.Name == EnvGitHubPublisherKey }) {
		t.Errorf("a run's sources name the publishing key: %v", sources)
	}
	setAll()
	if byHand, _, _, err := secretsAtStart(false, -1); err != nil || byHand.GitHubPublisherKey != "" {
		t.Errorf("a run by hand: %v", err)
	}
	publisherGone(t, "a run by hand")

	// The credentials folder holds a file of its name: a run's read of the
	// folder never opens it.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", EnvGitHubPublisherKey), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.FromFolder(&folder, sources, nil); err != nil || s.GitHubPublisherKey != "" {
		t.Errorf("a run's read of the folder: %v", err)
	}

	// The daemon's hand-over: a run is handed what its account and the
	// hosts need, and a pipe holds no publishing key, whatever the daemon's
	// Secrets held.
	holding := Secrets{Login: testLogin, LoginVar: EnvAPIKey, GitHub: testGitHub, GitHubPublisherKey: runner.Secret(key)}
	if handed := holding.ForAccount("", "", ""); handed.GitHubPublisherKey != "" {
		t.Errorf("a run is handed the publishing key")
	}
	raw, err := holding.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), EnvGitHubPublisherKey) || strings.Contains(string(raw), bodyLines(key)[0]) {
		t.Errorf("the pipe holds the publishing key")
	}
	setAll()
	daemons, _, _, err := secretsAtStart(true, pipeOf(t, raw))
	if err != nil || daemons.GitHubPublisherKey != "" || daemons.GitHub.Reveal() != testGitHub {
		t.Errorf("a run the daemon started: %v", err)
	}
	publisherGone(t, "a run the daemon started")
	body, err := json.Marshal(map[string]string{EnvGitHubToken: testGitHub, EnvGitHubPublisherKey: key})
	if err != nil {
		t.Fatal(err)
	}
	text := pipeMagic + " " + strconv.Itoa(len(body)) + "\n" + string(body)
	if _, _, _, err := SecretsFromPipe(pipeOf(t, []byte(text))); err == nil || !strings.Contains(err.Error(), "not in the pipe's form") || strings.Contains(err.Error(), bodyLines(key)[0]) {
		t.Errorf("a pipe that names the publishing key: %v", err)
	}
}
