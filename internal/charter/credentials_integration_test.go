//go:build integration

package charter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The places every start gathers: on each project of the machine, a grant,
// each of the Architect's session folders, and each Builder's preset paths,
// expanded as a run's would be, and its read-only folder, each refused at,
// above, or inside the folder, which is named. The refusals themselves are
// the credentials package's test of this name, and the five commands that
// make them cmd's.
func TestACredentialsFolderSessionsCouldReachIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(testutil.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	// A home folder the start can list for its OneDrive folders
	// (.saasy/blueprints/knowledge/gotchas.md).
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: root}
	shared, grant := filepath.Join(t.TempDir(), "shared"), filepath.Join(t.TempDir(), "g", "grant")
	testutil.CharterWith(t, p.Charter("town"), testutil.CharterHead("tw")+testutil.CharterBuilder("api", "git@github.com:town/api.git", "own"),
		map[string]string{"templates/presets/own.toml": "name = \"own\"\nallow = []\nread_paths = [\"" + shared + "\"]\nwrite_paths = [\"{run}/cache\"]\n"})
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{ArchitectGrants: []string{grant}}
	for dir, says := range map[string]string{
		p.Credentials():                       "",
		filepath.Join(grant, "creds"):         "project town's architect_grants entry " + grant + " holds it",
		filepath.Dir(grant):                   "project town's architect_grants entry " + grant + " lies inside it",
		filepath.Join(p.Studio("town"), "x"):  "its studio, " + p.Studio("town") + " holds it",
		p.Records("town"):                     "its records, " + p.Records("town") + " is that folder",
		filepath.Join(p.Pulls("town"), "c"):   "its pulls folder, " + p.Pulls("town") + " holds it",
		filepath.Join(p.ConfigDir(), "creds"): "its config folder, " + p.ConfigDir() + " holds it",
		filepath.Join(shared, "creds"):        "Builder api of project town's preset read path " + shared + " holds it",
		p.Run(startRun):                       "Builder api of project town's preset write path " + filepath.Join(p.Run(startRun), "cache") + " lies inside it",
	} {
		cfg.CredentialsDir = dir
		if dir == p.Credentials() {
			cfg.CredentialsDir = ""
		}
		err := CheckCredentials(t.Context(), p, cfg)
		switch {
		case says == "" && err != nil:
			t.Errorf("the default folder: %v", err)
		case says != "" && (err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "the credentials folder "+dir)):
			t.Errorf("%s: want %q, got %v", dir, says, err)
		}
	}

	// One of saasy's own six a link outside the root that does not hold it,
	// which SessionFolders hands to the session at its target: judged there.
	ext := filepath.Join(t.TempDir(), "data", "studio")
	if err := os.MkdirAll(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, p.Studio("town")); err != nil {
		t.Fatal(err)
	}
	for dir, says := range map[string]string{filepath.Join(ext, "creds"): "holds it", ext: "is that folder", filepath.Dir(ext): "lies inside it"} {
		cfg.CredentialsDir = dir
		if err := CheckCredentials(t.Context(), p, cfg); err == nil || !strings.Contains(err.Error(), "its studio, "+p.Studio("town")+" "+says) {
			t.Errorf("a linked studio, the folder %s: %v", dir, err)
		}
	}
	// A link SessionFolders refuses is judged by its own name, so that the
	// launch refuses it with SessionFolders' words.
	if err := os.Remove(p.Studio("town")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(root), p.Studio("town")); err != nil {
		t.Fatal(err)
	}
	cfg.CredentialsDir = ""
	if err := CheckCredentials(t.Context(), p, cfg); err != nil {
		t.Errorf("a link SessionFolders refuses: %v", err)
	}
	if _, err := SessionFolders(p, "town", nil); err == nil || !strings.Contains(err.Error(), "which holds the config root") {
		t.Errorf("SessionFolders on a studio that holds the root: %v", err)
	}
	if err := os.Remove(p.Studio("town")); err != nil {
		t.Fatal(err)
	}

	// On a disk that does not mind the case of a name, as macOS's does by
	// default: a folder in each of saasy's own six, and in a grant, named in
	// other letters.
	other := func(dir string) string { return filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir))) }
	a, aerr := os.Stat(root)
	if b, err := os.Stat(other(root)); aerr != nil || err != nil || !os.SameFile(a, b) {
		t.Log("this disk minds the case of a name; the rows in other letters are not run")
		return
	}
	for _, dir := range []string{p.Studio("town"), p.Architect("town"), p.Charter("town"), p.Records("town"), p.Pulls("town"), p.ConfigDir(), grant} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg.CredentialsDir = filepath.Join(other(dir), "creds")
		if err := CheckCredentials(t.Context(), p, cfg); err == nil || !strings.Contains(err.Error(), dir+" holds it") {
			t.Errorf("%s: %v", cfg.CredentialsDir, err)
		}
	}
}

// A grant, which the Architect's session writes, is refused where it is the
// credentials folder, lies in it, or holds it, naming the grant and the
// folder, as a read is; a grant beside the folder is taken.
func TestACredentialsFolderAGrantIsLiesInOrHoldsIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(testutil.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	// A home folder the start can list for its OneDrive folders
	// (.saasy/blueprints/knowledge/gotchas.md).
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: root}
	grant := filepath.Join(t.TempDir(), "g", "grant")
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{ArchitectGrants: []string{grant}}
	for dir, says := range map[string]string{
		grant:                         "project town's architect_grants entry " + grant + " is that folder",
		filepath.Join(grant, "creds"): "project town's architect_grants entry " + grant + " holds it",
		filepath.Dir(grant):           "project town's architect_grants entry " + grant + " lies inside it",
	} {
		cfg.CredentialsDir = dir
		if err := CheckCredentials(t.Context(), p, cfg); err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "the credentials folder "+dir) {
			t.Errorf("%s: want %q, got %v", dir, says, err)
		}
	}
	cfg.CredentialsDir = filepath.Join(filepath.Dir(grant), "creds")
	if err := CheckCredentials(t.Context(), p, cfg); err != nil {
		t.Errorf("a grant beside the credentials folder: %v", err)
	}
}
