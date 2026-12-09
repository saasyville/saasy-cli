package studio

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RemoteSuffix marks the copy of origin's version that a sync keeps beside a
// file both sides changed.
const RemoteSuffix = ".remote"

// Status is what is pending in a studio: what a sync would commit, push, or
// pull, and what an earlier sync left to be settled by hand.
type Status struct {
	Studio string `json:"studio"`
	// HasRemote is false for a studio with no origin: nothing to push to and
	// nothing to be behind.
	HasRemote bool `json:"has_remote"`
	// FetchWarning is set when origin could not be reached; Behind is then as
	// of the last fetch that worked.
	FetchWarning string `json:"fetch_warning,omitempty"`
	// Uncommitted are the files that differ from the last commit, and
	// OldestChange when the one changed longest ago was changed. A deleted
	// file has no time to give.
	Uncommitted  []string   `json:"uncommitted"`
	OldestChange *time.Time `json:"oldest_change,omitempty"`
	// Unpushed are the subjects of the commits origin does not have, newest
	// first; Behind is how many commits origin has that are not here.
	Unpushed []string `json:"unpushed"`
	Behind   int      `json:"behind"`
	// RemoteFiles are the <file>.remote copies an earlier sync kept.
	RemoteFiles []string `json:"remote_files"`
	// Clean is true when none of the above holds anything.
	Clean bool `json:"clean"`
}

// ReadStatus reports what is pending in the studio at repo.Dir. It never
// commits, never changes the work tree or the index, and never pushes; it
// fetches, which moves only origin's refs. A fetch that fails is a warning,
// and the rest is reported from the local copy.
func ReadStatus(ctx context.Context, repo vcs.Repo) (Status, error) {
	st := Status{Studio: repo.Dir, Uncommitted: []string{}, Unpushed: []string{}, RemoteFiles: []string{}}
	st.HasRemote = repo.HasRemote(ctx)
	if st.HasRemote {
		if err := repo.Fetch(ctx); err != nil {
			st.FetchWarning = "origin could not be fetched, so what it holds is as of the last fetch: " + err.Error()
		}
	}
	var err error
	if st.Uncommitted, err = repo.Uncommitted(ctx); err != nil {
		return st, err
	}
	for _, rel := range st.Uncommitted {
		info, err := os.Lstat(filepath.Join(repo.Dir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if at := info.ModTime().UTC(); st.OldestChange == nil || at.Before(*st.OldestChange) {
			st.OldestChange = &at
		}
	}
	if st.Unpushed, err = repo.UnpushedLog(ctx); err != nil {
		return st, err
	}
	if st.Behind, err = repo.Behind(ctx); err != nil {
		return st, err
	}
	if st.RemoteFiles, err = remoteFiles(repo.Dir); err != nil {
		return st, err
	}
	st.Clean = len(st.Uncommitted) == 0 && len(st.Unpushed) == 0 && st.Behind == 0 && len(st.RemoteFiles) == 0
	return st, nil
}

// remoteFiles lists the *.remote files in the studio, by their path from its
// top folder. Git's own folder is not looked into, and no link is followed.
func remoteFiles(dir string) ([]string, error) {
	found := []string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), RemoteSuffix) {
			if rel, err := filepath.Rel(dir, path); err == nil {
				found = append(found, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(found)
	return found, err
}

// age renders how long ago at was, in the largest unit that fits.
func age(now, at time.Time) string {
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute")
	case d < 48*time.Hour:
		return plural(int(d/time.Hour), "hour")
	}
	return plural(int(d/(24*time.Hour)), "day")
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}
