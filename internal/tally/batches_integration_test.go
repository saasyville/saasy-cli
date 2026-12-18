//go:build integration

package tally

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// atClock sets the tally's clock to at for the test, which therefore does not
// run in parallel.
func atClock(t *testing.T, at time.Time) {
	t.Helper()
	was := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = was })
}

// batchWorld is a machine whose one project, p, has a charter of Builders api
// and web on one repository, web's batch at level 3 from 2027-03-18, after
// the since of the charter fixture's roster entries, so that no move stops
// it, for two tickets; its records, cloned from an origin, holding runs, each
// pushed there; and a studio holding reads, findings, and, where batches is
// not "", the reader batches' file, each committed. It returns the machine's
// paths.
func batchWorld(t *testing.T, runs []*ticket.RunRecord, reads, findings, batches string) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	origin := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{RecordsRemote: origin}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("sv")+testutil.CharterBuilder("api", "git@example.invalid:org/api.git", "go")+
		testutil.CharterBuilder("web", "git@example.invalid:org/api.git", "go")+"\n[[shadow_batch]]\nbuilder = \"web\"\nlevels = [3]\ncount = 2\nfrom = 2027-03-18\n")
	seed := testutil.CloneOf(t, origin)
	for _, keep := range []string{"tickets/.keep", "runs/.keep"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(seed, keep)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(seed, keep), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range runs {
		r.SchemaVersion, r.Project, r.Machine = ticket.SchemaVersion, "p", "host-b"
		if err := (ticket.Store{Dir: seed}).WriteRun(r); err != nil {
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
	files := map[string]string{ReadsFile: reads, FindingsFile: findings}
	if batches != "" {
		files[ReaderShadowsFile] = batches
	}
	committed(t, p.Studio("p"), files)
	return p
}

// claimedRuns are a real run of ticket tk by api at level 3, claimed at
// claimed, and a shadow of it by web.
func claimedRuns(tk, realID, shadowID string, claimed time.Time) []*ticket.RunRecord {
	entry := ticket.BuilderEntry("", config.VendorClaudeCode, "", "")
	real := &ticket.RunRecord{RunID: realID, Ticket: tk, RunEntry: entry, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, Level: 3, StartedAt: claimed,
		BuilderPart: ticket.BuilderPart{Builder: "api", BaseCommit: strings.Repeat("a", 40)}}
	shadow := &ticket.RunRecord{RunID: shadowID, Ticket: tk, RunEntry: entry, Attempt: ticket.AttemptShadow, Status: ticket.StatusDone, Level: 3, StartedAt: claimed.Add(time.Hour),
		BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: realID, BaseCommit: strings.Repeat("a", 40)}}
	return []*ticket.RunRecord{real, shadow}
}

// `saasy tally` counts the charter's batches from the records it pulled and
// the studio's from its reads, each with its state, a shadow no batch holds
// named, under the clock the test sets; a reader batch its file's keys leave
// wrong, and a read naming it, are named, and the tally goes on, with the
// same in the text, after the entries, and none of it among what is left
// out.
func TestTheTallyCountsTheBatchesAndGoesOnPastTheirProblems(t *testing.T) {
	atClock(t, time.Date(2027, 3, 20, 12, 0, 0, 0, time.UTC))
	runs := append(claimedRuns("ex-0000001", "0b5c1c9e-6a53-4c5e-9a55-000000000001", "0b5c1c9e-6a53-4c5e-9a55-000000000002", time.Date(2027, 3, 19, 9, 0, 0, 0, time.UTC)),
		claimedRuns("ex-0000002", "0b5c1c9e-6a53-4c5e-9a55-000000000003", "0b5c1c9e-6a53-4c5e-9a55-000000000004", time.Date(2027, 3, 17, 9, 0, 0, 0, time.UTC))...)
	batches := "[[batch]]\nentry = \"inspector;review;codex;gpt-6.3-astra;max\"\nlevels = [3]\ncount = 4\nfrom = 2027-03-18\nokayed = \"a person, 2026-01-30\"\n\n" +
		"[[batch]]\nentry = \"inspector;review;codex;gpt-6.3-astra;high\"\nlevels = [2]\ncount = 0\nfrom = 2027-03-18\nokayed = \"a person, 2026-01-30\"\n"
	reads := "pr,reader,effort,date,held_h,held_mh,held_m,risk_level,read_kind,round,batch\n" +
		"1,astra-6.3,max,2027-03-19,0,0,0,3,first,1,2027-03-18\n" +
		"2,astra-6.3,high,2027-03-19,0,0,0,2,first,1,2027-03-18\n"
	p := batchWorld(t, runs, reads, worldFindings, batches)
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	b := rep.Batches
	if len(b.Builder) != 1 || b.Builder[0].Builder != "web" || b.Builder[0].State != StateOpen || !slices.Equal(b.Builder[0].Counted, []string{"ex-0000001"}) {
		t.Errorf("the Builder batches: %+v", b.Builder)
	}
	if len(b.Reader) != 2 || b.Reader[0].State != StateOpen || !slices.Equal(b.Reader[0].Counted, []string{"#1"}) || b.Reader[1].State != "" ||
		!slices.Equal(b.Reader[1].Named, []string{"it has count 0: it is 1 or more, the first reads the batch counts; a batch that is to count no more takes an ended", ReadsFile + " row 3: its batch is given no state, so the read counts under none"}) {
		t.Errorf("the reader batches: %+v", b.Reader)
	}
	if len(b.Named) != 1 || !strings.HasPrefix(b.Named[0], "shadow run 0b5c1c9e-6a53-4c5e-9a55-000000000004 (ex-0000002) of builder web, its real run at level 3 claimed 2027-03-17T09:00:00Z: its claim is before 2027-03-18") {
		t.Errorf("named of no batch: %q", b.Named)
	}
	for _, left := range rep.LeftOut {
		if strings.Contains(left, "batch") {
			t.Errorf("a batch's name among what is left out: %q", left)
		}
	}
	out, _, err := tally(t, false, "--studio", p.Studio("p"))
	entries, batch := strings.Index(out, "\nbuilder;code;claudecode;claude-fable-5-1;high  tier 5"), strings.Index(out, "\nbuilder batch web  levels 3, count 2, from 2027-03-18\n  state          open\n  counted        1 of 2: ex-0000001\n")
	if err != nil || entries < 0 || batch < entries || !strings.Contains(out, "\nreader batch inspector;review;codex;gpt-6.3-astra;high  levels 2, count 0, from 2027-03-18") {
		t.Errorf("printed, %v:\n%s", err, out)
	}
}

// The studio's line names the reader batches' file where it differs from the
// studio's commit, beside the tables, and --json's uncommitted holds it; one
// as its commit holds it is not named; and one missing from the studio and
// its commit alike holds no batch, which the tally says, and goes on.
func TestTheStudiosLineNamesTheReaderBatchesFileWhereItDiffers(t *testing.T) {
	atClock(t, time.Date(2027, 3, 20, 12, 0, 0, 0, time.UTC))
	batches := "[[batch]]\nentry = \"inspector;review;codex;gpt-6.3-astra;max\"\nlevels = [3]\ncount = 4\nfrom = 2027-03-18\nokayed = \"a person, 2026-01-30\"\n"
	p := batchWorld(t, nil, worldReads, worldFindings, batches)
	out, warned, err := tally(t, false, "--studio", p.Studio("p"))
	if err != nil || strings.Contains(strings.SplitN(out, "\n", 3)[1], "not in that commit") {
		t.Errorf("the studio as its commit holds it, %v:\n%s%s", err, out, warned)
	}
	if err := os.WriteFile(filepath.Join(p.Studio("p"), filepath.FromSlash(ReaderShadowsFile)), []byte(batches+"\n[[batch]]\nentry = \"inspector;review;codex;gpt-6.3-astra;high\"\nlevels = [2]\ncount = 6\nfrom = 2027-03-19\nokayed = \"a person\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, warned, err = tally(t, false, "--studio", p.Studio("p"))
	if lines := strings.SplitN(out, "\n", 3); err != nil || len(lines) < 2 || !strings.HasPrefix(lines[1], "studio") || !strings.Contains(lines[1], "batches not in that commit: "+ReaderShadowsFile) || strings.Contains(lines[1], "rows not in that commit") {
		t.Errorf("the studio's line, %v:\n%s%s", err, out, warned)
	}
	raw, _, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || !slices.Equal(rep.Uncommitted, []string{ReaderShadowsFile}) || len(rep.Batches.Reader) != 2 {
		t.Errorf("--json: %+v, %v", rep, err)
	}

	p = batchWorld(t, nil, worldReads, worldFindings, "")
	raw, warned, err = tally(t, true, "--studio", p.Studio("p"))
	rep = Report{}
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil || len(rep.Batches.Reader) != 0 || len(rep.Uncommitted) != 0 ||
		!slices.Equal(rep.Batches.Named, []string{ReaderShadowsFile + " is not in the studio, so it holds no reader batch"}) {
		t.Errorf("a studio with no reader batches' file: %+v, %v\n%s", rep, err, warned)
	}
}
