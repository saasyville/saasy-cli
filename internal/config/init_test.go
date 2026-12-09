package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

var errNoSpace = errors.New("no space left on device")

// stepFile is the file Write writes beside the config, each of its steps
// recorded and the one named fail failing: a failed write writes half its
// bytes first, as a full disk does, and a failed close closes the file all
// the same.
type stepFile struct {
	*os.File
	fail   string
	steps  *[]string
	onSync func()
}

func (f *stepFile) step(name string) error {
	*f.steps = append(*f.steps, name)
	if f.fail == name {
		return errNoSpace
	}
	return nil
}

func (f *stepFile) Chmod(mode os.FileMode) error {
	if err := f.step("chmod"); err != nil {
		return err
	}
	return f.File.Chmod(mode)
}

func (f *stepFile) Write(b []byte) (int, error) {
	if err := f.step("write"); err != nil {
		n, _ := f.File.Write(b[:len(b)/2])
		return n, err
	}
	return f.File.Write(b)
}

func (f *stepFile) Sync() error {
	if f.onSync != nil {
		f.onSync()
	}
	if err := f.step("sync"); err != nil {
		return err
	}
	return f.File.Sync()
}

func (f *stepFile) Close() error {
	cerr := f.File.Close()
	if err := f.step("close"); err != nil {
		return err
	}
	return cerr
}

// stepWrites makes Write's file a stepFile until the test ends, and returns
// the steps it records.
func stepWrites(t *testing.T, fail string, onSync func()) *[]string {
	t.Helper()
	steps := &[]string{}
	prev := createTemp
	createTemp = func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		return &stepFile{File: f, fail: fail, steps: steps, onSync: onSync}, nil
	}
	t.Cleanup(func() { createTemp = prev })
	return steps
}

// A config with a project in it, so that a write of it differs from the
// starter config init writes.
func configWithAProject() *Config {
	cfg := Default()
	cfg.Projects["town"] = Project{RecordsRemote: "git@example.invalid:org/town-records.git"}
	return cfg
}

func TestAFailedStepOfAConfigWriteLeavesTheConfigAsItWas(t *testing.T) {
	for _, fail := range []string{"chmod", "write", "sync", "close"} {
		t.Run(fail, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "saasy")
			if _, err := Init(root); err != nil {
				t.Fatal(err)
			}
			p := Paths{Root: root}
			before, err := os.ReadFile(p.Config())
			if err != nil {
				t.Fatal(err)
			}
			stepWrites(t, fail, nil)

			err = Write(p.Config(), configWithAProject())
			if !errors.Is(err, errNoSpace) || !strings.Contains(err.Error(), p.Config()) {
				t.Fatalf("a failed %s: want its error, naming the config, got %v", fail, err)
			}
			after, err := os.ReadFile(p.Config())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, before) {
				t.Errorf("a failed %s changed the config:\n%s", fail, after)
			}
			entries, err := os.ReadDir(p.ConfigDir())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(p.Config()) {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Errorf("a failed %s left %v beside the config, want the config alone", fail, names)
			}
		})
	}
}

func TestAConfigWriteReachesTheDiskBeforeItIsPutInPlace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: root}
	before, err := os.ReadFile(p.Config())
	if err != nil {
		t.Fatal(err)
	}
	synced := false
	steps := stepWrites(t, "", func() {
		synced = true
		if now, err := os.ReadFile(p.Config()); err != nil || !bytes.Equal(now, before) {
			t.Errorf("the config was put in place before its file was synced (%v)", err)
		}
	})

	if err := Write(p.Config(), configWithAProject()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if want := "chmod,write,sync,close"; strings.Join(*steps, ",") != want {
		t.Errorf("steps = %v, want %s", *steps, want)
	}
	if !synced {
		t.Fatal("the file was never synced to the disk")
	}
	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Projects["town"]; !ok {
		t.Errorf("the written config is not in place: %+v", cfg.Projects)
	}
	if info, err := os.Stat(p.Config()); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestInitCreatesLayoutAndConfig(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")

	res, err := Init(root)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	p := Paths{Root: root}
	for _, dir := range []string{p.Projects(), p.Runs()} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Errorf("layout dir %s missing", dir)
		}
	}
	// As in TestInitCreatesNeitherFolder: the folders of editable
	// copies are retired; init creates neither, and names neither as created.
	for _, dir := range []string{p.Skills(), p.Templates()} {
		if _, err := os.Lstat(dir); err == nil {
			t.Errorf("init created the retired folder %s", dir)
		}
	}
	if got := p.Retired(); len(got) != 0 {
		t.Errorf("a fresh root has no retired folder, got %v", got)
	}
	cfg, err := Read(p)
	if err != nil {
		t.Fatalf("written config does not load: %v", err)
	}
	if len(cfg.Projects) != 0 {
		t.Errorf("starter config should be empty, got %+v", cfg)
	}
	if res.Config != p.Config() {
		t.Errorf("result config path = %q", res.Config)
	}
	if res.Created[len(res.Created)-1] != p.Config() {
		t.Errorf("config should be the last thing created, got %v", res.Created)
	}
}

func TestInitRefusesExistingConfig(t *testing.T) {
	root := t.TempDir()
	p := Paths{Root: root}
	if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Config(), []byte("schema_version = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Init(root)
	if err == nil || !strings.Contains(err.Error(), "never overwrites") {
		t.Fatalf("want a refusal, got %v", err)
	}
	body, _ := os.ReadFile(p.Config())
	if string(body) != "schema_version = 1\n" {
		t.Error("existing config was modified")
	}
}

func TestInitKeepsExistingDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	p := Paths{Root: root}
	if err := os.MkdirAll(p.Runs(), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Created {
		if c == p.Runs() {
			t.Error("a pre-existing directory must not be reported as created")
		}
	}
}

// A retired folder that is still there is named, and never removed.
func TestInitCreatesNeitherFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	p := Paths{Root: root}
	if err := os.MkdirAll(filepath.Join(p.Templates(), "presets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	if got := p.Retired(); len(got) != 1 || got[0] != p.Templates() {
		t.Errorf("Retired = %v, want the templates folder alone", got)
	}
	if _, err := os.Stat(filepath.Join(p.Templates(), "presets")); err != nil {
		t.Errorf("saasy never removes a retired folder: %v", err)
	}
	if !strings.Contains(RetiredNotice(p.Templates()), p.Templates()) || !strings.Contains(RetiredNotice(p.Templates()), "remove it") {
		t.Errorf("notice = %q", RetiredNotice(p.Templates()))
	}
}

// The config init writes holds its schema's version and the log level as
// lines of the file, and no project.
func TestTheStarterConfigWritesItsVersionAndLogLevelAndNoProject(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: root}
	body, err := os.ReadFile(p.Config())
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(body), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	for _, want := range []string{"schema_version = 1", `log_level = "info"`} {
		if !slices.Contains(lines, want) {
			t.Errorf("the starter config does not write %q: %q", want, lines)
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "[projects.") || strings.Contains(line, "_remote") {
			t.Errorf("the starter config writes a project: %q", line)
		}
	}
	if cfg, err := Read(p); err != nil || len(cfg.Projects) != 0 {
		t.Errorf("the starter config as read: %+v, %v", cfg, err)
	}
}

// init prints the root, each path it made, and `saasy project add` as the
// next step; --json gives the root, the config, and the paths made.
func TestInitPrintsTheRootWhatItMadeAndTheNextStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	p := Paths{Root: root}
	made := []string{root, p.ConfigDir(), p.Projects(), p.Runs(), p.Config()}
	var stdout bytes.Buffer
	if err := runCommand(t, root, newInitCmd(newOut(&stdout, false))); err != nil {
		t.Fatal(err)
	}
	want := []string{"initialized " + root}
	for _, path := range made {
		want = append(want, "created "+path)
	}
	want = append(want, "next: saasy project add <name> [--records-remote <url>] [--studio-remote <url>] [--charter-remote <url>]")
	got := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	for i := range got {
		got[i] = strings.TrimSpace(got[i])
	}
	if !slices.Equal(got, want) {
		t.Errorf("init printed %q, want %q", got, want)
	}

	other := filepath.Join(t.TempDir(), "saasy")
	q := Paths{Root: other}
	stdout.Reset()
	if err := runCommand(t, other, newInitCmd(newOut(&stdout, true))); err != nil {
		t.Fatal(err)
	}
	var res struct {
		Root    string   `json:"root"`
		Config  string   `json:"config"`
		Created []string `json:"created"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("init --json: %v\n%s", err, stdout.String())
	}
	if res.Root != other || res.Config != q.Config() || !slices.Equal(res.Created, []string{other, q.ConfigDir(), q.Projects(), q.Runs(), q.Config()}) {
		t.Errorf("init --json: %+v", res)
	}
}

// Under a umask of 022, the folders init and project add make are open to
// read, 0755, and the config is its owner's alone, 0600.
func TestTheFoldersInitAndProjectAddMakeAre0755AndTheConfig0600(t *testing.T) {
	prev := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(prev) })
	root := filepath.Join(t.TempDir(), "saasy")
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{}); err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: root}
	for _, dir := range append(p.layoutDirs(), p.projectDirs("town")...) {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v; want a folder of mode 0755", dir, modeOf(info, err))
		}
	}
	if info, err := os.Lstat(p.Config()); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("the config: %v; want a file of mode 0600", modeOf(info, err))
	}
}

// modeOf is what a failed check of a mode says: the error, or the mode.
func modeOf(info os.FileInfo, err error) any {
	if err != nil {
		return err
	}
	return info.Mode()
}
