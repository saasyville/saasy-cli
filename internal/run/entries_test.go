package run

import (
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// A ticket's --model or --effort, laid over its Builder's table, is held to
// the charter's roster before the claim, as at filing (Studio.CheckTicket with
// the charter's Place, which Driver.Run hands it). The filing, scheduling, and
// update rows are the ticket's test of this name.
func TestTablesAndOverridesNameEntries(t *testing.T) {
	t.Parallel()
	day := charter.DayOf(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
	roster := &charter.Roster{}
	for _, s := range []string{"builder;code;claudecode;claude-fable-5-1;high", "builder;code;claudecode;claude-opus-5-5;xhigh"} {
		k, err := config.ParseKey(s)
		if err != nil {
			t.Fatal(err)
		}
		e, ok := charter.StartingEntry(k, day)
		if !ok {
			t.Fatalf("%s is not a key of saasy's list", s)
		}
		roster.Entries = append(roster.Entries, e)
	}
	ch := &charter.Charter{Builders: config.Builders{"api": {Harness: config.VendorClaudeCode, Kind: config.KindCode, Model: "claude-fable-5-1", Effort: "high"}}, Roster: roster}
	s := fixtureStudio(t)
	s.Place = ch.Place
	for name, c := range map[string]struct{ model, effort, want string }{
		"no override":                  {"", "", ""},
		"an override the roster holds": {"claude-opus-5-5", "xhigh", ""},
		"an effort alone not there":    {"", "max", "ticket ex-3f9a1c2: its --model or --effort: its entry builder;code;claudecode;claude-fable-5-1;max is not in roster.toml"},
		"an effort its model lacks":    {"claude-opus-4-6", "xhigh", `effort "xhigh" is not one claude-opus-4-6 takes`},
		"an alias":                     {"opus", "", `model "opus" is an alias claudecode documents`},
	} {
		tk := task("api", goodBody)
		tk.Model, tk.Effort = c.model, c.effort
		_, problems := s.CheckTicket(tk)
		if c.want == "" && len(problems) > 0 || c.want != "" && !holds(problems, c.want) {
			t.Errorf("%s: %v; want %q", name, problems, c.want)
		}
	}
}
