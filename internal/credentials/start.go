package credentials

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// Place is a folder a session or a Builder's run is opened to, by what it
// is: a grant, one of the Architect's session folders, a Builder's path,
// each judged by where it leads. Own marks one of saasy's own folders of the
// session that charter.SessionFolders refuses, a link that leads under the
// config root to another place or to a folder that holds the root: its own
// name is judged as it is, the link not followed (spot), so that the launch
// refuses it with SessionFolders' own words.
type Place struct {
	What string
	Path string
	Own  bool
}

// synced are the places under the home folder a sync client keeps, by their
// path from it; every folder whose name begins with OneDrive is one too
// (syncedUnder).
var synced = []string{"Desktop", "Documents", "Library/Mobile Documents", "Library/CloudStorage", "Dropbox", "Google Drive", "Box"}

// CheckStart is the start's refusals, made at every start of serve, run,
// architect, login, and credentials, whether or not the folder is there yet,
// so that no grant can be made over it in advance: the folder and what it
// holds held to its rules (Check); each place that is the folder, holds it,
// or lies inside it, judged by identity (relation); the folder at or under a
// place a sync client keeps; on macOS, once the folder is there, the folder
// not excluded from Time Machine; and last, one of its key's two files there
// without the other (HalfKeyError). Each refusal names the folder and the
// path at fault, and a path that cannot be looked at is refused as well,
// since where it leads cannot then be told.
func (f Folder) CheckStart(ctx context.Context, home string, places []Place) error {
	there, err := f.Check()
	if err != nil {
		return err
	}
	unknown := func(err error) error {
		return writtenErr{fmt.Errorf("whether the credentials folder %s may be where it is cannot be told, since %w. Nothing was started", f.Dir, err)}
	}
	folder, err := locate(f.Dir, false)
	if err != nil {
		return unknown(err)
	}
	for _, place := range places {
		at, err := locate(place.Path, place.Own)
		if err != nil {
			return unknown(fmt.Errorf("%s %s: %w", place.What, place.Path, err))
		}
		if why := relation(at, folder); why != "" {
			return fmt.Errorf("the credentials folder %s is closed to every session and every run, and %s %s %s: name another folder in credentials_dir, or take the path out. Nothing was started", written(f.Dir), place.What, written(place.Path), why)
		}
	}
	place, err := syncedUnder(home, folder)
	if err != nil {
		return unknown(err)
	}
	if place != "" {
		return fmt.Errorf("the credentials folder %s lies at or under %s, a place a sync client keeps, which would copy every secret in it off the machine: name a folder elsewhere in credentials_dir. Nothing was started", written(f.Dir), written(place))
	}
	if !there {
		return nil
	}
	if darwin {
		if err := f.excluded(ctx); err != nil {
			return err
		}
	}
	// Last, so that encrypt and decrypt, which finish a folder that holds
	// key.pub alone, know every other refusal was passed (HalfKeyError).
	if _, err := f.Steady().sealed(); err != nil {
		return writtenErr{err}
	}
	return nil
}

// excluded refuses the folder, there, when Time Machine does not exclude it.
func (f Folder) excluded(ctx context.Context) error {
	excluded, err := TimeMachine.Excluded(ctx, f.Dir)
	if err != nil {
		return fmt.Errorf("whether Time Machine excludes the credentials folder %s could not be asked (`tmutil isexcluded`): %s. Nothing was started", written(f.Dir), written(err.Error()))
	}
	if !excluded {
		return fmt.Errorf("the credentials folder %s is not excluded from Time Machine, which would keep a copy of every secret in it: run `tmutil addexclusion %s`. Nothing was started", written(f.Dir), shellWord(f.Dir))
	}
	return nil
}

// spot is a path by identity, nearest first: the path and each folder above
// it, each the deepest of it that exists (info, by where it leads) and the
// names below that, which do not (rest, folded to lower case where that
// folder's volume does not mind the case of a name, policy.Caseless). Two
// paths of one spot are one folder however they are spelled: through a link,
// in other letters on a disk that does not mind the case of a name, or, not
// made yet, by where they would land.
type spot []node

type node struct {
	info fs.FileInfo
	rest string
}

// locate is path's spot. With own, the path's own name is looked at as it is,
// a link there taken as the link and not followed, and the folders above it
// by where they lead. A name that is not there is taken by its name; one that
// cannot be looked at is an error, since where it leads cannot be told.
func locate(path string, own bool) (spot, error) {
	path = filepath.Clean(path)
	var missing []string
	var info fs.FileInfo
	for {
		var err error
		if own && len(missing) == 0 {
			info, err = os.Lstat(path)
		} else {
			info, err = os.Stat(path)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) || path == filepath.Dir(path) {
			return nil, fmt.Errorf("%s cannot be looked at (%w)", path, err)
		}
		missing = append([]string{filepath.Base(path)}, missing...)
		path = filepath.Dir(path)
	}
	if len(missing) > 0 {
		fold, err := policy.Caseless(path)
		if err != nil {
			return nil, fmt.Errorf("whether the volume of %s minds the case of a name cannot be told (%w)", path, err)
		}
		if fold {
			for i := range missing {
				missing[i] = strings.ToLower(missing[i])
			}
		}
	}
	var s spot
	for n := len(missing); n >= 0; n-- {
		s = append(s, node{info, strings.Join(missing[:n], "/")})
	}
	if path == filepath.Dir(path) {
		return s, nil
	}
	// The folders above by where they lead: from the path's own folder where
	// its own name is taken as it is, else from where the path leads.
	from := path
	if own && len(missing) == 0 {
		from = filepath.Dir(path)
	}
	real, err := filepath.EvalSymlinks(from)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be followed (%w)", from, err)
	}
	up := real
	if from == path {
		up = filepath.Dir(real)
	}
	for {
		info, err := os.Stat(up)
		if err != nil {
			return nil, fmt.Errorf("%s cannot be looked at (%w)", up, err)
		}
		if s = append(s, node{info, ""}); up == filepath.Dir(up) {
			return s, nil
		}
		up = filepath.Dir(up)
	}
}

// relation says how the place stands to the folder: "is that folder",
// "holds it", "lies inside it", or "" for apart.
func relation(place, folder spot) string {
	same := func(i, j int) bool {
		return place[i].info != nil && folder[j].info != nil && os.SameFile(place[i].info, folder[j].info) && place[i].rest == folder[j].rest
	}
	if same(0, 0) {
		return "is that folder"
	}
	for j := 1; j < len(folder); j++ {
		if same(0, j) {
			return "holds it"
		}
	}
	for i := 1; i < len(place); i++ {
		if same(i, 0) {
			return "lies inside it"
		}
	}
	return ""
}

// syncedUnder is the place a sync client keeps that the folder is at or
// under, "" for none: each synced place under the home folder, and each
// folder of the home whose name begins with OneDrive, as written and by
// where it leads, judged by identity (relation). A home folder that cannot
// be listed, or a place that cannot be looked at, is an error.
func syncedUnder(home string, folder spot) (string, error) {
	places := []string{}
	for _, place := range synced {
		places = append(places, filepath.Join(home, place))
	}
	entries, err := os.ReadDir(home)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the home folder %s cannot be listed for its OneDrive folders (%w)", home, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(strings.ToLower(e.Name()), "onedrive") {
			places = append(places, filepath.Join(home, e.Name()))
		}
	}
	for _, place := range places {
		at, err := locate(place, false)
		if err != nil {
			return "", err
		}
		if why := relation(at, folder); why == "is that folder" || why == "holds it" {
			return place, nil
		}
	}
	// A OneDrive folder not made yet, by its name in the home folder.
	h, err := locate(home, false)
	if err != nil {
		return "", err
	}
	prefix := h[0].rest
	if prefix != "" {
		prefix += "/"
	}
	rel, under := strings.CutPrefix(folder[0].rest, prefix)
	if first, _, _ := strings.Cut(rel, "/"); under && strings.HasPrefix(strings.ToLower(first), "onedrive") && folder[0].info != nil && h[0].info != nil && os.SameFile(folder[0].info, h[0].info) {
		return filepath.Join(home, first), nil
	}
	return "", nil
}

// TimeMachine is how saasy asks macOS's backup about the folder and excludes
// it; a test replaces it.
var TimeMachine timeMachine = tmutil{}

type timeMachine interface {
	Excluded(ctx context.Context, dir string) (bool, error)
	Exclude(dir string) error
}

// tmutil is Time Machine through its own tool, which answers isexcluded with
// [Excluded] or [Included] before the path.
type tmutil struct{}

// tmutilTimeout bounds one question to tmutil.
const tmutilTimeout = 30 * time.Second

func (tmutil) Excluded(ctx context.Context, dir string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, tmutilTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmutil", "isexcluded", dir).Output()
	if err != nil {
		return false, err
	}
	switch said := strings.TrimSpace(string(out)); {
	case strings.HasPrefix(said, "[Excluded]"):
		return true, nil
	case strings.HasPrefix(said, "[Included]"):
		return false, nil
	}
	return false, fmt.Errorf("tmutil answered neither [Excluded] nor [Included]")
}

func (tmutil) Exclude(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), tmutilTimeout)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "tmutil", "addexclusion", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, written(strings.TrimSpace(string(out))))
	}
	return nil
}
