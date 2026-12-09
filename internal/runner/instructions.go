package runner

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Instructions is the text a run's session is given as its instructions,
// built here for either harness, in this order: the Builder protocol,
// rendered for the run's harness (spec.Protocol); the list of the run's
// skills, as the harness's launcher writes it (skills, "" for none); the
// repository's own instruction files as a commit of the base branch holds
// them (spec.RepoFiles, RepoRules), never as the clone does; and last the
// run's bounds (Bounds). The Claude launcher passes it as system prompt text;
// the Codex launcher writes it as the run's AGENTS.md. saasy's own parts are
// held to ProtocolMax (CheckInstructions); the repository's files are passed as
// RepoRules passes them, each whole up to RepoFileMax or named, and never
// refuse the run: they are the owners' to shape.
func Instructions(spec RunSpec, skills string) (string, error) {
	return instructions(spec, skills, RepoRules(spec.RepoFiles))
}

// instructions is Instructions with the repository's files read already.
func instructions(spec RunSpec, skills, rules string) (string, error) {
	if err := CheckInstructions(spec, skills); err != nil {
		return "", err
	}
	return strings.TrimRight(spec.Protocol, "\n") + skills + rules + Bounds(spec) + "\n", nil
}

// Instructor is a launcher that says, before a run's claim, what its launch
// adds to the run's instructions: the list of the run's skills, written for
// its harness from the skills under spec.SkillDirs (RunSpec.SkillList), and
// the paths in the run directory its boundary opens to writing
// (RunSpec.RunWrites). The run checks the instructions with both before its
// claim and carries the list to the launch, so that the two checks judge the
// same text.
type Instructor interface {
	Instructed(spec RunSpec) (skills string, writes []string, err error)
}

// CheckInstructions holds saasy's own parts of a run's instructions, the
// protocol, the skills' list, and the bounds, to ProtocolMax: past it the
// run is refused, never cut. A run makes the check before its claim, with
// the list and the run directory's paths its launcher said (Instructor);
// Instructions makes it again at the launch with the list the run carried.
func CheckInstructions(spec RunSpec, skills string) error {
	n := len(strings.TrimRight(spec.Protocol, "\n")) + len(skills) + len(Bounds(spec)) + 1
	if n > ProtocolMax {
		return fmt.Errorf("saasy's own parts of the run's instructions, the protocol, the skills' list, and the run's bounds, are %d bytes, over the %d they may be. Nothing of them is cut, so the run is refused; the protocol is what a project shortens, in its charter's templates/protocol.md.tmpl", n, ProtocolMax)
	}
	return nil
}

// boundsShown is how many protected tests the bounds name one by one.
const boundsShown = 20

// Bounds is the instructions' closing section: the run's bounds as its
// RunSpec sets them, which saasy's boundary holds whatever the protocol says.
// It is written here and not in the protocol's template, so that a project's
// own template cannot drop it: the folders the session writes, as the
// boundary opens them (policy.Confine), each of the run directory's by its
// path (RunSpec.RunWrites) and on a subscription account each of its
// account's folder's, the protected tests and the folders of the outside's,
// the network, and that every refusal is the boundary's. A name that is not saasy's is set as code
// nothing in it can end (cli.CodeSpan).
func Bounds(spec RunSpec) string {
	var b strings.Builder
	b.WriteString("\n\n## This run's bounds\n\n")
	b.WriteString("saasy runs this session inside a boundary of its own, set before the session started, which nothing in the session changes:\n\n")
	fmt.Fprintf(&b, "- You write in the clone, %s; in the run's temporary folder, `$TMPDIR`; ", cli.CodeSpan(spec.Clone))
	if writes := presetWrites(spec); len(writes) > 0 {
		fmt.Fprintf(&b, "in the preset's folders, %s; ", spans(writes))
	}
	if len(spec.RunWrites) == 0 {
		b.WriteString("and nowhere in the run directory, " + cli.CodeSpan(spec.RunDir))
	} else {
		fmt.Fprintf(&b, "and in the run directory, %s, at %s alone, where the harness keeps its own state for the run", cli.CodeSpan(spec.RunDir), spans(spec.RunWrites))
		if spec.BridgeToken != "" {
			b.WriteString(" and your calls to the bridge go")
		}
		if len(spec.RunClosed) > 0 {
			fmt.Fprintf(&b, ", but for %s, which are closed", spans(spec.RunClosed))
		}
	}
	if spec.LoginDir != "" {
		// A subscription account's folder, which the session runs on, opened by
		// name (policy.LoginOpening): its login's names, the run's history
		// folder, and the session's own folder of session-env/.
		_, writes := policy.LoginOpening(spec.LoginDir, spec.Clone, spec.RunID)
		fmt.Fprintf(&b, "; and in the account's folder, %s, at %s alone, where Claude Code keeps its login and this session's history", cli.CodeSpan(spec.LoginDir), spans(writes))
	}
	if spec.Apple.On() {
		// Apple's build tools' folders of the user's temp folder, which the
		// charter opens to this Builder alone (policy.AppleTools), and
		// Foundation's home in the run directory, which is Foundation's and not
		// the harness's.
		fmt.Fprintf(&b, "; and, for Apple's build tools, in the run directory at %s as well, Foundation's home, which `%s` names, and in the user's temp folder, at %s alone",
			cli.CodeSpan(filepath.Join(spec.RunDir, policy.FoundationHomeFolder)), policy.FoundationHomeEnv, spans(spec.Apple.Openings()))
	}
	b.WriteString(". Nothing else is open to writing.\n")
	// What the boundary closes in the clone's git folder: the hooks and the
	// config, which saasy's own git would run or read outside the session's
	// boundary, and the names that send git to another folder or give its
	// commits another history.
	fmt.Fprintf(&b, "- In the clone's git folder, and in any git folder below it, `hooks` and `config` are closed, and so are %s: what `git add`, `git commit`, `git rm`, and `git mv` write stays open. A clone that holds one of them, or a repository nested in it, is refused at collect.\n", spans(append(append([]string{}, vcs.RedirectFiles...), vcs.RedirectDirs...)))
	switch n := len(spec.Protected); {
	case n == 0:
		b.WriteString("- No test is closed to writes for this run; ")
	case n <= boundsShown:
		fmt.Fprintf(&b, "- These protected tests are closed to writes: %s; ", spans(spec.Protected))
	default:
		fmt.Fprintf(&b, "- These protected tests are closed to writes: %s, and %d more; ", spans(spec.Protected[:boundsShown]), n-boundsShown)
	}
	if len(spec.OutsideTests) == 0 {
		b.WriteString("whatever the boundary closes, the gate fails a branch that changes a test `.saasy/gate.toml` protects, unless the ticket allows it.\n")
	} else {
		fmt.Fprintf(&b, "whatever the boundary closes, the gate fails a branch that changes a test `.saasy/gate.toml` protects, or a test of the repository's outside, under %s, unless the ticket allows it.\n", spans(spec.OutsideTests))
	}
	if hosts := spec.Preset.Hosts; len(hosts) > 0 {
		fmt.Fprintf(&b, "- Your commands reach no network but the model's own hosts and the ones the preset names, %s.\n", spans(hosts))
	} else {
		b.WriteString("- Your commands reach no network but the model's own hosts: what the work needs was fetched before the session.\n")
	}
	b.WriteString("- Every refusal you meet, a command's, a file's, or a host's, is this boundary's. Say it in your summary, and never work around it.")
	return b.String()
}

// presetWrites are the preset's write paths with the run's own folders put
// in for the placeholders a write path may hold; a path the launcher will
// refuse is said as it is written.
func presetWrites(spec RunSpec) []string {
	repl := strings.NewReplacer("{run}", spec.RunDir, "{clone}", spec.Clone, "{cache}", spec.Cache)
	out := make([]string, 0, len(spec.Preset.WritePaths))
	for _, p := range spec.Preset.WritePaths {
		out = append(out, repl.Replace(p))
	}
	return out
}

// spans writes each of items as code (cli.CodeSpan), joined in a sentence.
func spans(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = cli.CodeSpan(s)
	}
	switch len(quoted) {
	case 1:
		return quoted[0]
	case 2:
		return quoted[0] + " and " + quoted[1]
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + ", and " + quoted[len(quoted)-1]
}
