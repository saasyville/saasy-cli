package charter

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// head is a charter's top with what every charter holds: its threat level,
// and the Architect's model and effort, as an inline table, so that a key
// written after it stays at the top.
const head = headBare + "architect = { model = \"claude-opus-5-5\", effort = \"xhigh\" }\n"

// headBare is head with no [architect], for a test that writes its own.
const headBare = "schema_version = 1\nticket_prefix = \"sv\"\nthreat_level = 5\n"

const apiBuilder = "[builders.api]\nremote = \"git@example.invalid:org/api.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n"

const builderHead = head + apiBuilder

func parse(t *testing.T, text string) *Contents {
	t.Helper()
	c, err := Parse([]byte(text))
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, text)
	}
	return c
}

func TestCharterTomlIsParsedAndChecked(t *testing.T) {
	c := parse(t, builderHead)
	if c.TicketPrefix != "sv" || len(c.Builders) != 1 {
		t.Fatalf("contents = %+v", c)
	}
	if got := c.Builders["api"].Kind; got != config.KindCode {
		t.Errorf("kind = %q, want %q by default", got, config.KindCode)
	}
	if bare := parse(t, head); bare.Builders == nil || len(bare.Builders) != 0 {
		t.Errorf("a charter with no Builders = %+v, want an empty table", bare.Builders)
	}

	for name, c := range map[string]struct{ text, want string }{
		"a key saasy does not know":           {head + "tiket_prefix = \"x\"\n", "tiket_prefix"},
		"a builder key saasy does not know":   {builderHead + "polcy = \"go\"\n", "builders.api.polcy"},
		"no schema version":                   {"ticket_prefix = \"sv\"\n", "schema_version is 0"},
		"a prefix that is not one":            {"schema_version = 1\nticket_prefix = \"SV\"\n", "ticket_prefix"},
		"no prefix":                           {"schema_version = 1\n", "ticket_prefix"},
		"a builder with no model":             {strings.Replace(builderHead, "model = \"claude-sonnet-5-5\"\n", "", 1), "model must be set"},
		"a builder under a role's name":       {strings.Replace(builderHead, "builders.api", "builders.mayor", 1), "role name"},
		"text that is not TOML":               {"schema_version = \n", "cannot be read"},
		"a charter from a newer saasy":        {"schema_version = 2\nticket_prefix = \"sv\"\n[inspector]\nmodel = \"x\"\n", "this saasy is older than the charter"},
		"a builder of a kind there is not":    {builderHead + "kind = \"mayor\"\n", "kind"},
		"a table for something not built yet": {head + "[inspector]\nmodel = \"x\"\n", "inspector"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.text))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

// A Builder's entry takes unattended_in_weaker_mode, false when absent, a
// bool or refused, and written back only when set.
func TestABuildersEntryTakesUnattendedInWeakerMode(t *testing.T) {
	if parse(t, builderHead).Builders["api"].UnattendedInWeakerMode {
		t.Error("an entry without the key allows the weaker mode")
	}
	allowed := parse(t, builderHead+"unattended_in_weaker_mode = true\n")
	if !allowed.Builders["api"].UnattendedInWeakerMode {
		t.Error("an entry with the key set does not allow the weaker mode")
	}
	if raw, err := allowed.Encode(); err != nil || !parse(t, string(raw)).Builders["api"].UnattendedInWeakerMode {
		t.Errorf("the key is lost in a round trip: %s, %v", raw, err)
	}
	if raw, _ := parse(t, builderHead).Encode(); strings.Contains(string(raw)[strings.Index(string(raw), "schema_version = 1"):], "unattended_in_weaker_mode") {
		t.Errorf("a key never set is written:\n%s", raw)
	}
	if _, err := Parse([]byte(builderHead + "unattended_in_weaker_mode = \"yes\"\n")); err == nil || !strings.Contains(err.Error(), "unattended_in_weaker_mode") {
		t.Errorf("a key that is not a bool: %v", err)
	}
}

// A Builder's entry takes reviewers, none when absent, each a user's login as
// the host carries one, an Enterprise Managed User's among them, named once
// whatever its case, and written back only when set. A bot's login, or
// anything else, is refused, with the Builder named.
func TestABuildersEntryTakesReviewers(t *testing.T) {
	if got := parse(t, builderHead).Builders["api"].Reviewers; len(got) != 0 {
		t.Errorf("an entry without the key names reviewers: %q", got)
	}
	named := parse(t, builderHead+"reviewers = [\"example\", \"Second-Reader\", \"ann_acme\"]\n")
	if got := named.Builders["api"].Reviewers; strings.Join(got, ",") != "example,Second-Reader,ann_acme" {
		t.Errorf("reviewers = %q", got)
	}
	if raw, err := named.Encode(); err != nil || len(parse(t, string(raw)).Builders["api"].Reviewers) != 3 {
		t.Errorf("the key is lost in a round trip: %s, %v", raw, err)
	}
	if raw, _ := parse(t, builderHead).Encode(); strings.Contains(string(raw)[strings.Index(string(raw), "schema_version = 1"):], "reviewers") {
		t.Errorf("a key never set is written:\n%s", raw)
	}
	for name, value := range map[string]string{
		"an App's bot":            `["example[bot]"]`,
		"an empty login":          `[""]`,
		"a login with a space":    `["an example"]`,
		"a login starting a dash": `["-example"]`,
		"a login named twice":     `["example", "Example"]`,
		"not a list":              `"example"`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(builderHead + "reviewers = " + value + "\n")); err == nil || !strings.Contains(err.Error(), "reviewers") || !strings.Contains(err.Error(), "api") {
				t.Errorf("reviewers = %s: %v", value, err)
			}
		})
	}
}

// The decoder reads a key whatever its case, and what asks whether the file
// holds a key asks by its lower-case name. A key written with a capital is
// refused, so that neither a limit written as zero nor anything else is read
// and not seen.
func TestAKeyWrittenWithACapitalIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"a top-level key":          "Schema_Version = 1\nticket_prefix = \"tw\"\n",
		"the builders table":       head + strings.Replace(apiBuilder, "[builders.api]", "[Builders.api]", 1),
		"a builder's name":         head + strings.Replace(apiBuilder, "[builders.api]", "[builders.Api]", 1),
		"a builder's key":          head + strings.Replace(apiBuilder, "remote =", "Remote =", 1),
		"a limit, written as zero": builderHead + "[builders.api.limits]\nMax_Turns = 0\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(text))
			if err == nil || !strings.Contains(err.Error(), "written with a capital letter") {
				t.Fatalf("want the key refused for its case, got %v", err)
			}
		})
	}
}

// No key lives in both files. A machine's key written in a charter is
// refused by name, and told where it belongs.
func TestAMachineKeyInTheCharterIsRefused(t *testing.T) {
	for _, key := range []string{
		"deny_read = [\"/data\"]\n", "log_level = \"debug\"\n", "records_remote = \"r\"\n", "studio_remote = \"s\"\n",
		"charter_remote = \"c\"\n", "architect_grants = [\"/x\"]\n", "architect_tmux = true\n",
		"[pin.claude]\nversion = \"1.0.0\"\n", "[projects.p]\nrecords_remote = \"r\"\n",
		"[daemon]\nmax_builder_lanes_per_machine = 3\n", "[hosts.\"github.com\"]\nkind = \"github\"\n",
	} {
		_, err := Parse([]byte(head + key))
		if err == nil || !strings.Contains(err.Error(), "a fact about one machine") || !strings.Contains(err.Error(), "config.toml") {
			t.Errorf("%q in a charter: %v", strings.TrimSpace(key), err)
		}
	}
}

func TestCharterTomlRoundTrips(t *testing.T) {
	want := parse(t, builderHead+"policy = \"go\"\ncontract_paths = [\"proto\"]\ncontract_check = \"make contract\"\n[builders.api.limits]\ntimeout = \"45m\"\nmax_diff_lines = 900\n")
	raw, err := want.Encode()
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "# The charter of a saasy project") {
		t.Errorf("the written file should open by saying what it is:\n%s", text)
	}
	for _, wanted := range []string{"schema_version = 1", `ticket_prefix = "sv"`, "[builders.api]", "[builders.api.limits]", `timeout = "45m0s"`, "max_diff_lines = 900"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("the written charter lacks %q:\n%s", wanted, text)
		}
	}
	// Defaults are not copied into the file, so a later change of a default
	// reaches a Builder that set none.
	body := text[strings.Index(text, "schema_version = 1"):]
	for _, unwanted := range []string{"max_turns", "check_timeout", "calls_per_run", "consumers"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the written charter holds %q, which was never set:\n%s", unwanted, body)
		}
	}
	got := parse(t, text)
	if diff := differences(want, got); len(diff) != 0 {
		t.Errorf("a charter differs from itself after a round trip: %v", diff)
	}
	if bare, _ := parse(t, builderHead).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "limits") {
		t.Errorf("a builder with no limits must be written with none:\n%s", bare)
	}
}

func TestDifferencesAreNamed(t *testing.T) {
	a := parse(t, builderHead+"policy = \"go\"\n")
	if diff := differences(a, parse(t, builderHead+"policy = \"go\"\n")); len(diff) != 0 {
		t.Errorf("two equal charters differ: %v", diff)
	}
	b := parse(t, strings.Replace(builderHead, `"sv"`, `"tw"`, 1)+"policy = \"node\"\n[builders.api.limits]\nmax_turns = 9\n[builders.web]\nremote = \"r/web.git\"\nharness = \"claudecode\"\nmodel = \"m\"\neffort = \"low\"\naccount = \"claude\"\n")
	got := strings.Join(differences(a, b), "\n")
	for _, want := range []string{`ticket_prefix is "sv" in the config and "tw" in the charter`, `builder "api" differs in policy, limits`, `builder "web" is in the charter and not in the config`} {
		if !strings.Contains(got, want) {
			t.Errorf("differences lack %q:\n%s", want, got)
		}
	}
	if got := strings.Join(differences(b, a), "\n"); !strings.Contains(got, `builder "web" is in the config and not in the charter`) {
		t.Errorf("the other way round:\n%s", got)
	}
}

// Every limit that bounds a run is a key of the Builder's limits table; a
// key left out takes the code's default.
func TestLimitsComeFromTheCharterWithDefaults(t *testing.T) {
	t.Run("no table gives the defaults", func(t *testing.T) {
		b := parse(t, builderHead).Builders["api"]
		if b.Limits != (config.Limits{}) {
			t.Errorf("limits as loaded = %+v, want none written", b.Limits)
		}
		if got := b.Limits.WithDefaults(); got != config.DefaultLimits {
			t.Errorf("limits in force = %+v, want the defaults %+v", got, config.DefaultLimits)
		}
	})
	t.Run("a written key wins and the others stay default", func(t *testing.T) {
		got := parse(t, builderHead+"[builders.api.limits]\nmax_turns = 40\ntimeout = \"25m\"\nmax_diff_lines = 600\ncheck_timeout = \"90s\"\nmax_budget_usd = 2.5\ntasks_per_run = 1\nnotes_per_run = 2\ncalls_per_run = 50\nrun_timeout = \"3h\"\nci_wait_timeout = \"6h\"\nruns_per_round = 2\n").Builders["api"].Limits.WithDefaults()
		want := config.Limits{
			MaxTurns: 40, MaxBudgetUSD: 2.5, Timeout: config.Duration(25 * time.Minute), MaxDiffLines: 600,
			TasksPerRun: 1, NotesPerRun: 2, CallsPerRun: 50, CheckTimeout: config.Duration(90 * time.Second),
			RunTimeout: config.Duration(3 * time.Hour), CIWaitTimeout: config.Duration(6 * time.Hour), RunsPerRound: 2,
		}
		if got != want {
			t.Errorf("limits = %+v, want %+v", got, want)
		}
		got = parse(t, builderHead+"[builders.api.limits]\nmax_turns = 40\n").Builders["api"].Limits.WithDefaults()
		want = config.DefaultLimits
		want.MaxTurns = 40
		if got != want {
			t.Errorf("limits = %+v, want the defaults with max_turns 40", got)
		}
	})
}

// A Builder's table takes rounds_before_approval, a whole number of 1 or
// more, 2 when left out, and written back only where set; one written as
// zero or below is refused. The limits' and the caps' rounds key is refused
// by name, naming rounds_before_approval, and the header names the new key
// and not the old.
func TestTheThresholdIsACharterKeyAndTheRoundsLimitIsRefused(t *testing.T) {
	if got := parse(t, builderHead).Builders["api"]; got.RoundsBeforeApproval != 0 || got.Threshold() != 2 {
		t.Errorf("an entry without the key: %d, threshold %d", got.RoundsBeforeApproval, got.Threshold())
	}
	set := parse(t, builderHead+"rounds_before_approval = 3\n")
	if got := set.Builders["api"]; got.Threshold() != 3 {
		t.Errorf("an entry with the key at 3: threshold %d", got.Threshold())
	}
	raw, err := set.Encode()
	if err != nil || !strings.Contains(string(raw), "rounds_before_approval = 3\n") || parse(t, string(raw)).Builders["api"].Threshold() != 3 {
		t.Errorf("the key is lost in a round trip: %v\n%s", err, raw)
	}
	if !strings.Contains(string(raw), "#   rounds_before_approval = 2") || strings.Contains(string(raw), "rounds, runs_per_round") {
		t.Errorf("the header does not name the threshold in place of the rounds limit:\n%s", raw)
	}
	for name, c := range map[string]struct{ text, want string }{
		"the key at zero":       {builderHead + "rounds_before_approval = 0\n", "rounds_before_approval is zero"},
		"the key below zero":    {builderHead + "rounds_before_approval = -1\n", "rounds_before_approval is -1"},
		"the limits' rounds":    {builderHead + "[builders.api.limits]\nrounds = 4\n", "builder \"api\": limits.rounds is no limit any more"},
		"the caps' rounds":      {builderHead + "[builders.api.caps]\nrounds = 4\n", "builder \"api\": caps.rounds is no limit any more"},
		"the limits' rounds, 0": {builderHead + "[builders.api.limits]\nrounds = 0\n", "rounds_before_approval in the Builder's table"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		}
	}
}

// A Builder's table takes max_builder_lanes_per_repo at 1, which is what a
// table that leaves it out has; 0 and below are refused as a limit's are; more
// than 1 for the order of pull requests it needs; and two tables of one repository that
// name different numbers in the key's own words, one that leaves it out read
// as 1.
func TestTheRepositorysLanesAreACharterKeyOfOneForNow(t *testing.T) {
	second := strings.Replace(apiBuilder, "[builders.api]", "[builders.beside]", 1)
	for name, text := range map[string]string{"left out": builderHead, "at 1": builderHead + "max_builder_lanes_per_repo = 1\n", "at 1 beside one left out": builderHead + "max_builder_lanes_per_repo = 1\n" + second} {
		c := parse(t, text)
		if got := c.Builders["api"].RepoLanes(); got != 1 {
			t.Errorf("%s: %d lanes", name, got)
		}
		raw, err := c.Encode()
		if err != nil || strings.Contains(string(raw), " max_builder_lanes_per_repo = 1\n") != (name != "left out") {
			t.Errorf("%s: the round trip: %v", name, err)
		}
		if !strings.Contains(string(raw), "#   max_builder_lanes_per_repo = 1") {
			t.Errorf("%s: the header does not name the key", name)
		}
	}
	for name, c := range map[string]struct {
		text, want string
		code       cli.ErrorCode
		hint       string
	}{
		"zero":               {builderHead + "max_builder_lanes_per_repo = 0\n", `builder "api": max_builder_lanes_per_repo is zero`, config.CodeRepoLanesRefused, "write 1"},
		"below zero":         {builderHead + "max_builder_lanes_per_repo = -1\n", "max_builder_lanes_per_repo is -1", config.CodeRepoLanesRefused, "write 1"},
		"no whole number":    {builderHead + "max_builder_lanes_per_repo = 1.5\n", "max_builder_lanes_per_repo", "", ""},
		"more than one":      {builderHead + "max_builder_lanes_per_repo = 2\n", "need their pull requests merged in order, which saasy cannot do yet", config.CodeRepoLanesRefused, "write 1"},
		"two numbers":        {builderHead + "max_builder_lanes_per_repo = 2\n" + second + "max_builder_lanes_per_repo = 3\n", "differ in max_builder_lanes_per_repo (2 and 3, 1 when left out)", CodeRepoLanesDiffer, "the same number"},
		"one and one absent": {builderHead + second + "max_builder_lanes_per_repo = 2\n", "differ in max_builder_lanes_per_repo (1 and 2, 1 when left out)", CodeRepoLanesDiffer, "the same number"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		} else if v := cli.ValuesOf(err); v.Code != c.code || !strings.Contains(v.Hint, c.hint) {
			t.Errorf("%s: the refusal's values are %+v; want the code %q and a hint holding %q", name, v, c.code, c.hint)
		}
	}
}

func TestLimitsAreValidatedAtLoad(t *testing.T) {
	for name, c := range map[string]struct{ table, want string }{
		"a limit written as zero":          {"max_turns = 0\n", "limits.max_turns is zero"},
		"a time limit written as zero":     {"timeout = \"0s\"\n", "limits.timeout is zero"},
		"a limit below zero":               {"max_diff_lines = -1\n", "limits.max_diff_lines is below zero"},
		"a time limit below zero":          {"check_timeout = \"-5m\"\n", "limits.check_timeout is below zero"},
		"a budget under one cent":          {"max_budget_usd = 0.001\n", "one cent"},
		"a budget of infinity":             {"max_budget_usd = inf\n", "not a number a run can be held to"},
		"a budget that is not a number":    {"max_budget_usd = nan\n", "not a number a run can be held to"},
		"a time limit with no unit":        {"timeout = 60\n", "not a duration"},
		"a time limit that is not a time":  {"timeout = \"an hour\"\n", "not a duration"},
		"a key the limits table lacks":     {"max_tokens = 5\n", "max_tokens"},
		"a number where a count is wanted": {"tasks_per_run = \"five\"\n", "tasks_per_run"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(builderHead + "[builders.api.limits]\n" + c.table))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

// A Builder's entry takes [builders.<name>.caps], the limits table's keys in
// the same forms, none when absent, and written back only when set. A cap
// written as zero, below zero, or in a form the limits refuse is refused
// with the Builder and the key named; and a Builder whose limits, saasy's
// defaults laid in, pass a cap is refused, naming the key. The header the
// file is written under names the table.
func TestABuildersEntryTakesCaps(t *testing.T) {
	if got := parse(t, builderHead).Builders["api"].Caps; got != (config.Limits{}) {
		t.Errorf("an entry without the table has caps: %+v", got)
	}
	text := builderHead + "[builders.api.limits]\nmax_diff_lines = 3000\n[builders.api.caps]\nmax_turns = 400\nmax_budget_usd = 25\ntimeout = \"2h\"\nmax_diff_lines = 6000\ntasks_per_run = 9\nnotes_per_run = 20\ncalls_per_run = 900\ncheck_timeout = \"30m\"\nrun_timeout = \"6h\"\nci_wait_timeout = \"24h\"\nruns_per_round = 4\n"
	capped := parse(t, text)
	want := config.Limits{
		MaxTurns: 400, MaxBudgetUSD: 25, Timeout: config.Duration(2 * time.Hour), MaxDiffLines: 6000,
		TasksPerRun: 9, NotesPerRun: 20, CallsPerRun: 900, CheckTimeout: config.Duration(30 * time.Minute),
		RunTimeout: config.Duration(6 * time.Hour), CIWaitTimeout: config.Duration(24 * time.Hour), RunsPerRound: 4,
	}
	if got := capped.Builders["api"].Caps; got != want {
		t.Errorf("caps = %+v, want %+v", got, want)
	}
	raw, err := capped.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "[builders.api.caps]") || parse(t, string(raw)).Builders["api"].Caps != want {
		t.Errorf("the caps are lost in a round trip:\n%s", raw)
	}
	if !strings.Contains(string(raw), "# [builders.<name>.caps]") {
		t.Errorf("the header does not name the caps table:\n%s", raw)
	}
	if bare, _ := parse(t, builderHead).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "caps") {
		t.Errorf("a builder with no caps must be written with none:\n%s", bare)
	}
	if diff := differences(parse(t, builderHead), capped); len(diff) != 1 || !strings.Contains(diff[0], `builder "api" differs in limits, caps`) {
		t.Errorf("caps are not named among the differences: %v", diff)
	}

	for name, c := range map[string]struct{ table, want string }{
		"a cap written as zero":            {"[builders.api.caps]\nmax_turns = 0\n", `builder "api": caps.max_turns is zero`},
		"a time cap written as zero":       {"[builders.api.caps]\nrun_timeout = \"0s\"\n", `builder "api": caps.run_timeout is zero`},
		"a cap below zero":                 {"[builders.api.caps]\nmax_diff_lines = -1\n", `builder "api": caps.max_diff_lines is below zero`},
		"a time cap with no unit":          {"[builders.api.caps]\ntimeout = 60\n", "not a duration"},
		"a key the caps table lacks":       {"[builders.api.caps]\nmax_tokens = 5\n", "builders.api.caps.max_tokens"},
		"a key written with a capital":     {"[builders.api.caps]\nMax_Turns = 9\n", "written with a capital letter"},
		"a default past its cap":           {"[builders.api.caps]\nmax_turns = 100\n", `builder "api": limits.max_turns is 300 (saasy's default, the table leaving the key out), past its cap of 100`},
		"a limit of the Builder's past it": {"[builders.api.limits]\nmax_diff_lines = 900\n[builders.api.caps]\nmax_diff_lines = 800\n", `builder "api": limits.max_diff_lines is 900, past its cap of 800`},
		"a bound past its cap":             {"[builders.api.caps]\nrun_timeout = \"1h\"\n", "limits.run_timeout is 2h0m0s (saasy's default"},
		"the runs of a round past its cap": {"[builders.api.limits]\nruns_per_round = 5\n[builders.api.caps]\nruns_per_round = 4\n", `builder "api": limits.runs_per_round is 5, past its cap of 4`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(builderHead + c.table))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
	// Both written and default limits may equal their caps.
	parse(t, builderHead+"[builders.api.limits]\nmax_diff_lines = 900\n[builders.api.caps]\nmax_diff_lines = 900\nmax_turns = 300\nrun_timeout = \"2h\"\n")
}

const twoBuilders = builderHead +
	"contract_paths = [\"proto\", \"api/openapi.yaml\"]\ncontract_check = \"make contract\"\nconsumers = [\"web\"]\n" +
	"[builders.web]\nremote = \"git@example.invalid:org/web.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n"

// Contract paths, the check, and the dependency map are the Builder's keys;
// the level is derived.
func TestContractConfigAndDerivedLevel(t *testing.T) {
	c := parse(t, twoBuilders)
	api, web := c.Builders["api"], c.Builders["web"]
	if api.ContractLevel() != config.ContractEnforced || web.ContractLevel() != config.ContractDocumented {
		t.Errorf("levels = %s and %s, want enforced and documented", api.ContractLevel(), web.ContractLevel())
	}
	for file, want := range map[string]bool{
		"proto/user.proto": true, "proto/v2/a/b.proto": true, "api/openapi.yaml": true,
		"proto": true, "protobuf/x.proto": false, "api/openapi.yaml.bak": false, "api/other.yaml": false, "README.md": false,
	} {
		if got := api.UnderContractPath(file); got != want {
			t.Errorf("UnderContractPath(%q) = %v, want %v", file, got, want)
		}
	}
	if problems := c.Builders.ContractProblems(); len(problems) != 0 {
		t.Errorf("a project set up whole has no problems: %v", problems)
	}
}

// A repo with paths but no check command is reported as misconfigured, not
// silently treated as documented.
func TestPathsWithoutACheckAreMisconfigured(t *testing.T) {
	c := parse(t, strings.Replace(twoBuilders, "contract_check = \"make contract\"\n", "", 1))
	if level := c.Builders["api"].ContractLevel(); level != config.ContractMisconfigured {
		t.Errorf("level = %s, want misconfigured", level)
	}
	problems := c.Builders.ContractProblems()
	if len(problems) != 1 || !strings.Contains(problems[0], `builder "api"`) || !strings.Contains(problems[0], "no contract_check") {
		t.Errorf("problems = %v, want the builder named with what is missing", problems)
	}
	c = parse(t, strings.Replace(twoBuilders, "contract_paths = [\"proto\", \"api/openapi.yaml\"]\n", "", 1))
	if problems = c.Builders.ContractProblems(); len(problems) != 1 || !strings.Contains(problems[0], "no contract_paths") {
		t.Errorf("a check with no paths is reported too: %v", problems)
	}
}

func TestContractConfigIsValidated(t *testing.T) {
	for name, c := range map[string]struct{ from, to, want string }{
		"an absolute contract path":      {`"proto"`, `"/proto"`, "relative"},
		"a contract path that climbs":    {`"proto"`, `"../proto"`, "plainly"},
		"a contract path with a pattern": {`"proto"`, `"proto/*.proto"`, "plain path"},
		"a contract path given twice":    {`"proto"`, `"api/openapi.yaml"`, "twice"},
		"an empty contract path":         {`"proto"`, `""`, "empty"},
		"a consumer that is not there":   {`consumers = ["web"]`, `consumers = ["mobile"]`, "not a registered builder"},
		"a builder as its own consumer":  {`consumers = ["web"]`, `consumers = ["api"]`, "the builder itself"},
		"a consumer listed twice":        {`consumers = ["web"]`, `consumers = ["web", "web"]`, "twice"},
		"a check of white space":         {`"make contract"`, `"  "`, "white space"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(strings.Replace(twoBuilders, c.from, c.to, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

// The Architect's [architect] table names the exact model ID; an alias is
// refused at the charter's check, naming it, and an exact ID taken. Each row
// writes the effort, which the table requires
// (TestTablesAndOverridesNameEntries).
func TestModelsAreExactIDs(t *testing.T) {
	if _, err := Parse([]byte(headBare + apiBuilder + "[architect]\nmodel = \"opus\"\neffort = \"xhigh\"\n")); err == nil || !strings.Contains(err.Error(), `[architect] model "opus" is an alias claudecode documents`) {
		t.Errorf("an alias in [architect]: %v", err)
	}
	if _, err := Parse([]byte(headBare + apiBuilder + "[architect]\nmodel = \"claude-opus-5-5\"\neffort = \"xhigh\"\n")); err != nil {
		t.Errorf("an exact ID in [architect]: %v", err)
	}
}

// private_words is read, written back, and held to what the leak scan can
// find; the reserved examples' prefix is no project's; and the header says
// both.
func TestPrivateWordsAreReadAndCheckedAndTheExamplesPrefixIsRefused(t *testing.T) {
	c := parse(t, head+"private_words = [\"zorblax\", \"a host\"]\n"+apiBuilder)
	if strings.Join(c.PrivateWords, "|") != "zorblax|a host" {
		t.Errorf("private words = %q", c.PrivateWords)
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); strings.Join(again.PrivateWords, "|") != "zorblax|a host" {
		t.Errorf("after a round trip: %q", again.PrivateWords)
	}
	for _, says := range []string{"# private_words = [", "never ex, the reserved examples'", "lowercase letters or\n#                                # digits, the first a letter"} {
		if !strings.Contains(string(raw), says) {
			t.Errorf("the header does not say %q", says)
		}
	}
	if bare, _ := parse(t, builderHead).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "private_words") {
		t.Error("a charter with no private words is written with none")
	}
	for name, c := range map[string]struct{ text, want string }{
		"the examples' prefix":              {strings.Replace(builderHead, `ticket_prefix = "sv"`, `ticket_prefix = "ex"`, 1), "reserved examples' prefix"},
		"an empty private word":             {head + "private_words = [\"\"]\n", "empty word"},
		"a private word of two lines":       {head + "private_words = [\"two\\nlines\"]\n", "line break"},
		"a private word twice":              {head + "private_words = [\"zorblax\", \"ZorBlax\"]\n", "one word twice"},
		"private words that are not a list": {head + "private_words = \"zorblax\"\n", "cannot be read"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// [mirror] names the public repository and the Builder whose repository is
// published, and both round-trip; a charter without it has none and writes
// none. A remote that does not parse, one on another host than github.com, a
// Builder's own (by its key, however it is spelled), a Builder the charter
// does not name, and the table with one key alone are each refused.
func TestTheMirrorNamesAPublicRepositoryOnGitHubAndABuilder(t *testing.T) {
	const gh = "[builders.api]\nremote = \"git@github.com:org/api.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n"
	mirror := func(remote, builder string) string {
		return head + "[mirror]\nremote = \"" + remote + "\"\nbuilder = \"" + builder + "\"\n" + gh
	}
	c := parse(t, mirror("https://github.com/org/api-public", "api"))
	if c.Mirror != (Mirror{Remote: "https://github.com/org/api-public", Builder: "api"}) {
		t.Errorf("mirror = %+v", c.Mirror)
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); again.Mirror != c.Mirror {
		t.Errorf("after a round trip: %+v", again.Mirror)
	}
	if bare, _ := parse(t, head+gh).Encode(); parse(t, string(bare)).Mirror != (Mirror{}) || strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "[mirror]") {
		t.Errorf("a charter with no mirror is written with one:\n%s", bare)
	}
	for name, c := range map[string]struct{ text, want string }{
		"a remote that does not parse":   {mirror("/srv/public.git", "api"), "names no code host"},
		"a remote on another host":       {mirror("https://gitlab.com/org/api-public", "api"), "the publishing App is a GitHub App"},
		"the Builder's own":              {mirror("https://github.com/ORG/API.git", "api"), "builder \"api\"'s own repository"},
		"a Builder the charter lacks":    {mirror("https://github.com/org/api-public", "web"), "builder \"web\" is not a Builder"},
		"a remote and no Builder":        {head + "[mirror]\nremote = \"https://github.com/org/api-public\"\n" + gh, "give both"},
		"a key the table does not have":  {head + "[mirror]\nremote = \"https://github.com/org/p\"\nbuilder = \"api\"\nbranch = \"main\"\n" + gh, "mirror.branch"},
		"a Builder and no public remote": {head + "[mirror]\nbuilder = \"api\"\n" + gh, "give both"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// shadow_usage_max is read, its default where left out (50%), and one out of
// its range is refused naming it; shadows_per_window is read and warned of as
// a key that limits nothing, [[shadow_batch]] tables doing so, and one below
// 0 is refused saying the same.
func TestTheShadowsLimitsAreTheCharters(t *testing.T) {
	c, err := Parse([]byte(head + apiBuilder))
	if err != nil || c.ShadowUsage() != 50 || len(c.warnings()) != 0 {
		t.Errorf("left out: %d, %q, %v", c.ShadowUsage(), c.warnings(), err)
	}
	c, err = Parse([]byte(head + "shadows_per_window = 3\nshadow_usage_max = 70\n" + apiBuilder))
	if err != nil || c.ShadowUsage() != 70 || !slices.Equal(c.warnings(), []string{"charter.toml holds shadows_per_window = 3, which no longer limits shadows: [[shadow_batch]] tables do, and the line can be removed"}) {
		t.Errorf("set: %d, %q, %v", c.ShadowUsage(), c.warnings(), err)
	}
	for keys, want := range map[string]string{
		"shadows_per_window = -1\n": "shadows_per_window is -1, and the key limits nothing now: [[shadow_batch]] tables limit shadows, so the line can be removed",
		"shadow_usage_max = 101\n":  "shadow_usage_max is 101: it is a share of each usage window in percent, 1 to 100 (50 left out)",
		"shadow_usage_max = -5\n":   "shadow_usage_max is -5: it is a share",
	} {
		if _, err := Parse([]byte(head + keys + apiBuilder)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", strings.TrimSpace(keys), err)
		}
	}
}
