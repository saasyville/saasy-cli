package templates

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/markdown"
)

// safetyLines bounds the safety part's lines, a placeholder until the
// instructions' sizes are set: it is rendered after a charter's own
// instructions, which are held to their tier alone, so it stays small.
const safetyLines = 12

// The built-in instructions' version is the one key of instructions.toml, a
// whole number of 1 or more, read strictly; each version's text from 1 on
// is kept as instructions/<version>.md, and nothing else is kept there.
func TestTheInstructionsVersionIsReadStrictlyAndEachVersionsTextIsKept(t *testing.T) {
	version, err := InstructionsVersion()
	if err != nil || version < 1 {
		t.Fatalf("the built-in's version: %d, %v", version, err)
	}
	for text, want := range map[string]string{
		"version = 3\n":            "",
		"version = 0\n":            "a whole number of 1 or more",
		"version = -1\n":           "a whole number of 1 or more",
		"":                         "a whole number of 1 or more",
		"version = 2\nnotes = 1\n": "no other key",
		"version = \"2\"\n":        "instructions.toml",
		"version = 2.5\n":          "instructions.toml",
		"[version]\nnumber = 2\n":  "instructions.toml",
		"version = 2\nversion = 3": "instructions.toml",
	} {
		got, err := ParseInstructionsVersion([]byte(text))
		switch {
		case want == "" && (err != nil || got != 3):
			t.Errorf("%q: %d, %v", text, got, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: %d, %v; want an error saying %q", text, got, err, want)
		}
	}
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, name := range names {
		if rest, ok := strings.CutPrefix(name, KeptInstructionsDir); ok {
			kept = append(kept, rest)
		}
	}
	var want []string
	for v := 1; v <= version; v++ {
		want = append(want, strconv.Itoa(v)+".md")
		if raw, err := KeptInstructions(v); err != nil || len(raw) == 0 {
			t.Errorf("version %d's text: %v", v, err)
		}
	}
	slices.Sort(want)
	if !slices.Equal(kept, want) {
		t.Errorf("the kept texts are %q, want %q", kept, want)
	}
	if _, err := KeptInstructions(version + 1); err == nil || !strings.Contains(err.Error(), "keeps no text") {
		t.Errorf("a version past the built-in's: %v", err)
	}
}

// The built-in instructions are rendered from the project's name and the
// layout alone: every other field of Data set otherwise changes nothing of
// them, so one project's are the same on every machine.
func TestTheBuiltInInstructionsTakeTheProjectsNameAndTheLayoutAlone(t *testing.T) {
	stated, err := Instructions("town", sampleLayout())
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := Read(Set{}, InstructionsFile)
	if err != nil {
		t.Fatal(err)
	}
	full := sample()
	full.Project, full.Layout = "town", sampleLayout()
	full.Home, full.Charter, full.Records, full.DaemonRecords, full.Grants = "/home/x", "/r/charter", "/r/architect/records", "/r/records", []string{"/home/x/code"}
	full.Floor = Floor{DenyWrite: []string{"/r/charter"}, DenyRead: []string{"~/.ssh"}, Deny: []string{"Bash(rm *)"}}
	full.Defaults = Defaults{Deny: []string{"Bash(curl *)"}, Ask: []string{"Bash(brew *)"}}
	full.Ticket, full.Date = Ticket{ID: "ex-0000000", Title: "a title"}, "2030-01-01"
	full.Builder.MaxDiffLines = 400
	all, err := RenderText(InstructionsFile, raw, full)
	if err != nil || string(all) != string(stated) {
		t.Errorf("the instructions read more than the project's name and the layout: %v", err)
	}
	other, err := Instructions("village", sampleLayout())
	if err != nil || string(other) == string(stated) || !strings.HasPrefix(string(other), "# village\n") {
		t.Errorf("another project's name changes nothing: %v", err)
	}
	// A charter's text under the built-in's name, or the safety part's, is
	// never taken: neither is a template a project may override.
	for _, name := range []string{InstructionsFile, SafetyFile, InstructionsVersionFile, KeptInstructionsDir + "1.md"} {
		if Overridable(name) {
			t.Errorf("%s is overridable", name)
		}
	}
	own := With(map[string][]byte{SafetyFile: []byte("## Nothing\n"), InstructionsFile: []byte("# Nothing\n")})
	if got, err := Render(own, InstructionsFile, Data{Project: "town", Layout: sampleLayout()}); err != nil || string(got) != "# Nothing\n" {
		t.Fatalf("the Set's own text is not what Render reads: %q, %v", got, err)
	}
	if got, err := Instructions("town", sampleLayout()); err != nil || string(got) != string(stated) {
		t.Errorf("the instructions took a Set's text: %v", err)
	}
	if got, err := Safety(sample()); err != nil || !strings.Contains(string(got), "saasy-within-the-boundary") {
		t.Errorf("the safety part: %q, %v", got, err)
	}
}

// The safety part is within its bound of lines, with the machine's paths in
// it; every rule of it is in the rule's form with an ID opening with saasy-,
// its rules the boundary's, the credentials', the records', the charter's,
// the Chief's fields', and the Chief's acts', each saying what it holds.
func TestTheSafetyPartIsBoundedAndHoldsSaasysRules(t *testing.T) {
	data := sample()
	data.Charter, data.Records, data.DaemonRecords = "/r/projects/town/charter", "/r/projects/town/architect/records", "/r/projects/town/records"
	safety, err := Safety(data)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(safety), "\n"); lines > safetyLines || !strings.HasSuffix(string(safety), "\n") {
		t.Errorf("the safety part is %d lines, and its bound is %d:\n%s", lines, safetyLines, safety)
	}
	var ids []string
	for _, item := range markdown.Parse(safety).TaggedItems() {
		if !item.Exact || !strings.HasPrefix(item.Code, RulePrefix) {
			t.Errorf("line %d's rule %q is not in the rule's form with saasy's prefix", item.Line, item.Code)
		}
		ids = append(ids, item.Code)
	}
	if want := []string{"saasy-within-the-boundary", "saasy-no-credentials", "saasy-no-record-writes", "saasy-draft-the-charter", "saasy-chiefs-fields", "saasy-chiefs-acts"}; !slices.Equal(ids, want) {
		t.Errorf("the safety part's rules are %q, want %q", ids, want)
	}
	text := strings.Join(strings.Fields(string(safety)), " ")
	for _, says := range []string{
		data.Studio, data.Charter, data.Records, data.DaemonRecords, "`charter-draft/`", "`saasy charter apply`",
		"A refused command or a closed path is a stop or a request to the Chief, never a way around, and no approval is taken around a rule.",
		"Never read the credentials or the logins",
		"Only saasy writes the records",
		"`tests_for_existing_code`, `test_allowance`, `contract_allowance`, `allow_below_tier`, or `approved`, or a limit past the charter's caps",
		"What merges and what may merge on its own, every act on a live outside service, every change to a repository's outside, and every git write and code host tool are the Chief's.",
	} {
		if !strings.Contains(text, says) {
			t.Errorf("the safety part does not say %q:\n%s", says, safety)
		}
	}
	for _, gone := range []string{"studio sync", "delet", "Claude", "Codex"} {
		if strings.Contains(text, gone) {
			t.Errorf("the safety part says %q:\n%s", gone, safety)
		}
	}
}
