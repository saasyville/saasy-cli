package templates

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// ScaffoldResult reports what Scaffold did.
type ScaffoldResult struct {
	Written []string `json:"written"`
	Kept    []string `json:"kept"`
}

// Scaffold renders the files a Builder's repo carries into dir: everything
// under repo/ in the template tree, into the one folder that is saasy's
// there. Nothing outside that folder is created or changed: the repo's root
// AGENTS.md and CLAUDE.md, its .gitignore, and the rest are its owners'.
// Existing files are kept unless force. These files are the binary's: no
// project overrides them (Overridable).
func Scaffold(dir string, data Data, force bool) (*ScaffoldResult, error) {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	// Everything is written through the folder opened as a root: the checkout
	// is a repo a Builder commits to, and a link it left at .saasy or inside
	// it must not carry a write to the root AGENTS.md or anywhere else
	// outside.
	checkout, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer checkout.Close()
	root, err := safefs.OpenDir(checkout, RepoDir, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; saasy keeps its files in a plain folder of that name", filepath.Join(dir, RepoDir), err)
	}
	defer root.Close()
	names, err := Names()
	if err != nil {
		return nil, err
	}
	res := &ScaffoldResult{}
	for _, name := range names {
		inside, ok := strings.CutPrefix(name, repoTree)
		if !ok {
			continue
		}
		inside = strings.TrimSuffix(inside, Suffix)
		rel := path.Join(RepoDir, inside)
		local := filepath.FromSlash(inside)
		if _, err := root.Lstat(local); err == nil && !force {
			res.Kept = append(res.Kept, rel)
			continue
		}
		content, err := Render(Set{}, name, data)
		if err != nil {
			return nil, err
		}
		if err := root.MkdirAll(filepath.Dir(local), 0o755); err != nil {
			return nil, fmt.Errorf("%s: %w; a link that leads out of %s is refused", rel, err, RepoDir)
		}
		// Whatever is at the name is taken away and a new file made: a link
		// of either kind there is replaced, never written through.
		if err := root.Remove(local); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		if err := safefs.Create(root, local, content, 0o644); err != nil {
			return nil, fmt.Errorf("%s: %w; a link that leads out of %s is refused", rel, err, RepoDir)
		}
		res.Written = append(res.Written, rel)
	}
	return res, nil
}
