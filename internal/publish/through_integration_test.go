//go:build integration

package publish

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// throughPublished runs saasy publish --through named with args, and holds
// what it did to one commit on the public main, holding named's tree, its
// parent the main before it, its message the report's line, and to each
// merge it covers recorded with that commit and the line and kind the report
// gives it.
func (f *fixture) throughPublished(named string, args ...string) Report {
	f.t.Helper()
	parent := f.publicMain()
	stdout, stderr, status := f.run(append([]string{"--through", named[:12], "--json"}, args...)...)
	var rep Report
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Published || rep.Merge != named {
		f.t.Fatalf("--through %s: %d %+v\n%s%s", named[:10], status, rep, stdout, stderr)
	}
	public := f.publicMain()
	if got, want := testutil.GitOut(f.t, f.public, "rev-parse", public+"^{tree}"), testutil.GitOut(f.t, f.work, "rev-parse", named+"^{tree}"); public != rep.Public || got != want {
		f.t.Errorf("the public main %s holds the tree %s, the named merge %s", public, got, want)
	}
	if got := testutil.GitOut(f.t, f.public, "log", "-1", "--format=%P|%B", public); got != parent+"|"+rep.Line {
		f.t.Errorf("the public commit's parent and message: %q", got)
	}
	pubs := f.publications()
	for _, c := range append(slices.Clone(rep.Covered), Covered{Merge: named, Line: rep.Line, Kind: rep.Kind}) {
		at := slices.IndexFunc(pubs, func(p *ticket.Publication) bool { return p.Merge == c.Merge })
		if at < 0 || pubs[at].Public != public || pubs[at].Line != c.Line || pubs[at].Kind != c.Kind {
			f.t.Errorf("the record of %s: %+v, want the line %q (%s) on %s", c.Merge[:10], pubs, c.Line, c.Kind, public[:10])
		}
	}
	return rep
}

// --through publishes a later merge's tree as one commit over the merges not
// yet published before it, each recorded with that commit, with its own
// ticket's line and kind, or the named merge's where it has none it can take,
// the report naming why; one stuck on a scan hit a later merge mends, one
// stuck on a submodule a later one takes out, and one stuck on its trailer.
// Each refusal of the oldest merge names --through and the merge. Then there
// is nothing to publish.
func TestThroughPublishesALaterMergesTreeOverTheStuckOnes(t *testing.T) {
	f := newFixture(t)
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added the notes", Kind: "added"}, nil)
	f.task("qa-5d6e7f8", "proj", "api", ticket.PublicLine{Text: "Fixed the readme", Kind: "fixed"}, nil)
	f.task("qa-0be1e55", "proj", "api", ticket.PublicLine{Text: "Removed the vendored code", Kind: "removed"}, nil)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	stuck := func(name, merge string, want int, args ...string) {
		t.Helper()
		if _, stderr, status := f.run(args...); status != want || !strings.Contains(stderr, "stops "+merge[:10]+", saasy publish --through <that merge> publishes") {
			t.Errorf("%s: %d %s", name, status, stderr)
		}
	}

	f.write("notes.md", "zorblax\n", "")
	hit := f.merge(ticketMerge("Merge pull request 1", "qa-1a2b3c4"))
	stuck("a scan hit", hit, 1)
	f.write("notes.md", "the notes\n", "")
	mend := f.merge("a merge of the Architect's own")
	stuck("a scan hit, mended later", hit, 1)
	rep := f.throughPublished(mend, "--kind", "fixed", "--line", "Mended the notes")
	if want := []Covered{{Merge: hit, Ticket: "qa-1a2b3c4", Line: "Added the notes", Kind: "added"}}; !slices.Equal(rep.Covered, want) {
		t.Errorf("a merge stuck on a scan hit is covered as %+v", rep.Covered)
	}

	testutil.Git(t, f.work, "update-index", "--add", "--cacheinfo", "160000,"+mend+",vendored")
	testutil.Git(t, f.work, "commit", "-q", "-m", "a submodule")
	testutil.Git(t, f.work, "push", "-q", "origin", "main")
	sub := testutil.GitOut(t, f.work, "rev-parse", "HEAD")
	stuck("a submodule", sub, exitNotMade, "--kind", "changed", "--line", "Vendor the code")
	testutil.Git(t, f.work, "rm", "-q", "--cached", "vendored")
	f.write("README.md", "the code, unvendored\n", "")
	unvendored := f.merge(ticketMerge("Merge pull request 2", "qa-0be1e55"))
	rep = f.throughPublished(unvendored)
	if len(rep.Covered) != 1 || rep.Covered[0].Merge != sub || rep.Covered[0].Ticket != "" || rep.Covered[0].Line != "Removed the vendored code" || rep.Covered[0].Kind != "removed" || !strings.Contains(rep.Covered[0].Why, "names no ticket") {
		t.Errorf("a merge stuck on a submodule is covered as %+v", rep.Covered)
	}

	f.write("README.md", "the code, again\n", "")
	trailer := f.merge(ticketMerge("Merge pull request 3", "zz-1a2b3c4"))
	stuck("a trailer", trailer, exitNotMade)
	f.write("README.md", "the code, a third time\n", "")
	named := f.merge(ticketMerge("Merge pull request 4", "qa-5d6e7f8"))
	if stdout, stderr, status := f.run("--through", named[:12], "--dry-run"); status != 0 || !strings.Contains(stdout, "covers  "+trailer[:10]+"  Fixed the readme  (fixed, the line of "+named[:10]+": the merge "+trailer[:10]+" names `zz-1a2b3c4` in its Saasy-Ticket trailer") {
		t.Errorf("the dry run's report of a merge stuck on its trailer: %d %s%s", status, stdout, stderr)
	}
	rep = f.throughPublished(named)
	if len(rep.Covered) != 1 || rep.Covered[0].Merge != trailer || rep.Covered[0].Line != "Fixed the readme" || rep.Covered[0].Kind != "fixed" || rep.Ticket != "qa-5d6e7f8" {
		t.Errorf("a merge stuck on its trailer is covered as %+v", rep)
	}
	if stdout, _, status := f.run("--kind", "changed", "--line", "Nothing new"); status != 0 || !strings.Contains(stdout, "nothing to publish") || len(f.publications()) != 7 {
		t.Errorf("with every merge published: %d %s, %d records", status, stdout, len(f.publications()))
	}
}

// --through is refused, nothing fetched, published, or recorded, where it
// names no merge's ID, where nothing is left to publish, where it names the
// oldest merge not yet published, an earlier one, or a commit off the base
// branch's first-parent history, and while the Architect's records clone
// holds a write not yet taken where a merge it covers names a ticket; naming
// the merge of a side branch that mends the oldest, it publishes, and the
// side branch's commit is never recorded.
func TestThroughIsRefusedUnlessItNamesALaterMergeOfTheFirstParentHistory(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	first := f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	public := f.publicMain()
	refused := func(name, through, want string) {
		t.Helper()
		f.calls()
		_, stderr, status := f.run("--through", through, "--kind", "changed", "--line", "Change the code")
		if status != exitNotMade || !strings.Contains(stderr, want) {
			t.Errorf("%s: %d %s\nwant %q", name, status, stderr, want)
		}
		for _, c := range f.calls() {
			if strings.Contains(c.args, f.p.Mirror("proj")) {
				t.Errorf("%s: %s was started on the public side", name, c.args)
			}
		}
		if f.publicMain() != public || len(f.publications()) != 1 {
			t.Errorf("%s: something was published or recorded", name)
		}
	}
	refused("nothing to publish", first[:12], "every merge of the base branch is published already")
	refused("no merge's ID", "HEAD", "--through `HEAD` is no merge's ID")

	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added the notes", Kind: "added"}, nil)
	f.write("notes.md", "zorblax\n", "")
	oldest := f.merge(ticketMerge("a hit", "qa-1a2b3c4"))
	testutil.Git(t, f.work, "checkout", "-q", "-b", "side")
	f.write("notes.md", "the notes\n", "")
	testutil.Git(t, f.work, "commit", "-q", "-am", "a mend on the side branch")
	side := testutil.GitOut(t, f.work, "rev-parse", "HEAD")
	testutil.Git(t, f.work, "checkout", "-q", "main")
	testutil.Git(t, f.work, "merge", "-q", "--no-ff", "-m", "merge the side branch", "side")
	testutil.Git(t, f.work, "push", "-q", "origin", "main")
	merge := testutil.GitOut(t, f.work, "rev-parse", "HEAD")
	refused("the oldest", oldest[:12], "names "+oldest[:10]+", the oldest merge not yet published")
	refused("an earlier merge", first, "names "+first[:10]+", which comes before "+oldest[:10])
	refused("a commit off the first-parent history", side[:12], "names no commit of the base branch's first-parent history")

	// The wait for the Architect's writes holds for a covered merge's ticket,
	// though the named merge names none.
	clone := f.p.ArchitectRecords("proj")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), f.p.Records("proj"), clone); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "a write not yet taken")
	refused("a covered merge's ticket before the Architect's writes are taken", merge[:12], "holds 1 commit(s) they have not taken, which may change its line: the daemon's next tick takes them, within about a minute while saasy serve runs, or says in its log why it refuses them. Nothing is published: once they are taken, run saasy publish --through "+merge[:10]+" again, with the same --line and --kind")
	if err := os.RemoveAll(clone); err != nil {
		t.Fatal(err)
	}

	rep := f.throughPublished(merge, "--kind", "fixed", "--line", "Mended the notes")
	if want := []Covered{{Merge: oldest, Ticket: "qa-1a2b3c4", Line: "Added the notes", Kind: "added"}}; !slices.Equal(rep.Covered, want) {
		t.Errorf("the merge of a side branch covers %+v", rep.Covered)
	}
	if slices.ContainsFunc(f.publications(), func(p *ticket.Publication) bool { return p.Merge == side }) {
		t.Error("the side branch's commit was recorded")
	}
}

// A merge --through covers keeps its own ticket's line in its record, so a
// line of its ticket that holds a hit of the scan or a secret the command
// holds refuses the publication, exit 2, naming the merge, its ticket, and
// the mend, before anything is started on the public side, the error holding
// no secret; nothing is published or recorded.
func TestACoveredMergesLineHoldingAHitOrAHeldSecretRefusesThrough(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	base := f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	public := f.publicMain()
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added the zorblax notes", Kind: "added"}, nil)
	f.task("qa-5d6e7f8", "proj", "api", ticket.PublicLine{Text: "Added " + builderToken, Kind: "added"}, nil)
	for _, c := range []struct{ name, id, want string }{
		{"a hit of the scan", "qa-1a2b3c4", "holds what the scan refuses in published text, "},
		{"the Builder's token", "qa-5d6e7f8", "holds what saasy publish takes out of all it prints and records"},
	} {
		testutil.Git(t, f.work, "reset", "-q", "--hard", base)
		f.write("notes.md", "notes\n", "")
		covered := f.merge(ticketMerge("a covered merge", c.id))
		f.write("notes.md", "the notes\n", "")
		named := f.merge("the named merge")
		f.calls()
		_, stderr, status := f.run("--through", named[:12], "--kind", "added", "--line", "Added the notes")
		at := "the merge " + covered[:10] + ", which --through " + named[:10] + " covers, names ticket " + c.id + ", whose public line its record would keep, and it " + c.want
		mend := "`saasy ticket update " + c.id + " --public-line \"<sentence>\" --public-kind <kind>`, then run saasy publish --through " + named[:10] + " again, with the same --line and --kind. Nothing is published"
		if status != exitNotMade || !strings.Contains(stderr, at) || !strings.Contains(stderr, mend) || strings.Contains(stderr, builderToken) {
			t.Errorf("%s: %d %s", c.name, status, stderr)
		}
		for _, call := range f.calls() {
			if strings.Contains(call.args, f.p.Mirror("proj")) {
				t.Errorf("%s: %s was started on the public side", c.name, call.args)
			}
		}
		if f.publicMain() != public || len(f.publications()) != 1 {
			t.Errorf("%s: something was published or recorded", c.name)
		}
	}
}

// A repository's first publication takes the branch as it stands, so a
// refusal of it by the scan offers no --through, and --through there is
// refused, saying that a run without it publishes the branch's newest merge;
// nothing is published or recorded.
func TestAFirstPublicationOffersNoWayPastAndRefusesThrough(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	older := f.merge("a merge")
	f.write("notes.md", "zorblax\n", "")
	newest := f.merge("a hit")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 1 || !strings.Contains(stderr, "the scan found") || strings.Contains(stderr, "--through") {
		t.Errorf("a first publication refused by the scan: %d %s", status, stderr)
	}
	want := "and this is the public repository's first publication, which takes the base branch as it stands: saasy publish without --through publishes " + newest[:10]
	for _, named := range []string{older, newest} {
		if _, stderr, status := f.run("--through", named[:12], "--kind", "changed", "--line", "Publish the code"); status != exitNotMade || !strings.Contains(stderr, want) {
			t.Errorf("--through %s at a first publication: %d %s", named[:10], status, stderr)
		}
	}
	if f.publicMain() != "" || len(f.publications()) != 0 {
		t.Error("something was published or recorded")
	}
}

// The records of a --through publication are written in one commit; one that
// cannot be committed after the push is put back whole, so no covered merge
// stands as the newest recorded, the next plain run stops for the Chief, and
// --through again finds the public side holding the named merge's tree and
// writes them all, with no push; then there is nothing to publish.
func TestTheCoveredRecordsAreWrittenInOneCommitAndAWriteThatFailsIsMadeAgain(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	f.write("notes.md", "zorblax\n", "")
	stuck := f.merge("a hit")
	f.write("notes.md", "the notes\n", "")
	named := f.merge("a mend")
	records := f.p.Records("proj")
	commits := testutil.GitOut(t, records, "rev-list", "--count", "HEAD")
	lock := filepath.Join(records, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--through", named[:12], "--kind", "fixed", "--line", "Mended the notes"}
	_, stderr, status := f.run(args...)
	if status != exitNotMade || !strings.Contains(stderr, "is published as") || !strings.Contains(stderr, "run saasy publish --through "+named[:10]+" again, with the same --line and --kind: it finds the public side holding its tree") {
		t.Fatalf("a records' write that fails: %d %s", status, stderr)
	}
	holding := f.publicMain()
	if pubs := f.publications(); len(pubs) != 1 || testutil.GitOut(t, records, "rev-list", "--count", "HEAD") != commits {
		t.Errorf("after a records' write that failed, the records hold %d publications", len(pubs))
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, stderr, status := f.run("--kind", "fixed", "--line", "Mended the notes"); status != exitNotMade || !strings.Contains(stderr, "someone else changed the public side, or a publication's record is missing") {
		t.Errorf("a plain run after it: %d %s", status, stderr)
	}

	stdout, stderr, status := f.run(append(args, "--json")...)
	var rep Report
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != Recorded || rep.Public != holding || f.publicMain() != holding {
		t.Fatalf("--through again: %d %+v %s%s", status, rep, stdout, stderr)
	}
	files := strings.Fields(testutil.GitOut(t, records, "show", "--name-only", "--format=", "HEAD"))
	if pubs := f.publications(); len(pubs) != 3 || len(files) != 2 || !strings.HasSuffix(files[0]+files[1], ".json") {
		t.Errorf("the records' last commit holds %q, and %d publications are recorded", files, len(pubs))
	}
	if pubs := f.publications(); !slices.ContainsFunc(pubs, func(p *ticket.Publication) bool { return p.Merge == stuck && p.Public == holding }) {
		t.Errorf("the covered merge's record: %+v", pubs)
	}
	if stdout, _, status := f.run("--kind", "fixed", "--line", "Nothing new"); status != 0 || !strings.Contains(stdout, "nothing to publish") {
		t.Errorf("with every merge published: %d %s", status, stdout)
	}
}
