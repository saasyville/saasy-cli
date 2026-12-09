package credentialscmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
)

const (
	oldPass = "the passphrase the folder had"
	newPass = "the passphrase the folder has now"
)

// asking stands in for the terminal's prompts: unlock opens the key with
// pass, a new passphrase is next, and each is counted.
type asking struct {
	pass, next     string
	unlocked, made int
}

// sealing is machine's root, scrypt's work lowered, the secrets GH_TOKEN and
// OPENAI_API_KEY, an api_key account's, in the folder, and the prompts
// played.
func sealing(t *testing.T) (config.Paths, credentials.Folder, *asking) {
	t.Helper()
	p, folder := machine(t, config.Accounts{config.ServerOpenAI: {
		"plan": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"},
	}})
	putSecrets(t, folder, map[string]string{"GH_TOKEN": "github-token-in-the-folder-0123", "OPENAI_API_KEY": "sk-api-key-in-the-folder-0123"})
	a := &asking{pass: oldPass, next: oldPass}
	work, can, open, made := credentials.WorkFactor, canAsk, unlock, askNew
	credentials.WorkFactor, canAsk = 10, func() bool { return true }
	unlock = func(f credentials.Folder) (*credentials.Key, error) { a.unlocked++; return f.OpenKey([]byte(a.pass)) }
	askNew = func(string) ([]byte, error) { a.made++; return []byte(a.next), nil }
	t.Cleanup(func() { credentials.WorkFactor, canAsk, unlock, askNew = work, can, open, made })
	return p, folder, a
}

// holding plays serve, or another command, holding the folder's lock,
// shared or alone, until the function it returns is called.
func holding(t *testing.T, folder credentials.Folder, alone bool) func() {
	t.Helper()
	take := func() (credentials.Folder, func(), error) { return folder.Share(t.Context()) }
	if alone {
		take = folder.Alone
	}
	_, release, err := take()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return release
}

func sealed(t *testing.T, path string) bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.HasPrefix(string(raw), "age-encryption.org/v1\n")
}

// encrypt refused from a session, with no terminal, while serve holds the
// folder's lock shared and while another encrypt holds it alone, nothing
// asked; then the folder sealed under the passphrase asked twice; and run
// again, what was added sealed, asking nothing, and refused beside serve.
func TestTheFolderIsSealedUnderAKeyThePassphraseOpens(t *testing.T) {
	_, folder, a := sealing(t)
	key := filepath.Join(folder.Dir, "secrets", "OPENAI_API_KEY")
	t.Setenv(config.EnvSession, "architect")
	if _, err := saasy(t, "credentials", "encrypt"); err == nil || !strings.Contains(err.Error(), "is not run from a session") {
		t.Errorf("from a session: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	canAsk = func() bool { return false }
	if _, err := saasy(t, "credentials", "encrypt"); err == nil || !strings.Contains(err.Error(), "is run in your own terminal") {
		t.Errorf("with no terminal: %v", err)
	}
	canAsk = func() bool { return true }
	for _, alone := range []bool{false, true} {
		release := holding(t, folder, alone)
		if _, err := saasy(t, "credentials", "encrypt"); err == nil || !strings.Contains(err.Error(), "is in use: saasy serve, which holds its lock for as long as it runs, or another saasy command") || a.made != 0 {
			t.Errorf("while the lock is held (alone %v): %v, asked %d", alone, err, a.made)
		}
		release()
	}
	if _, err := os.Lstat(filepath.Join(folder.Dir, "key.age")); !os.IsNotExist(err) || a.made != 0 || sealed(t, key) {
		t.Errorf("a refused encrypt asked %d times or sealed: %v", a.made, err)
	}
	if said, err := saasy(t, "credentials", "encrypt"); err != nil || a.made != 1 || !sealed(t, key) || !strings.Contains(said, "is sealed: its key is") || !strings.Contains(said, "every secret in it is sealed to it") {
		t.Fatalf("encrypt: %v, asked %d\n%s", err, a.made, said)
	}
	// Run again: refused beside serve; then asks nothing, seals what was
	// added.
	gitlab := filepath.Join(folder.Dir, "secrets", "GITLAB_TOKEN")
	if err := os.WriteFile(gitlab, []byte("gitlab-token-added-since-0123"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holding(t, folder, false)
	if _, err := saasy(t, "credentials", "encrypt"); err == nil || !strings.Contains(err.Error(), "is in use") || sealed(t, gitlab) {
		t.Errorf("encrypt run again beside serve: %v", err)
	}
	release()
	if _, err := saasy(t, "credentials", "encrypt"); err != nil || a.made != 1 || a.unlocked != 0 || !sealed(t, gitlab) {
		t.Errorf("encrypt run again: %v, asked %d and %d", err, a.made, a.unlocked)
	}
}

// The passphrase changed beside serve, which holds the folder's lock shared,
// the old asked and the new; decrypt refused beside it, from a session, and
// with no terminal; then every file plain and no key file.
func TestEncryptionIsTurnedOnAndOff(t *testing.T) {
	_, folder, a := sealing(t)
	key := filepath.Join(folder.Dir, "secrets", "OPENAI_API_KEY")
	if _, err := saasy(t, "credentials", "encrypt"); err != nil {
		t.Fatal(err)
	}
	release := holding(t, folder, false)
	a.next = newPass
	if _, err := saasy(t, "credentials", "encrypt", "--change-passphrase"); err != nil || a.unlocked != 1 || a.made != 2 {
		t.Fatalf("the passphrase changed beside serve: %v, asked %d and %d", err, a.unlocked, a.made)
	}
	if _, err := folder.OpenKey([]byte(newPass)); err != nil {
		t.Errorf("the new passphrase does not open the key: %v", err)
	}
	a.pass = newPass
	if _, err := saasy(t, "credentials", "decrypt"); err == nil || !strings.Contains(err.Error(), "is in use") || a.unlocked != 1 {
		t.Errorf("decrypt beside serve: %v, asked %d", err, a.unlocked)
	}
	release()
	t.Setenv(config.EnvSession, "architect")
	if _, err := saasy(t, "credentials", "decrypt"); err == nil || !strings.Contains(err.Error(), "is not run from a session") {
		t.Errorf("decrypt from a session: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	canAsk = func() bool { return false }
	if _, err := saasy(t, "credentials", "decrypt"); err == nil || !strings.Contains(err.Error(), "is run in your own terminal") {
		t.Errorf("decrypt with no terminal: %v", err)
	}
	canAsk = func() bool { return true }
	if said, err := saasy(t, "credentials", "decrypt"); err != nil || a.unlocked != 2 || sealed(t, key) || sealed(t, filepath.Join(folder.Dir, "secrets", "GH_TOKEN")) || !strings.Contains(said, "every secret in it is, and it holds no key") {
		t.Fatalf("decrypt: %v, asked %d\n%s", err, a.unlocked, said)
	}
	for _, name := range []string{"key.age", "key.pub"} {
		if _, err := os.Lstat(filepath.Join(folder.Dir, name)); !os.IsNotExist(err) {
			t.Errorf("decrypt left %s: %v", name, err)
		}
	}
}

// credentials list with no terminal lists each sealed secret by its name and
// says the folder sealed and closed, asking nothing; and on one opens it.
func TestOnlyAReadAsksForThePassphrase(t *testing.T) {
	_, _, a := sealing(t)
	if _, err := saasy(t, "credentials", "encrypt"); err != nil {
		t.Fatal(err)
	}
	canAsk = func() bool { return false }
	said, err := saasy(t, "credentials", "list")
	asJSON, jerr := saasy(t, "credentials", "list", "--json")
	var l listing
	if err != nil || jerr != nil || json.Unmarshal([]byte(asJSON), &l) != nil || a.unlocked != 0 {
		t.Fatalf("list with no terminal: %v, %v, asked %d\n%s", err, jerr, a.unlocked, asJSON)
	}
	for _, want := range []string{"sealed and closed", "GH_TOKEN                     the credentials folder, sealed and closed", "OPENAI_API_KEY               the credentials folder, sealed and closed"} {
		if !strings.Contains(said, want) {
			t.Errorf("the list lacks %q:\n%s", want, said)
		}
	}
	if l.Sealing != "sealed and closed" {
		t.Errorf("--json with no terminal: %s", asJSON)
	}
	canAsk = func() bool { return true }
	if said, err := saasy(t, "credentials", "list"); err != nil || a.unlocked != 1 || !strings.Contains(said, "sealed and open") || !strings.Contains(said, "GH_TOKEN                     the credentials folder\n") || !strings.Contains(said, "OPENAI_API_KEY               the credentials folder\n") {
		t.Errorf("list on a terminal: %v, asked %d\n%s", err, a.unlocked, said)
	}
}
