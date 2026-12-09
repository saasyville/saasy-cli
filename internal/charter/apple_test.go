package charter

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// A Claude Builder's table takes apple_build_tools, false where left out and
// written back only when set; a Codex Builder's table with it is refused,
// naming the key and the harness; two tables on one repository that differ
// on it are refused, naming the key, as the outside's keys are; a machine
// that is not macOS refuses a charter that turns it on, naming the key; and
// the header says what it opens and the two promises it weakens. Its
// boundary is policy's TestAppleBuildToolsOpenFivePatternsAndNothingElse.
func TestACharterTakesAppleBuildToolsForAClaudeBuilderOnMacOS(t *testing.T) {
	defer func(was bool) { config.OnMacOS = was }(config.OnMacOS)
	config.OnMacOS = true
	if parse(t, builderHead).Builders["api"].AppleBuildTools {
		t.Error("a table without the key turns Apple's build tools on")
	}
	on := parse(t, builderHead+"apple_build_tools = true\n")
	if !on.Builders["api"].AppleBuildTools {
		t.Error("a table with the key set leaves Apple's build tools off")
	}
	raw, err := on.Encode()
	if err != nil || !parse(t, string(raw)).Builders["api"].AppleBuildTools {
		t.Errorf("the key is lost in a round trip: %v", err)
	}
	if off, _ := parse(t, builderHead).Encode(); strings.Contains(string(off)[strings.Index(string(off), "schema_version = 1"):], "apple_build_tools") {
		t.Errorf("a key never set is written:\n%s", off)
	}
	for _, says := range []string{"#   apple_build_tools = true     # claudecode on macOS alone", "the folders of five\n#                                # patterns, each matching many,", "TemporaryDirectory.*,\n#                                # swbuild.tmp.*", "the swift-*\n#                                # tools, and SWBBuildService. It weakens two\n#                                # promises: a run reaches", "temp folders\n#                                # are its own. Said on every run"} {
		if !strings.Contains(string(raw), says) {
			t.Errorf("the header does not say %q", says)
		}
	}

	codex := strings.Replace(builderHead, `harness = "claudecode"`, `harness = "codex"`, 1)
	codex = strings.Replace(codex, `model = "claude-sonnet-5-5"`, `model = "gpt-6-astra"`, 1)
	if _, err := Parse([]byte(codex)); err != nil {
		t.Fatalf("the Codex table without the key: %v", err)
	}
	if _, err := Parse([]byte(codex + "apple_build_tools = true\n")); err == nil || !strings.Contains(err.Error(), `builder "api": apple_build_tools is a key of a Builder whose harness is "claudecode" alone, and this one's is "codex"`) {
		t.Errorf("a Codex table with the key: %v", err)
	}

	if _, err := Parse([]byte(builderHead + "apple_build_tools = true\n" + onApi("apple_build_tools = true\n"))); err != nil {
		t.Errorf("two tables on one repository that agree: %v", err)
	}
	_, err = Parse([]byte(builderHead + "apple_build_tools = true\n" + onApi("")))
	if err == nil || !strings.Contains(err.Error(), `builders "api" and "api2" are on one repository, example.invalid/org/api, and differ in apple_build_tools (true and false)`) {
		t.Errorf("two tables on one repository that differ: %v", err)
	}
	if _, err := Parse([]byte(builderHead + webBuilder + "apple_build_tools = true\n")); err != nil {
		t.Errorf("a table on another repository is free to differ: %v", err)
	}

	config.OnMacOS = false
	if _, err := Parse([]byte(builderHead + "apple_build_tools = true\n")); err == nil || !strings.Contains(err.Error(), `builder "api": apple_build_tools is true, and this machine is`) {
		t.Errorf("a charter turning it on off macOS: %v", err)
	}
	if _, err := Parse([]byte(builderHead)); err != nil {
		t.Errorf("a charter leaving it off, off macOS: %v", err)
	}
}
