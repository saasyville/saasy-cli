//go:build integration

package tally

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// tree is every file under dir by its path, with its bytes and mode.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		info, _ := d.Info()
		files[path] = info.Mode().String() + " " + string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// committed makes dir a repository holding files in one commit, and returns
// it and its commit.
func committed(t *testing.T, dir string, files map[string]string) (vcs.Repo, string) {
	t.Helper()
	if err := vcs.Init(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	for rel, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repo := vcs.Repo{Dir: dir, Name: "mayor", Email: "mayor@host-a", Held: true}
	if _, err := repo.Commit(t.Context(), "the fixture"); err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return repo, head
}

// `saasy tally --studio` brings the records current, and its first lines name
// the project's records commit and the studio's commit its tables came from,
// saying which of them hold rows that commit lacks, comparisons.csv among
// them, and then each table missing from the studio, on a line of its own;
// --json says the same; the reads and the findings with an outcome of an
// entry the roster lacks are named; it changes no file of the records or the
// studio; and it refuses a folder that is no repository. The counts are
// TestTheTallyCountsEachEntrysReadsAndResults and
// TestEachFindingsOutcomeIsCountedForItsReader.
func TestTheTallyNamesTheCommitsItRead(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("sv")+testutil.CharterBuilder("api", "git@example.invalid:org/api.git", "go"))
	_, records := committed(t, p.Records("p"), map[string]string{"tickets/.keep": "", "runs/.keep": ""})
	const reads = "date,pr,reader,effort,held_h,held_mh,held_m\n2026-10-30,1,astra,max,1,,0\n"
	const findings = "pr,finding,grade,reader,effort,found,outcome,date\n1,the lock is dropped,high,astra,max,yes,fixed,2026-10-30\n"
	_, studio := committed(t, p.Studio("p"), map[string]string{ReadsFile: reads, FindingsFile: findings})
	if err := os.WriteFile(filepath.Join(p.Studio("p"), filepath.FromSlash(ReadsFile)), []byte(reads+"2026-10-30,2,astra,max,0,0,0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	command := func(jsonOut bool, args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr, JSON: jsonOut})
		root.SetArgs(args)
		root.SetContext(t.Context())
		err := root.Execute()
		return stdout.String(), err
	}
	before := map[string]map[string]string{"records": tree(t, p.Records("p")), "studio": tree(t, p.Studio("p"))}

	out, err := command(false, "tally", "--studio", p.Studio("p"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 4 || !strings.HasPrefix(lines[0], "records") || !strings.Contains(lines[0], "p at "+records) ||
		!strings.HasPrefix(lines[1], "studio") || !strings.Contains(lines[1], p.Studio("p")+" at "+studio) || !strings.Contains(lines[1], "rows not in that commit: "+ReadsFile) || strings.Contains(lines[1], FindingsFile) ||
		lines[2] != "missing        "+missingSaid(ChecksFile) || lines[3] != "missing        "+missingSaid(ComparisonsFile) {
		t.Errorf("the first lines:\n%s", out)
	}
	// The studio holds no evaluations' folder: its line, after the missing
	// tables', says so, and the flag's follows it.
	if len(lines) < 6 || !strings.HasPrefix(lines[4], "evaluation ") || !holds(lines[4], "none", EvaluationsDir, "folder") || !strings.HasPrefix(lines[5], "flag ") {
		t.Errorf("the evaluation's line and the flag's:\n%s", out)
	}
	if !strings.Contains(out, "builder;code;claudecode;claude-fable-5-1;high  tier 5, since 2026-10-29") {
		t.Errorf("no entry of the roster:\n%s", out)
	}
	raw, err := command(true, "tally", "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || rep.RecordsCommit != records || rep.StudioCommit != studio || strings.Join(rep.Uncommitted, " ") != ReadsFile || len(rep.Entries) == 0 ||
		!slices.Equal(rep.Missing, []string{missingSaid(ChecksFile), missingSaid(ComparisonsFile)}) {
		t.Errorf("--json: %+v, %v\n%s", rep, err, raw)
	}
	// The reads of an entry the roster lacks, Astra's reader here, are named,
	// and so are the findings it found with an outcome.
	if left := strings.Join(rep.LeftOut, "\n"); !names(rep.LeftOut, ReadsFile, 3, "entry inspector;review;codex;gpt-6-astra;max is not in the roster", "still another reader") ||
		!strings.Contains(left, FindingsFile+" row 2: entry inspector;review;codex;gpt-6-astra;max is not in the roster, so it is left out of its reader's findings by outcome and grade alone") {
		t.Errorf("the reads and findings of no roster entry: %q", rep.LeftOut)
	}
	for name, dir := range map[string]string{"records": p.Records("p"), "studio": p.Studio("p")} {
		if now := tree(t, dir); len(now) != len(before[name]) {
			t.Errorf("the tally changed the %s: %d files, was %d", name, len(now), len(before[name]))
		} else {
			for path, was := range before[name] {
				if now[path] != was {
					t.Errorf("the tally changed %s", path)
				}
			}
		}
	}
	if _, err := command(false, "tally", "--studio", t.TempDir()); err == nil || !strings.Contains(err.Error(), "is no git repository") {
		t.Errorf("a studio that is no repository: %v", err)
	}
	// A comparisons.csv the studio's commit lacks is named on its line, and
	// is no longer missing.
	path := filepath.Join(p.Studio("p"), filepath.FromSlash(ComparisonsFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ticket,pr,level,builder,preferred\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = command(false, "tally", "--studio", p.Studio("p"))
	if lines := strings.Split(out, "\n"); err != nil || len(lines) < 4 || !holds(lines[1], "rows not in that commit: ", ReadsFile, ComparisonsFile) ||
		lines[2] != "missing        "+missingSaid(ChecksFile) || strings.HasPrefix(lines[3], "missing") {
		t.Errorf("with comparisons.csv uncommitted, %v:\n%s", err, out)
	}
	// So is a chief-checks.csv the studio's commit lacks, which is then no
	// longer missing either.
	if err := os.WriteFile(filepath.Join(p.Studio("p"), filepath.FromSlash(ChecksFile)), []byte("pr,round,result\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = command(false, "tally", "--studio", p.Studio("p"))
	if lines := strings.Split(out, "\n"); err != nil || len(lines) < 3 || !holds(lines[1], "rows not in that commit: ", ReadsFile, ChecksFile, ComparisonsFile) || strings.HasPrefix(lines[2], "missing") {
		t.Errorf("with chief-checks.csv uncommitted, %v:\n%s", err, out)
	}
}

// tallyWorld is a machine whose one project, p, has a charter, its records
// cloned from an origin, and a studio holding reads and findings, each
// committed. It returns the machine's paths and config, and the records'
// origin.
func tallyWorld(t *testing.T, reads, findings string) (config.Paths, *config.Config, string) {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	origin := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{RecordsRemote: origin}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("sv")+testutil.CharterBuilder("api", "git@example.invalid:org/api.git", "go"))
	seed := testutil.CloneOf(t, origin)
	for _, keep := range []string{"tickets/.keep", "runs/.keep"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(seed, keep)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(seed, keep), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "the records")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	if err := os.MkdirAll(filepath.Dir(p.Records("p")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), origin, p.Records("p")); err != nil {
		t.Fatal(err)
	}
	committed(t, p.Studio("p"), map[string]string{ReadsFile: reads, FindingsFile: findings})
	return p, cfg, origin
}

// tally runs `saasy tally` with args, and returns what it printed, what it
// warned, and its error.
func tally(t *testing.T, jsonOut bool, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, warned bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &out, Stderr: &warned, JSON: jsonOut})
	root.SetArgs(append([]string{"tally"}, args...))
	root.SetContext(t.Context())
	err = root.Execute()
	return out.String(), warned.String(), err
}

// The readers' tables of tallyWorld's studio: one read and one finding.
const (
	worldReads    = "date,pr,reader,effort,held_h,held_mh,held_m\n2026-10-30,1,astra,max,1,,0\n"
	worldFindings = "pr,finding,grade\n1,the lock is dropped,high\n"
)

// With the records' origin out of reach, the tally warns that the fetch
// failed, counts all the same, and its records line names the records'
// local HEAD, not the commit origin went on to hold.
func TestTheTallyCountsTheRecordsAsTheyStandWhereOriginIsOutOfReach(t *testing.T) {
	p, _, origin := tallyWorld(t, worldReads, worldFindings)
	local := testutil.GitOut(t, p.Records("p"), "rev-parse", "HEAD")
	seed := testutil.CloneOf(t, origin)
	if err := os.WriteFile(filepath.Join(seed, "runs", "later.txt"), []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "later")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	if err := os.Rename(origin, origin+".gone"); err != nil {
		t.Fatal(err)
	}
	out, warned, err := tally(t, false, "--studio", p.Studio("p"))
	if err != nil || !strings.Contains(warned, "fetch failed") {
		t.Fatalf("a tally with the records' origin out of reach: %v\n%s%s", err, out, warned)
	}
	if first, _, _ := strings.Cut(out, "\n"); first != "records        p at "+local {
		t.Errorf("the records line %q; want the local HEAD %s", first, local)
	}
	if !strings.Contains(out, "builder;code;claudecode;claude-fable-5-1;high  tier 5, since 2026-10-29\n  no build or shadow at any level") {
		t.Errorf("the entries were not counted:\n%s", out)
	}
	raw, _, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || rep.RecordsCommit != local || len(rep.Entries) != 2 {
		t.Errorf("--json: %+v, %v\n%s", rep, err, raw)
	}
}

// `saasy tally` takes no argument, and --studio is a required flag; --assess
// takes each of the seven readers' percentages and the Builders' five by
// name, given more than once, and refuses any other, naming the seven and the
// five; with two projects it is refused without --project, and goes on with
// --project naming one of them.
func TestTheTallyTakesNoArgumentItsStudioAndOneProject(t *testing.T) {
	p, cfg, _ := tallyWorld(t, worldReads, worldFindings)
	if _, _, err := tally(t, false, "extra", "--studio", p.Studio("p")); err == nil || !strings.Contains(err.Error(), `"extra"`) {
		t.Errorf("an argument: %v", err)
	}
	if _, _, err := tally(t, false); err == nil || !strings.Contains(err.Error(), `required flag(s) "studio" not set`) {
		t.Errorf("no --studio: %v", err)
	}
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"), "--assess", "recall-high", "--assess", "recall-low", "--assess", "false-findings", "--assess", GateFirstTry)
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || !slices.Equal(rep.Readers.Assessed, []string{RecallHighToMedium, FalseFindings, "recall-high", "recall-low"}) ||
		!slices.Equal(rep.Builders.Assessed, append(slices.Clone(BuilderCorePercentages), GateFirstTry)) {
		t.Errorf("--assess given four times: %+v, %+v, %v\n%s%s", rep.Readers, rep.Builders, err, raw, warned)
	}
	if _, _, err := tally(t, false, "--studio", p.Studio("p"), "--assess", "unique-high"); err == nil ||
		!holds(err.Error(), append(append([]string{`--assess "unique-high"`, "none of the percentages the summary assesses"}, Percentages...), BuilderPercentages...)...) {
		t.Errorf("--assess of a name it does not take: %v", err)
	}
	cfg.Projects["q"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tally(t, false, "--studio", p.Studio("p")); err == nil || !strings.Contains(err.Error(), "several projects are registered (p, q); pass --project") {
		t.Errorf("two projects and no --project: %v", err)
	}
	if out, warned, err := tally(t, false, "--project", "p", "--studio", p.Studio("p")); err != nil || !strings.HasPrefix(out, "records        p at ") {
		t.Errorf("two projects and --project p: %v\n%s%s", err, out, warned)
	}
}

// The project's studio is a held repository, its origin the config's studio
// remote: one whose origin is another is refused, naming the studio, and so
// is one whose own config holds a key planted there; with neither, the tally
// goes on.
func TestTheTallyRefusesAStudioItsGuardRefuses(t *testing.T) {
	p, cfg, _ := tallyWorld(t, worldReads, worldFindings)
	remote := filepath.Join(t.TempDir(), "studio.git")
	cfg.Projects["p"] = config.Project{RecordsRemote: cfg.Projects["p"].RecordsRemote, StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	studio := p.Studio("p")
	testutil.Git(t, studio, "remote", "add", "origin", filepath.Join(t.TempDir(), "other.git"))
	if _, _, err := tally(t, false, "--studio", studio); err == nil || !strings.Contains(err.Error(), "the studio: "+studio+": its origin is ") || !strings.Contains(err.Error(), "names "+remote) {
		t.Errorf("a studio of another origin: %v", err)
	}
	testutil.Git(t, studio, "remote", "set-url", "origin", remote)
	testutil.Git(t, studio, "config", "--local", "core.hooksPath", "/dev/null")
	if _, _, err := tally(t, false, "--studio", studio); err == nil || !strings.Contains(err.Error(), "the studio: "+studio+": its own git config holds core.hookspath = /dev/null") {
		t.Errorf("a studio with a key planted in its config: %v", err)
	}
	testutil.Git(t, studio, "config", "--local", "--unset", "core.hooksPath")
	if out, warned, err := tally(t, false, "--studio", studio); err != nil {
		t.Errorf("the studio mended: %v\n%s%s", err, out, warned)
	}
}

// `saasy tally` prints the evaluation's line after the commits' lines and the
// missing tables', and the flag after it, before the entries, and --json
// carries last_evaluation and flag between missing and the entries. The
// studio's line names a record of the evaluations' folder the studio's commit
// lacks, as it names a table, never one the commit holds nor a name of no
// record's, and --json's uncommitted holds it; a name of no record's is
// named among what is left out; and the folder as a link out of the studio
// refuses the tally.
func TestTheEvaluationsLineAndTheFlagFollowTheCommitsLines(t *testing.T) {
	p, _, _ := tallyWorld(t, worldReads, worldFindings)
	studio := p.Studio("p")
	folder := filepath.Join(studio, filepath.FromSlash(EvaluationsDir))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTable(t, filepath.Join(folder, "2026-12-01-the-first.md"), "# an evaluation\n")
	testutil.Git(t, studio, "add", "-A")
	testutil.Git(t, studio, "commit", "-q", "-m", "an evaluation's record")
	writeTable(t, filepath.Join(folder, "2026-12-20-the-second.md"), "# an evaluation\n")
	writeTable(t, filepath.Join(folder, "notes.txt"), "notes\n")
	out, warned, err := tally(t, false, "--studio", studio)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, warned)
	}
	second := EvaluationsDir + "/2026-12-20-the-second.md"
	lines := strings.Split(out, "\n")
	if len(lines) < 7 || !strings.HasPrefix(lines[1], "studio") || !strings.Contains(lines[1], "evaluations not in that commit: "+second) || strings.Contains(lines[1], "2026-12-01") ||
		strings.Contains(lines[1], "notes.txt") || strings.Contains(lines[1], "rows not in that commit") || !strings.HasPrefix(lines[2], "missing ") || !strings.HasPrefix(lines[3], "missing ") ||
		!strings.HasPrefix(lines[4], "evaluation ") || !holds(lines[4], "2026-12-20", "2026-12-20-the-second.md", "2026-12-01") || strings.Contains(lines[4], "the-first") ||
		strings.Index(lines[4], "2026-12-20") > strings.Index(lines[4], "2026-12-01") || !strings.HasPrefix(lines[5], "flag ") || !holds(lines[5], "no case fires") || lines[6] != "" {
		t.Errorf("the first lines:\n%s", out)
	}
	if !strings.Contains(out, EvaluationsDir+"/notes.txt: "+unreadName.words()) {
		t.Errorf("the name of no record's is not left out:\n%s", out)
	}
	raw, _, err := tally(t, true, "--studio", studio)
	var rep Report
	at := func(key string) int { return strings.Index(raw, `"`+key+`":`) }
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || !slices.Equal(rep.Uncommitted, []string{second}) || rep.LastEvaluation.Day != "2026-12-20" ||
		rep.LastEvaluation.Before != "2026-12-01" || rep.Flag == nil || len(rep.Flag) != 0 || at("missing") > at("last_evaluation") || at("last_evaluation") > at("flag") || at("flag") > at("entries") {
		t.Errorf("--json: %+v, %v\n%s", rep, err, raw)
	}
	outside := t.TempDir()
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, folder); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tally(t, false, "--studio", studio); err == nil || !strings.Contains(err.Error(), "the studio's "+EvaluationsDir+": ") {
		t.Errorf("the folder as a link out of the studio: %v", err)
	}
}

// A read whose effort places it in an entry the roster lacks is named with
// its entry's key whole, an effort of 90 letters uncut.
func TestAReadOfNoRosterEntryIsNamedWithItsEffortWhole(t *testing.T) {
	effort := strings.Repeat("e", 90)
	p, _, _ := tallyWorld(t, worldReads+"2026-10-30,2,astra,"+effort+",1,,0\n", worldFindings)
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	whole := "entry inspector;review;codex;gpt-6-astra;" + effort + " is not in the roster"
	if !names(rep.LeftOut, ReadsFile, 3, whole) {
		t.Errorf("left out %q; want row 3 named with %q", rep.LeftOut, whole)
	}
	if out, _, err := tally(t, false, "--studio", p.Studio("p")); err != nil || !strings.Contains(out, ReadsFile+" row 3: "+whole) {
		t.Errorf("printed, %v:\n%s", err, out)
	}
}

// `saasy tally` over a read and a finding whose reader's name saasy's table
// lacks refuses neither and goes on: it names each, the read left out of its
// reader's counts and still another reader of its read, and the finding left
// out of its reader's findings by outcome and grade, in its report and its
// text. Its other readers' counts are
// TestCoReaderRecallCountsWhatAnotherReaderOfTheReadFound.
func TestTheTallyNamesAReaderTheTableLacksAndGoesOn(t *testing.T) {
	reads := "date,pr,reader,effort,held_h,held_mh,held_m\n2026-10-30,1,gemini-3,high,1,0,0\n"
	findings := "pr,finding,grade,reader,effort,found,outcome,date\n1,the lock is dropped,high,gemini-3,high,yes,fixed,2026-10-30\n"
	p, _, _ := tallyWorld(t, reads, findings)
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	unknown := []string{`reader "gemini-3"`, "not a name the tally knows", "astra, astra-6.3, fable-5.1, opus-5.5, opus-5.6, sonnet-5.5"}
	if len(rep.LeftOut) != 2 || !names(rep.LeftOut, ReadsFile, 2, append(unknown, "still another reader")...) ||
		!names(rep.LeftOut, FindingsFile, 2, append(unknown, "left out of its reader's findings by outcome and grade alone")...) {
		t.Errorf("left out %q", rep.LeftOut)
	}
	out, _, err := tally(t, false, "--studio", p.Studio("p"))
	if err != nil || !strings.Contains(out, ReadsFile+` row 2: reader "gemini-3"`) || !strings.Contains(out, FindingsFile+` row 2: reader "gemini-3"`) {
		t.Errorf("printed, %v:\n%s", err, out)
	}
}

// `saasy tally` over a read of Sonnet 5.5 at high, a reader the table names
// and the roster lacks, and a finding it found with an outcome, refuses
// neither: it names the read as of no roster entry, counted in no reader's
// summary, and the finding as left out of its reader's findings by outcome
// and grade alone, and names nothing else. The counts are
// TestSonnetsReadAndFindingsCountForTheirPullRequestAlone.
func TestTheTallyNamesSonnetsReadAndFindingAsOfNoRosterEntry(t *testing.T) {
	reads := "date,pr,reader,effort,held_h,held_mh,held_m,outcomes\n2026-10-30,1,sonnet-5.5,high,1,0,0,yes\n"
	findings := "pr,finding,grade,reader,effort,found,outcome,date\n1,the lock is dropped,high,sonnet-5.5,high,yes,fixed,2026-10-30\n"
	p, _, _ := tallyWorld(t, reads, findings)
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	notInRoster := " entry inspector;review;claudecode;claude-sonnet-5-5;high is not in the roster, "
	finding := FindingsFile + " row 2:" + notInRoster + "so it is left out of its reader's findings by outcome and grade alone"
	if len(rep.LeftOut) != 2 || !names(rep.LeftOut, ReadsFile, 2, notInRoster, "no reader's summary counts the read", "still another reader") || !slices.Contains(rep.LeftOut, finding) {
		t.Errorf("left out %q", rep.LeftOut)
	}
	out, _, err := tally(t, false, "--studio", p.Studio("p"))
	if err != nil || !strings.Contains(out, ReadsFile+" row 2:"+notInRoster) || !strings.Contains(out, finding) {
		t.Errorf("printed, %v:\n%s", err, out)
	}
}
