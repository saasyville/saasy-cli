//go:build integration

package tally

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// `saasy tally` over records of two repositories' pull requests 1 names, in
// its report's rows left out, each row of pr 1 that gives no repo, a read's
// and a finding's, and names that read for nothing else: it is out of the
// tables before the roster is looked at. The counts are
// TestARowWithNoRepoOfANumberTwoRepositoriesShareIsLeftOutAndNamed.
func TestTheTallyReportsARowOfASharedNumberThatGivesNoRepo(t *testing.T) {
	reads := "date,pr,reader,effort,held_h,held_mh,held_m,repo\n2026-10-30,1,astra,max,1,,0,example/api\n2026-10-30,1,astra,max,1,,0,\n"
	findings := "pr,finding,grade\n1,the lock is dropped,high\n"
	p, _, origin := tallyWorld(t, reads, findings)
	seed := testutil.CloneOf(t, origin)
	for i, repo := range []string{"example/api", "example/app"} {
		if err := (ticket.Store{Dir: seed}).WriteRun(run(i+1, 30, 1, "merged", in(repo, 1, opus))); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "two repositories' pull requests 1")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	for _, want := range []string{ReadsFile + " row 3: pr 1 is a pull request's number in more than one repository (example/api, example/app)", FindingsFile + " row 2: pr 1 is a pull request's number in more than one repository (example/api, example/app)"} {
		if !slices.ContainsFunc(rep.LeftOut, func(s string) bool { return strings.HasPrefix(s, want) }) {
			t.Errorf("left out %q; want %q", rep.LeftOut, want)
		}
	}
	notInRoster := " entry inspector;review;codex;gpt-6-astra;max is not in the roster"
	if !slices.Contains(rep.LeftOut, ReadsFile+" row 2:"+notInRoster+", so no window counts the read") || slices.ContainsFunc(rep.LeftOut, func(s string) bool { return strings.HasPrefix(s, ReadsFile+" row 3:"+notInRoster) }) {
		t.Errorf("the reads named for no roster entry: %q", rep.LeftOut)
	}
}

// `saasy tally` names a finding of an entry the roster lacks, Astra's here,
// whose repo, an address, matches none of the project's pull requests, as
// left out of its reader's findings by outcome and grade without "alone": it
// is held for no pull request, as its other name says. A finding whose repo
// matches example/api's pull request 1 is named with "alone", held for it.
func TestTheTallyNamesAFindingOfNoRosterEntryWhoseRepoMatchesNoneAsHeldForNone(t *testing.T) {
	findings := "pr,finding,grade,reader,effort,found,outcome,date,repo\n" +
		"1,the lock is dropped,high,astra,max,yes,fixed,2026-10-30,example/api\n" +
		"1,a typo,low,astra,max,yes,fixed,2026-10-30,https://github.com/example/api\n"
	p, _, origin := tallyWorld(t, worldReads, findings)
	seed := testutil.CloneOf(t, origin)
	if err := (ticket.Store{Dir: seed}).WriteRun(run(1, 30, 1, "merged", in("example/api", 1, opus))); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "example/api's pull request 1")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	raw, warned, err := tally(t, true, "--studio", p.Studio("p"))
	var rep Report
	if err != nil || json.Unmarshal([]byte(raw), &rep) != nil {
		t.Fatalf("--json: %v\n%s%s", err, raw, warned)
	}
	notInRoster := " entry inspector;review;codex;gpt-6-astra;max is not in the roster, so it is left out of its reader's findings by outcome and grade"
	for _, want := range []string{
		FindingsFile + " row 2:" + notInRoster + " alone",
		FindingsFile + " row 3:" + notInRoster,
		FindingsFile + ` row 3: repo "https://github.com/example/api" and pr 1 name none of the project's pull requests: those numbered 1 are in example/api, so the finding is held for no pull request`,
	} {
		if !slices.Contains(rep.LeftOut, want) {
			t.Errorf("left out %q; want %q", rep.LeftOut, want)
		}
	}
	if slices.Contains(rep.LeftOut, FindingsFile+" row 3:"+notInRoster+" alone") {
		t.Errorf("the finding held for no pull request named as held still: %q", rep.LeftOut)
	}
}
