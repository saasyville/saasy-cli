package lanes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy lanes set`, through the command, over a config root of the test's own.

const (
	machineKey = "max_builder_lanes_per_machine"
	ciKey      = "max_ci_lanes_per_machine"
)

// lanesSet runs `saasy lanes set` and returns what it printed and its refusal.
func lanesSet(t *testing.T, jsonOut bool, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	o := &cli.Output{Stdout: &out, Stderr: &bytes.Buffer{}, JSON: jsonOut}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, o)
	root.SetArgs(append([]string{"lanes", "set"}, args...))
	root.SetContext(t.Context())
	err := root.Execute()
	return out.String(), err
}

// configOf is a config root whose config is text.
func configOf(t *testing.T, text string) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	noError(t, errors.Join(os.MkdirAll(p.ConfigDir(), 0o755), os.WriteFile(p.Config(), []byte(text), 0o600)))
	return p
}

// longAgo makes a write of any file under root show in its time.
func longAgo(t *testing.T, root string) map[string]string {
	t.Helper()
	before := filesUnder(t, root)
	for path := range before {
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		noError(t, os.Chtimes(path, at, at))
	}
	return before
}

// untouched holds every file under root to what it held, and to its time, since
// longAgo.
func untouched(t *testing.T, what, root string, before map[string]string) {
	t.Helper()
	now := filesUnder(t, root)
	if changed := changedFiles(before, now); len(changed) != 0 {
		t.Errorf("%s: it changed %v", what, changed)
	}
	for path := range now {
		info, err := os.Lstat(path)
		noError(t, err)
		if info.ModTime().UTC().Year() != 2026 || info.ModTime().UTC().YearDay() != 2 {
			t.Errorf("%s: %s was written again, at %s", what, path, info.ModTime())
		}
	}
}

// Each setting is raised, lowered, and set where its line was left out, when the
// number before is the default. Both forms give the number before and after, the
// text says from when the new one counts and that nothing that goes is stopped,
// and the other setting stays as it was.
func TestTheCommandChangesEachOfTheMachinesTwoNumbersOfLanes(t *testing.T) {
	const both = "schema_version = 1\n[daemon]\n" + machineKey + " = 3\n" + ciKey + " = 4\n"
	for _, c := range []struct {
		what, config, key string
		was, now          int
		other             int
		says              []string
	}{
		{"Builder lanes raised", both, machineKey, 3, 5, 4, []string{"5 machine Builder lanes now", "had 3 before", "next tick", "no run that goes is stopped"}},
		{"Builder lanes lowered", both, machineKey, 3, 1, 4, []string{"1 machine Builder lane now", "had 3 before"}},
		{"Builder lanes left out", "schema_version = 1\n", machineKey, config.DefaultMaxBuilderLanesPerMachine, 7, config.DefaultMaxCILanesPerMachine, []string{"7 machine Builder lanes now", "had 2 before"}},
		{"CI lanes raised", both, ciKey, 4, 6, 3, []string{"6 CI lanes now", "had 4 before", "next look", "no gate that goes is stopped"}},
		{"CI lanes lowered", both, ciKey, 4, 1, 3, []string{"1 CI lane now", "had 4 before"}},
		{"CI lanes left out", "schema_version = 1\n", ciKey, config.DefaultMaxCILanesPerMachine, 2, config.DefaultMaxBuilderLanesPerMachine, []string{"2 CI lanes now", "had 1 before"}},
	} {
		t.Run(c.what, func(t *testing.T) {
			for _, jsonOut := range []bool{false, true} {
				p := configOf(t, c.config)
				out, err := lanesSet(t, jsonOut, c.key, fmt.Sprint(c.now))
				noError(t, err)
				if jsonOut {
					var got map[string]any
					noError(t, json.Unmarshal([]byte(out), &got))
					if want := map[string]any{"setting": c.key, "was": float64(c.was), "now": float64(c.now), "written": true}; !maps.Equal(got, want) {
						t.Errorf("--json: %v, want %v", got, want)
					}
				} else {
					testutil.SaysEach(t, "the command", out, append(c.says, c.key, "with no restart")...)
				}
				cfg, err := config.Read(p)
				noError(t, err)
				set, other := cfg.Daemon.Cap(), cfg.Daemon.CILanes()
				if c.key == ciKey {
					set, other = other, set
				}
				if set != c.now || other != c.other {
					t.Errorf("the config names %d, want %d, and %d of the other kind, want %d", set, c.now, other, c.other)
				}
			}
		})
	}
}

// The number that stands already, by its line or by the default, is said to stand,
// and the config's file keeps its bytes, a person's comment among them, and its
// time.
func TestANumberOfLanesThatStandsAlreadyIsNotWritten(t *testing.T) {
	const comment = "# a person's own words\n"
	for _, c := range []struct {
		what, config, key, number, says string
	}{
		{"Builder lanes, by the line", comment + "schema_version = 1\n[daemon]\n" + machineKey + " = 3\n", machineKey, "3", "3 machine Builder lanes already"},
		{"Builder lanes, by the default", comment + "schema_version = 1\n", machineKey, "2", "2 machine Builder lanes already"},
		{"CI lanes, by the line", comment + "schema_version = 1\n[daemon]\n" + ciKey + " = 3\n", ciKey, "3", "3 CI lanes already"},
		{"CI lanes, by the default", comment + "schema_version = 1\n", ciKey, "1", "1 CI lane already"},
	} {
		t.Run(c.what, func(t *testing.T) {
			p := configOf(t, c.config)
			before := longAgo(t, p.Root)
			out, err := lanesSet(t, false, c.key, c.number)
			noError(t, err)
			testutil.SaysEach(t, "the command", out, c.says, "nothing was written")
			out, err = lanesSet(t, true, c.key, c.number)
			noError(t, err)
			testutil.SaysEach(t, "--json", out, `"was": `+c.number, `"now": `+c.number, `"written": false`)
			untouched(t, c.what, p.Root, before)
		})
	}
}

// A config with a value in each table it takes comes back with every other value
// as it was. A table that the config gains later fails this until it is in the
// text below.
func TestTheCommandChangesNothingElseOfTheConfig(t *testing.T) {
	sum := strings.Repeat("0123456789abcdef", 4)
	tool := func(name string) string {
		return "[pin." + name + "]\nversion = \"1.2.3\"\npath = \"/opt/" + name + "\"\nsha256 = \"" + sum + "\"\n"
	}
	text := `schema_version = 1
log_level = "debug"
deny_read = ["/data"]
architect_tmux = true
credentials_dir = "/opt/credentials"
[daemon]
max_builder_lanes_per_machine = 3
max_ci_lanes_per_machine = 2
[after_hours]
start = "01:00"
end = "05:30"
[hosts."github.com"]
kind = "github"
identity = "app"
app_client_id = "Iv23liAbCdEfGhIjKlMn"
publisher_app_client_id = "Iv23liAbCdEfGhIjKlMo"
reviewer_app_client_id = "Iv23liAbCdEfGhIjKlMp"
[hosts."gitlab.example.com"]
kind = "gitlab"
identity = "token"
[accounts.anthropic.plan]
kind = "subscription"
[accounts.openai.plan]
kind = "api_key"
secret = "PLAN_KEY"
[prices."a-model"]
input = 1.0
cached = 0.1
cache_write = 1.25
output = 5.0
long_input = 2.0
long_cached = 0.2
long_cache_write = 2.5
long_output = 7.5
[projects.shop]
records_remote = "https://example.com/acme/records.git"
studio_remote = "https://example.com/acme/studio.git"
charter_remote = "https://example.com/acme/charter.git"
architect_grants = ["/opt/granted"]
architect_reads = ["/opt/read"]
[projects.local]
` + tool("claude") + tool("sandbox_runtime") + tool("node") + tool("codex")
	for key, change := range map[string]func(*config.Daemon){
		machineKey: func(d *config.Daemon) { d.MaxBuilderLanesPerMachine = 9 },
		ciKey:      func(d *config.Daemon) { d.MaxCILanesPerMachine = 9 },
	} {
		t.Run(key, func(t *testing.T) {
			p := configOf(t, text)
			want, err := config.Read(p)
			noError(t, err)
			for i, v := 0, reflect.ValueOf(*want); i < v.NumField(); i++ {
				if f := v.Type().Field(i); f.IsExported() && v.Field(i).IsZero() {
					t.Errorf("the config of this test has no value for %s", f.Name)
				}
			}
			_, err = lanesSet(t, false, key, "9")
			noError(t, err)
			change(&want.Daemon)
			if got, err := config.Read(p); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("the config reads back as %+v, want %+v: %v", got, want, err)
			}
		})
	}
}

// Each refusal of the command's own has its own code, says what is wrong, gives a
// hint where a person can mend it, and leaves the config as it was.
func TestEachRefusalOfTheCommandHasItsOwnCodeAndWritesNothing(t *testing.T) {
	type refusal struct {
		args []string
		code cli.ErrorCode
		says []string
		hint []string
	}
	rows := map[string]refusal{
		"a setting that is not known": {[]string{"max_lanes", "2"}, CodeLaneSettingUnknown, []string{`"max_lanes"`}, []string{machineKey, ciKey}},
		"an empty setting":            {[]string{"", "2"}, CodeLaneSettingUnknown, []string{`""`}, []string{machineKey, ciKey}},
		"the repository's":            {[]string{"max_builder_lanes_per_repo", "1"}, CodeRepoLanesNotSettable, []string{"max_builder_lanes_per_repo", "one repo Builder lane until saasy's merge queue can order several pull requests, which it cannot yet", "in the project's charter"}, nil},
		"the repository's below zero": {[]string{"max_builder_lanes_per_repo", "-1"}, CodeRepoLanesNotSettable, []string{"merge queue"}, nil},
	}
	for _, key := range []string{machineKey, ciKey} {
		for what, number := range map[string]string{"zero": "0", "below zero": "-3", "below zero and not whole": "-1.5", "not whole": "1.5", "a word": "two", "an empty text": "", "far below zero": "-99999999999999999999"} {
			rows[key+", "+what] = refusal{[]string{key, number}, CodeLaneNumberRefused, []string{key, fmt.Sprintf("%q", number), "whole number above zero"}, []string{"saasy lanes set " + key}}
		}
		rows[key+", too large to read"] = refusal{[]string{key, "99999999999999999999"}, CodeLaneNumberTooLarge, []string{key, "99999999999999999999", "larger"}, []string{"smaller"}}
	}
	codes := map[cli.ErrorCode]bool{}
	for what, c := range rows {
		t.Run(what, func(t *testing.T) {
			p := configOf(t, "schema_version = 1\n[daemon]\n"+machineKey+" = 3\n"+ciKey+" = 3\n")
			before := longAgo(t, p.Root)
			out, err := lanesSet(t, true, c.args...)
			if err == nil || out != "" {
				t.Fatalf("it is not refused: %q", out)
			}
			v := cli.ValuesOf(err)
			if codes[v.Code] = true; v.Code != c.code || (v.Hint == "") != (c.hint == nil) {
				t.Errorf("the refusal is %+v, want the code %q and a hint holding %q", v, c.code, c.hint)
			}
			testutil.SaysEach(t, "the refusal", v.Message, c.says...)
			testutil.SaysEach(t, "its hint", v.Hint, c.hint...)
			untouched(t, what, p.Root, before)
		})
	}
	if len(codes) != 4 {
		t.Errorf("the four causes have the codes %v", slices.Collect(maps.Keys(codes)))
	}
	// A flag that is none is no number.
	if _, err := lanesSet(t, false, machineKey, "-five"); err == nil || cli.ValuesOf(err).Code != "" {
		t.Errorf("a flag not known: %v", err)
	}
}

// Every session is refused, whatever it asks for, before the config is read, and
// an empty variable is none.
func TestTheCommandIsRefusedFromEverySessionBeforeTheConfigIsRead(t *testing.T) {
	for _, text := range []string{"schema_version = 1\n", "not a config"} {
		p := configOf(t, text)
		before := longAgo(t, p.Root)
		for _, session := range []string{config.SessionArchitect, "builder", " ", "0"} {
			t.Setenv(config.EnvSession, session)
			for _, args := range [][]string{{machineKey, "3"}, {ciKey, "3"}, {ciKey, "-3"}, {"max_lanes", "two"}} {
				_, err := lanesSet(t, false, args...)
				if err == nil {
					t.Fatalf("%s=%q: %v is not refused", config.EnvSession, session, args)
				}
				if v := cli.ValuesOf(err); v.Code != CodeLanesSetInSession || !strings.Contains(v.Message, config.EnvSession) || !strings.Contains(v.Hint, "terminal") {
					t.Errorf("%s=%q: %v is refused with %+v", config.EnvSession, session, args, v)
				}
			}
		}
		untouched(t, "from a session", p.Root, before)
	}
	configOf(t, "schema_version = 1\n")
	t.Setenv(config.EnvSession, "")
	if _, err := lanesSet(t, false, ciKey, "3"); err != nil {
		t.Errorf("with %s empty: %v", config.EnvSession, err)
	}
}

// A config that is missing, does not read, or is at its old place alone is refused
// in the words of every other read and write of it, and nothing is made or moved.
func TestAConfigThatCannotBeWrittenIsRefusedInTheWordsOfItsOtherReadersAndWriters(t *testing.T) {
	read := func(p config.Paths) error { _, err := config.Read(p); return err }
	for what, c := range map[string]struct {
		place func(p config.Paths) string
		text  string
		as    func(config.Paths) error
	}{
		"missing":                {nil, "", read},
		"not TOML":               {config.Paths.Config, "not a config", read},
		"a number of zero":       {config.Paths.Config, "schema_version = 1\n[daemon]\n" + ciKey + " = 0\n", read},
		"at its old place alone": {config.Paths.OldConfig, "schema_version = 1\n", config.Writable},
	} {
		t.Run(what, func(t *testing.T) {
			p := config.Paths{Root: testutil.TempHome(t)}
			if c.place != nil {
				path := c.place(p)
				noError(t, errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(c.text), 0o600)))
			}
			before := longAgo(t, p.Root)
			want := c.as(p)
			if want == nil {
				t.Fatal("the config is not refused by its other readers, so nothing is shown")
			}
			for _, key := range []string{machineKey, ciKey} {
				if _, err := lanesSet(t, false, key, "3"); err == nil || err.Error() != want.Error() {
					t.Errorf("%s: %v, want %v", key, err, want)
				}
			}
			untouched(t, what, p.Root, before)
		})
	}
}

func TestTheHelpOfLanesSetSaysWhatEachNumberCountsAndWhatAChangeDoes(t *testing.T) {
	help := strings.Join(strings.Fields(lanesSetHelp), " ")
	testutil.SaysEach(t, "the help", help,
		machineKey+" is how many runs may go at once", fmt.Sprintf("%d where the config leaves it out", config.DefaultMaxBuilderLanesPerMachine), "from its next tick, within a minute",
		ciKey+" is how many gates may run their commands at once", fmt.Sprintf("%d where the config leaves it out", config.DefaultMaxCILanesPerMachine), "from its next look",
		"With more than one CI lane the commands of several gates run side by side",
		"nothing that goes is stopped", "Neither needs a restart",
		"comments that a person wrote in it are not kept, as saasy pin set keeps none",
		"refused from a session", config.EnvSession, "max_builder_lanes_per_repo", "merge queue can order several pull requests, which it cannot yet", "charter")
}

func TestTheHelpOfLanesNamesTheCommandThatChangesTheMachinesNumbers(t *testing.T) {
	testutil.SaysEach(t, "the help", strings.Join(strings.Fields(lanesHelp), " "), "`saasy lanes set` changes how many machine Builder lanes or CI lanes this machine has")
}
