package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The config is read in its own folder, and at its old place while only that
// holds it, held against the config root either way; init and every write use
// the new place, making the folder, and a write is refused while the file is
// at its old place alone; Move renames it into its folder and says so in one
// line, and nothing else moves it (Read, the writers, a session); from the
// Architect's session a config at its old place is refused, saying to move it
// from a terminal; a file at both places is refused, naming both. The
// commands that call Move are held by the tests of this name in charter and
// daemon.
func TestTheConfigMovesIntoItsOwnFolder(t *testing.T) {
	t.Setenv(EnvSession, "")
	closes := func(Paths, string) (bool, error) { return true, nil }
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
	refused := func(name string, err error, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: want %q, got %v", name, want, err)
			}
		}
	}

	// init writes the new place, its folder made.
	p := Paths{Root: t.TempDir()}
	res, err := Init(p.Root)
	if err != nil || res.Config != p.Config() || !at(p.Config()) || at(p.OldConfig()) {
		t.Fatalf("init: %+v, %v", res, err)
	}
	if cfg, err := Read(p); err != nil || cfg.SchemaVersion != SchemaVersion {
		t.Errorf("read at the new place: %v", err)
	}
	if err := Save(p, Default()); err != nil {
		t.Errorf("a write at the new place: %v", err)
	}
	// Held against the root, not the config's own folder.
	grant := func(p Paths) string {
		return "schema_version = 1\n[projects.p]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\narchitect_grants = [" + strconv.Quote(p.Projects()) + "]\n"
	}
	write(p.Config(), grant(p))
	_, err = Read(p)
	refused("a grant inside the root, from the new place", err, "lies inside the config root "+p.Root)
	_, err = load(p.Config(), p.Root, false)
	refused("a grant inside the root, by load", err, "lies inside the config root "+p.Root)

	// The old place alone: read there, by Read and ReadForInit, and moved by
	// neither; refused to every write, nothing changed.
	p = Paths{Root: t.TempDir()}
	old := "schema_version = 1\nlog_level = \"debug\"\n"
	write(p.OldConfig(), old)
	if path, err := Locate(p); err != nil || path != p.OldConfig() {
		t.Errorf("Locate with the old place alone: %q, %v", path, err)
	}
	if cfg, err := Read(p); err != nil || cfg.LogLevel != "debug" {
		t.Errorf("read at the old place: %+v, %v", cfg, err)
	}
	if _, err := ReadForInit(p); err != nil {
		t.Errorf("read for init at the old place: %v", err)
	}
	refused("a write", Save(p, Default()), "still at its old place, "+p.OldConfig(), "`saasy serve` or `saasy charter sync` from a terminal", "Nothing was changed")
	refused("a writer's first question", Writable(p), "still at its old place")
	_, err = Init(p.Root)
	refused("init", err, "config already exists at "+p.OldConfig())
	if at(p.ConfigDir()) || !at(p.OldConfig()) {
		t.Fatal("a read or a refused write moved the config")
	}
	write(p.OldConfig(), grant(p))
	_, err = Read(p)
	refused("a grant inside the root, from the old place", err, "lies inside the config root "+p.Root)
	write(p.OldConfig(), old)

	// From the Architect's session: refused, and not moved.
	t.Setenv(EnvSession, SessionArchitect)
	_, err = Read(p)
	refused("a read from the session", err, "still at its old place, "+p.OldConfig(), "Architect's session", "`saasy serve` or `saasy charter sync` from a terminal first")
	if said, err := Move(p, closes); err != nil || said != "" || !at(p.OldConfig()) {
		t.Errorf("a move from the session: %q, %v", said, err)
	}
	t.Setenv(EnvSession, "")

	// The move: a rename, said in one line, read at the new place after.
	said, err := Move(p, closes)
	if want := "moved the machine's config from " + p.OldConfig() + " into its own folder, " + p.ConfigDir(); err != nil || !strings.HasPrefix(said, want) || strings.Contains(said, "\n") {
		t.Errorf("Move said %q, %v; want one line starting %q", said, err, want)
	}
	if raw, err := os.ReadFile(p.Config()); err != nil || string(raw) != old || at(p.OldConfig()) {
		t.Errorf("the config moved: %q, %v, the old place there: %v", raw, err, at(p.OldConfig()))
	}
	if said, err := Move(p, closes); err != nil || said != "" {
		t.Errorf("a second move: %q, %v", said, err)
	}
	t.Setenv(EnvSession, SessionArchitect)
	if cfg, err := Read(p); err != nil || cfg.LogLevel != "debug" {
		t.Errorf("a read from the session once moved: %v", err)
	}
	t.Setenv(EnvSession, "")

	// Both places: refused, naming both, and neither moved.
	write(p.OldConfig(), old)
	_, err = Read(p)
	refused("a read with both", err, p.Config(), p.OldConfig(), "compare the two, and remove the one you do not mean")
	if err != nil && strings.Contains(err.Error(), "where a saasy before") {
		t.Errorf("the refusal says which to remove: %v", err)
	}
	refused("a write with both", Save(p, Default()), p.Config(), p.OldConfig())
	if said, err := Move(p, closes); err != nil || said != "" || !at(p.OldConfig()) || !at(p.Config()) {
		t.Errorf("a move with both: %q, %v", said, err)
	}

	// A link at the old place is not moved into the folder the floor closes.
	p = Paths{Root: t.TempDir()}
	elsewhere := filepath.Join(t.TempDir(), "config.toml")
	write(elsewhere, old)
	if err := os.Symlink(elsewhere, p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	_, err = Move(p, closes)
	refused("a link at the old place", err, "is not a plain file")
	if at(p.ConfigDir()) {
		t.Error("a link was moved")
	}
}

// The config's move does nothing wherever the session's marker is set to the
// Architect's value or another that is not empty: the file stays at its old
// place, and its accounts table in its old shape, until a command with the
// marker empty moves them both.
func TestTheConfigsMoveDoesNothingUnderAnySessionsMarker(t *testing.T) {
	closes := func(Paths, string) (bool, error) { return true, nil }
	p := Paths{Root: t.TempDir()}
	old := "schema_version = 1\n[accounts.claude]\nserver = \"anthropic\"\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n"
	if err := os.WriteFile(p.OldConfig(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{SessionArchitect, "builder"} {
		t.Setenv(EnvSession, value)
		if said, err := Move(p, closes); err != nil || said != "" {
			t.Errorf("%s=%s: the move said %q, %v", EnvSession, value, said, err)
		}
		if raw, err := os.ReadFile(p.OldConfig()); err != nil || string(raw) != old {
			t.Errorf("%s=%s: the config at its old place: %v\n%s", EnvSession, value, err, raw)
		}
		if _, err := os.Lstat(p.ConfigDir()); err == nil {
			t.Errorf("%s=%s: the move made the config's folder", EnvSession, value)
		}
	}
	t.Setenv(EnvSession, "")
	said, err := Move(p, closes)
	if err != nil || !strings.Contains(said, "moved the machine's config") || !strings.Contains(said, "again with its accounts table in its new shape") {
		t.Errorf("the move with the marker empty: %q, %v", said, err)
	}
}

// The move waits until every project's workspace closes the config's folder,
// and says the config stays; the move, a write, and init refuse a config
// folder that is a link or not a folder, the move one that holds anything,
// and every read a link at the file in its folder; a second mover that finds
// the file moved counts it as moved, and a read that finds the old place gone
// looks again; the move's line writes out its paths.
func TestTheConfigsFolderIsAPlainOneAndTheMoveWaitsForTheFloor(t *testing.T) {
	t.Setenv(EnvSession, "")
	old := "schema_version = 1\nlog_level = \"debug\"\n[projects.town]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\n"
	fresh := func(root string) Paths {
		t.Helper()
		p := Paths{Root: root}
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.OldConfig(), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	closed := map[string]bool{}
	closes := func(_ Paths, project string) (bool, error) { return closed[project], nil }
	at := func(path string) bool { _, err := os.Lstat(path); return err == nil }

	// Held while the workspace does not close the folder, made once it does.
	p := fresh(t.TempDir())
	said, err := Move(p, closes)
	if want := "the machine's config stays at its old place, " + p.OldConfig() + ", until every project's workspace closes its own folder, " + p.ConfigDir() + ", and project town's does not yet: run `saasy charter sync --project town`"; err != nil || !strings.HasPrefix(said, want) || !at(p.OldConfig()) || at(p.ConfigDir()) {
		t.Errorf("a move held: %q, %v; want %q", said, err, want)
	}
	closed["town"] = true
	if said, err := Move(p, closes); err != nil || !strings.HasPrefix(said, "moved the machine's config") || at(p.OldConfig()) {
		t.Errorf("a move once closed: %q, %v", said, err)
	}

	// The folder: a link, a plain file, and one that holds a file already.
	for _, c := range []struct {
		what  string
		place func(p Paths) error
	}{
		{" is a link", func(p Paths) error { return os.Symlink(t.TempDir(), p.ConfigDir()) }},
		{" is not a folder", func(p Paths) error { return os.WriteFile(p.ConfigDir(), nil, 0o600) }},
	} {
		p := fresh(t.TempDir())
		if err := c.place(p); err != nil {
			t.Fatal(err)
		}
		want := p.ConfigDir() + c.what
		if _, err := Move(p, closes); err == nil || !strings.Contains(err.Error(), want) || !at(p.OldConfig()) {
			t.Errorf("moved, where %s: %v", want, err)
		}
		if err := os.Remove(p.OldConfig()); err != nil {
			t.Fatal(err)
		}
		if err := Save(p, Default()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("written, where %s: %v", want, err)
		}
		if _, err := Init(p.Root); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("init, where %s: %v", want, err)
		}
	}
	p = fresh(t.TempDir())
	if err := os.Mkdir(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.ConfigDir(), "notes"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Move(p, closes); err == nil || !strings.Contains(err.Error(), p.ConfigDir()+" already holds notes") || !at(p.OldConfig()) {
		t.Errorf("a folder that holds a file: %v", err)
	}

	// A link at the file in its folder.
	p = Paths{Root: t.TempDir()}
	elsewhere := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(elsewhere, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, p.Config()); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p); err == nil || !strings.Contains(err.Error(), p.Config()+" is a link") {
		t.Errorf("a link at the file in its folder: %v", err)
	}

	// Two movers, the second renaming after the first: moved, no error.
	p = fresh(t.TempDir())
	beforeRename = func() {
		beforeRename = nil
		if said, err := Move(p, closes); err != nil || said == "" {
			t.Errorf("the first mover: %q, %v", said, err)
		}
	}
	t.Cleanup(func() { beforeRename, betweenLocateAndRead = nil, nil })
	if said, err := Move(p, closes); err != nil || said != "" || !at(p.Config()) || at(p.OldConfig()) {
		t.Errorf("the second mover: %q, %v", said, err)
	}
	// A read that finds the old place, which a mover then takes.
	p = fresh(t.TempDir())
	betweenLocateAndRead = func() {
		betweenLocateAndRead = nil
		if _, err := Move(p, closes); err != nil {
			t.Errorf("the mover: %v", err)
		}
	}
	if cfg, err := Read(p); err != nil || cfg.LogLevel != "debug" || at(p.OldConfig()) {
		t.Errorf("a read during the move: %v", err)
	}

	// The move's line writes out its paths.
	p = fresh(filepath.Join(t.TempDir(), "r\x1b[2J\nx"))
	said, err = Move(p, closes)
	if err != nil || strings.ContainsAny(said, "\x1b\n") || !strings.Contains(said, `r\u{001b}[2J\u{000a}x`) {
		t.Errorf("the move's line: %q, %v", said, err)
	}
}

// A config whose accounts table has the shape before this one is read as the
// new by every command, which writes nothing, the Architect's session among
// them; Move, which serve's start and charter sync call, writes it again in
// the new shape once it is in its folder, every account kept, and says so,
// and a second Move writes nothing; a file still at its old place is written
// again only once it has moved, in the same Move; one that still holds what
// charter init moves is left to charter init's own write; and any write of
// the config while it is in the old shape writes the new. The commands'
// halves are the tests of this name in charter and daemon.
func TestTheAccountsMoveToTheNewShapeAtServesStartAndCharterSync(t *testing.T) {
	t.Setenv(EnvSession, "")
	stays := func(Paths, string) (bool, error) { return false, nil }
	closes := func(Paths, string) (bool, error) { return true, nil }
	old := "schema_version = 1\n[projects.town]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\n[accounts.claude]\nserver = \"anthropic\"\nkind = \"subscription\"\n[accounts.keyed]\nserver = \"anthropic\"\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n[accounts.personal]\nserver = \"openai\"\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"
	want := Accounts{
		ServerAnthropic: {"claude": {Kind: AccountSubscription}, "keyed": {Kind: AccountAPIKey, Secret: "TEAM_KEY"}},
		ServerOpenAI:    {"personal": {Kind: AccountAPIKey, Secret: "OPENAI_API_KEY"}},
	}
	plant := func(at func(Paths) string, body string) Paths {
		t.Helper()
		p := Paths{Root: t.TempDir()}
		if err := os.MkdirAll(filepath.Dir(at(p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(p), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	unchanged := func(name, path string) {
		t.Helper()
		if raw, err := os.ReadFile(path); err != nil || string(raw) != old {
			t.Errorf("%s wrote the config: %v\n%s", name, err, raw)
		}
	}
	newShape := func(name string, p Paths) {
		t.Helper()
		raw, err := os.ReadFile(p.Config())
		cfg, rerr := Read(p)
		if err != nil || rerr != nil || !strings.Contains(string(raw), "[accounts.anthropic.claude]") || strings.Contains(string(raw), "server =") || cfg.oldAccounts || fmt.Sprint(cfg.Accounts) != fmt.Sprint(want) {
			t.Errorf("%s: %v, %v, the accounts %v\n%s", name, err, rerr, cfg, raw)
		}
	}

	p := plant(Paths.Config, old)
	if cfg, err := Read(p); err != nil || fmt.Sprint(cfg.Accounts) != fmt.Sprint(want) {
		t.Errorf("a read of the old shape: %v, %v", cfg, err)
	}
	unchanged("a read", p.Config())
	t.Setenv(EnvSession, SessionArchitect)
	if cfg, err := Read(p); err != nil || fmt.Sprint(cfg.Accounts) != fmt.Sprint(want) {
		t.Errorf("a read from the Architect's session: %v, %v", cfg, err)
	}
	if said, err := Move(p, closes); err != nil || said != "" {
		t.Errorf("a move from the Architect's session: %q, %v", said, err)
	}
	unchanged("a move from the Architect's session", p.Config())
	t.Setenv(EnvSession, "")
	said, err := Move(p, closes)
	if err != nil || !strings.HasPrefix(said, "wrote the machine's config, "+p.Config()+", again with its accounts table in its new shape, [accounts.<server>.<name>]") || strings.Contains(said, "\n") {
		t.Errorf("the move: %q, %v", said, err)
	}
	newShape("the move", p)
	if said, err := Move(p, closes); err != nil || said != "" {
		t.Errorf("a second move: %q, %v", said, err)
	}

	// At the old place: not written while the file stays there, and moved and
	// written in one Move once every workspace closes the folder.
	p = plant(Paths.OldConfig, old)
	if said, err := Move(p, stays); err != nil || !strings.HasPrefix(said, "the machine's config stays at its old place") || strings.Contains(said, "\n") {
		t.Errorf("a move that waits for the floor: %q, %v", said, err)
	}
	unchanged("a move that waits for the floor", p.OldConfig())
	said, err = Move(p, closes)
	if lines := strings.Split(said, "\n"); err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], "moved the machine's config from") || !strings.HasPrefix(lines[1], "wrote the machine's config, "+p.Config()) {
		t.Errorf("the move from the old place: %q, %v", said, err)
	}
	newShape("the move from the old place", p)

	// What charter init moves is left to its own write.
	legacy := strings.Replace(old, "charter_remote = \"\"\n", "charter_remote = \"\"\nticket_prefix = \"tw\"\n", 1)
	p = plant(Paths.Config, legacy)
	if said, err := Move(p, closes); err != nil || said != "" {
		t.Errorf("a move of a config charter init moves: %q, %v", said, err)
	}
	if raw, err := os.ReadFile(p.Config()); err != nil || string(raw) != legacy {
		t.Errorf("a move wrote a config charter init moves: %v\n%s", err, raw)
	}

	// Any write while in the old shape writes the new.
	p = plant(Paths.Config, old)
	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LogLevel = "debug"
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	newShape("a write", p)
}

// A config from before the charter writes a Builder's harness as vendor, its
// name then, which charter init reads as harness; a Builder that writes both
// is refused.
func TestALegacyBuildersVendorIsItsHarness(t *testing.T) {
	legacy := "schema_version = 1\n[projects.p]\nticket_prefix = \"tw\"\n[projects.p.builders.b]\nremote = \"r\"\nvendor = \"codex\"\nmodel = \"m\"\neffort = \"high\"\naccount = \"plan\"\n"
	cfg, err := loadForInit(writeConfig(t, legacy))
	if err != nil || cfg.Projects["p"].LegacyBuilders["b"].Harness != VendorCodex {
		t.Fatalf("a legacy Builder's vendor: %+v, %v", cfg, err)
	}
	_, err = loadForInit(writeConfig(t, strings.Replace(legacy, "vendor =", "harness = \"codex\"\nvendor =", 1)))
	if err == nil || !strings.Contains(err.Error(), "writes both vendor and harness") {
		t.Errorf("a Builder that writes both: %v", err)
	}
}

// The config in its folder is a plain file: a folder there is refused on a
// read, and a link there on a write, which changes neither the link nor what
// it points to; a config at the old place that is a link is read through it.
func TestTheConfigInItsFolderIsAPlainFileAndTheOldPlaceIsReadThroughALink(t *testing.T) {
	t.Setenv(EnvSession, "")
	const body = "schema_version = 1\nlog_level = \"debug\"\n"

	p := Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.Config(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p); err == nil || !strings.Contains(err.Error(), p.Config()+" is a link or something else that is no plain file") {
		t.Errorf("a folder at the config's place, read: %v", err)
	}

	p = Paths{Root: t.TempDir()}
	elsewhere := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(elsewhere, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, p.Config()); err != nil {
		t.Fatal(err)
	}
	if err := Save(p, configWithAProject()); err == nil || !strings.Contains(err.Error(), p.Config()+" is a link") {
		t.Errorf("a link at the config's place, written: %v", err)
	}
	if target, err := os.Readlink(p.Config()); err != nil || target != elsewhere {
		t.Errorf("the refused write changed the link: %q, %v", target, err)
	}
	if now, err := os.ReadFile(elsewhere); err != nil || string(now) != body {
		t.Errorf("the refused write changed what the link points to: %q, %v", now, err)
	}
	if entries, err := os.ReadDir(p.ConfigDir()); err != nil || len(entries) != 1 {
		t.Errorf("the refused write left %d entries in the config's folder, want the link alone (%v)", len(entries), err)
	}

	p = Paths{Root: t.TempDir()}
	if err := os.Symlink(elsewhere, p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Read(p); err != nil || cfg.LogLevel != "debug" {
		t.Errorf("a link at the old place, read: %+v, %v; want the file it points to", cfg, err)
	}
}
