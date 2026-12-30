//go:build integration

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
	"github.com/saasyville/saasy-cli/internal/runner/codex"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// ruledStudio are the studio's two files that hold its rules: the rules' text,
// and each rule of ids written for roles.
func ruledStudio(text, roles string, ids ...string) map[string]string {
	var table strings.Builder
	for _, id := range ids {
		table.WriteString("[[rule]]\nid = \"" + id + "\"\nroles = [" + roles + "]\n")
	}
	return map[string]string{config.StudioRulesFile: text, config.StudioRuleRolesFile: table.String()}
}

// studioRepo is the scratch's studio as the machine's commands hold it.
func (s *scratch) studioRepo() vcs.Repo {
	return vcs.Repo{Dir: s.p.Studio("proj"), Name: "architect", Email: "architect@host-a", Held: true}
}

// studioCommit commits files to the scratch's studio, a repository from here
// on, and returns the commit. It is not the one last synced: no run takes a
// rule from it.
func (s *scratch) studioCommit(files map[string]string) string {
	s.t.Helper()
	repo := s.studioRepo()
	if !isDir(filepath.Join(repo.Dir, ".git")) {
		repo = s.studio()
	}
	for name, text := range files {
		writeStudio(s.t, repo.Dir, name, text)
	}
	if _, err := repo.Commit(s.t.Context(), "the project's rules"); err != nil {
		s.t.Fatal(err)
	}
	head, err := repo.Head(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return head
}

// rulesInForce commits the rules to the scratch's studio and keeps the commit
// as the one this machine last synced the studio at, as studio sync does, and
// returns it.
func (s *scratch) rulesInForce(text, roles string, ids ...string) string {
	s.t.Helper()
	commit := s.studioCommit(ruledStudio(text, roles, ids...))
	if err := s.studioRepo().KeepCommit(s.t.Context(), studioindex.SyncedRef, commit); err != nil {
		s.t.Fatal(err)
	}
	return commit
}

// townWords is one rule of the project's, in the words given.
func townWords(words string) string { return "- **Words** (`town-words`). " + words + "\n" }

// turnOff turns off, in the scratch's charter as it stands, the default rules
// of ids.
func (s *scratch) turnOff(ids ...string) {
	s.t.Helper()
	held, err := os.ReadFile(filepath.Join(s.p.Charter("proj"), "charter.toml"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.charterCommit(map[string]string{"charter.toml": string(held) + "\n[rules]\noff = [\"" + strings.Join(ids, "\", \"") + "\"]\n"}, "rules turned off")
}

// inOrder holds the instructions a launch writes from spec to their order: the
// Builder's instructions, the default rules, the project's, the repository's
// own files, the safety rules, and the run's bounds.
func inOrder(t *testing.T, name string, spec runner.RunSpec) {
	t.Helper()
	text, err := runner.Instructions(spec, spec.SkillList)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	last := -1
	for _, part := range []string{"You are the Builder", "(`saasy-the-codes-way`)", "(`town-words`)", "The repository's own line.", "(`saasy-keep-the-tests`)", "## This run's bounds"} {
		at := strings.Index(text, part)
		if at <= last {
			t.Errorf("%s: %q stands at %d, after a part at %d:\n%s", name, part, at, last, text)
		}
		last = at
	}
}

// A new run and a round are each given the rules in force when they start, in
// their three groups, and name the commit of the project's in their records. A
// run reads them once: the check before its claim, its record, and its launch
// hold the same rules, though the studio is synced between them, and the next
// run, a round, has the ones synced since. A rule committed to the studio and
// not synced is in neither.
func TestARunReadsItsRulesOnceAndItsRecordNamesTheirCommit(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, map[string]string{"AGENTS.md": "The repository's own line.\n"}, "")
	first := s.rulesInForce(townWords("As first written."), `"builder"`, "town-words")
	second := ""
	var checked runner.RunSpec
	s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
		if checked = spec; second == "" {
			second = s.rulesInForce(townWords("As reworded."), `"builder"`, "town-words")
		}
		return spec, nil
	}
	tk, _, rec := gateFailed(t, s, threeLines(t))
	given := s.session.spec
	if second == "" || second == first {
		t.Fatal("the studio was not synced while the run was set up: the test shows nothing")
	}
	if rec.RulesCommit != first || !strings.Contains(given.Rules.Project, "As first written.") || checked.Rules != given.Rules {
		t.Errorf("the run's record names the rules of %q, want %s; its check had\n%+v\nand its launch\n%+v", rec.RulesCommit, first, checked.Rules, given.Rules)
	}
	inOrder(t, "a new run", given)

	s.studioCommit(ruledStudio(townWords("Not synced."), `"builder"`, "town-words"))
	s.ready(tk.ID)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n") }
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || res.Round != 1 {
		t.Fatalf("the round: %+v, %v", res, err)
	}
	given = s.session.spec
	if rec := s.record(res.RunID); rec.RulesCommit != second || !strings.Contains(given.Rules.Project, "As reworded.") || strings.Contains(given.Rules.Project, "first written") {
		t.Errorf("the round's record names the rules of %q, want %s; it was given\n%s", rec.RulesCommit, second, given.Rules.Project)
	}
	inOrder(t, "a round", given)
}

// Every run of a shadow is given the rules its first real run was: neither a
// sync of the studio nor a default rule the charter turns off since reaches its
// first run or a later one, and each record names the real run's commit, a gate
// judged again's among them. A run of another ticket has the rules as they are
// now, so the change was there to reach the shadow. The bounds name the
// shadow's Builder's own contract paths.
func TestEveryRunOfAShadowIsGivenItsFirstRealRunsRules(t *testing.T) {
	t.Parallel()
	s := newScratch(t, map[string]string{"AGENTS.md": "The repository's own line.\n"})
	first := s.rulesInForce(townWords("As first written."), `"builder"`, "town-words")
	tk, real := s.shadowed()
	was := s.session.spec.Rules
	if real.RulesCommit != first || !strings.Contains(was.Project, "As first written.") || !strings.Contains(was.Default, "(`saasy-one-home`)") {
		t.Fatalf("the real run's rules, of commit %q: %+v", real.RulesCommit, was)
	}
	second := s.rulesInForce(townWords("As reworded."), `"builder"`, "town-words")
	s.turnOff("saasy-one-home")

	given := func(name string, res Result) {
		t.Helper()
		spec, rec := s.session.spec, s.record(res.RunID)
		if spec.RunID != res.RunID || spec.Rules != was || rec.RulesCommit != first {
			t.Errorf("%s names the rules of %q, want %s, and was given\n%+v\nwant\n%+v", name, rec.RulesCommit, first, spec.Rules, was)
		}
		inOrder(t, name, spec)
	}
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	given("a shadow's first run", res)

	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on the base\n") }
	s.session.result = atTurns
	res, _ = s.driver.Shadow(t.Context(), tk.ID, "web")
	given("a shadow's later run", res)
	if rec := s.record(res.RunID); rec.ShadowContinues == "" || !CapEnded(rec) {
		t.Fatalf("the later run did not end at its turns: %+v", rec)
	}

	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
		t.Fatal(err)
	}
	res, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	if err != nil || s.record(res.RunID).RulesCommit != first {
		t.Errorf("the shadow's gate judged again names the rules of %q, want %s: %v", s.record(res.RunID).RulesCommit, first, err)
	}

	s.session.work, s.session.result = goodWork(t), nil
	s.landed(tk.ID)
	if res, err = s.driver.Run(t.Context(), s.ticket(goodBody).ID); err != nil {
		t.Fatal(err)
	}
	if now := s.session.spec.Rules; s.record(res.RunID).RulesCommit != second || !strings.Contains(now.Project, "As reworded.") || strings.Contains(now.Default, "(`saasy-one-home`)") {
		t.Errorf("a run that starts now, naming the rules of %q, want %s, was given\n%+v", s.record(res.RunID).RulesCommit, second, now)
	}
}

// Rules in force that hold an ID a rule of saasy's own once had, which a sync
// of today refuses, stop no run: a run starts and is given them, and so does a
// shadow of it, which reads them at the real run's commit.
func TestARunAndItsShadowStartOnRulesWithAnIDThatWasSaasysOwn(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	text := "- **Reverses** (`what-it-reverses`). The project's own.\n- **The code** (`the-codes-way`). The project's too.\n"
	commit := s.rulesInForce(text, `"builder"`, "what-it-reverses", "the-codes-way")
	tk, real := s.shadowed()
	if got := s.session.spec.Rules.Project; !strings.HasSuffix(got, text) || real.RulesCommit != commit {
		t.Errorf("the run, naming the rules of %q, want %s, was given\n%s", real.RulesCommit, commit, got)
	}
	s.rulesInForce(townWords("In force now."), `"builder"`, "town-words")
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.session.spec; got.RunID != res.RunID || !strings.HasSuffix(got.Rules.Project, text) || s.record(res.RunID).RulesCommit != commit {
		t.Errorf("the shadow, naming the rules of %q, want %s, was given\n%s", s.record(res.RunID).RulesCommit, commit, got.Rules.Project)
	}
}

// A shadow whose real run's record names no commit of the rules, one from
// before records did or of a project that had none in force, is given what a
// run starting now is, and its own record names that commit.
func TestAShadowOfARunThatNamesNoRulesIsGivenThoseInForce(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	if real.RulesCommit != "" {
		t.Fatalf("the real run names the rules of %q, in a project with none", real.RulesCommit)
	}
	now := s.rulesInForce(townWords("In force now."), `"builder"`, "town-words")
	s.turnOff("saasy-one-home")
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.session.spec.Rules; s.record(res.RunID).RulesCommit != now || !strings.Contains(got.Project, "In force now.") || strings.Contains(got.Default, "(`saasy-one-home`)") {
		t.Errorf("the shadow names the rules of %q, want %s, and was given\n%+v", s.record(res.RunID).RulesCommit, now, got)
	}
}

// A shadow whose real run's rules cannot be read here starts no session: its
// record is held in its place and says which commit and why, and never takes
// other rules instead.
func TestAShadowWhoseRealRunsRulesCannotBeReadIsHeld(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.rulesInForce(townWords("As first written."), `"builder"`, "town-words")
	tk, real := s.shadowed()
	lost := strings.Repeat("b", 40)
	real.RulesCommit = lost
	if err := s.svc.As(config.ActorSaasy, real.RunID).WriteRun(t.Context(), real); err != nil {
		t.Fatal(err)
	}
	sessions := s.session.launched
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err == nil || s.session.launched != sessions {
		t.Fatalf("the shadow: %+v, %v, %d sessions", res, err, s.session.launched-sessions)
	}
	rec := s.record(res.RunID)
	if rec.Held == nil || rec.Held.Why != ticket.HeldRefused || rec.RulesCommit != "" || rec.Status != ticket.StatusBlocked {
		t.Fatalf("the shadow's record: %+v", rec)
	}
	for name, said := range map[string]string{"the refusal": err.Error(), "the record": rec.Held.Said} {
		testutil.SaysEach(t, name, said, real.RunID, lost, "cannot be read on this machine", "no origin that could bring the commit")
	}
}

// What is counted before the claim is what the launch writes, for a real run
// and a shadow under either harness, by what each harness's own launcher says
// of the run: the longest instructions the check takes are launched as text of
// InstructionsMax bytes, and with one byte more the run is refused before its
// claim. On a Claude subscription account the text names the account's folder
// and the run's ID, and under Codex the names closed in the run's Codex
// folder, which a check not told of them would count short.
func TestARunIsCountedBeforeItsClaimAsItsLaunchWritesIt(t *testing.T) {
	t.Parallel()
	codexed := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`)
	for harness, launcher := range map[string]runner.Instructor{config.VendorClaudeCode: &claudecode.Launcher{}, config.VendorCodex: &codex.Launcher{}} {
		for _, shadow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a shadow %v", harness, shadow), func(t *testing.T) {
				t.Parallel()
				s := newScratch(t, nil)
				subscribed(t, s)
				var tk *ticket.Ticket
				if shadow {
					tk, _ = s.shadowed()
				}
				api, web := testutil.CharterBuilder("api", s.remote, "plain"), strings.Replace(testutil.CharterBuilder("web", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
				if harness == config.VendorCodex {
					codexBuilder(t, s)
					api = strings.Replace(codexed.Replace(api), `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`, 1)
					web = strings.Replace(codexed.Replace(web), `model = "claude-opus-5-5"`, `model = "gpt-6-astra"`, 1)
				}
				var checked runner.RunSpec
				s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
					var err error
					checked, err = launcher.Instructed(spec)
					return checked, err
				}
				// start starts the run with instructions of n bytes of the
				// charter's own.
				start := func(n int) (launched bool, err error) {
					s.charterCommit(map[string]string{
						"charter.toml":                           testutil.CharterHead("sv") + api + web,
						"templates/instructions/builder.md.tmpl": `{{if harness "claudecode" "own"}}{{end}}{{if harness "codex" "own"}}{{end}}` + strings.Repeat("p", n),
					}, fmt.Sprintf("instructions of %d bytes", n))
					before := s.session.launched
					if shadow {
						_, err = s.driver.Shadow(t.Context(), tk.ID, "web")
					} else {
						_, err = s.driver.Run(t.Context(), tk.ID)
					}
					return s.session.launched > before, err
				}
				if !shadow {
					tk = s.ticket(goodBody)
				}
				refused := func(name string, n int) {
					t.Helper()
					if launched, err := start(n); launched || err == nil || !strings.Contains(err.Error(), "Nothing of them is cut") {
						t.Fatalf("%s: launched %v, %v", name, launched, err)
					}
					if shadow {
						if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); err != nil {
							t.Fatal(err)
						}
					} else if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(got.Comments) != 0 {
						t.Errorf("%s: the refused run's ticket is %s, with %d comments", name, got.Status, len(got.Comments))
					}
				}
				refused("instructions of the most bytes alone", runner.InstructionsMax)
				rest := checked
				rest.Instructions = "p"
				text, err := runner.Instructions(rest, rest.SkillList)
				if err != nil {
					t.Fatal(err)
				}
				full := runner.InstructionsMax - (len(text) - 1)
				refused("one byte past the most", full+1)
				if launched, err := start(full); !launched || err != nil {
					t.Fatalf("instructions of the most bytes: launched %v, %v", launched, err)
				}
				// As the launcher writes the run it was handed, not the one checked.
				wrote, err := launcher.Instructed(s.session.spec)
				if err != nil {
					t.Fatal(err)
				}
				if text, err = runner.Instructions(wrote, s.session.spec.SkillList); err != nil || len(text) != runner.InstructionsMax {
					t.Errorf("the launch would write %d bytes, want %d: %v", len(text), runner.InstructionsMax, err)
				}
				if said := runner.Bounds(wrote); harness == config.VendorCodex && len(wrote.RunClosed) == 0 || harness == config.VendorClaudeCode && !strings.Contains(said, wrote.LoginDir+"/session-env/"+wrote.RunID) {
					t.Errorf("the launch's bounds hold nothing of its harness's own, so this shows nothing of it:\n%s", said)
				}
			})
		}
	}
}

// A run refused past the cap is offered the parts of this run that the project
// can shorten, its own skills in the studio among them. A shadow held to the
// commits its real run read its rules at is given those rules whatever is
// changed now, so it is offered neither the project's rules nor a default rule
// turned off.
func TestARunPastTheCapIsOfferedWhatItsProjectCanShorten(t *testing.T) {
	t.Parallel()
	const own, off, rules, skills = "templates/instructions/builder.md.tmpl", "[rules] off", config.StudioRulesFile, "the studio's skills/"
	s := newScratch(t, nil)
	s.rulesInForce(townWords("Plain ones."), `"builder"`, "town-words")
	refused := func(name string, err error, offers ...string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: not refused", name)
		}
		for _, offer := range []string{own, off, rules, skills} {
			if got := strings.Contains(err.Error(), offer); got != slices.Contains(offers, offer) {
				t.Errorf("%s: the refusal says %q: %v\n%v", name, offer, got, err)
			}
		}
	}
	tk, _ := s.shadowed()
	// saasy's own instructions, too long by the skills' list alone.
	s.session.instructed = func(spec runner.RunSpec) (runner.RunSpec, error) {
		spec.SkillList = "\n\n## Skills\n\n" + strings.Repeat("s", runner.InstructionsMax)
		return spec, nil
	}
	other := s.ticket(goodBody)
	s.set(other.ID, func(x *ticket.Ticket) { x.HoldsLane = true }) // or the first, in review, would refuse it
	_, err := s.driver.Run(t.Context(), other.ID)
	refused("a run of a project with rules alone", err, off, rules)
	s.charterCommit(map[string]string{"templates/instructions/builder.md.tmpl": "# The project's own\n"}, "own instructions")
	writeStudio(t, s.p.Studio("proj"), "skills/builder/deploy/SKILL.md", "---\nname: deploy\ndescription: How to deploy.\n---\n\nRead the notes.\n")
	_, err = s.driver.Run(t.Context(), other.ID)
	refused("a run of a project with every part", err, own, off, rules, skills)
	_, err = s.driver.Shadow(t.Context(), tk.ID, "web")
	refused("a shadow held to its real run's rules", err, own, skills)
}

// Both a real run and its shadow are told, in their bounds, the contract paths
// of their own Builder, which nothing closes and the gate alone holds.
func TestTheBoundsOfARunAndItsShadowNameTheirContractPaths(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	if s.session.spec.ContractPaths != nil || strings.Contains(runner.Bounds(s.session.spec), "contract") {
		t.Errorf("a Builder with no contract paths is told of some:\n%s", runner.Bounds(s.session.spec))
	}
	held, err := os.ReadFile(filepath.Join(s.p.Charter("proj"), "charter.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// The Builders of one repository name the same contract.
	text := string(held)
	for _, table := range []string{"[builders.api]\n", "[builders.web]\n"} {
		text = strings.Replace(text, table, table+"contract_paths = [\"schema/\"]\ncontract_check = \"json-schema\"\n", 1)
	}
	s.charterCommit(map[string]string{"charter.toml": text}, "the contract")
	for _, start := range []func() (Result, error){
		func() (Result, error) { return s.driver.Shadow(t.Context(), tk.ID, "web") },
		func() (Result, error) {
			s.landed(tk.ID)
			own, err := s.svc.Create(t.Context(), ticket.Ticket{To: "web", Title: "web's work", Body: goodBody, Level: 2})
			if err != nil {
				t.Fatal(err)
			}
			return s.driver.Run(t.Context(), own.ID)
		},
	} {
		res, err := start()
		if err != nil || s.session.spec.RunID != res.RunID {
			t.Fatalf("%+v, %v", res, err)
		}
		if bounds := runner.Bounds(s.session.spec); !slices.Equal(s.session.spec.ContractPaths, []string{"schema/"}) || !strings.Contains(bounds, "`schema/`") {
			t.Errorf("run %s of builder %s is not told its contract paths:\n%s", res.RunID, res.Builder, bounds)
		}
	}
}
