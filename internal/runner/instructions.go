package runner

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Rules are the rules a run is given, each group as the run's instructions
// hold it, its heading and its opening words before its rules: Default,
// saasy's default rules, and Project, the project's own, each "" where it has
// none to give; and Safety, saasy's safety rules, without which nothing is
// launched (RunSpec.Validate).
type Rules struct {
	Default string
	Project string
	Safety  string
}

// Shortens is which parts of a run's instructions its project can shorten for
// the run's next start, which the refusal of ones that are too long offers
// (CheckInstructions). Instructions is whether the charter holds its own
// Builder's instructions, Skills whether the run's list holds skills of the
// project's own, and Rules whether the run is given the default rules and the
// project's as they stand now: a shadow held to its real run's is given the
// same ones again whatever is changed since.
type Shortens struct{ Instructions, Skills, Rules bool }

// Instructions is the text a run's session is given as its instructions,
// built here for either harness, in this order: the Builder's instructions,
// rendered for the run's harness (spec.Instructions); the list of the run's
// skills, as the harness's launcher writes it (skills, "" for none); the
// default rules and the project's (spec.Rules); the repository's own
// instruction files as a commit of the base branch holds them
// (spec.RepoFiles, RepoRules), never as the clone does; the safety rules,
// after those files so that none of them speaks last; and the run's bounds
// (Bounds). The Claude launcher passes it as system prompt text; the Codex
// launcher writes it as the run's AGENTS.md. All of it but the repository's
// files is held to InstructionsMax (CheckInstructions); those are passed as
// RepoRules passes them, each whole up to RepoFileMax or named, and never
// refuse the run: they are the owners' to shape.
func Instructions(spec RunSpec, skills string) (string, error) {
	return instructions(spec, skills, RepoRules(spec.RepoFiles))
}

// instructions is Instructions with the repository's files read already.
func instructions(spec RunSpec, skills, repo string) (string, error) {
	if err := CheckInstructions(spec, skills); err != nil {
		return "", err
	}
	return withRepo(spec, skills, repo), nil
}

// withRepo is a run's instructions with repo, the text of the repository's own
// files, in its place, or without it where it is "". The count against the cap
// and the text a session gets are both made here, so that neither can hold a
// part the other leaves out.
func withRepo(spec RunSpec, skills, repo string) string {
	return sections(strings.TrimRight(spec.Instructions, "\n"), skills, spec.Rules.Default, spec.Rules.Project, repo, spec.Rules.Safety, Bounds(spec))
}

// sections sets texts one after another with one blank line between two, a
// text of white space alone left out with its blank line. Of a text's own end
// only the line break that its last line ends in is taken off, which the blank
// line puts back, so that a rule is given to its last character; a text that
// opens with the blank line itself, as the skills' list, the repository's
// files, and the bounds do, is given no other.
func sections(texts ...string) string {
	var b strings.Builder
	for _, text := range texts {
		if strings.TrimSpace(text) == "" {
			continue
		}
		if b.Len() > 0 && !strings.HasPrefix(text, "\n\n") {
			b.WriteString("\n\n")
		}
		b.WriteString(strings.TrimSuffix(text, "\n"))
	}
	return b.String() + "\n"
}

// Instructor is a launcher that says, before a run's claim, what its launch
// writes the run's instructions from. Instructed returns spec with everything
// they take from the launcher: the list of the run's skills, written for its
// harness from the skills under spec.SkillDirs (SkillList); the paths in the
// run directory its boundary opens to writing and those it closes again
// (RunWrites, RunClosed); and the folders the bounds name at the paths the
// launch writes, each link in them resolved. The launch sets the same by the
// same code, so the check before the claim counts the bytes the launch
// writes, as long as spec holds all else the bounds are written from, the
// run's ID and its account's folder among it.
type Instructor interface {
	Instructed(spec RunSpec) (RunSpec, error)
}

// CheckInstructions holds a run's instructions, but for the repository's own
// files, to InstructionsMax: the Builder's instructions, the skills' list, the
// rules of every kind, and the bounds. Past it the run is refused, never cut,
// and the refusal offers what this run's project can shorten (spec.Shortens),
// each with where, and nothing that would not free the run. A run makes the
// check before its claim, over the spec its launcher answers (Instructor);
// Instructions makes it again at the launch.
func CheckInstructions(spec RunSpec, skills string) error {
	n := len(withRepo(spec, skills, ""))
	if n <= InstructionsMax {
		return nil
	}
	var ways []string
	studio := false
	if spec.Shortens.Instructions {
		ways = append(ways, "its own Builder's instructions, the charter's templates/instructions/builder.md.tmpl")
	}
	if spec.Shortens.Rules && spec.Rules.Default != "" {
		ways = append(ways, "saasy's default rules, by turning one off in charter.toml's [rules] off, which turns it off for the Architect too")
	}
	if spec.Shortens.Rules && spec.Rules.Project != "" {
		ways, studio = append(ways, "its own rules, the studio's "+config.StudioRulesFile), true
	}
	if spec.Shortens.Skills {
		ways, studio = append(ways, "its own skills, by the description of each in the studio's "+config.StudioSkillsDir+"/"), true
	}
	mend := "None of these parts is the project's to shorten for this run"
	if len(ways) > 0 {
		mend = "What the project can shorten: " + strings.Join(ways, "; or ")
	}
	if studio {
		mend += ". A change in the studio counts once `saasy studio sync` has run"
	}
	return fmt.Errorf("the run's instructions without the repository's own files (the Builder's instructions, the skills' list, the default rules, the project's rules, the safety rules, and the run's bounds) are %d bytes, over the %d they may be. Nothing of them is cut, so the run is refused. %s", n, InstructionsMax, mend)
}

// boundsShown is how many protected tests the bounds name one by one.
const boundsShown = 20

// Bounds is the instructions' closing section: the run's bounds as its
// RunSpec sets them, which saasy holds whatever the Builder's instructions
// say. It is written here and not in their template, so that a project's own
// version cannot drop it: the folders the session writes, as the boundary
// opens them (policy.Confine), each of the run directory's by its path
// (RunSpec.RunWrites) and on a subscription account each of its account's
// folder's, the protected tests and the folders of the outside's, the contract
// paths, which the gate alone holds and the session would otherwise learn of
// when it fails, the network, and that every refusal is the boundary's. A name
// that is not saasy's is set as code nothing in it can end (cli.CodeSpan).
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
	if len(spec.ContractPaths) > 0 {
		fmt.Fprintf(&b, "- A file under %s is a contract that other repositories may rely on: the gate fails a branch that changes one, unless the ticket's `contract_allowance` names it.\n", spans(spec.ContractPaths))
	}
	if hosts := spec.Preset.Hosts; len(hosts) > 0 {
		fmt.Fprintf(&b, "- Your commands reach no network but the model's own hosts and the ones the preset names, %s.\n", spans(hosts))
	} else {
		b.WriteString("- Your commands reach no network but the model's own hosts: what the work needs was fetched before the session.\n")
	}
	b.WriteString("- Every refusal you meet, a command's, a file's, or a host's, is this boundary's. Say it in your summary, and never work around it. Where only the command was refused, an allowed command that does the same read is no way around.")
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
