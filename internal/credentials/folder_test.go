package credentials

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// fakeTM stands in for Time Machine: the folders excluded, by path.
type fakeTM struct{ excluded map[string]bool }

func (f *fakeTM) Excluded(_ context.Context, dir string) (bool, error) { return f.excluded[dir], nil }
func (f *fakeTM) Exclude(dir string) error                             { f.excluded[dir] = true; return nil }

// testFolder is a credentials folder, not made yet, in a folder of the
// test's own by its real path, on a machine whose Time Machine is a fake.
func testFolder(t *testing.T) (Folder, *fakeTM) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tm := &fakeTM{excluded: map[string]bool{}}
	was, wasDarwin := TimeMachine, darwin
	TimeMachine = tm
	t.Cleanup(func() { TimeMachine, darwin = was, wasDarwin })
	return Folder{Dir: filepath.Join(base, "credentials")}, tm
}

func wantErr(t *testing.T, err error, says ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error saying %q, got none", says)
	}
	for _, s := range says {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the error does not say %q: %v", s, err)
		}
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

// The credentials folder made 0700 only when something is stored in it, its
// files 0600, and on macOS excluded from Time Machine, said; a wider mode,
// another owner, and a link at the folder or in it each refused, naming it,
// and never mended. The floor's and a Builder's side are the policy package's
// test of this name, the default folder's the charter's.
func TestTheCredentialsFolderIsClosedToEverySession(t *testing.T) {
	f, tm := testFolder(t)
	darwin = true
	if there, err := f.Check(); there || err != nil {
		t.Fatalf("a folder not made: %v, %v", there, err)
	}
	if _, found, err := f.Secret("GH_TOKEN"); found || err != nil {
		t.Fatalf("a secret of a folder not made: %v, %v", found, err)
	}
	if _, err := os.Lstat(f.Dir); !os.IsNotExist(err) {
		t.Fatalf("reading made the folder: %v", err)
	}
	var said []string
	// Under a narrow umask, every mode exact all the same.
	defer syscall.Umask(syscall.Umask(0o277))
	if err := f.Make(func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	if mode(t, f.Dir) != os.ModeDir|0o700 || !tm.excluded[f.Dir] || len(said) != 1 || !strings.Contains(said[0], "tmutil addexclusion "+f.Dir) {
		t.Errorf("the folder made: %v, excluded %v, said %q", mode(t, f.Dir), tm.excluded, said)
	}
	// The folders above it that are missing made 0700 too, one that is there
	// left as it was.
	base := filepath.Dir(f.Dir)
	if err := os.Chmod(base, 0o750); err != nil {
		t.Fatal(err)
	}
	deep := Folder{Dir: filepath.Join(base, "a", "b", "credentials")}
	if err := deep.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(base, "a"), filepath.Dir(deep.Dir), deep.Dir} {
		if mode(t, dir) != os.ModeDir|0o700 {
			t.Errorf("%s made %v", dir, mode(t, dir))
		}
	}
	if mode(t, base) != os.ModeDir|0o750 {
		t.Errorf("the folder that was there changed: %v", mode(t, base))
	}
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	// The folder's lock, made 0600 at its first share, and a secret in
	// secrets/, which a person writes there.
	_, release, err := f.Share(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if mode(t, filepath.Join(f.Dir, folderLock)) != 0o600 {
		t.Errorf("the folder's lock is %v", mode(t, filepath.Join(f.Dir, folderLock)))
	}
	syscall.Umask(0o077)
	secrets, secret := filepath.Join(f.Dir, "secrets"), filepath.Join(f.Dir, "secrets", "GH_TOKEN")
	if err := os.Mkdir(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("github-token-in-the-folder-0123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A folder in it held itself: another owner.
	was := owner
	owner = func(path string, st *syscall.Stat_t) uint32 {
		if path == secrets {
			return st.Uid + 1
		}
		return st.Uid
	}
	_, err = f.Check()
	wantErr(t, err, secrets, "is owned by user")
	if _, _, err := f.Secret("GH_TOKEN"); err == nil {
		t.Error("a secret was read through a folder of another owner")
	}
	owner = was
	// Finder's file named as Finder's; a parent other users can write
	// refused, a sticky one not.
	if err := os.WriteFile(filepath.Join(f.Dir, ".DS_Store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.Dir, ".DS_Store"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.Check()
	wantErr(t, err, "is Finder's own file", "wider than 0600")
	if err := os.Remove(filepath.Join(f.Dir, ".DS_Store")); err != nil {
		t.Fatal(err)
	}
	for perm, says := range map[os.FileMode]string{0o777: "which other users can write", os.ModeSticky | 0o777: ""} {
		if err := os.Chmod(filepath.Dir(f.Dir), perm); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Check(); (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("a parent of mode %v: %v", perm, err)
		}
	}
	if err := os.Chmod(filepath.Dir(f.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if there, err := f.Check(); !there || err != nil {
		t.Fatalf("the folder as saasy made it: %v", err)
	}

	// Each refused, naming it, and left as it was.
	for name, c := range map[string]struct {
		change, undo func() error
		path         string
		says         string
	}{
		"a folder of a wider mode":       {func() error { return os.Chmod(f.Dir, 0o750) }, func() error { return os.Chmod(f.Dir, 0o700) }, f.Dir, "wider than 0700"},
		"a file of a wider mode":         {func() error { return os.Chmod(secret, 0o644) }, func() error { return os.Chmod(secret, 0o600) }, secret, "wider than 0600"},
		"a folder in it of a wider mode": {func() error { return os.Chmod(secrets, 0o755) }, func() error { return os.Chmod(secrets, 0o700) }, secrets, "wider than 0700"},
		"a link in it":                   {func() error { return os.Symlink(secret, filepath.Join(f.Dir, "elsewhere")) }, func() error { return os.Remove(filepath.Join(f.Dir, "elsewhere")) }, filepath.Join(f.Dir, "elsewhere"), "is a link"},
		"another owner":                  {func() error { uid = func() int { return os.Getuid() + 1 }; return nil }, func() error { uid = os.Getuid; return nil }, f.Dir, "is owned by user"},
	} {
		if err := c.change(); err != nil {
			t.Fatal(err)
		}
		before := mode(t, c.path)
		_, err := f.Check()
		if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), c.path) {
			t.Errorf("%s: %v", name, err)
		}
		if _, _, rerr := f.Secret("GH_TOKEN"); rerr == nil && name != "a link in it" {
			t.Errorf("%s: the secret was read through it", name)
		}
		if mode(t, c.path) != before {
			t.Errorf("%s: saasy mended it", name)
		}
		if err := c.undo(); err != nil {
			t.Fatal(err)
		}
	}
	// A link at the folder itself, and at the secret, relative and inside the
	// folder: refused, and never followed.
	link := filepath.Join(filepath.Dir(f.Dir), "linked")
	if err := os.Symlink(f.Dir, link); err != nil {
		t.Fatal(err)
	}
	_, err = Folder{Dir: link}.Check()
	wantErr(t, err, link, "is a link")
	if _, _, err := (Folder{Dir: link}).Secret("GH_TOKEN"); err == nil {
		t.Error("a secret was read through a link at the folder")
	}
	if err := os.Rename(secret, secret+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("GH_TOKEN.real", secret); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Secret("GH_TOKEN"); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("a secret that is a link: %v", err)
	}
}

// A share of the folder's lock waits while a turn holds it alone, looking
// again every 100 ms, and is refused once 30 seconds have passed, naming what
// holds it; a turn that lets go within them lets the share through. The
// clock is the test's, moved on by each pause.
func TestAShareWaitsThirtySecondsForATurnLookingEveryTenthOfASecond(t *testing.T) {
	f, _ := testFolder(t)
	if err := f.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	now := start
	var pauses []time.Duration
	var paused func()
	wasNow, wasAfter := lockNow, lockAfter
	t.Cleanup(func() { lockNow, lockAfter = wasNow, wasAfter })
	lockNow = func() time.Time { return now }
	lockAfter = func(d time.Duration) <-chan time.Time {
		pauses = append(pauses, d)
		now = now.Add(d)
		if paused != nil {
			paused()
		}
		ch := make(chan time.Time, 1)
		ch <- now
		return ch
	}
	every := func(row string) {
		t.Helper()
		for _, d := range pauses {
			if d != 100*time.Millisecond {
				t.Errorf("%s: a pause of %v between looks; want 100ms", row, d)
				return
			}
		}
	}

	_, release, err := f.Alone()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.Share(t.Context())
	wantErr(t, err, "another saasy holds the credentials folder "+f.Dir+" alone (`saasy credentials encrypt` or `decrypt`)", "held it past 30s")
	if waited := now.Sub(start); waited < 30*time.Second || waited > 30*time.Second+100*time.Millisecond {
		t.Errorf("the share was refused after %v; want it refused once 30s had passed", waited)
	}
	every("held past the wait")
	release()

	// Let go at the fifth look: the share is taken then.
	_, release, err = f.Alone()
	if err != nil {
		t.Fatal(err)
	}
	pauses, now = nil, start
	paused = func() {
		if len(pauses) == 5 {
			release()
		}
	}
	held, let, err := f.Share(t.Context())
	if err != nil || held.holding != shared || len(pauses) != 5 {
		t.Fatalf("a turn that let go after %d pauses: %v, holding %v", len(pauses), err, held.holding)
	}
	every("let go within the wait")
	let()
}

// A grant, a session folder, and a Builder's path each at, above, and inside
// the folder, whether or not it is there and as written or through a link;
// the folder under each synced place; on macOS, a folder that is there and
// not excluded from Time Machine, the refusal naming the command. The places
// each start gathers are the charter package's test of this name; the five
// commands, cmd's.
func TestACredentialsFolderSessionsCouldReachIsRefused(t *testing.T) {
	f, tm := testFolder(t)
	base := filepath.Dir(f.Dir)
	home := filepath.Join(base, "home")
	for _, made := range []bool{false, true} {
		for _, what := range []string{"project town's architect_grants entry", "the Architect's session folder of project town, its studio,", "Builder api of project town's preset read path"} {
			for rel, path := range map[string]string{"is that folder": f.Dir, "holds it": base, "lies inside it": filepath.Join(f.Dir, "secrets", "GH_TOKEN")} {
				err := f.CheckStart(t.Context(), home, []Place{{What: "something else", Path: filepath.Join(base, "other")}, {What: what, Path: path, Own: strings.Contains(what, "studio")}})
				wantErr(t, err, f.Dir, what+" "+path+" "+rel, "Nothing was started")
			}
		}
		if err := f.CheckStart(t.Context(), home, []Place{{What: "a grant", Path: filepath.Join(base, "other")}}); err != nil {
			t.Errorf("a place apart from the folder: %v", err)
		}
		if !made {
			if err := f.Make(func(string) {}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// By where a path leads: a link to the folder's parent holds it, and a
	// folder not made yet is judged by the folders above it.
	link := filepath.Join(t.TempDir(), "via")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.CheckStart(t.Context(), home, []Place{{What: "a grant", Path: link}}), "a grant "+link+" holds it")
	notMade := Folder{Dir: filepath.Join(link, "later", "credentials")}
	wantErr(t, notMade.CheckStart(t.Context(), home, []Place{{What: "a grant", Path: filepath.Join(base, "later")}}), "holds it")
	// One of saasy's own folders is judged by where it leads, as
	// SessionFolders hands it on; a link at it that SessionFolders refuses
	// (Own) at its place, the folders above it resolved.
	wantErr(t, f.CheckStart(t.Context(), home, []Place{{What: "the studio", Path: link}}), "the studio "+link+" holds it")
	if err := f.CheckStart(t.Context(), home, []Place{{What: "the studio", Path: link, Own: true}}); err != nil {
		t.Errorf("a link at one of saasy's own folders that SessionFolders refuses: %v", err)
	}
	wantErr(t, f.CheckStart(t.Context(), home, []Place{{What: "the studio", Path: filepath.Join(link, filepath.Base(f.Dir), "x"), Own: true}}), "lies inside it")
	// Not made yet, two names in other letters: one folder on a volume that
	// does not mind case, two on one that does (policy.Caseless).
	was := policy.Caseless
	defer func() { policy.Caseless = was }()
	for caseless, says := range map[bool]string{true: "holds it", false: ""} {
		policy.Caseless = func(string) (bool, error) { return caseless, nil }
		err := (Folder{Dir: filepath.Join(base, "later", "credentials")}).CheckStart(t.Context(), home, []Place{{What: "a grant", Path: filepath.Join(base, "LATER")}})
		if (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("a volume that minds case %v: %v", !caseless, err)
		}
	}
	policy.Caseless = was
	if dir := filepath.Join(base, "case"); runtime.GOOS == "darwin" {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		a, _ := os.Stat(dir)
		b, err := os.Stat(filepath.Join(base, "CASE"))
		if got, perr := policy.Caseless(dir); perr != nil || got != (err == nil && os.SameFile(a, b)) {
			t.Errorf("pathconf says caseless %v (%v) where the other letters reach the folder: %v", got, perr, err == nil)
		}
	}

	for _, under := range []string{"Desktop", "Documents", "Library/Mobile Documents/com~apple~CloudDocs", "Library/CloudStorage/GoogleDrive-a", "Dropbox", "Google Drive", "OneDrive - Town", "OneDrive", "Box", "desktop"} {
		folder := Folder{Dir: filepath.Join(home, under, "credentials")}
		wantErr(t, folder.CheckStart(t.Context(), home, nil), folder.Dir, "a sync client keeps")
	}
	if err := (Folder{Dir: filepath.Join(home, "Boxes", "credentials")}).CheckStart(t.Context(), home, nil); err != nil {
		t.Errorf("a folder under no synced place: %v", err)
	}
	// A sync client's folder that is a link to a drive: a folder named by
	// the drive's own path is under it all the same.
	drive := filepath.Join(base, "drive")
	for _, dir := range []string{home, drive} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(drive, filepath.Join(home, "Dropbox")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, (Folder{Dir: filepath.Join(drive, "credentials")}).CheckStart(t.Context(), home, nil), filepath.Join(home, "Dropbox"), "a sync client keeps")

	// What cannot be looked at is refused, naming it, and not taken as not
	// there: a home folder that cannot be listed, a place in a folder that
	// cannot be searched, and the folder there, its refusal written out.
	locked := filepath.Join(base, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	for perm, c := range map[os.FileMode]struct {
		home  string
		place []Place
		says  string
	}{
		0o300: {locked, nil, "the home folder " + locked + " cannot be listed"},
		0o000: {home, []Place{{What: "a grant", Path: filepath.Join(locked, "x")}}, "a grant " + filepath.Join(locked, "x") + ": " + filepath.Join(locked, "x") + " cannot be looked at"},
	} {
		if err := os.Chmod(locked, perm); err != nil {
			t.Fatal(err)
		}
		wantErr(t, f.CheckStart(t.Context(), c.home, c.place), f.Dir, c.says, "Nothing was started")
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	_, err := (Folder{Dir: filepath.Join(locked, "x\x1b[2J", "credentials")}).Check()
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("a folder that cannot be looked at: %q", err)
	}

	// Time Machine, on macOS alone, once the folder is there.
	darwin = true
	delete(tm.excluded, f.Dir)
	wantErr(t, f.CheckStart(t.Context(), home, nil), "not excluded from Time Machine", "`tmutil addexclusion "+f.Dir+"`")
	// A writer that finds the folder there checks it too, before it goes on.
	wantErr(t, f.Make(func(string) {}), "not excluded from Time Machine")
	// The command's path shell-quoted where a shell would split it.
	spaced := Folder{Dir: filepath.Join(base, "a folder")}
	if err := spaced.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	delete(tm.excluded, spaced.Dir)
	wantErr(t, spaced.CheckStart(t.Context(), home, nil), "`tmutil addexclusion '"+spaced.Dir+"'`")
	darwin = false
	if err := f.CheckStart(t.Context(), home, nil); err != nil {
		t.Errorf("Linux has no Time Machine check: %v", err)
	}
	darwin = true
	if err := (Folder{Dir: filepath.Join(base, "fresh")}).CheckStart(t.Context(), home, nil); err != nil {
		t.Errorf("a folder not made is not asked of Time Machine: %v", err)
	}
	if err := tm.Exclude(f.Dir); err != nil {
		t.Fatal(err)
	}
	if err := f.CheckStart(t.Context(), home, nil); err != nil {
		t.Errorf("an excluded folder: %v", err)
	}
}

// The real twin of Time Machine's seam, on macOS: tmutil's answer read for
// the home folder, and a folder of the test's own under it, removed when the
// test ends, excluded once `tmutil addexclusion` has run. The machine's temp
// folders are excluded by the system already (seen 2026-10-23), so the
// folder is not made there. The test skips in a Builder's session because
// it cannot ask Time Machine about the home folder.
func TestACredentialsFolderSessionsCouldReachIsRefusedByTheRealTimeMachine(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Time Machine is macOS's")
	}
	home, _ := os.UserHomeDir()
	if _, err := (tmutil{}).Excluded(t.Context(), home); err != nil {
		t.Skipf("tmutil cannot be asked here: %v", err)
	}
	dir, err := os.MkdirTemp(home, ".saasy-time-machine-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	excluded, err := tmutil{}.Excluded(t.Context(), dir)
	if err != nil {
		t.Fatalf("tmutil on a folder of the test's own: %v", err)
	}
	if excluded {
		t.Skipf("%s is excluded by the system already", dir)
	}
	if err := (tmutil{}).Exclude(dir); err != nil {
		t.Skipf("tmutil addexclusion cannot run here: %v", err)
	}
	if excluded, err := (tmutil{}).Excluded(t.Context(), dir); err != nil || !excluded {
		t.Errorf("after addexclusion: %v, %v", excluded, err)
	}
}
