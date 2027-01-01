package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Check is one thing judged by running something in a checkout.
// Implementations: CommandCheck, a command that must pass, which is the
// gate's and the machine test's (MachineTest); and antiCheat, one test command
// run on the base commit with the branch's test files laid over it, which is
// RunOnBase's and no gate's. What the gate judges from the diff alone (its
// size, the protected paths) is plain code (run.static) and needs no port.
type Check interface {
	Name() string
	// Run judges the checkout at dir. It never returns an error: a check that
	// could not be judged has failed, and its Result says why.
	Run(ctx context.Context, dir string) Result
}

// The checks, by the name each is reported and recorded under.
const (
	// CheckGateFile is reading the repo's gate settings from the base commit
	// (ReadTesting), and CheckGateFileBranch holding the branch's own, where it
	// touches their files, to what a later claim reads the base's by. A record
	// written before the settings moved to File names them testing-file and
	// testing-file-branch.
	CheckGateFile       = "gate-file"
	CheckGateFileBranch = "gate-file-branch"
	CheckDiffSize       = "diff-size"
	// CheckPaths is the look for paths the branch adds that are another
	// path's double on a disk that ignores case.
	CheckPaths     = "path-collisions"
	CheckProtected = "protected-tests"
	// CheckOutside holds the tests of the repository's outside, under the
	// Builder's outside_test_paths, as CheckProtected holds protected tests.
	CheckOutside = "outside-tests"
	// CheckBoundary is the proof that the sandbox enforces a stage's
	// boundary; it is reported once per stage, under the name of the check
	// the stage is for: boundary-test, boundary-test-tier-1, boundary-lint.
	CheckBoundary = "boundary"
	CheckTest     = "test"
	// CheckTestTier names the checks of the test tiers, each with its number
	// (TierCheck).
	CheckTestTier  = "test-tier"
	CheckLint      = "lint"
	CheckTypecheck = "typecheck"
	CheckContract  = "contract"
	// CheckAntiCheat names the test command's run on the base (RunOnBase), and
	// with "-tier-<n>" after it a tier's. No gate makes them, and the names
	// stay as they are: older run records hold them.
	CheckAntiCheat = "anti-cheat"
	// CheckLeakScan is the scan of the branch's added lines for what public
	// text may not hold (leak.go).
	CheckLeakScan = "leak-scan"
)

// The menders of a failed check (Result.Mend), as the run record names them:
// the work, by a round on its branch (a command that exited with a failure or
// was ended by a signal, two paths that are each other's doubles, a leak
// scan's hit, a contract schema narrowed or that does not compile at the
// branch's commit, the branch's settings file that a later claim would
// refuse, deleted, or added in other letters); the Chief alone (a limit, an
// allowance, the charter, the base branch's settings file, the allow-list
// changed by the branch or at the base one that does not parse, an entry of it
// that matches nothing at the branch's commit or whose file could not be read
// there, a contract schema at the base that does not compile, a command
// stopped at check_timeout); the machine, by the gate run again (a stage or a
// boundary not set up or not proven, a read that failed, a command that could
// not start, reported no status, or whose output was not written in full, or
// that the limit of all the commands together stopped or left unstarted). A
// run on the base marks its failures the same way, and its tests passing there
// are the work's.
const (
	MendWork    = ticket.MendWork
	MendChief   = ticket.MendChief
	MendMachine = ticket.MendMachine
)

// Result is one check's outcome.
type Result struct {
	Check  string `json:"check"`
	Passed bool   `json:"passed"`
	// Skipped is true for a check that was not run, with the reason in
	// Detail. A skipped check has not failed and has not passed either. The
	// gate skips none; a run on the base with nothing to judge does, and a
	// machine test where the settings name no test command.
	Skipped bool `json:"skipped,omitempty"`
	// Command is the command line a command check ran.
	Command string `json:"command,omitempty"`
	// Detail says what was found, in a sentence a person can act on. A
	// failure names the check and, when there is one, the command.
	Detail string `json:"detail"`
	// Mend says who can mend a failed check: MendWork, MendChief, or
	// MendMachine. It is set where the failure is recorded, never told from
	// the check's name, since one name fails both ways (a diff too large is
	// the Chief's limit, one that could not be read the machine's); a passed or
	// skipped check has none.
	Mend string `json:"mend,omitempty"`
	// OutputPath is the check's output file in the run directory.
	OutputPath string        `json:"output_path,omitempty"`
	Duration   time.Duration `json:"duration,omitempty"`
}

// Limits are the two limits of a run that the gate holds.
type Limits struct {
	// MaxDiffLines is the largest diff accepted, added and deleted lines
	// together, a binary file counting as one.
	MaxDiffLines int
	// CheckTimeout is the longest one command may run.
	CheckTimeout time.Duration
}

// LimitsFrom takes the gate's limits from a Builder's config, with the
// default for every key the config leaves out.
func LimitsFrom(l config.Limits) Limits {
	l = l.WithDefaults()
	return Limits{MaxDiffLines: l.MaxDiffLines, CheckTimeout: l.CheckTimeout.Std()}
}

// Repo is what the gate needs from the daemon's git adapter; vcs.BuilderRepo
// is it. Everything the gate knows about a branch comes through here, from
// the daemon's own checkout: the gate never reads the Builder's clone.
type Repo interface {
	Changes(ctx context.Context, c vcs.Collected) ([]vcs.Change, error)
	AddedLines(ctx context.Context, c vcs.Collected, visit func(vcs.AddedLine) error) error
	Paths(ctx context.Context, c vcs.Collected) ([]string, error)
	FilesAt(ctx context.Context, commit string) ([]string, error)
	FileAt(ctx context.Context, commit, path string, max int64) (content []byte, found bool, err error)
	SizeAt(ctx context.Context, commit, path string) (size int64, found bool, err error)
	Snapshot(ctx context.Context, c vcs.Collected, commit, dir string, overlay []string) error
}

// Spec is one gate run: a collected branch and what it is judged by.
type Spec struct {
	// RunID is the run's ID; Root the saasy config root; RunDir the run's
	// directory, where the gate keeps its folder.
	RunID  string
	Root   string
	RunDir string
	// Repo is the Builder's repository as the daemon holds it, and Collected
	// the branch Collect verified.
	Repo      Repo
	Collected vcs.Collected
	// Cache is the project's dependency cache ({cache} in a preset); DenyRead
	// the machine's own denied folders; Preset the Builder's command preset,
	// as loaded. The gate's commands get the preset's toolchain variables and
	// read paths, and caches of their own.
	Cache    string
	DenyRead []string
	Preset   policy.Preset
	// Credentials is the machine's credentials folder, closed to the
	// commands wherever it is; "" names none.
	Credentials string
	// Apple is the user's temp folder, as the run resolved it before its
	// claim, where the Builder's charter turns on Apple's build tools: every
	// stage opens the folders of their five patterns (policy.AppleTools) and a
	// Foundation's home of its own, and says so at its start. The zero value
	// for every other Builder.
	Apple policy.AppleTools
	// ExtraEnv are the variables the Builder's config declares beyond the
	// preset's, as a session gets them.
	ExtraEnv map[string]string
	// AuthorName and AuthorEmail are the git identity a session's commits
	// carry. The gate's commands get the same, so a test that commits behaves
	// in the gate as it did in the session. Both may be empty.
	AuthorName  string
	AuthorEmail string
	// Limits come from the Builder's config (LimitsFrom).
	Limits Limits
	// Allowance is the ticket's test_allowance: the protected test files this
	// run may change. Only a person sets it.
	Allowance []string
	// Contract is the Builder's contract config: its paths and its check
	// command, or config.ContractJSONSchema.
	Contract Contract
	// ContractAllowance is the ticket's contract_allowance: the files under a
	// contract path this run may add, change, or remove. Only a person sets
	// it, and it never takes the breaking-change check away.
	ContractAllowance []string
	// OutsideTests are the Builder's outside_test_paths, the folders of the
	// tests of the repository's outside: a file there is changed or deleted
	// only where Allowance names it, as a protected test is.
	OutsideTests []string
	// TicketPrefix is the project's ticket prefix, PrivateWords the charter's
	// private_words, and OldIDForms its old_id_forms: what the leak scan looks
	// for in the branch's added lines beside ScanList, the studio's exact
	// list, which the run read at its claim from the folder its blueprints are
	// read from, the gate reading no studio. The prefix is required.
	TicketPrefix string
	PrivateWords []string
	OldIDForms   bool
	ScanList     scan.List
	// Progress, when set, is told as a command starts and as each check ends,
	// for whoever watches the run. It decides nothing.
	Progress func(Progress)
	// Lane, when set, is asked for a CI lane once the change alone is judged and
	// commands are left to run, and may wait for one. free gives the lane back,
	// once the last command has ended. Where it errs no command runs, and Run
	// gives its error as it is. Nil waits for nothing.
	Lane func(ctx context.Context, job Job) (free func(), err error)
}

// Progress is one step of a gate run as it happens: a command that is
// starting, with its command line, or a check that has ended, with its
// result.
type Progress struct {
	Check   string
	Started bool
	Line    string
	Result  Result
}

// tell reports a step to whoever watches the run.
func (r *run) tell(p Progress) {
	if r.spec.Progress != nil {
		r.spec.Progress(p)
	}
}

// Contract is a Builder's contract config as the gate uses it.
type Contract struct {
	// Paths are files and folders of the repo other repos depend on.
	Paths []string
	// Check is the breaking-change command, run like any other check, or
	// config.ContractJSONSchema, the gate's own comparison of the JSON Schema
	// files under Paths (schema.go), which is never run as a command.
	Check string
}

// builtIn reports whether the contract's check is the gate's own.
func (c Contract) builtIn() bool { return c.Check == config.ContractJSONSchema }

// ContractFrom takes a Builder's contract config.
func ContractFrom(b config.Builder) Contract {
	return Contract{Paths: b.ContractPaths, Check: strings.TrimSpace(b.ContractCheck)}
}

// Report is what a gate run found.
type Report struct {
	// Passed is true when every check that ran passed. It is false for a
	// gate that could not finish, whatever the reason.
	Passed bool `json:"passed"`
	// Results are the checks in the order they were judged.
	Results []Result `json:"results"`
	// Notes are things the Chief should know that are not failures: no
	// settings file at the base commit, a branch that changes one, a process
	// a command left running.
	Notes []string `json:"notes"`
	// DiffLines is the size of the diff as the limit counts it.
	DiffLines int `json:"diff_lines"`
	// BehaviourLines are the diff's lines, as the limit counts them, in the
	// changed files that are neither test files (the base commit's test_files)
	// nor documents (Document), counted wherever the diff's size is:
	// descriptive, read by no rule. Nil where the gate stopped before it
	// counted the diff.
	BehaviourLines *int `json:"behaviour_lines,omitempty"`
	// TestFiles are the test files the branch modifies or deletes, for the
	// pull request.
	TestFiles []vcs.Change `json:"test_files"`
	// ProtectedAdded are the files the branch adds under a protected path.
	// Adding one needs no allowance, and it is listed for the reviewer all
	// the same: a file added beside a regression test can change what that
	// test does.
	ProtectedAdded []string `json:"protected_added"`
	// OutsideAdded are the files the branch adds under an outside's test
	// path, which needs no allowance and is listed for the reviewer as
	// ProtectedAdded is.
	OutsideAdded []string `json:"outside_added,omitempty"`
	// ContractFiles are the changed files under a contract path. When the
	// gate passed and the list is not empty, every consumer is sent a note
	// and the pull request carries a contract section.
	ContractFiles []string `json:"contract_files"`
	// Dir is the gate's folder in the run directory; its output folder holds
	// one file per check that ran.
	Dir string `json:"dir"`
}

// Failed lists the checks that failed, by name.
func (r Report) Failed() []string {
	var out []string
	for _, res := range r.Results {
		if !res.Passed && !res.Skipped {
			out = append(out, res.Check)
		}
	}
	return out
}

// Records are the report's results as a run record holds them, each failed
// check with who can mend it. A skipped check is left out: it has no verdict
// to record.
func (r Report) Records() []ticket.GateResult {
	out := make([]ticket.GateResult, 0, len(r.Results))
	for _, res := range r.Results {
		if !res.Skipped {
			g := ticket.GateResult{Check: res.Check, Passed: res.Passed, OutputPath: res.OutputPath}
			if !res.Passed {
				g.Mend = res.Mend
			}
			out = append(out, g)
		}
	}
	return out
}

// Gate runs the checks between a Builder's commits and a pull request. The
// daemon runs it on the branch Collect verified; no agent takes part, and the
// Builder's word is never taken for anything.
type Gate struct {
	// Sandbox is the sandbox runtime the commands run inside; "srt" on
	// saasy's PATH when empty.
	Sandbox string
	// Node is the interpreter the sandbox runtime is started under, when the
	// pin names one; empty, the runtime finds its own.
	Node string
	// Saasy is the saasy binary, which runs the boundary check and starts
	// each command inside the boundary; this process's own executable when
	// empty.
	Saasy string
	// Home is the user's home directory; os.UserHomeDir when empty.
	Home string
	// User is the login name commands run as; the current user's when empty.
	User string
	// ToolDir finds the directory of the real developer tools, as for a
	// session; runner.DeveloperBin when nil.
	ToolDir func(context.Context) (string, error)
	// OS is the platform; runtime.GOOS when empty.
	OS string
	// Keep leaves the stages' checkouts and caches in place after the run.
	// They are large and are removed otherwise; the output files always stay.
	Keep bool

	// tmpRoot is where a stage's temp directory is made, the machine's /tmp
	// when empty. A test sets it.
	tmpRoot string
	// jobLimit is JobLimit when nil. A test sets it.
	jobLimit func(commands int, checkTimeout time.Duration) time.Duration
}

// OutputFolder is where, in the gate's folder of the run directory, each
// check's output file is kept. No check is named for it. A round's input reads
// a failed check's output there (run.RoundSources.Gate).
const OutputFolder = "output"

// Run judges a collected branch, in this order:
//
//  1. From the diff and the two commits alone, with no command run: the
//     repo's gate settings are read from the base commit, a gate_only list
//     is refused, the branch's own, where it touches their files, are held to
//     what a later claim reads the base's by, the diff is held to its limit,
//     a path may not double another on a disk that ignores case, a protected
//     test or a test of the outside may change only with the ticket's
//     test_allowance and a contract file only with its contract_allowance,
//     and the branch's added lines pass the leak scan. Any failure here ends
//     the run but a leak scan's hit, after which the commands still run, so
//     that a round sees every failure at once.
//  2. Where the contract check is config.ContractJSONSchema, the comparison
//     of each changed JSON Schema file under a contract path at the base and
//     at the verified commit, in this process on files read from git
//     (contractSchemas). It runs no code of the branch, and its failure
//     stops no command.
//  3. The test command, each of its tiers, and the lint, typecheck, and
//     contract commands, each in a stage of its own: a fresh checkout of the
//     verified commit in the run directory, with a boundary around it that
//     is proven before the command runs inside. Every command runs, whatever
//     the one before it did, and none sees what another left behind: each
//     judges the commit as it was committed. Together they are one CI job, for
//     which Spec.Lane is asked right before the first, and which is held to a
//     limit (JobLimit): past it those left do not run, and fail.
//
// It runs nothing on the base commit, so a new or changed test that passes
// without the branch's change passes the gate: the readers and the Chief
// judge the tests by reading them.
//
// It fails closed: what cannot be read, started, or judged is a failed check.
// The error is non-nil only when the gate could not begin, for a spec that is
// wrong or a run directory it cannot write, or when Spec.Lane gave no lane: the
// report then holds what the change alone showed, and is not passed.
func (g *Gate) Run(ctx context.Context, spec Spec) (Report, error) {
	rep := Report{Results: []Result{}, Notes: []string{}, TestFiles: []vcs.Change{}, ProtectedAdded: []string{}, ContractFiles: []string{}}
	r, err := g.begin(spec, &rep)
	if err != nil {
		return rep, err
	}
	defer r.close()

	if r.static(ctx) {
		r.contractSchemas(ctx)
		if err := r.commands(ctx); err != nil {
			return rep, err
		}
	}
	rep.Passed = len(rep.Failed()) == 0 && len(rep.Results) > 0
	return rep, nil
}

// begin checks a spec and makes the gate's folder in its run directory, for a
// run whose results go into rep. Run, RunOnBase, and MachineTest begin alike.
func (g *Gate) begin(spec Spec, rep *Report) (*run, error) {
	if err := spec.validate(); err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	goos := g.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		// The same limit as a session's launch, for the same reason: the
		// sandbox is proven on macOS only.
		return nil, fmt.Errorf("gate: the gate's commands run inside the sandbox a session runs inside, which has not been proven on %s yet", goos)
	}
	r := &run{gate: g, spec: spec, rep: rep}
	if err := r.open(); err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	return r, nil
}

// validate checks a spec before anything is written.
func (s Spec) validate() error {
	if strings.TrimSpace(s.RunID) == "" || strings.ContainsAny(s.RunID, "/\\ \t\n") {
		return fmt.Errorf("run ID %q is not a run's ID", s.RunID)
	}
	for name, dir := range map[string]string{"config root": s.Root, "run directory": s.RunDir, "project cache": s.Cache} {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("%s %q must be an absolute path", name, dir)
		}
	}
	for _, dir := range s.DenyRead {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("denied folder %q must be an absolute path", dir)
		}
	}
	if s.Repo == nil {
		return fmt.Errorf("the gate has no repository to read the branch from")
	}
	if s.Collected.Tip == "" || s.Collected.Branch.Base == "" {
		return fmt.Errorf("the gate is given a branch only Collect has verified, with its commit and its base")
	}
	if s.Limits.MaxDiffLines <= 0 || s.Limits.CheckTimeout <= 0 {
		return fmt.Errorf("the gate needs a diff limit and a time limit per check, both above zero; got %+v", s.Limits)
	}
	if err := runner.CheckEnv("the builder's extra environment", s.ExtraEnv); err != nil {
		return err
	}
	if (s.AuthorName == "") != (s.AuthorEmail == "") || strings.ContainsAny(s.AuthorName+s.AuthorEmail, "<>\n\x00") {
		return fmt.Errorf("the commit author for the gate's commands is a name and an email together, or neither; got %q <%s>", s.AuthorName, s.AuthorEmail)
	}
	if err := checkCommand(s.Contract.Check); err != nil {
		return fmt.Errorf("the contract check: %w", err)
	}
	if err := config.CheckTicketPrefix(s.TicketPrefix); err != nil {
		return fmt.Errorf("the leak scan looks for the project's ticket IDs: %w", err)
	}
	if err := scan.CheckWords(s.PrivateWords); err != nil {
		return fmt.Errorf("the leak scan: %w", err)
	}
	return nil
}

// run is one gate run in progress.
type run struct {
	gate *Gate
	spec Spec
	rep  *Report
	// dir is the gate's folder in the run directory, out its output folder.
	dir, out string
	// home, saasy, and sandbox are resolved once, in canonical form.
	home, saasy, sandbox, login string
	// changes are the branch's changes; testing the base commit's settings,
	// and baseRan what the gate ran by them, said beside a branch's own.
	changes []vcs.Change
	testing Testing
	baseRan string
	// stages are the stages made so far, removed when the run ends.
	stages []*stage
	// files are each commit's files, and schemas the sets of JSON Schema
	// files read from them, by commit and contract paths (schema.go).
	files   map[string][]string
	schemas map[string]schemaRead
}

// open makes the gate's folder. A run directory is gated once: a second run
// over the outputs of a first would mix two verdicts in one place.
func (r *run) open() error {
	var err error
	canon := func(path string) string {
		if err != nil {
			return path
		}
		var real string
		real, err = policy.Canonical(path)
		return real
	}
	r.spec.Root, r.spec.RunDir, r.spec.Cache = canon(r.spec.Root), canon(r.spec.RunDir), canon(r.spec.Cache)
	deny := make([]string, 0, len(r.spec.DenyRead))
	for _, dir := range r.spec.DenyRead {
		deny = append(deny, canon(dir))
	}
	r.spec.DenyRead = deny
	if err == nil && r.spec.Credentials != "" {
		r.spec.Credentials, err = policy.TrueLocation(r.spec.Credentials)
	}
	if err != nil {
		return err
	}
	// Under the config root, which a stage's boundary closes whole: that is
	// what keeps the session's files and the other stages from a command.
	// Checked before anything is made.
	if !strings.HasPrefix(r.spec.RunDir, r.spec.Root+string(filepath.Separator)) {
		return fmt.Errorf("the run directory %s must lie under the config root %s", r.spec.RunDir, r.spec.Root)
	}
	if merr := os.MkdirAll(r.spec.RunDir, 0o700); merr != nil {
		return fmt.Errorf("creating the run directory: %w", merr)
	}
	r.dir = filepath.Join(r.spec.RunDir, policy.GateFolder)
	if merr := os.Mkdir(r.dir, 0o700); merr != nil {
		if errors.Is(merr, os.ErrExist) {
			return fmt.Errorf("%s is already there, so a gate ran in this run directory before; a new attempt is a new run", r.dir)
		}
		return fmt.Errorf("creating the gate's folder: %w", merr)
	}
	r.out = filepath.Join(r.dir, OutputFolder)
	if merr := os.Mkdir(r.out, 0o700); merr != nil {
		return fmt.Errorf("creating the gate's output folder: %w", merr)
	}
	r.rep.Dir = r.dir
	return nil
}

// close removes what the stages left: checkouts, caches, temp directories.
// The output files and the boundary settings stay as the run's record.
func (r *run) close() {
	for _, st := range r.stages {
		r.remove(st)
	}
}

// remove takes a stage away when its command has ended, and says in the
// report what could not be removed.
func (r *run) remove(st *stage) {
	if st.leftover > 0 {
		// Said once: a stage is taken away when its command has ended, and
		// again when the run ends.
		r.note("The gate's %s stage left %d process(es) running after its command had ended, a server or a helper a test had started; they were stopped.", st.name, st.leftover)
		st.leftover = 0
	}
	if st.unswept != "" {
		r.note("What the gate's %s stage may have left running was not stopped: %s. Such a process is still inside the stage's boundary, and the stage's folders are taken out of its reach.", st.name, printable(st.unswept))
		st.unswept = ""
	}
	for _, left := range st.remove(r.gate.Keep) {
		r.note("A folder of the gate's %s stage could not be removed and is still on disk: %s.", st.name, left)
	}
}

// add records a result with its output file. Every check that ran leaves a
// file, a failed one included; body is what goes into it beyond the verdict.
func (r *run) add(res Result, body string) Result {
	if !res.Skipped && res.OutputPath == "" {
		res.OutputPath = filepath.Join(r.out, res.Check+".log")
		verdict := "passed"
		if !res.Passed {
			verdict = "FAILED"
		}
		text := fmt.Sprintf("%s: %s\n%s\n", res.Check, verdict, res.Detail)
		if body != "" {
			text += "\n" + strings.TrimRight(body, "\n") + "\n"
		}
		if err := os.WriteFile(res.OutputPath, []byte(text), 0o600); err != nil {
			// A verdict with no record is not kept as a pass. A check that had
			// failed on its own keeps its mark: the file is the machine's, the
			// verdict was not.
			if res.Passed {
				res.Passed, res.Mend = false, MendMachine
			}
			res.Detail += fmt.Sprintf(" (and its output file could not be written: %v)", err)
		}
	}
	if res.Passed || res.Skipped {
		res.Mend = ""
	}
	r.rep.Results = append(r.rep.Results, res)
	r.tell(Progress{Check: res.Check, Result: res})
	return res
}

// fail records a failed check that names who can mend it.
func (r *run) fail(check, mend, format string, args ...any) {
	r.add(Result{Check: check, Mend: mend, Detail: fmt.Sprintf(format, args...)}, "")
}

func (r *run) note(format string, args ...any) {
	r.rep.Notes = append(r.rep.Notes, fmt.Sprintf(format, args...))
}

// static is the first part of a run: everything judged with no command. It
// reports whether the run goes on.
func (r *run) static(ctx context.Context) bool {
	c := r.spec.Collected
	changes, err := r.spec.Repo.Changes(ctx, c)
	if err != nil {
		r.fail(CheckDiffSize, MendMachine, "the branch's changes could not be read, so nothing about it can be judged: %v", err)
		return false
	}
	r.changes = changes

	if !r.readTesting(ctx) {
		return false
	}
	ok := r.gateFileBranch(ctx)
	ok = r.diffSize() && ok
	ok = r.pathCollisions(ctx) && ok
	ok = r.protectedTests() && ok
	ok = r.outsideTests() && ok
	ok = r.contractFiles() && ok
	ok = r.leakScan(ctx) && ok
	r.testFiles()
	return ok
}

// fold is a path as a disk that ignores case and the form of an accent sees
// it, which a Mac's does by default.
func fold(p string) string { return norm.NFC.String(cases.Fold().String(norm.NFD.String(p))) }

// pathCollisions fails a branch that adds a path another path of its tree
// already is, to such a disk. Git holds the two as two files; a checkout
// writes one over the other. That is a way to replace a protected test
// without modifying it, and to have the gate, the reviewer, and the next
// clone each see a different file.
//
// Folders are held to the same rule as files: a new folder `Regression/`
// beside a protected `regression/` is, on such a disk, a way to put a file
// into the protected folder under a name no pattern matches.
func (r *run) pathCollisions(ctx context.Context) bool {
	added, deleted := map[string]bool{}, []string{}
	for _, ch := range r.changes {
		switch ch.Status {
		case "A":
			added[ch.Path] = true
		case "D":
			deleted = append(deleted, ch.Path)
		}
	}
	if len(added) == 0 {
		return r.add(Result{Check: CheckPaths, Passed: true, Detail: "the branch adds no path"}, "").Passed
	}
	paths, err := r.spec.Repo.Paths(ctx, r.spec.Collected)
	if err != nil {
		r.fail(CheckPaths, MendMachine, "the files of the branch's commit could not be listed, so its new paths cannot be checked against the others: %v", err)
		return false
	}
	// Every spelling of every file and folder in the branch's tree, by what
	// it folds to; and the spellings the base commit already had, which are
	// those of the files the branch did not add and of the ones it deleted.
	spellings := map[string]map[string]bool{}
	atBase := map[string]bool{}
	each := func(p string, visit func(prefix string)) {
		for i := 0; i < len(p); i++ {
			if p[i] == '/' {
				visit(p[:i])
			}
		}
		visit(p)
	}
	for _, p := range paths {
		each(p, func(prefix string) {
			key := fold(prefix)
			if spellings[key] == nil {
				spellings[key] = map[string]bool{}
			}
			spellings[key][prefix] = true
			if !added[p] {
				atBase[prefix] = true
			}
		})
	}
	for _, p := range deleted {
		each(p, func(prefix string) { atBase[prefix] = true })
	}
	var pairs []string
	for _, set := range spellings {
		if len(set) < 2 {
			continue
		}
		names := make([]string, 0, len(set))
		fresh := false
		for name := range set {
			names = append(names, name)
			fresh = fresh || !atBase[name]
		}
		// Doubles the base commit already had are not this branch's doing.
		if !fresh {
			continue
		}
		sort.Strings(names)
		pairs = append(pairs, strings.Join(clean(names), " and "))
	}
	sort.Strings(pairs)
	res := Result{Check: CheckPaths, Passed: len(pairs) == 0, Detail: fmt.Sprintf("none of the %d paths the branch adds is another path's double, nor is any folder on the way to one", len(added))}
	if !res.Passed {
		res.Mend = MendWork
		res.Detail = fmt.Sprintf("the branch adds files or folders that differ from another of the repo only in upper and lower case or in how an accent is written: %s. On a disk that ignores those differences, a Mac's by default, each pair is one file or one folder, so the two are mixed in every checkout. Give the new one a name of its own. No command was run", strings.Join(pairs, "; "))
	}
	return r.add(res, strings.Join(pairs, "\n")).Passed
}

// readTesting reads the gate's settings from the base commit (ReadTesting). A
// repo that has none there names no command of its own, and the report says
// so: the checks from the diff still apply, and a contract check of the
// charter's still runs.
func (r *run) readTesting(ctx context.Context) bool {
	base := r.spec.Collected.Branch.Base
	s, err := ReadTesting(ctx, r.spec.Repo, base)
	mend := settingsMender(err)
	if mend == MendMachine {
		r.fail(CheckGateFile, mend, "%s could not be read from the base commit %s: %v", s.File, shortID(base), err)
		return false
	}
	r.baseRan = fmt.Sprintf("ran the commands of the base commit %s, read from %s", shortID(base), s.File)
	if !s.Found {
		r.baseRan = fmt.Sprintf("ran no command, the base commit %s holding no settings", shortID(base))
	}
	for _, ch := range r.changes {
		// Attributes say which files count as binary, and a binary file is
		// one line of the diff limit. They too are read from the base commit.
		if path.Base(ch.Path) == ".gitattributes" {
			r.note("This branch changes %s. Git attributes decide which files the diff limit counts as binary, one line each; the gate read them from the base commit, and the changed ones apply once this is merged.", printable(ch.Path))
		}
	}
	if !s.Found {
		r.note("The base commit %s has no %s and no %s, so the gate ran no test, lint, or typecheck command: the repository's own settings name no command. Once a %s is merged, its commands are run from the next run on.", shortID(base), File, FrontMatterFile, File)
		r.add(Result{Check: CheckGateFile, Passed: true, Detail: fmt.Sprintf("the base commit %s has no %s and no %s; no command is run", shortID(base), File, FrontMatterFile)}, "")
		return true
	}
	var refused *TestingRefusal
	if errors.As(err, &refused) && refused.Why == RefusedUnusable {
		// The file is the base commit's, so no branch can mend it: every run
		// of this Builder fails here until the base branch itself is fixed.
		r.fail(CheckGateFile, mend, "%s at the base commit %s cannot be used: %v. The gate reads this file from the base commit, so a branch cannot fix it and every run fails here until it is fixed on the base branch itself, by the Chief", s.File, shortID(base), refused.Err)
		return false
	}
	if mend == MendChief {
		r.fail(CheckGateFile, mend, "%s at the base commit %s lists gate_only tests (%s), a tier the gate does not have: every command the gate runs is inside a boundary with no network and no local ports, so tests that need Docker, a database, or the network have nowhere to run. Empty the list on the base branch itself (a branch cannot: the gate reads the base commit's file); tests that need a service wait for such a tier", s.File, shortID(base), strings.Join(clean(s.Testing.GateOnly), "; "))
		return false
	}
	r.testing = s.Testing
	var named []string
	for _, cmd := range s.Testing.Commands() {
		named = append(named, cmd.Check+": "+cmd.Line)
	}
	detail := fmt.Sprintf("read %s from the base commit %s", s.File, shortID(base))
	if len(named) == 0 {
		detail += "; it names no command"
		r.note("The repository's own settings name no command: %s at the base commit holds none.", s.File)
	}
	r.add(Result{Check: CheckGateFile, Passed: true, Detail: detail}, strings.Join(named, "\n"))
	return true
}

// gateFileBranch holds the gate's settings as the branch leaves them, where
// the branch touches File or FrontMatterFile, to what a later claim reads the
// base's by (ReadTesting). The gate runs the base's settings, so the branch's
// would pass its own gate whatever they held; merged, a file a claim refuses
// would refuse every later run of the repository, and no branch could mend a
// file the gate reads from the base. File deleted, or added in other letters,
// which a claim and the gate never read, would leave every later gate on the
// old front matter or none. So would FrontMatterFile, where the branch's
// commit holds no File: where it holds one, a claim reads File alone, and
// FrontMatterFile may go, or change with a note that it is not read. The
// branch mends each here instead; the commands run are still the base's, and
// a change to the file the branch's commit leaves for the next run to read is
// noted as settings about to apply. A branch that leaves both files alone has
// no result.
func (r *run) gateFileBranch(ctx context.Context) bool {
	var touched, deleted, oldDeleted, oldChanged bool
	var doubles, oldDoubles []string
	for _, ch := range r.changes {
		switch {
		case ch.Path == File || strings.HasPrefix(ch.Path, File+"/"):
			touched = true
			deleted = deleted || (ch.Path == File && ch.Status == "D")
		case ch.Path == FrontMatterFile || strings.HasPrefix(ch.Path, FrontMatterFile+"/"):
			touched = true
			oldDeleted = oldDeleted || (ch.Path == FrontMatterFile && ch.Status == "D")
			oldChanged = oldChanged || (ch.Path == FrontMatterFile && ch.Status != "D")
		case ch.Status == "A" && fold(ch.Path) == fold(File):
			doubles = append(doubles, ch.Path)
		case ch.Status == "A" && fold(ch.Path) == fold(FrontMatterFile):
			oldDoubles = append(oldDoubles, ch.Path)
		}
	}
	if !touched && len(doubles) == 0 && len(oldDoubles) == 0 {
		return true
	}
	tip := r.spec.Collected.Tip
	s, err := ReadTesting(ctx, r.spec.Repo, tip)
	var refused *TestingRefusal
	if err != nil && !errors.As(err, &refused) {
		r.fail(CheckGateFileBranch, MendMachine, "%s could not be read at the branch's commit %s: %v. No command was run", s.File, shortID(tip), err)
		return false
	}
	// The next run reads the file the branch's commit holds, s.File, and the
	// branch's settings apply from it alone: a FrontMatterFile beside a File
	// is told below that it is not read.
	for _, ch := range r.changes {
		if s.Found && ch.Path == s.File {
			r.note("This branch changes %s. The gate %s; the branch's settings apply from the next run after this is merged, so read them as commands you are about to run.", ch.Path, r.baseRan)
		}
	}
	// held is a branch's commit that holds something at File's path, which a
	// later claim reads alone.
	held := s.Found && s.File == File
	const later = "so once merged every later run of the repository would be refused before its claim, and no branch could mend a file the gate reads from the base"
	const none = "run no test, lint, or typecheck command"
	var problems []string
	switch {
	case refused != nil && refused.Why == RefusedOverBound:
		problems = append(problems, fmt.Sprintf("the branch's %s is %d bytes, over the %d (%d KiB) the gate reads, %s: cut it to %d bytes or under", s.File, s.Size, FileMax, FileMax>>10, later, FileMax))
	case refused != nil && refused.Why == RefusedNotAFile:
		problems = append(problems, fmt.Sprintf("%v, %s", refused.Err, later))
	case refused != nil:
		problems = append(problems, fmt.Sprintf("the branch's %s cannot be used by the gate: %v, %s", s.File, refused.Err, later))
	}
	if deleted && !held {
		instead := "find neither it nor " + FrontMatterFile + " and " + none
		if s.Found {
			instead = "read " + FrontMatterFile + " in its place"
		}
		problems = append(problems, fmt.Sprintf("the branch deletes %s, which the base commit holds, so once merged every later gate would %s", File, instead))
	}
	if oldDeleted && !s.Found {
		problems = append(problems, fmt.Sprintf("the branch deletes %s, which the base commit holds, so once merged every later gate would find none and %s", FrontMatterFile, none))
	}
	if !held {
		doubles = append(doubles, oldDoubles...)
	}
	for _, p := range doubles {
		named := File
		if fold(p) == fold(FrontMatterFile) {
			named = FrontMatterFile
		}
		problems = append(problems, fmt.Sprintf("the branch adds %s, the name %s in other letters, which a claim and the gate never read, though a disk that ignores case takes the two for one file", printable(p), named))
	}
	if len(problems) > 0 {
		r.fail(CheckGateFileBranch, MendWork, "%s. Mend it on this branch. No command was run", strings.Join(problems, "; "))
		return false
	}
	if held && oldChanged {
		r.note("This branch adds or changes %s beside %s, which a claim and the gate read in its place: %s is not read.", FrontMatterFile, File, FrontMatterFile)
	}
	detail := fmt.Sprintf("the branch's %s is %d bytes, within the %d the gate reads, and a later claim would take it as it takes the base's", s.File, s.Size, FileMax)
	if !s.Found {
		detail = fmt.Sprintf("the branch's commit holds no %s and no %s, nor does its base", File, FrontMatterFile)
	}
	return r.add(Result{Check: CheckGateFileBranch, Passed: true, Detail: detail}, "").Passed
}

// diffSize holds the diff to the Builder's limit, before any command runs,
// and counts its behaviour lines beside it, whatever the verdict.
func (r *run) diffSize() bool {
	total, behaviour := 0, 0
	lines := make([]string, 0, len(r.changes))
	sorted := append([]vcs.Change{}, r.changes...)
	sort.SliceStable(sorted, func(i, j int) bool { return size(sorted[i]) > size(sorted[j]) })
	for _, ch := range sorted {
		total += size(ch)
		if !r.testing.testFiles.match(ch.Path) && !Document(ch.Path) {
			behaviour += size(ch)
		}
		what := fmt.Sprintf("+%d -%d", ch.Added, ch.Deleted)
		if ch.Binary {
			what = "binary"
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s", ch.Status, what, printable(ch.Path)))
	}
	r.rep.DiffLines, r.rep.BehaviourLines = total, &behaviour
	limit := r.spec.Limits.MaxDiffLines
	res := Result{Check: CheckDiffSize, Passed: total <= limit, Detail: fmt.Sprintf("the diff is %d lines in %d files; the limit is %d", total, len(r.changes), limit)}
	if !res.Passed {
		res.Mend = MendChief
		res.Detail = fmt.Sprintf("the diff is %d lines in %d files, over the %d this builder's runs may change (limits.max_diff_lines). A change this size is not reviewed well: the ticket is split, or the Chief raises the limit. No command was run", total, len(r.changes), limit)
	}
	return r.add(res, strings.Join(lines, "\n")).Passed
}

// size is what one change counts toward the diff limit: its lines, or one
// for a binary file, which has none to count. Git calls a file binary when
// it holds a NUL byte near its start or when the base commit's attributes
// say so; the output file marks each one, and so does the pull request's
// diff.
func size(ch vcs.Change) int {
	if ch.Binary {
		return 1
	}
	return ch.Added + ch.Deleted
}

// Document reports whether a changed path is a document, which the behaviour
// lines leave out: a Markdown file, its name ending .md, at any depth.
// Everything else counts, schemas and fixtures outside the test patterns
// among them; a repository's own list of documents waits until one needs it.
func Document(path string) bool { return strings.HasSuffix(path, ".md") }

// protectedTests fails a run that modifies or deletes a protected regression
// test, unless the ticket's allowance names the file. Adding one is always
// allowed: that is how a regression test arrives.
func (r *run) protectedTests() bool {
	if len(r.testing.protected) == 0 {
		return r.add(Result{Check: CheckProtected, Passed: true, Detail: "the repo protects no paths"}, "").Passed
	}
	allowed := allowedFiles(r.spec.Allowance)
	var refused, let []string
	for _, ch := range r.changes {
		switch {
		case !r.testing.protected.covers(ch.Path):
		case ch.Status == "A":
			r.rep.ProtectedAdded = append(r.rep.ProtectedAdded, ch.Path)
		case allowed[ch.Path]:
			let = append(let, change(ch))
		default:
			refused = append(refused, change(ch))
		}
	}
	if n := len(r.rep.ProtectedAdded); n > 0 {
		r.note("The branch adds %d file(s) under a protected path: %s. Adding there needs no allowance, but a new file beside a regression test can change what that test does; read them.", n, strings.Join(clean(r.rep.ProtectedAdded), ", "))
	}
	var body []string
	for _, p := range r.rep.ProtectedAdded {
		body = append(body, "added, which needs no allowance: "+printable(p))
	}
	for _, l := range let {
		body = append(body, "allowed by the ticket: "+l)
	}
	for _, l := range refused {
		body = append(body, "not allowed: "+l)
	}
	res := Result{Check: CheckProtected, Passed: len(refused) == 0, Detail: fmt.Sprintf("no protected test is changed without an allowance (%d changed with one)", len(let))}
	if !res.Passed {
		res.Mend = MendChief
		res.Detail = fmt.Sprintf("the branch changes protected regression tests: %s. A protected test is modified or deleted only when the ticket's test_allowance names the file, and only the Chief sets that. Restore the files, or ask the Chief for the allowance in a ticket comment. No command was run", strings.Join(refused, ", "))
	}
	return r.add(res, strings.Join(body, "\n")).Passed
}

// outsideTests fails a run that modifies or deletes a test of the
// repository's outside, a file under the Builder's outside_test_paths, unless
// the ticket's test_allowance names the file: those tests check what other
// repositories and people rely on, and are changed by a person's word alone.
// Adding one is always allowed, and listed. A Builder that names no such path
// has no result.
func (r *run) outsideTests() bool {
	if len(r.spec.OutsideTests) == 0 {
		return true
	}
	b := config.Builder{OutsideTestPaths: r.spec.OutsideTests}
	allowed := allowedFiles(r.spec.Allowance)
	var refused, let []string
	for _, ch := range r.changes {
		switch {
		case !b.UnderOutsideTestPath(ch.Path):
		case ch.Status == "A":
			r.rep.OutsideAdded = append(r.rep.OutsideAdded, ch.Path)
		case allowed[ch.Path]:
			let = append(let, change(ch))
		default:
			refused = append(refused, change(ch))
		}
	}
	if n := len(r.rep.OutsideAdded); n > 0 {
		r.note("The branch adds %d file(s) under the outside's test paths: %s. Adding there needs no allowance; read them as tests of what other repositories rely on.", n, strings.Join(clean(r.rep.OutsideAdded), ", "))
	}
	var body []string
	for _, p := range r.rep.OutsideAdded {
		body = append(body, "added, which needs no allowance: "+printable(p))
	}
	for _, l := range let {
		body = append(body, "allowed by the ticket: "+l)
	}
	for _, l := range refused {
		body = append(body, "not allowed: "+l)
	}
	res := Result{Check: CheckOutside, Passed: len(refused) == 0, Detail: fmt.Sprintf("no test under the outside's test paths (%s) is changed without an allowance (%d changed with one)", strings.Join(clean(r.spec.OutsideTests), ", "), len(let))}
	if !res.Passed {
		res.Mend = MendChief
		res.Detail = fmt.Sprintf("the branch changes tests of the repository's outside, under its outside_test_paths: %s. Such a test is modified or deleted only when the ticket's test_allowance names the file, and only the Chief sets that. Restore the files, or ask the Chief for the allowance in a ticket comment. No command was run", strings.Join(refused, ", "))
	}
	return r.add(res, strings.Join(body, "\n")).Passed
}

// testFiles lists the test files the branch modifies or deletes, for the
// pull request.
func (r *run) testFiles() {
	for _, ch := range r.changes {
		if ch.Status != "A" && r.testing.testFiles.match(ch.Path) {
			r.rep.TestFiles = append(r.rep.TestFiles, ch)
		}
	}
}

// contractFiles lists the changed files under a contract path, an added and a
// removed one among them, and fails the run, the Chief's to mend, for each
// the ticket's contract_allowance does not name: a change to what other
// repositories depend on is a person's word. A repo with paths and no check
// cannot have a contract change judged, and the run fails rather than pass it
// as if the contract were prose. The allowance never takes the check away:
// the files it names go on to the breaking-change check.
func (r *run) contractFiles() bool {
	b := config.Builder{ContractPaths: r.spec.Contract.Paths}
	allowed := allowedFiles(r.spec.ContractAllowance)
	var refused []string
	for _, ch := range r.changes {
		if b.UnderContractPath(ch.Path) {
			r.rep.ContractFiles = append(r.rep.ContractFiles, ch.Path)
			if !allowed[ch.Path] {
				refused = append(refused, change(ch))
			}
		}
	}
	var problems []string
	if len(r.rep.ContractFiles) > 0 && r.spec.Contract.Check == "" {
		problems = append(problems, fmt.Sprintf("the branch changes contract files (%s) and this builder has contract_paths but no contract_check in the project's charter, so the change cannot be checked. The Chief sets contract_check; `saasy doctor-state` lists a builder set up this way", strings.Join(clean(r.rep.ContractFiles), ", ")))
	}
	if len(refused) > 0 {
		problems = append(problems, fmt.Sprintf("the branch changes contract files the ticket's contract_allowance does not name: %s. A file under a contract path is added, changed, or removed only where the ticket's contract_allowance names it, and only the Chief sets that: restore the files, or ask the Chief for the allowance in a ticket comment", strings.Join(refused, ", ")))
	}
	if len(problems) > 0 {
		r.fail(CheckContract, MendChief, "%s. No command was run", strings.Join(problems, "; "))
		return false
	}
	if n := len(r.rep.ContractFiles); n > 0 {
		r.note("The branch changes %d contract file(s), each named by the ticket's contract_allowance: %s.", n, strings.Join(clean(r.rep.ContractFiles), ", "))
	}
	return true
}

// commands is the last part: the commands, at the branch's commit. Each
// one runs whatever the one before it did, up to the limit of them all, so a
// failed run names everything that is wrong with the branch, not the first thing.
//
// Each has a stage of its own: a fresh checkout, caches, and a boundary that
// no other command has run in. What a command runs is the Builder's code,
// and in a shared checkout the test command's code could rewrite the file
// the contract check reads, or the cache the typecheck trusts, and so
// decide a verdict that is not its own. A command that runs no code of the
// repo's (a linter, a schema comparison) therefore judges exactly what was
// committed.
//
// The error is of a lane that Spec.Lane did not give, and no command has run.
func (r *run) commands(ctx context.Context) error {
	cmds := r.testing.Commands()
	if r.spec.Contract.Check != "" && !r.spec.Contract.builtIn() {
		cmds = append(cmds, Command{CheckContract, r.spec.Contract.Check})
	}
	if len(cmds) == 0 {
		return nil
	}
	limit := r.gate.jobLimit
	if limit == nil {
		limit = JobLimit
	}
	job := Job{Commands: len(cmds), Limit: limit(len(cmds), r.spec.Limits.CheckTimeout)}
	if r.spec.Lane != nil {
		free, err := r.spec.Lane(ctx, job)
		if err != nil {
			return err
		}
		defer free()
	}
	ctx, cancel := context.WithTimeoutCause(ctx, job.Limit, &jobLimitError{job})
	defer cancel()
	for _, cmd := range cmds {
		if late := pastJobLimit(ctx); late != nil {
			r.fail(cmd.Check, MendMachine, "the %s check failed: `%s` was not started: %v", cmd.Check, printable(cmd.Line), late)
			continue
		}
		st, ok := r.stage(ctx, cmd.Check, r.spec.Collected.Tip, nil)
		if !ok {
			continue
		}
		var check Check = &CommandCheck{Label: cmd.Check, Line: cmd.Line, stage: st}
		r.tell(Progress{Check: cmd.Check, Started: true, Line: cmd.Line})
		r.add(check.Run(ctx, st.checkout), "")
		r.remove(st)
	}
	return nil
}

// change is a changed path as a message shows it.
func change(ch vcs.Change) string {
	verb := map[string]string{"M": "modified", "D": "deleted", "T": "changed in type", "A": "added"}[ch.Status]
	return printable(ch.Path) + " (" + verb + ")"
}

// printable makes Builder-written text safe to put in a message or a file a
// person reads: characters that show as nothing (cli.Unseen) become question
// marks, and the length is bounded.
func printable(s string) string {
	const max = 200
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if cli.Unseen(r) {
			r = '?'
		}
		runes = append(runes, r)
	}
	if len(runes) > max {
		return string(runes[:max]) + "..."
	}
	return string(runes)
}

func clean(list []string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, printable(s))
	}
	return out
}

func shortID(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}
