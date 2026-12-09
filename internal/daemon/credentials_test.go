package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
)

// excludesAll is a Time Machine that excludes every folder.
type excludesAll struct{}

func (excludesAll) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excludesAll) Exclude(string) error                           { return nil }

// Serve and the credentials folder's key and lock: with no terminal, serve
// starts with the folder closed and says so; on one, its key opened at the
// start by its opener (openKey), and a key not opened, three wrong answers
// among it (passphrase.Unlock's test of this name), ends the start with
// nothing started; a plain folder asks nothing and says nothing; and the
// folder's lock is held shared until serve ends, a turn refused meanwhile.
func TestOnlyAReadAsksForThePassphrase(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	t.Setenv("HOME", t.TempDir())
	base, _ := filepath.EvalSymlinks(t.TempDir())
	p := config.Paths{Root: filepath.Join(base, ".saasy")}
	cfg := config.Default()
	cfg.CredentialsDir = filepath.Join(base, "credentials")
	folder := credentials.For(p, cfg)
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	asked := 0
	const pass = "the passphrase of the folder"
	open := func(f credentials.Folder) (*credentials.Key, error) { asked++; return f.OpenKey([]byte(pass)) }
	was := openKey
	t.Cleanup(func() { openKey = was })
	opener := func(o func(credentials.Folder) (*credentials.Key, error)) {
		openKey = func() func(credentials.Folder) (*credentials.Key, error) { return o }
	}
	sources := []run.Source{{Name: run.EnvAPIKey, From: run.FromEnvironment}}
	secrets := run.Secrets{Login: "a-login-token-of-the-environment"}
	start := func() (credentials.Folder, string, error) {
		got, closed, release, err := credentialsAtStart(t.Context(), p, cfg, &secrets, sources)
		if release != nil {
			release()
		}
		return got, closed, err
	}
	opener(open)
	if _, closed, err := start(); err != nil || closed != "" || asked != 0 {
		t.Errorf("a plain folder: asked %d, said %q, %v", asked, closed, err)
	}
	if err := folder.Encrypt([]byte(pass), nil); err != nil {
		t.Fatal(err)
	}
	opener(nil)
	got, closed, err := start()
	if err != nil || got.Key != nil || !strings.Contains(closed, "the credentials folder "+folder.Dir+" is sealed, and closed") || !strings.Contains(closed, "a secret it alone holds is not found until saasy serve is started again on a terminal, and a Builder whose account names one is not picked") || strings.Contains(closed, "Codex") {
		t.Errorf("no terminal: %q, %v", closed, err)
	}
	opener(open)
	got, closed, err = start()
	if err != nil || got.Key == nil || closed != "" || asked != 1 {
		t.Errorf("on a terminal: asked %d, said %q, %v", asked, closed, err)
	}
	opener(func(credentials.Folder) (*credentials.Key, error) { return nil, credentials.ErrWrongPassphrase })
	if _, _, err := start(); !errors.Is(err, credentials.ErrWrongPassphrase) {
		t.Errorf("a key not opened: %v", err)
	}
	if _, rel, err := folder.Alone(); err != nil {
		t.Errorf("a start refused let the folder's lock stay held: %v", err)
	} else {
		rel()
	}

	// The folder's lock, shared, until serve lets it go as it ends.
	opener(open)
	_, _, release, err := credentialsAtStart(t.Context(), p, cfg, &secrets, sources)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := folder.Alone(); err == nil || !strings.Contains(err.Error(), "saasy serve, which holds its lock for as long as it runs") {
		t.Errorf("a turn beside serve: %v", err)
	}
	release()
	if _, rel, err := folder.Alone(); err != nil {
		t.Errorf("a turn once serve has ended: %v", err)
	} else {
		rel()
	}
}

// serve's help says what a sealed folder it started closed costs: a secret
// only the folder holds is not found, a host's refusing the start and an
// account's the pick of its Builders' tickets, and nothing of Codex alone; and
// it names no plan login, no refresh of one, and no dead login.
func TestServesHelpNamesNoPlanLoginOrRefresher(t *testing.T) {
	long := newServeCmd(nil, "test").Long
	help := strings.Join(strings.Fields(long), " ")
	if want := "With no terminal it starts with the folder closed and says so: a secret only the sealed folder holds is then not found, until it is started again on a terminal. A host's refuses the start, as a missing one does, and an account's keeps the account's Builders' tickets from being picked, each refusal saying that the folder holds it sealed and is closed."; !strings.Contains(help, want) {
		t.Errorf("serve's help lacks %q:\n%s", want, long)
	}
	for _, stale := range []string{"refresh", "plan login", "login codex", "dead", "no Codex run starts"} {
		if strings.Contains(help, stale) {
			t.Errorf("serve's help says %q:\n%s", stale, long)
		}
	}
}
