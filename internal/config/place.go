package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Where the machine's config is: <root>/config/config.toml, in a folder of
// its own, since a session is given folders and never a single file. A saasy
// before the folder reads <root>/config.toml, and a daemon still running one
// keeps reading it at every tick until its restart, so only `saasy serve` at
// its start and `saasy charter sync`, each run from a terminal, move the file
// (Move), once every project's workspace closes the folder, and every other
// command reads it at its old place while only that holds it (Locate). Every
// write goes to the new place (Save). The folder is a plain one, never a
// link: the floor closes it by its name. The accounts table moves the same
// way: a file whose table has the shape before the server was its first key
// is read as the new one by every command (readAccounts), is written in the
// new one by every write, and is written again in it, for that alone, by
// the same two commands (Move), once the file is in its folder.

// Seams for the tests that interleave two movers, or a mover and a read:
// nil otherwise.
var beforeRename, betweenLocateAndRead func()

// Locate is the config file a command reads: the one in its own folder, or
// the old place while only that holds the file. A file at both places is
// refused, naming both, and so is the old place from the Architect's
// session, which cannot move it, and a config folder or a file in it that is
// a link or anything but plain (plainConfigDir). With neither, it is the new
// place, which load then says is missing.
func Locate(p Paths) (string, error) {
	if err := plainConfigDir(p); err != nil {
		return "", err
	}
	atNew, err := lookAt(p.Config())
	if err != nil {
		return "", err
	}
	if atNew != nil && !atNew.Mode().IsRegular() {
		return "", fmt.Errorf("%s is a link or something else that is no plain file, and the machine's config is read from a plain file there, in the folder the Architect's floor closes: a read through a link reads what it points to. Put the file itself there", p.Config())
	}
	atOld, err := lookAt(p.OldConfig())
	if err != nil {
		return "", err
	}
	switch {
	case atNew != nil && atOld != nil:
		return "", fmt.Errorf("the machine's config is at two places, %s and %s, and saasy reads one: compare the two, and remove the one you do not mean", p.Config(), p.OldConfig())
	case atOld != nil && ArchitectSession():
		return "", fmt.Errorf("the machine's config is still at its old place, %s, and this command was started from the Architect's session (%s is set), which reads it in its own folder, %s: run `saasy serve` or `saasy charter sync` from a terminal first, which moves it there", p.OldConfig(), EnvSession, p.ConfigDir())
	case atOld != nil:
		return p.OldConfig(), nil
	}
	return p.Config(), nil
}

// lookAt is what is at path, a link not followed, nil for nothing.
func lookAt(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("looking for the machine's config at %s: %w", path, err)
	}
	return info, nil
}

// plainConfigDir refuses a config folder that is a link or anything else but
// a plain folder, naming it: the floor closes the folder by its name, and a
// link there would carry the config, and every write of it, wherever it
// points. Nothing there is no refusal.
func plainConfigDir(p Paths) error {
	info, err := lookAt(p.ConfigDir())
	switch {
	case err != nil || info == nil:
		return err
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a link, and the machine's config is kept in a plain folder there, which the Architect's floor closes by its name: the config would go where the link points. Remove the link, and run this again", p.ConfigDir())
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder, and the machine's config is kept in a plain folder there: move what is there away, and run this again", p.ConfigDir())
	}
	return nil
}

// Read loads the machine's config where Locate finds it, its grants held
// against the config root p names.
func Read(p Paths) (*Config, error) { return read(p, false) }

// ReadForInit is Read for `saasy charter init`, as LoadForInit is Load.
func ReadForInit(p Paths) (*Config, error) { return read(p, true) }

// read is Read, looking again once when the old place is gone between the
// look and the open: a mover took the file into its folder in between.
func read(p Paths, legacy bool) (*Config, error) {
	for again := true; ; again = false {
		path, err := Locate(p)
		if err != nil {
			return nil, err
		}
		if betweenLocateAndRead != nil {
			betweenLocateAndRead()
		}
		cfg, err := load(path, p.Root, legacy)
		if again && path == p.OldConfig() && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return cfg, err
	}
}

// Writable refuses a write of the config while the file is at its old place
// alone: a write goes to the config's own folder, which would leave a file at
// both places, and the move is `saasy serve`'s and `saasy charter sync`'s
// alone. A command that writes the config asks it before it changes anything.
func Writable(p Paths) error {
	path, err := Locate(p)
	if err != nil {
		return err
	}
	if path == p.OldConfig() {
		return fmt.Errorf("the machine's config is still at its old place, %s, and a write goes to its own folder, %s, which would leave it at both: run `saasy serve` or `saasy charter sync` from a terminal first, which moves it there. Nothing was changed", p.OldConfig(), p.ConfigDir())
	}
	return nil
}

// Save writes cfg into the config's own folder (Write), making the folder
// where it is missing, once Writable allows it.
func Save(p Paths, cfg *Config) error {
	if err := Writable(p); err != nil {
		return err
	}
	if _, err := mkdir(p.ConfigDir()); err != nil {
		return err
	}
	return Write(p.Config(), cfg)
}

// Move makes the config's moves, for `saasy serve` at its start and `saasy
// charter sync`, and returns the lines that say what it did, "" for none:
// the file into its own folder (moveFile), then, once it is there, its
// accounts table into its new shape (moveAccounts). From a session, its
// marker set to any value but the empty one, it moves nothing; from the
// Architect's, Locate refuses the old place too.
func Move(p Paths, closes func(p Paths, project string) (bool, error)) (string, error) {
	if InSession() {
		return "", nil
	}
	moved, err := moveFile(p, closes)
	if err != nil {
		return "", err
	}
	reshaped, err := moveAccounts(p)
	if err != nil {
		return moved, err
	}
	return strings.Trim(moved+"\n"+reshaped, "\n"), nil
}

// moveAccounts writes the config in its folder again where its accounts
// table has the shape before the server was its first key, as load read it,
// [accounts.<server>.<name>], every account keeping its name, kind, and
// secret, and returns the line that says so: "" where the file is
// not in its folder alone, which takes no write and whose refusal by Locate
// is the next read's to say, its table is in the new shape, or a project
// still holds what `saasy charter init` moves, whose own write of the file
// writes the new shape.
func moveAccounts(p Paths) (string, error) {
	if path, err := Locate(p); err != nil || path != p.Config() {
		return "", nil
	}
	path := p.Config()
	cfg, err := load(path, p.Root, true)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !cfg.oldAccounts {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, proj := range cfg.Projects {
		if proj.Legacy() {
			return "", nil
		}
	}
	if err := Write(path, cfg); err != nil {
		return "", err
	}
	return cli.WrittenOut(fmt.Sprintf("wrote the machine's config, %s, again with its accounts table in its new shape, [accounts.<server>.<name>], every account keeping its name, kind, and secret", path)), nil
}

// moveFile moves the config from its old place into its own folder by a
// rename and returns the line that says so: "" when there was nothing to
// move, the file in its folder already, at neither place, or at both, which
// Locate refuses next. It moves only once closes says every project's
// workspace closes the folder, so that the session's floor holds the file
// from the moment it lands, and else says, in its line, that the config
// stays. A link or anything else that is no plain file at the old place is
// not moved, nor is the file into a folder that is no plain one, or that
// holds anything already. A rename that finds the file gone and in its
// folder, another mover's work, counts as moved. The line writes out its
// paths.
func moveFile(p Paths, closes func(p Paths, project string) (bool, error)) (string, error) {
	info, err := lookAt(p.OldConfig())
	if err != nil || info == nil {
		return "", err
	}
	if err := plainConfigDir(p); err != nil {
		return "", err
	}
	if atNew, err := lookAt(p.Config()); err != nil || atNew != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a plain file, and the machine's config is moved into its own folder, %s, as one: put the file itself at %s, and run this again", p.OldConfig(), p.ConfigDir(), p.OldConfig())
	}
	if there, err := os.ReadDir(p.ConfigDir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else if len(there) > 0 {
		return "", fmt.Errorf("%s already holds %s, and the machine's config is moved into an empty folder there: look at what it holds, move it away, and run this again", p.ConfigDir(), there[0].Name())
	}
	cfg, err := load(p.OldConfig(), p.Root, true)
	if err != nil {
		return "", err
	}
	projects := make([]string, 0, len(cfg.Projects))
	for name := range cfg.Projects {
		projects = append(projects, name)
	}
	sort.Strings(projects)
	for _, name := range projects {
		if closed, err := closes(p, name); err != nil {
			return "", fmt.Errorf("reading the settings of project %s's workspace: %w", name, err)
		} else if !closed {
			return cli.WrittenOut(fmt.Sprintf("the machine's config stays at its old place, %s, until every project's workspace closes its own folder, %s, and project %s's does not yet: run `saasy charter sync --project %s` from a terminal, which writes it and moves the config", p.OldConfig(), p.ConfigDir(), name, name)), nil
		}
	}
	if _, err := mkdir(p.ConfigDir()); err != nil {
		return "", err
	}
	if beforeRename != nil {
		beforeRename()
	}
	if err := os.Rename(p.OldConfig(), p.Config()); err != nil {
		if moved, _ := lookAt(p.Config()); errors.Is(err, fs.ErrNotExist) && moved != nil {
			return "", nil
		}
		return "", fmt.Errorf("moving the machine's config into its own folder: %w", err)
	}
	return cli.WrittenOut(fmt.Sprintf("moved the machine's config from %s into its own folder, %s", p.OldConfig(), p.ConfigDir())), nil
}
