package studioindex

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The studio's last synced commit, what every check that holds the studio to
// what is synced compares with: the sync's, and a ticket's track at its
// filing and its claim. Unlike the builders, these read the studio through
// git, and run only git commands that write nothing.

// Synced is the last synced commit, At, "" where there is none: origin's
// last, as the studio keeps it from its last fetch or push, or the studio's
// own last commit where it has no remote. A decision or a track committed
// here whose push was lost to another machine's is not synced, and may still
// be renamed. Where names it in a message, and Origin says it is origin's.
type Synced struct {
	At, Where string
	Origin    bool
}

// LastSynced finds the last synced commit of repo, the studio's held
// repository, which every check that compares with it is handed.
func LastSynced(ctx context.Context, repo vcs.Repo) (Synced, error) {
	s := Synced{Where: "the studio's last commit"}
	var err error
	if repo.HasRemote(ctx) {
		s.Where, s.Origin = "origin's last commit", true
		s.At, err = repo.OriginCommit(ctx)
	} else {
		s.At, err = repo.Head(ctx)
	}
	if err != nil {
		return Synced{}, fmt.Errorf("could not find %s, which holds what is synced: %w", s.Where, err)
	}
	return s, nil
}

// MaxSynced bounds a file of the last synced commit that is read, as a check
// bounds a file of the studio's.
const MaxSynced = 1 << 20

// Change is what a sync's commit may change of the last synced commit, for
// the size, name and skill checks (Limits). Paths are each path from the studio's
// top that the commits made here since it, or the work tree, change: an
// untracked file git does not ignore among them, and one removed, which is no
// longer on disk. Held is what the last synced commit holds in each folder on
// the way to each of them and to the board, by path, mapped to its entry's
// git object ID, and Folders the paths of it that are folders. With no last
// synced commit, every file is listed and nothing is held.
type Change struct {
	Paths   []string
	Held    map[string]string
	Folders map[string]bool
	// A link and a plain file holding its target have the same object ID.
	// Replacing one with the other changes what a skill loader reads.
	links map[string]bool
}

// ChangeSince lists the paths a sync's commit may change of the last synced
// commit s, through git: those that HEAD's tree holds otherwise than s's,
// where HEAD is not s, and those git status names. Those HEAD changes are
// found by reading both commits' whole trees (vcs.Repo.ChangedEntries, by
// TreeAt), HEAD's alone where there is no last synced commit: each tree held
// to its ID and refused past 1 MiB or nested more than 16 folders deep, and a
// commit refused past 65,536 files, any of which stops the sync. What s holds
// on the way to each path is read from the trees on its path alone
// (vcs.Repo.FolderAt), each folder once, each held to its ID and refused past
// vcs.MaxFolderEntries entries, as the decisions' IDs are.
func ChangeSince(ctx context.Context, repo vcs.Repo, s Synced) (Change, error) {
	c := Change{Held: map[string]string{}, Folders: map[string]bool{}, links: map[string]bool{}}
	paths := map[string]bool{}
	head, err := repo.Head(ctx)
	if err != nil {
		return c, fmt.Errorf("could not find the studio's own last commit: %w", err)
	}
	if head != "" && head != s.At {
		changed, err := repo.ChangedEntries(ctx, s.At, head)
		if err != nil {
			return c, fmt.Errorf("could not list what the studio's own commits change of %s (%s): %w", s.Where, s.At, err)
		}
		for _, e := range changed {
			if e.Status != "D" {
				paths[e.Path] = true
			}
		}
	}
	uncommitted, err := repo.Uncommitted(ctx)
	if err != nil {
		return c, fmt.Errorf("could not list what the studio changes uncommitted: %w", err)
	}
	for _, p := range uncommitted {
		// A folder git does not enter, such as one holding a repository of
		// its own, is named with a slash after it.
		if p = strings.TrimSuffix(p, "/"); p != "" {
			paths[p] = true
		}
	}
	c.Paths = slices.Sorted(maps.Keys(paths))
	if s.At == "" {
		return c, nil
	}
	// The board too, which the sync writes whether or not anything on its
	// way changed, and holds to what the last synced commit holds of it.
	listed := map[string]bool{}
	for _, p := range append(slices.Clone(c.Paths), boardFile) {
		folder, parts := "", strings.Split(p, "/")
		for i, part := range parts {
			if !listed[folder] {
				entries, err := repo.FolderAt(ctx, s.At, folder)
				if err != nil {
					return c, fmt.Errorf("could not read the files %s (%s) holds: %w", s.Where, s.At, err)
				}
				listed[folder] = true
				for _, e := range entries {
					c.Held[e.Path] = e.Object
					if e.Type == "tree" {
						c.Folders[e.Path] = true
					}
					if e.Mode == "120000" {
						c.links[e.Path] = true
					}
				}
			}
			next := path.Join(folder, part)
			if i == len(parts)-1 || !c.Folders[next] {
				break
			}
			folder = next
		}
	}
	return c, nil
}

// TrackFolders are the names of the folders in the tracks' folder of the last
// synced commit s, read from the trees on that folder's path alone, the
// commit's top tree and the tracks' folder's (vcs.Repo.FolderAt), each held
// to its ID and refused past vcs.MaxFolderEntries entries, so that nothing
// elsewhere in the studio bears on them. held is false where s is no commit,
// or holds no tracks' folder.
func TrackFolders(ctx context.Context, repo vcs.Repo, s Synced) (ids []string, held bool, err error) {
	if s.At == "" {
		return nil, false, nil
	}
	entries, err := repo.FolderAt(ctx, s.At, config.StudioTracksDir)
	if err != nil || entries == nil {
		return nil, false, err
	}
	for _, e := range entries {
		if e.Type == "tree" {
			ids = append(ids, path.Base(e.Path))
		}
	}
	return ids, true, nil
}
