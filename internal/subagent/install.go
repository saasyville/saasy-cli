package subagent

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// ManifestName is the install's own list in the agents folder, under a name
// the harness does not load as a definition: what it installed, each
// definition's fields and body, and why the last install was refused, if it
// was. It is TOML, a list of other files a program decides on.
const ManifestName = ".saasy-installed.toml"

// manifestNew is the name a new manifest is written under before it is
// renamed into place.
const manifestNew = ManifestName + ".new"

// manifestMax bounds the manifest that is read back, and so what is written.
const manifestMax = 4 << 20

// manifestHeader opens every manifest written.
const manifestHeader = "# saasy writes this file: the subagents it installed in this folder, each\n# with the fields and the body it wrote the definition from, and why the\n# last install was refused, if it was. Edit nothing here.\n\n"

// manifest is the install's list as written and read back.
type manifest struct {
	// Refused says why the last install was refused, "" when it was not.
	Refused   string       `toml:"refused,omitempty"`
	Subagents []Definition `toml:"subagent,omitempty"`
}

// InstallResult reports what Install did.
type InstallResult struct {
	Installed []string `json:"installed"`
	Removed   []string `json:"removed"`
	// Refused says why the studio's definitions were refused, every name and
	// path in it written out; nothing was installed then, and every
	// definition saasy had installed before was removed.
	Refused string `json:"refused,omitempty"`
}

// Install writes the definitions in the studio's subagents folder (Load)
// into the workspace's agents folder, each rendered with the safety part
// (Render), so that a definition there grants nothing the parser refused and
// carries the session's boundary.
//
// The folder is brought in line with the studio: a definition installed
// earlier and gone from the studio is removed. A file there that Install did
// not write is someone's own and is never replaced or removed.
//
// The install is refused whole when a definition in the studio is refused,
// or its name is held in the folder by a file saasy did not write: nothing
// new is written, every file the manifest lists is removed, and no other, so
// that none stays with an older safety part, and the manifest keeps no
// definition and records the refusal. That is a result, Refused set, not an
// error: an error is an install that could not be made, a manifest that is
// a link, not a plain file, or does not parse among them, which leaves the
// folder as it was.
//
// Install runs with the Chief's rights, on a folder a session may have been
// able to write, so nothing in that folder can lead it elsewhere: the
// workspace is opened as a root that no path leaves, the agents folder under
// it as a plain folder, and every read, write, and removal is made inside it.
// The manifest is read as a plain file of modest size and replaced by
// renaming a new file over it.
func Install(studio, workspace string, safety []byte) (*InstallResult, error) {
	defs, refused := Load(studio)
	res := &InstallResult{Installed: []string{}, Removed: []string{}}
	dst := filepath.Join(workspace, config.WorkspaceAgentsDir)
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("installing subagents: %w", err)
	}
	defer root.Close()
	// Every folder on the way is a plain one: a link, even one that stays
	// inside the workspace, would have the definitions written elsewhere.
	folder, err := safefs.OpenDir(root, config.WorkspaceAgentsDir, len(defs) > 0 || refused != nil)
	if errors.Is(err, fs.ErrNotExist) && len(defs) == 0 && refused == nil {
		return res, nil
	}
	if err != nil {
		return nil, fmt.Errorf("installing subagents into %s: %w; the harness's agents folder must be a plain folder", dst, err)
	}
	defer folder.Close()
	m, err := readManifest(folder)
	if err != nil {
		return nil, fmt.Errorf("installing subagents: %s: %w", filepath.Join(dst, ManifestName), err)
	}
	mine := map[string]bool{}
	for _, d := range m.Subagents {
		mine[d.Name] = true
	}
	if refused == nil {
		for _, d := range defs {
			if _, err := folder.Lstat(d.Name + Suffix); err == nil && !mine[d.Name] {
				refused = fmt.Errorf("%s is already there and saasy did not write it; rename the subagent %s in the studio, or move that file away", filepath.Join(dst, d.Name+Suffix), d.Name)
				break
			}
		}
	}
	if refused != nil {
		return refuse(folder, m, cli.WrittenOut(refused.Error()), res)
	}
	if len(defs) == 0 && len(m.Subagents) == 0 && m.Refused == "" {
		return res, nil
	}
	contents := make([][]byte, len(defs))
	for i, d := range defs {
		if contents[i], err = Render(d, safety); err != nil {
			return nil, err
		}
	}
	// The list first, holding what was there and what is about to be: if a
	// step below fails, the next call still knows every file that is its own.
	want := map[string]bool{}
	both := manifest{Subagents: append([]Definition{}, m.Subagents...)}
	for _, d := range defs {
		want[d.Name] = true
		if !mine[d.Name] {
			both.Subagents = append(both.Subagents, d)
		}
	}
	if err := writeManifest(folder, both); err != nil {
		return nil, err
	}
	for _, d := range m.Subagents {
		if want[d.Name] {
			continue
		}
		if err := folder.RemoveAll(d.Name + Suffix); err != nil {
			return nil, err
		}
		res.Removed = append(res.Removed, d.Name)
	}
	for i, d := range defs {
		// Whatever is at the name goes first, a link of either kind among it,
		// so that the new file is written in its place and never through it.
		if err := folder.RemoveAll(d.Name + Suffix); err != nil {
			return nil, err
		}
		if err := safefs.Create(folder, d.Name+Suffix, contents[i], 0o644); err != nil {
			return nil, err
		}
		res.Installed = append(res.Installed, d.Name)
	}
	if err := writeManifest(folder, manifest{Subagents: defs}); err != nil {
		return nil, err
	}
	return res, nil
}

// refuse removes every definition the manifest m lists from folder and no
// other file, then records why in a manifest that lists none.
func refuse(folder *os.Root, m manifest, why string, res *InstallResult) (*InstallResult, error) {
	for _, d := range m.Subagents {
		if err := folder.RemoveAll(d.Name + Suffix); err != nil {
			return nil, err
		}
		res.Removed = append(res.Removed, d.Name)
	}
	if err := writeManifest(folder, manifest{Refused: why}); err != nil {
		return nil, err
	}
	res.Refused = why
	return res, nil
}

// readManifest returns what an earlier Install wrote, an empty manifest
// where there is none. The file is read only as a plain file: not through a
// link, not waiting on a pipe, and not past its bound. It must parse as the
// manifest's form, each key as written there and none other, and each
// definition in it must pass Check, none twice: a name becomes a file that
// is removed, and the fields and the body are what the comparison renders.
func readManifest(folder *os.Root) (manifest, error) {
	var m manifest
	raw, err := safefs.ReadIn(folder, ManifestName, manifestMax)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	const mend = "remove it, and the definitions saasy installed beside it, by hand, then sync again"
	md, err := toml.Decode(string(raw), &m)
	if err != nil {
		return manifest{}, fmt.Errorf("it does not parse as saasy's list of the subagents it installed (%v); %s", err, mend)
	}
	for _, k := range md.Keys() {
		if last := k[len(k)-1]; last != strings.ToLower(last) {
			return manifest{}, fmt.Errorf("its key %q is not one saasy writes; %s", k.String(), mend)
		}
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return manifest{}, fmt.Errorf("its key %q is not one saasy writes; %s", undecoded[0].String(), mend)
	}
	seen := map[string]bool{}
	for _, d := range m.Subagents {
		if err := d.Check(); err != nil {
			return manifest{}, fmt.Errorf("its entry for %q is not a definition saasy installs (%v); %s", d.Name, err, mend)
		}
		if seen[d.Name] {
			return manifest{}, fmt.Errorf("it lists %q twice; %s", d.Name, mend)
		}
		seen[d.Name] = true
	}
	return m, nil
}

// writeManifest replaces the manifest by renaming a new file over it, so
// that whatever sits at its name, a link included, is replaced and never
// written through.
func writeManifest(folder *os.Root, m manifest) error {
	m.Subagents = append([]Definition{}, m.Subagents...)
	sort.Slice(m.Subagents, func(i, j int) bool { return m.Subagents[i].Name < m.Subagents[j].Name })
	var buf bytes.Buffer
	buf.WriteString(manifestHeader)
	if err := toml.NewEncoder(&buf).Encode(m); err != nil {
		return err
	}
	if buf.Len() > manifestMax {
		return fmt.Errorf("the list of the subagents installed would be %d bytes, past the %d saasy reads back; hold the studio to fewer or shorter definitions", buf.Len(), manifestMax)
	}
	if err := folder.RemoveAll(manifestNew); err != nil {
		return err
	}
	if err := safefs.Create(folder, manifestNew, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return folder.Rename(manifestNew, ManifestName)
}

// Comparison is how the workspace's agents folder stands against what the
// manifest says saasy installed there, for `charter status` and `saasy
// architect`'s start. Differs lists each installed definition that is
// missing, not a plain file of one name, or not what its fields and body
// render to with the current safety part, the manifest itself where it is a
// link, not a plain file, or does not parse, and the folder where it is not
// a plain folder. Unreadable lists what this process was not allowed to
// open, which it cannot compare. Refused is the refusal the last install
// recorded. Unlisted are the files in the folder the manifest does not list:
// saasy did not write them.
type Comparison struct {
	Differs, Unreadable []string
	Refused             string
	Unlisted            []string
}

// Compare compares the workspace's agents folder with its manifest, each
// listed definition rendered again from the manifest's fields and body with
// safety and compared byte for byte with the installed file. The studio is
// not read: what it holds now and has not been installed differs from
// nothing. A folder that is not there holds nothing saasy installed.
func Compare(workspace string, safety []byte) (Comparison, error) {
	var c Comparison
	dst := filepath.Join(workspace, config.WorkspaceAgentsDir)
	root, err := os.OpenRoot(workspace)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	defer root.Close()
	folder, err := safefs.OpenDir(root, config.WorkspaceAgentsDir, false)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return c, nil
	case errors.Is(err, fs.ErrPermission):
		c.Unreadable = append(c.Unreadable, dst)
		return c, nil
	case err != nil:
		c.Differs = append(c.Differs, dst)
		return c, nil
	}
	defer folder.Close()
	m, err := readManifest(folder)
	switch {
	case errors.Is(err, fs.ErrPermission):
		c.Unreadable = append(c.Unreadable, filepath.Join(dst, ManifestName))
		return c, nil
	case err != nil:
		c.Differs = append(c.Differs, filepath.Join(dst, ManifestName))
		return c, nil
	}
	c.Refused = m.Refused
	listed := map[string]bool{ManifestName: true, manifestNew: true}
	for _, d := range m.Subagents {
		name := d.Name + Suffix
		listed[name] = true
		want, err := Render(d, safety)
		if err != nil {
			return c, err
		}
		got, err := safefs.ReadIn(folder, name, int64(len(want)))
		switch {
		case errors.Is(err, fs.ErrPermission):
			c.Unreadable = append(c.Unreadable, filepath.Join(dst, name))
		case err != nil || !bytes.Equal(got, want):
			c.Differs = append(c.Differs, filepath.Join(dst, name))
		}
	}
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return c, fmt.Errorf("reading %s: %w", dst, err)
	}
	for _, e := range entries {
		if !listed[e.Name()] {
			c.Unlisted = append(c.Unlisted, filepath.Join(dst, e.Name()))
		}
	}
	return c, nil
}
