package credentialscmd

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// written lists every file and folder under dir, each file with what it
// holds, for a test to see that a refused command wrote nothing there.
func written(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		held := "folder"
		if !d.IsDir() {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			held = string(raw)
		}
		got[path] = held
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Each of the person's own commands here, login claude, login chatgpt, and
// credentials list, encrypt, and decrypt, is refused under a session's marker
// other than the Architect's, a Builder's, in its words, writing nothing under
// saasy's root or the home folder; and credentials list under the
// Architect's too. No terminal is there to ask at, so a command the marker let
// through would end otherwise.
func TestThePersonsCredentialsCommandsAreRefusedUnderAnySessionsMarker(t *testing.T) {
	p, folder := machine(t, config.Accounts{
		config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}},
		config.ServerOpenAI:    {"chat": {Kind: config.AccountSubscription}},
	})
	putSecrets(t, folder, map[string]string{"GH_TOKEN": "github-token-of-twenty-chars"})
	wasTerminal, wasAsk := terminal, canAsk
	t.Cleanup(func() { terminal, canAsk = wasTerminal, wasAsk })
	terminal, canAsk = func() bool { return false }, func() bool { return false }
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, homeHeld := written(t, p.Root), written(t, home)
	for _, c := range []struct {
		marker, what string
		args         []string
	}{
		{"builder", "login", []string{"login", "claude", "plan"}},
		{"builder", "login", []string{"login", "chatgpt", "chat"}},
		{"builder", "credentials list", []string{"credentials", "list"}},
		{config.SessionArchitect, "credentials list", []string{"credentials", "list"}},
		{"builder", "credentials encrypt", []string{"credentials", "encrypt"}},
		{"builder", "credentials decrypt", []string{"credentials", "decrypt"}},
	} {
		t.Setenv(config.EnvSession, c.marker)
		said, err := saasy(t, c.args...)
		if want := "saasy " + c.what + " is not run from a session (" + config.EnvSession + " is set): run it in your own terminal"; err == nil || err.Error() != want || said != "" {
			t.Errorf("%s=%s %s: %v, said %q; want it refused saying %q", config.EnvSession, c.marker, strings.Join(c.args, " "), err, said, want)
		}
		if !maps.Equal(written(t, p.Root), root) || !maps.Equal(written(t, home), homeHeld) {
			t.Errorf("%s=%s %s wrote under saasy's root or the home folder", config.EnvSession, c.marker, strings.Join(c.args, " "))
		}
	}
}
