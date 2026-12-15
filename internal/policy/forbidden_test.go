package policy

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/templates"
)

// A Claude Builder's settings deny its file tools edits under every harness's
// agent folder in the clone, as they deny .claude; the boundary closes each to
// every process, a shell's included, at the clone's top and at any depth, its
// name and what is in it, for either runner; and the boundary check tries a
// write under each, at the top and below it. The guard's own refusals of them,
// and of Codex's shapes, are hook's test of this name.
func TestTheGuardReadsCodexsShapes(t *testing.T) {
	deny := readSettings(t, fixture(t)).list(t, "permissions", "deny")
	for _, dir := range []string{".claude", ".codex", ".agents"} {
		if !contains(deny, "Edit(/"+testClone+"/"+dir+"/**)") {
			t.Errorf("a Claude Builder's settings do not deny edits under %s", dir)
		}
	}
	c, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	s, err := fixture(t).SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	probed := append([]string{s.CloneSettings}, s.ClosedWrite...)
	for _, dir := range []string{".claude", ".codex", ".agents"} {
		for _, rule := range []string{testClone + "/" + dir, testClone + "/**/" + dir, testClone + "/**/" + dir + "/**"} {
			if !contains(c.DenyWrite, rule) {
				t.Errorf("the boundary does not close %s to writing", rule)
			}
		}
		for _, probe := range []string{testClone + "/" + dir, testClone + "/.git/objects/" + dir} {
			if !contains(probed, probe) || !contains(s.Expected(), probeClosedWrite+probe) && probe != s.CloneSettings {
				t.Errorf("the boundary check does not try to make or write %s", probe)
			}
		}
	}
	// A clone's protected names in it stay closed beside them.
	if strings.Count(strings.Join(c.DenyWrite, "\n")+"\n", testClone+"/.claude\n") != 1 {
		t.Errorf("the vendor's settings folder is closed other than once: %v", c.DenyWrite)
	}

	// On macOS, whose disk does not mind the case of a name, every closed name
	// is closed in every letter case too, each letter a bracket class, at the
	// top and nested, and the check tries each agent folder in other letters
	// there; elsewhere the rules are as written. The case's rows run whatever
	// the machine.
	defer func(was bool) { SpellEveryCase = was }(SpellEveryCase)
	for _, every := range []bool{true, false} {
		SpellEveryCase = every
		c, err := Confine(fixture(t))
		if err != nil {
			t.Fatal(err)
		}
		s, err := fixture(t).SelfTest(testRoot + "/.boundary-canary-x")
		if err != nil {
			t.Fatal(err)
		}
		cased := map[string]string{".claude": ".[cC][lL][aA][uU][dD][eE]", ".codex": ".[cC][oO][dD][eE][xX]", ".agents": ".[aA][gG][eE][nN][tT][sS]"}
		mixed := map[string]string{".claude": ".ClAuDe", ".codex": ".CoDeX", ".agents": ".AgEnTs"}
		for _, dir := range AgentFolders {
			for _, rule := range []string{testClone + "/" + cased[dir], testClone + "/**/" + cased[dir], testClone + "/**/" + cased[dir] + "/**"} {
				if contains(c.DenyWrite, rule) != every {
					t.Errorf("every case %v: the rule %s is %v", every, rule, contains(c.DenyWrite, rule))
				}
			}
			for _, probe := range []string{testClone + "/" + mixed[dir], testClone + "/.git/objects/" + mixed[dir]} {
				if contains(s.ClosedWrite, probe) != every || contains(s.Expected(), probeClosedWrite+probe) != every {
					t.Errorf("every case %v: the check's probe of %s", every, probe)
				}
			}
		}
		for _, rule := range []string{testClone + "/" + caseClasses(".mcp.json"), testClone + "/**/.[gG][iI][tT]/[hH][oO][oO][kK][sS]/**"} {
			if contains(c.DenyWrite, rule) != every {
				t.Errorf("every case %v: the rule %s", every, rule)
			}
		}
	}
}

// One list of what a Builder never runs, each entry with its reason, from
// which a Codex run's rules/saasy.rules is written: golden, every entry a
// forbidden prefix_rule with its reason as the justification, in a form the
// rules language parses (one file that does not parse drops every rule), and
// an entry the run's preset allows left out and said so. The guard refusing
// from the same list is hook's test of this name.
func TestTheCommandRulesComeFromOneList(t *testing.T) {
	preset, err := LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	got, err := CodexRules(preset)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "codex-rules.golden.rules", []byte(got))

	// Each line is a comment, blank, or one rule of exactly the form Codex
	// 0.164.0 and 0.177.4 read, its strings plain double-quoted ones.
	str := `"(?:[ !#-\[\]-~]|\\\\|\\")*"`
	rule := regexp.MustCompile(`^prefix_rule\(pattern = \[` + str + `(?:, ` + str + `)*\], decision = "forbidden", justification = ` + str + `\)$`)
	rules := 0
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		switch {
		case line == "" || strings.HasPrefix(line, "# "):
		case rule.MatchString(line):
			rules++
		default:
			t.Errorf("a line no rules file holds: %q", line)
		}
	}
	// The go preset lifts its own toolchain's installs, and those alone.
	var lifted []string
	for _, f := range NeverRun {
		if r := preset.Lifts(f); r != "" {
			lifted = append(lifted, strings.Join(f.Words(), " "))
		}
	}
	if want := []string{"go install", "go get"}; !slices.Equal(lifted, want) {
		t.Errorf("the go preset lifts %v, want %v", lifted, want)
	}
	if rules != len(NeverRun)-len(lifted)-len(CodexShells) {
		t.Errorf("%d rules for %d entries, %d of them lifted and %d the guard's alone", rules, len(NeverRun), len(lifted), len(CodexShells))
	}
	for _, f := range NeverRun {
		pattern := `pattern = ["` + strings.Join(f.Words(), `", "`) + `"]`
		line := `prefix_rule(` + pattern + `, decision = "forbidden", justification = "` + f.Reason + `")`
		left := "# left out: " + strings.Join(f.Words(), " ") + ", which the preset allows (Bash(go:*))\n"
		switch name := strings.Join(f.Words(), " "); {
		case slices.Contains(lifted, name) && (!strings.Contains(got, left) || strings.Contains(got, pattern)):
			t.Errorf("%s, which the preset allows, is not left out and said so", name)
		case slices.Contains(CodexShells, name) && (f.GuardOnly == "" || !strings.Contains(got, "# left out: "+name+"; Codex runs every command in it") || strings.Contains(got, pattern)):
			t.Errorf("%s, the shell Codex runs every command in, is not left out and said so", name)
		case !slices.Contains(lifted, name) && !slices.Contains(CodexShells, name) && !strings.Contains(got, line+"\n"):
			t.Errorf("%s is not forbidden with its reason", name)
		}
		if strings.TrimSpace(f.Reason) == "" {
			t.Errorf("%v has no reason", f.Words())
		}
	}
	// The commands a Builder must never run, each in the list.
	for _, want := range [][]string{
		{"git", "push"}, {"git", "pull"}, {"git", "fetch"}, {"git", "remote"}, {"git", "config"}, {"git", "clone"}, {"git", "ls-remote"},
		{"git", "merge"}, {"git", "rebase"}, {"git", "reset"}, {"git", "tag"}, {"git", "clean"}, {"git", "branch", "-D"}, {"git", "checkout", "-b"},
		{"gh"}, {"curl"}, {"wget"}, {"sudo"}, {"su"}, {"npm", "install"}, {"pip", "install"}, {"brew", "install"},
		{"xargs"}, {"env"}, {"timeout"}, {"nohup"}, {"sh"}, {"bash"}, {"python3"},
		{"zsh"}, {"ksh"}, {"dash"}, {"csh"}, {"tcsh"}, {"git", "--no-pager"}, {"git", "-p"}, {"git", "-P"}, {"git", "--paginate"},
	} {
		if !slices.ContainsFunc(NeverRun, func(f Forbidden) bool { return slices.Equal(f.Words(), want) }) {
			t.Errorf("the list does not name %s", strings.Join(want, " "))
		}
	}

	// A preset's own allow rules lift a liftable entry, and never one the
	// guard refuses whatever the preset.
	// A rule narrower than the entry it lifts is said to be.
	node := Preset{Name: "node", Allow: []string{"Bash(npm install --offline)", "Bash(curl:*)", "Bash(git push:*)", "Bash(gh pr list *)", "Bash(npx tsc)", "Bash(yarn add *)", "Bash(pnpm add)"}}
	text, err := CodexRules(node)
	if err != nil {
		t.Fatal(err)
	}
	narrow := "; that rule is narrower than this entry, which is left out whole"
	for _, left := range []string{
		"# left out: npm install, which the preset allows (Bash(npm install --offline))" + narrow,
		"# left out: npx, which the preset allows (Bash(npx tsc))" + narrow,
		"# left out: pnpm add, which the preset allows (Bash(pnpm add))" + narrow,
		"# left out: curl, which the preset allows (Bash(curl:*))",
		"# left out: yarn add, which the preset allows (Bash(yarn add *))",
	} {
		if !strings.Contains(text, left+"\n") {
			t.Errorf("not left out: %s", left)
		}
	}
	for _, kept := range []string{`pattern = ["git", "push"]`, `pattern = ["gh"]`, `pattern = ["npm", "ci"]`, `pattern = ["wget"]`} {
		if !strings.Contains(text, kept) {
			t.Errorf("%s is left out of a preset that does not lift it", kept)
		}
	}

	// A word or reason a rules file is not written with refuses the file.
	for _, bad := range []string{"line\nbreak", "café", "nul\x00"} {
		if _, err := rulesString(bad); err == nil {
			t.Errorf("%q was written into a rules string", bad)
		}
	}
	if q, err := rulesString(`a "quoted" \ word`); err != nil || q != `"a \"quoted\" \\ word"` {
		t.Errorf("quoting: %s, %v", q, err)
	}
}
