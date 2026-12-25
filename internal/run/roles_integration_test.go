//go:build integration

package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// keptSpecGate is a gate that keeps the spec it was handed and judges with
// the real one.
type keptSpecGate struct {
	spec *gate.Spec
	real Gater
}

func (g keptSpecGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	*g.spec = spec
	return g.real.Run(ctx, spec)
}

// A Builder commits in its session, and the gate's commands run, as
// builder:<name> at <name>@builders.saasy.invalid: the launch and the gate are
// each handed both. That each launcher and the gate's stage set git's author
// and committer from them is claudecode's
// TestLaunchPassesExactFlagsAndACleanEnvironment, codex's
// TestTheCommandsEnvironmentIsTheRunsOwn, and gate's
// TestTheGatesCommandsCommitAsTheBuilder.
func TestTheSessionAndTheGateAreHandedTheBuildersGitIdentity(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	var judged gate.Spec
	s.driver.Gate = keptSpecGate{spec: &judged, real: s.driver.Gate}
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("Run: %+v, %v", res, err)
	}
	for name, pair := range map[string][2]string{
		"the launch": {s.session.spec.AuthorName, s.session.spec.AuthorEmail},
		"the gate":   {judged.AuthorName, judged.AuthorEmail},
	} {
		if pair[0] != "builder:api" || pair[1] != "api@builders.saasy.invalid" {
			t.Errorf("%s is handed %q <%s>, want builder:api <api@builders.saasy.invalid>", name, pair[0], pair[1])
		}
	}
}

// A run that takes files from the charter says so in one line naming each it
// took, in the order it read them; a run that takes none from the charter
// says no such line. Each run is stopped at its host, after the line and
// before its claim.
func TestARunSaysInOneLineEachFileItTakesFromTheCharter(t *testing.T) {
	t.Parallel()
	stopped := errors.New("the test stops the run at its host")
	said := func(s *scratch) []string {
		t.Helper()
		var lines []string
		s.driver.Say = func(format string, args ...any) {
			if line := fmt.Sprintf(format, args...); strings.Contains(line, "charter") {
				lines = append(lines, line)
			}
		}
		s.driver.Host = func(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
			return nil, codehost.Repo{}, stopped
		}
		if _, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID); !errors.Is(err, stopped) {
			t.Fatalf("the run was not stopped at its host: %v", err)
		}
		return lines
	}

	s := newScratch(t, nil)
	s.charterCommit(map[string]string{
		"templates/instructions/builder.md.tmpl": "# The project's own instructions for {{.Builder.Name}}\n",
		"templates/risk-levels.md":               "# Levels\n\nEverything is level 3 here.\n",
	}, "overrides")
	got := said(s)
	if len(got) != 1 {
		t.Fatalf("a run taking three files from the charter said %q, want one line", got)
	}
	testutil.SaysEach(t, "the line", got[0], "the project's charter")
	// Each file it took, and no other, in the order it read them.
	var named []string
	for _, word := range strings.Fields(got[0]) {
		if word = strings.TrimRight(word, ",."); strings.Contains(word, ".") {
			named = append(named, word)
		}
	}
	if want := []string{"presets/plain.toml", "instructions/builder.md.tmpl", "risk-levels.md"}; !slices.Equal(named, want) {
		t.Errorf("the line names %q, want %q: %s", named, want, got[0])
	}

	s = newScratch(t, nil)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "go")}, "the built-in preset")
	if got := said(s); len(got) != 0 {
		t.Errorf("a run taking nothing from the charter said %q", got)
	}
}

// A Builder's kind changes its instructions' text and the roster entry its table
// names, and nothing else: two Builders alike but for their kind, a code one
// and a contracts one, each with its own entry at one tier, are claimed,
// gated, and recorded alike. Their records, their tickets' comments and
// moves, their pull requests, and their prompts are the same but for each
// run's own names, commits, and times, and the entry's kind.
func TestABuildersKindChangesItsProtocolAndItsEntryAlone(t *testing.T) {
	t.Parallel()
	type ran struct {
		status, instructions string
		rules                runner.Rules
		entry                ticket.RunEntry
		record               map[string]any
		said                 []string
	}
	runAs := func(kind string) ran {
		s := newScratch(t, nil)
		if kind != config.KindCode {
			s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + strings.Replace(testutil.CharterBuilder("api", s.remote, "plain"), `kind = "code"`, `kind = "`+kind+`"`, 1)}, "kind "+kind)
		}
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil {
			t.Fatalf("the run of a %s Builder: %v", kind, err)
		}
		rec, err := s.svc.Store.ReadRun(res.RunID)
		if err != nil {
			t.Fatal(err)
		}
		// Each run's own names, commits, and times.
		own := []string{s.p.Root, "<root>", res.RunID, "<run>", tk.ID, "<ticket>"}
		for _, commit := range []struct{ id, as string }{{rec.BaseCommit, "<base>"}, {rec.VerifiedCommit, "<tip>"}, {rec.CharterCommit, "<charter>"}, {rec.StudioCommit, "<studio>"}} {
			for _, n := range []int{40, 10, 7} {
				if len(commit.id) >= n {
					own = append(own, commit.id[:n], commit.as)
				}
			}
		}
		named := strings.NewReplacer(own...)
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(named.Replace(string(raw))), &record); err != nil {
			t.Fatal(err)
		}
		delete(record, "started_at")
		delete(record, "ended_at")
		delete(record["entry"].(map[string]any), "kind")
		got := s.read(tk.ID)
		said := []string{"status " + got.Status, "prompt " + s.session.spec.Prompt}
		for _, c := range got.Comments {
			said = append(said, "comment by "+c.Author+": "+c.Text)
		}
		said = append(said, s.transitions()...)
		for _, pr := range s.host.opened {
			said = append(said, "pull request "+pr.Head+" into "+pr.Base+": "+pr.Title+"\n"+pr.Body)
		}
		for i := range said {
			said[i] = named.Replace(said[i])
		}
		return ran{status: res.Status, instructions: s.session.spec.Instructions, rules: s.session.spec.Rules, entry: rec.RunEntry, record: record, said: said}
	}
	code, contracts := runAs(config.KindCode), runAs(config.KindContracts)
	if code.status != ticket.StatusInReview || contracts.status != ticket.StatusInReview {
		t.Fatalf("the runs ended %s and %s", code.status, contracts.status)
	}
	if want := (ticket.RunEntry{Role: config.RoleBuilder, Kind: config.KindContracts, Harness: code.entry.Harness, Model: code.entry.Model, Effort: code.entry.Effort}); code.entry.Kind != config.KindCode || contracts.entry != want {
		t.Errorf("the entries: %+v and %+v", code.entry, contracts.entry)
	}
	if strings.Contains(code.instructions, "## Contracts Builder") || !strings.Contains(contracts.instructions, "## Contracts Builder") {
		t.Errorf("the instructions do not follow the kind:\n%s\n----\n%s", code.instructions, contracts.instructions)
	}
	if code.rules != contracts.rules || code.rules.Safety == "" {
		t.Errorf("the rules follow the kind:\n%+v\n----\n%+v", code.rules, contracts.rules)
	}
	if !reflect.DeepEqual(code.record, contracts.record) {
		a, _ := json.MarshalIndent(code.record, "", "  ")
		b, _ := json.MarshalIndent(contracts.record, "", "  ")
		t.Errorf("the records differ but for the kind:\n%s\n----\n%s", a, b)
	}
	if !reflect.DeepEqual(code.said, contracts.said) {
		t.Errorf("the tickets, the moves, the pull requests, or the prompts differ:\n%q\n----\n%q", code.said, contracts.said)
	}
}
