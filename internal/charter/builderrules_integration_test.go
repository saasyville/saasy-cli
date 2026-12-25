//go:build integration

package charter

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// ruledFor is ruled with each rule written for roles, as its file lists them.
func ruledFor(words, roles string, ids ...string) map[string]string {
	files := ruled(words, ids...)
	files[config.StudioRuleRolesFile] = strings.ReplaceAll(files[config.StudioRuleRolesFile], `"architect"`, roles)
	return files
}

// builderRules are the rules a run that starts now on the machine is given.
func (m *machine) builderRules() BuilderRules {
	m.t.Helper()
	rules, err := m.open().BuilderRules(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	return rules
}

// A run is given the project's rules for a Builder of the commit this machine
// last synced the studio at, and that commit's ID with them: a rule edited in
// the studio's folder, committed there, or fetched is in no run until its
// commit is the one kept. What the charter's own architect/AGENTS.md holds, a
// default rule, a safety rule, or one of the project's, by its ID, leaves
// nothing out.
func TestARunIsGivenTheProjectsRulesOfTheCommitLastSynced(t *testing.T) {
	m, _ := seeded(t, base+api)
	studioRemote := testutil.BareRemote(t)
	first := pushStudio(t, studioRemote, ruledFor("As first written.", `"architect", "builder"`, "town-words", "town-hours"))
	studio := m.withStudio(studioRemote)
	m.keep(studio, first)
	was := m.builderRules()
	if got := ruleIDsOf(was.Project); was.Commit != first || !slices.Equal(got, []string{"town-words", "town-hours"}) || !strings.Contains(was.Project, "As first written.") {
		t.Fatalf("the project's rules %q, of commit %q, want those of %s:\n%s", got, was.Commit, first, was.Project)
	}

	held := "# Town\n\n"
	for _, id := range []string{"town-words", "saasy-one-home", "saasy-the-codes-way", "saasy-keep-the-tests"} {
		held += "- **Ours** (`" + id + "`). In the Architect's file.\n"
	}
	m.write(ArchitectInstructions, held)
	m.commit("the project's own instructions")
	if now := m.builderRules(); now != was {
		t.Errorf("what the Architect's own file holds changed a run's rules:\n%+v\nwant\n%+v", now, was)
	}

	if err := os.WriteFile(filepath.Join(studio.Dir, config.StudioRulesFile), []byte(ruled("A draft.", "town-words", "town-hours")[config.StudioRulesFile]), 0o644); err != nil {
		t.Fatal(err)
	}
	if now := m.builderRules(); now != was {
		t.Errorf("a rule edited and not synced reached a run:\n%s", now.Project)
	}
	testutil.Git(t, studio.Dir, "commit", "-q", "-am", "by hand")
	if now := m.builderRules(); now != was {
		t.Errorf("a rule committed and not synced reached a run:\n%s", now.Project)
	}
	second := pushStudio(t, studioRemote, ruledFor("As reworded.", `"builder"`, "town-words"))
	if err := studio.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now := m.builderRules(); now != was {
		t.Errorf("a rule fetched and not synced reached a run:\n%s", now.Project)
	}
	m.keep(studio, second)
	if now := m.builderRules(); now.Commit != second || !slices.Equal(ruleIDsOf(now.Project), []string{"town-words"}) || !strings.Contains(now.Project, "As reworded.") {
		t.Errorf("once its commit is kept, a run is given the rules of %q:\n%s", now.Commit, now.Project)
	}
}

// Where the rules in force are not known, a studio whose last commit holds
// some and no commit kept, one kept that the clone does not hold, or one whose
// rules do not read, a run is given none and the error is the one that says
// so. A project whose studio is no repository here, and one whose last commit
// holds no rules' folder, have no rules of their own and no commit to name,
// and refuse nothing; a commit kept that holds none is named.
func TestARunsRulesNotKnownAreAnErrorAndNoRulesAreNot(t *testing.T) {
	m, _ := seeded(t, base+api)
	bare := m.builderRules()
	if bare.Project != "" || bare.Commit != "" || bare.Default == "" || bare.Safety == "" {
		t.Errorf("a project with no studio here: %+v", bare)
	}
	studioRemote := testutil.BareRemote(t)
	none := pushStudio(t, studioRemote, map[string]string{"blueprints/index.md": "# Studio\n"})
	studio := m.withStudio(studioRemote)
	if got := m.builderRules(); got != bare {
		t.Errorf("a studio with no rules and no commit kept: %+v", got)
	}
	m.keep(studio, none)
	if got := m.builderRules(); got.Project != "" || got.Commit != none {
		t.Errorf("a commit kept that holds no rules: %+v, want it named, %s", got, none)
	}

	good := pushStudio(t, studioRemote, ruledFor("In force.", `"builder"`, "town-words"))
	broken := pushStudio(t, studioRemote, map[string]string{config.StudioRulesFile: "- no ID\n"})
	if err := studio.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, studio.Dir, "reset", "-q", "--hard", good)
	ref := filepath.Join(studio.Dir, ".git", filepath.FromSlash(studioindex.SyncedRef))
	for name, kept := range map[string]string{"none kept": "", "one the clone does not hold": strings.Repeat("a", 40), "one whose rules do not read": broken} {
		if err := os.WriteFile(ref, []byte(kept+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if kept == "" {
			if err := os.Remove(ref); err != nil {
				t.Fatal(err)
			}
		}
		got, err := m.open().BuilderRules(t.Context())
		var unknown *studioindex.UnknownRulesError
		if !errors.As(err, &unknown) || got != (BuilderRules{}) {
			t.Errorf("%s: %+v, %v; want no rules and what is not known", name, got, err)
			continue
		}
		testutil.SaysEach(t, name, err.Error(), "`saasy studio sync`", kept)
	}
}

// The rules read at two commits are those a run was given that read the
// charter at one and the project's rules at the other, whatever the charter
// turns off and this machine has synced since. The charter's commit is read for
// its [rules] alone, so one with a template at a name it may no longer hold, or
// a key this saasy does not know, is read all the same. A commit that cannot be
// read here is an error that names it and why: the charter's, the studio's, or
// a studio that is no repository here.
func TestTheRulesOfTwoCommitsAreThoseARunThatReadThemWasGiven(t *testing.T) {
	const off = "\n[rules]\noff = [\"saasy-one-home\"]\n"
	m, _ := seeded(t, base+api+off)
	studioRemote := testutil.BareRemote(t)
	first := pushStudio(t, studioRemote, ruledFor("As first written.", `"builder"`, "town-words"))
	studio := m.withStudio(studioRemote)
	m.keep(studio, first)
	was, charterWas := m.builderRules(), m.git("rev-parse", "HEAD")
	if strings.Contains(was.Default, "(`saasy-one-home`)") {
		t.Fatalf("the setup: the rule turned off is given:\n%s", was.Default)
	}

	m.write(File, base+api)
	m.commit("nothing off")
	second := pushStudio(t, studioRemote, ruledFor("As reworded.", `"builder"`, "town-words"))
	if err := studio.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.keep(studio, second)
	ch := m.open()
	if now := m.builderRules(); now == was || !strings.Contains(now.Default, "(`saasy-one-home`)") {
		t.Fatalf("the setup: a run starting now is given what the older one was: %+v", now)
	}
	if got, err := ch.BuilderRulesAt(t.Context(), charterWas, first); err != nil || got != was {
		t.Errorf("the rules of the two commits: %v\n%+v\nwant\n%+v", err, got, was)
	}

	// A charter of before the Builder's instructions had their own name, and one
	// with a key this saasy does not know.
	m.write("templates/protocol.md.tmpl", "You are the Builder.\n")
	m.write(File, "a_newer_key = 1\n"+base+api+off)
	old := m.commit("as it was once written")
	if _, err := m.c.Open(t.Context()); err == nil {
		t.Fatal("the setup: the charter opens")
	}
	if got, err := ch.BuilderRulesAt(t.Context(), old, first); err != nil || got != was {
		t.Errorf("the rules of a charter this saasy does not open: %v\n%+v", err, got)
	}

	lost := strings.Repeat("b", 40)
	for name, c := range map[string]struct {
		charter, studio string
		says            []string
	}{
		"a charter's commit that is not here": {lost, first, []string{"the charter turned off", lost}},
		"a charter's commit with no name":     {"", first, []string{"the charter turned off"}},
		"a studio's commit that is not here":  {charterWas, lost, []string{"the project's rules", "the studio's commit", lost}},
	} {
		got, err := ch.BuilderRulesAt(t.Context(), c.charter, c.studio)
		if err == nil || got != (BuilderRules{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
			continue
		}
		testutil.SaysEach(t, name, err.Error(), append(c.says, "cannot be read on this machine")...)
	}
	if err := os.RemoveAll(filepath.Join(studio.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.BuilderRulesAt(t.Context(), charterWas, first); err == nil {
		t.Error("a studio that is no repository gives the rules of a commit")
	} else {
		testutil.SaysEach(t, "a studio that is no repository", err.Error(), first, "no repository here")
	}
}

// A commit whose rules hold an ID that a rule of saasy's own once had, which a
// sync of today refuses, is read all the same: a studio synced by an older
// saasy may hold one, and its rules are in force. A run that starts now is
// given them, a run given those of an older one's commits too, and the
// workspace holds the Architect's.
func TestACommitsRulesMayHaveAnIDThatWasSaasysOwn(t *testing.T) {
	m, _ := seeded(t, base+api)
	studioRemote := testutil.BareRemote(t)
	ids := []string{"what-it-reverses", "the-codes-way"}
	builtin, err := BuiltinRules()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if !slices.Contains(builtin, id) {
			t.Fatalf("%s is no ID of saasy's, so this shows nothing", id)
		}
	}
	commit := pushStudio(t, studioRemote, ruledFor("The project's own.", `"architect", "builder"`, ids...))
	studio := m.withStudio(studioRemote)
	m.keep(studio, commit)
	was := m.builderRules()
	if got := ruleIDsOf(was.Project); was.Commit != commit || !slices.Equal(got, ids) {
		t.Errorf("a run is given the rules %q of %q, want %q of %s", got, was.Commit, ids, commit)
	}
	if got, err := m.open().BuilderRulesAt(t.Context(), m.git("rev-parse", "HEAD"), commit); err != nil || got != was {
		t.Errorf("the rules of that commit: %v\n%+v\nwant\n%+v", err, got, was)
	}
	m.printed(false, "charter", "sync")
	if got, words := m.projectRulesIn(); !slices.Equal(got, ids) || !strings.Contains(words, "The project's own.") {
		t.Errorf("the workspace holds the project's rules %q, want %q:\n%s", got, ids, words)
	}
}

// The refusal of the project's rules at a commit that cannot be read offers the
// mend of its cause, and no other: a sync of the studio for a commit that is
// not here alone, which brings it once the machine that made it has pushed it,
// where the studio has an origin; by hand for a git folder saasy refuses; the
// studio set up where there is none; and nothing, said so, for a commit no
// origin could bring and for rules that break their form at that commit, which
// never changes.
func TestRulesThatCannotBeReadAtACommitAreMendedByTheirCause(t *testing.T) {
	m, _ := seeded(t, base+api)
	studioRemote := testutil.BareRemote(t)
	good := pushStudio(t, studioRemote, ruledFor("In force.", `"builder"`, "town-words"))
	broken := pushStudio(t, studioRemote, map[string]string{config.StudioRulesFile: "- no ID\n"})
	studio := m.withStudio(studioRemote)
	charterAt, lost := m.git("rev-parse", "HEAD"), strings.Repeat("b", 40)
	const sync, none = "`saasy studio sync` brings", "nothing mends this"
	for _, c := range []struct {
		row, commit string
		cause       func()
		says, not   []string
	}{
		{"a commit that is not here", lost, func() {}, []string{lost, sync, "has pushed it"}, []string{none}},
		{"rules that break their form", broken, func() {}, []string{broken, "break their form", none, "never changes"}, []string{"studio sync"}},
		{"a git folder saasy refuses", good, func() { testutil.Git(t, studio.Dir, "config", "core.fsmonitor", "planted") }, []string{good, "core.fsmonitor"}, []string{"studio sync", none}},
		{"a commit that is not here, and no origin", lost, func() {
			testutil.Git(t, studio.Dir, "config", "--unset", "core.fsmonitor")
			testutil.Git(t, studio.Dir, "remote", "remove", "origin")
			m.c = At(m.p, "town", config.Project{CharterRemote: m.c.Remote})
		}, []string{lost, "no origin", none}, []string{"studio sync"}},
		{"no studio here", good, func() {
			if err := os.RemoveAll(filepath.Join(studio.Dir, ".git")); err != nil {
				t.Fatal(err)
			}
		}, []string{good, "no repository here", "`saasy project add`"}, []string{"studio sync", none}},
	} {
		c.cause()
		rules, err := m.open().BuilderRulesAt(t.Context(), charterAt, c.commit)
		if err == nil || rules != (BuilderRules{}) {
			t.Errorf("%s: %+v, %v", c.row, rules, err)
			continue
		}
		testutil.SaysEach(t, c.row, err.Error(), c.says...)
		for _, words := range c.not {
			if strings.Contains(err.Error(), words) {
				t.Errorf("%s: the refusal says %q, which mends nothing here:\n%v", c.row, words, err)
			}
		}
	}
}

// No file of the workspace the Architect is given holds either of the rules
// written for a Builder alone, which a Builder's run on the same machine is
// given. The safety rules its subagents are given are the ones its AGENTS.md
// ends with (TestADefaultRuleTurnedOffOrHeldIsLeftOut).
func TestTheWorkspaceHoldsNoRuleOfTheBuildersAlone(t *testing.T) {
	m, _ := seeded(t, base+api)
	alone := []string{"saasy-keep-the-tests", "saasy-the-codes-way"}
	given := m.builderRules()
	for _, id := range alone {
		if !slices.Contains(ruleIDsOf(given.Default+"\n"+given.Safety), id) {
			t.Fatalf("a Builder's run is not given %s, so a workspace without it shows nothing:\n%+v", id, given)
		}
	}
	m.printed(false, "charter", "sync")
	agents := m.workspaceFile("AGENTS.md")
	if want := slices.Concat(defaultRulesFor(t, templates.RoleArchitect), []string{"saasy-within-the-boundary"}); !slices.Equal(ruleIDsOf(agents)[:len(want)], want) {
		t.Errorf("the workspace's rules are %q", ruleIDsOf(agents))
	}
	if err := filepath.WalkDir(m.p.Workspace("town"), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, id := range alone {
			if strings.Contains(string(raw), id) {
				t.Errorf("%s holds the Builders' rule %s", path, id)
			}
		}
		return nil
	}); err != nil {
		t.Errorf("the workspace was not read whole: %v", err)
	}
}
