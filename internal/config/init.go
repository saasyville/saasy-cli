package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// InitResult reports what init did, for both human and JSON output.
type InitResult struct {
	Root    string   `json:"root"`
	Config  string   `json:"config"`
	Created []string `json:"created"`
}

// Init creates the machine-level layout under root and writes a starter
// config with no projects. It installs nothing: the templates and skills
// are in the binary, and a project's own in its charter and its studio. It
// never overwrites an existing config: the file is the user's, and a second
// init on a machine should be a refusal, not a reset. Projects are added
// afterwards with `saasy project add`.
func Init(root string) (*InitResult, error) {
	p := Paths{Root: root}
	if err := plainConfigDir(p); err != nil {
		return nil, err
	}

	// At either place: the old one is a config too, until it is moved.
	for _, path := range []string{p.Config(), p.OldConfig()} {
		if _, err := os.Stat(path); err == nil {
			return nil, fmt.Errorf("config already exists at %s; init never overwrites. Edit it in place, or move it away and run init again", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("checking %s: %w", path, err)
		}
	}

	res := &InitResult{Root: root, Config: p.Config()}
	for _, dir := range p.layoutDirs() {
		created, err := mkdir(dir)
		if err != nil {
			return nil, err
		}
		if created {
			res.Created = append(res.Created, dir)
		}
	}
	if err := Write(p.Config(), Default()); err != nil {
		return nil, err
	}
	res.Created = append(res.Created, p.Config())
	return res, nil
}

const configHeader = `# saasy config (schema_version %d), created by ` + "`saasy init`" + `.
# Every path saasy uses derives from the config root, the directory above
# the folder this file sits in.
# Set SAASY_HOME to work against a different root.
#
# deny_read = ["/data"]   # optional, before the first [table]: folders on this
#                         # machine no builder session may read, beyond the
#                         # home directory and the other roots saasy closes
# architect_tmux = true   # optional, before the first [table]: ` + "`saasy architect`" + `
#                         # started outside tmux attaches or makes the tmux
#                         # session <project>-architect (false when left out)
# credentials_dir = "/x"  # optional, before the first [table]: the machine's
#                         # credentials folder, closed to every session
#                         # (credentials under the config root when left out)
#
# [accounts.openai.<name>]
#   kind = "api_key"      # optional: the accounts a Builder's charter entry
#   secret = "<NAME>"     # names (account = "<name>"), by the server its
#                         # harness reaches and then by name, so one name may
#                         # be on both servers. On openai, a codex Builder's,
#                         # "api_key", an OpenAI API key, with secret the
#                         # fixed secret's name, which the run's broker alone
#                         # holds; or "subscription", Sign in with ChatGPT,
#                         # which ` + "`saasy login chatgpt <name>`" + ` signs in,
#                         # though no Builder runs on it yet.
# [accounts.anthropic.<name>]
#   kind = "subscription" # On anthropic, a claudecode Builder's, Claude Code's
#                         # own login in logins/claude/<name>/ under the root,
#                         # which ` + "`saasy login claude <name>`" + ` signs in, or
#                         # "api_key", with secret = "<NAME>".
#
# [daemon]
#   max_builder_lanes_per_machine = 2
#                         # optional: how many machine Builder lanes there are.
#                         # Each builder run holds one while it goes, whichever
#                         # of this machine's projects it is of, and
#                         # ` + "`saasy serve`" + ` starts none past them. A run started
#                         # by hand counts, and is never refused for it. (One
#                         # real run a repository, and one shadow a ticket, at a
#                         # time either way.) ` + "`saasy lanes set`" + ` changes it,
#                         # taken up with no restart
#   max_ci_lanes_per_machine = 1
#                         # optional: how many gates may run their commands at
#                         # once, of all of this machine's projects, a run
#                         # started by hand among them. Another gate waits for
#                         # its turn, a real run's before a shadow's, and the
#                         # wait uses up none of its run's time.
#                         # ` + "`saasy lanes set`" + ` changes it. A change holds for
#                         # the gates that wait, and stops none that goes
#
# [after_hours]           # optional: when ` + "`saasy serve`" + ` does the work a
#   start = "02:00"       # project's charter lists for after hours, and none
#   end = "06:00"         # where it lists none: "HH:MM" on a 24-hour clock, by
#                         # this machine's own time, both or neither, and these
#                         # two when left out. More than 60 minutes apart; an
#                         # end earlier than the start is the next day's. No
#                         # work starts in the last 30 minutes, and what is
#                         # going at the end finishes. A change is taken up
#                         # with no restart
#
# [hosts."github.com"]    # optional: the code hosts a builder's remote may be
#   kind = "github"       # on, by name, each "github" or "gitlab", and the
#   identity = "token"    # identity a run takes there: "token" (GH_TOKEN,
#                         # GITLAB_TOKEN) or "app" (a GitHub App of yours,
#   app_client_id = "..." # its client ID here, its key SAASY_GITHUB_APP_KEY or
#                         # the file SAASY_GITHUB_APP_KEY_FILE names).
#   publisher_app_client_id = "..."
#                         # optional, a github host in either mode: the
#                         # publishing App's client ID, an App of its own that
#                         # a command that publishes alone uses, registered
#                         # with Contents write and Metadata read, and
#                         # Workflows write where the code holds workflow
#                         # files; its key SAASY_GITHUB_PUBLISHER_KEY or the
#                         # file SAASY_GITHUB_PUBLISHER_KEY_FILE names, which
#                         # no run and no daemon reads.
#   reviewer_app_client_id = "..."
#                         # optional, a github host in either mode: saasy's
#                         # reviewer App's client ID, an App of its own that
#                         # the daemon alone uses to request changes,
#                         # registered with Pull requests write and Metadata
#                         # read and never Contents write; its key
#                         # SAASY_GITHUB_REVIEWER_KEY or the file
#                         # SAASY_GITHUB_REVIEWER_KEY_FILE names, which
#                         # saasy serve alone reads, or the credentials
#                         # folder's file of that name, which saasy serve
#                         # reads and saasy credentials list names.
# With no hosts table, github.com in token mode is the one host, as before the
# table. A run whose builder's remote is on a host the table does not name is
# refused before it claims anything; ` + "`saasy run --help`" + ` has the secrets.
#
# This file holds facts about this one machine and is never synced. Who a
# project's Builders are and what they may do is in the project's charter
# (projects/<name>/charter/charter.toml), not here: a ticket_prefix or a
# builders table under a project is refused.
#
# Projects are added with ` + "`saasy project add <name>`" + `; each keeps its records,
# studio, and charter repos under projects/<name>/. An empty remote means a
# local-only repo.
#
# [projects.<name>]
#   records_remote = "git@github.com:<org>/<name>-records.git"
#   studio_remote = "git@github.com:<org>/<name>-studio.git"
#   charter_remote = "git@github.com:<org>/<name>-charter.git"

`

// tempFile is what Write needs of the file it writes beside the config.
type tempFile interface {
	Name() string
	Chmod(mode os.FileMode) error
	Write(b []byte) (int, error)
	Sync() error
	Close() error
}

// createTemp makes the file Write writes beside the config, and mkdirAll
// every folder mkdir makes: seams for the tests whose steps fail, the
// operating system's own otherwise.
var (
	createTemp = func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	mkdirAll = os.MkdirAll
)

// Write serialises cfg to path with a header that documents the layout.
// The file is written 0600: it names remotes and may later hold more.
func Write(path string, cfg *Config) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, configHeader, SchemaVersion)
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	// Whole or not at all: the file is written beside its place, synced to
	// the disk, and only then moved there, so a write that is cut short, that
	// fails partway, a full disk among its causes, or that a power loss
	// interrupts leaves the config as it was. Any step's failure stops the
	// write, and the file beside it is removed.
	tmp, err := createTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(buf.Bytes())
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// mkdir creates dir if needed and reports whether it did.
func mkdir(dir string) (bool, error) {
	if exists(dir) {
		return false, nil
	}
	if err := mkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("creating %s: %w", dir, err)
	}
	return true, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
