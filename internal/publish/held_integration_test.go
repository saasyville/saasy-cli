//go:build integration

package publish

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A charter.toml whose private_words, ticket_prefix, old_id_forms, or
// [mirror] remote or builder differ from its commit's stops the publication
// once the charter is opened, naming the key and the commit as the mend, with
// no git started past the charter's and nothing published or recorded;
// committed, it publishes.
func TestACharterFileThatDiffersFromItsCommitStopsPublish(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	file := filepath.Join(f.p.Charter("proj"), charter.File)
	committed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for key, c := range map[string]struct{ from, to string }{
		"private_words":    {`"zorblax", `, `"zorblax", "a-new-word", `},
		"ticket_prefix":    {`ticket_prefix = "qa"`, `ticket_prefix = "qb"`},
		"old_id_forms":     {`ticket_prefix = "qa"`, "ticket_prefix = \"qa\"\nold_id_forms = true"},
		"[mirror] remote":  {`remote = "` + publicRemote + `"`, `remote = "https://github.com/org/api-elsewhere"`},
		"[mirror] builder": {`builder = "api"`, `builder = "web"`},
	} {
		edited := strings.Replace(string(committed), c.from, c.to, 1)
		if edited == string(committed) {
			t.Fatalf("%s: the fixture's charter.toml holds no %q", key, c.from)
		}
		if err := os.WriteFile(file, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
		f.calls()
		_, stderr, status := f.run("--kind", "changed", "--line", "Publish the code")
		if status != exitNotMade || !strings.Contains(stderr, "differs in its charter.toml on disk from its commit") || !strings.Contains(stderr, " in "+key+", which saasy publish reads from the commit: nothing more is started. Commit the charter, `saasy charter sync`") {
			t.Errorf("%s: %d %s", key, status, stderr)
		}
		for _, c := range f.calls() {
			if strings.Contains(c.args, "-C ") && !strings.Contains(c.args, "-C "+f.p.Charter("proj")+" ") || strings.Contains(c.args, f.p.Checkouts("proj")) || strings.Contains(c.args, f.p.Records("proj")) {
				t.Errorf("%s: %s was started past the charter's open", key, c.args)
			}
		}
		if f.publicMain() != "" || len(f.publications()) != 0 {
			t.Errorf("%s: something was published or recorded", key)
		}
	}
	if err := os.WriteFile(file, committed, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 || f.publicMain() == "" {
		t.Errorf("the charter as committed: %d %s", status, stderr)
	}
}

// A public line, from --line or the ticket, and a file's bytes or path that
// hold a secret the command holds (the Builder's token, as written or with a
// zero-width space inside, a token a host minted for it, a line of the
// publishing App's key) are refused, exit 2, with the public side and the
// copy unchanged and nothing recorded, the error saying none of it.
func TestALineOrAFileHoldingASecretPublishHoldsIsRefusedWithThePublicSideUnchanged(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	base := f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	public := f.publicMain()
	f.task("qa-1a2b3c4", "proj", "api", ticket.PublicLine{Text: "Added " + builderToken, Kind: "added"}, nil)
	keyLine := strings.Split(publisherKey(), "\n")[3]
	flags := []string{"--kind", "added", "--line", "Added the notes"}
	held := "holds the GitHub token (" + run.EnvGitHubToken + "), which saasy publish holds, in "
	// The Builder's token with a zero-width space inside, which neither a
	// search of the text as written nor its packed view reads as the token.
	broken := builderToken[:10] + string(rune(0x200b)) + builderToken[10:]
	for _, c := range []struct {
		name, path, content string
		trailers, flags     []string
		want                string
	}{
		{"the Builder's token in --line", "notes.md", "notes\n", nil, []string{"--kind", "added", "--line", "Added " + builderToken}, "holds what saasy publish takes out of all it prints and records"},
		{"the Builder's token in the ticket's line", "notes.md", "notes\n", []string{"qa-1a2b3c4"}, nil, "holds what saasy publish takes out of all it prints and records"},
		{"the Builder's token in a file", "config.txt", "token = " + builderToken + "\n", nil, flags, held + "the file config.txt"},
		{"the Builder's token in a path", "docs/" + builderToken + ".md", "notes\n", nil, flags, held + "the path of docs/[the GitHub token (" + run.EnvGitHubToken + ") removed].md"},
		{"the Builder's token with a zero-width space inside in a file", "config.txt", "token = " + broken + "\n", nil, flags, held + "the file config.txt"},
		{"the Builder's token with a zero-width space inside in a path", "docs/" + broken + ".md", "notes\n", nil, flags, held + "the path of [removed: this text held the GitHub token (" + run.EnvGitHubToken + ")]"},
		{"a minted token in a file", "notes.md", "from " + privateToken + "\n", nil, flags, "holds a token a code host minted, which saasy publish holds, in the file notes.md"},
		{"a line of the publishing App's key in a file", "notes.md", keyLine + "\n", nil, flags, "holds the publishing App's key (" + run.EnvGitHubPublisherKey + "), which saasy publish holds, in the file notes.md"},
	} {
		testutil.Git(t, f.work, "reset", "-q", "--hard", base)
		f.write(c.path, c.content, "")
		f.merge(ticketMerge(c.name, c.trailers...))
		before := len(objects(t, f.p.Mirror("proj")))
		_, stderr, status := f.run(c.flags...)
		if status != exitNotMade || !strings.Contains(stderr, c.want) || !strings.Contains(stderr, "Nothing is published") && !strings.Contains(stderr, "nothing is published") {
			t.Errorf("%s: %d %s\nwant %q", c.name, status, stderr, c.want)
		}
		if strings.Contains(stderr, builderToken[:10]) || strings.Contains(stderr, builderToken[10:]) || strings.Contains(stderr, privateToken) || strings.Contains(stderr, keyLine) {
			t.Errorf("%s: the error holds the secret: %s", c.name, stderr)
		}
		if f.publicMain() != public || len(objects(t, f.p.Mirror("proj"))) != before || len(f.publications()) != 1 {
			t.Errorf("%s: the public side or the copy changed, or something was recorded", c.name)
		}
	}
}

// One project is taken through each end in turn, so a step leaves behind what
// the next one meets: the push whose record fails is what the run after it
// finds on the public side.
func TestEachEndOfAPublicationSaysTheCodeOfItsCause(t *testing.T) {
	f := newFixture(t)
	refused := func(what, code string, args ...string) cli.ErrorValues {
		t.Helper()
		stdout, stderr, status := f.run(append(args, "--json")...)
		var got struct{ Error cli.ErrorValues }
		if err := json.Unmarshal([]byte(stderr), &got); err != nil || status != 2 || stdout != "" || string(got.Error.Code) != code {
			t.Fatalf("%s: %v, exit %d, %q, %q, want the code %s", what, err, status, stdout, stderr, code)
		}
		return got.Error
	}
	line := []string{"--kind", "changed", "--line", "Change the code"}
	f.write("README.md", "the code\n", "")
	first := f.merge("a merge")
	// The merge and the public commit in the message, and in the hint the act
	// that writes the record.
	unrecorded := func(what, merge, act string, args ...string) {
		t.Helper()
		v := refused(what, "publication-not-recorded", args...)
		if !strings.Contains(v.Message, merge[:10]+" is published as "+f.publicMain()[:10]) || !strings.Contains(v.Hint, act) || !strings.Contains(v.Hint, "writes") {
			t.Errorf("%s: %+v, want the merge %s, the public commit %s, and %q", what, v, merge, f.publicMain(), act)
		}
	}

	file := filepath.Join(f.p.Charter("proj"), charter.File)
	committed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(committed), "[mirror]\nremote = \""+publicRemote+"\"\nbuilder = \"api\"\n", "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if v := refused("no [mirror]", "publication-not-made", line...); !strings.Contains(v.Message, "has no [mirror]") || !strings.Contains(v.Hint, "[mirror] names remote") {
		t.Errorf("no [mirror]: %+v", v)
	}
	if err := os.WriteFile(file, committed, 0o644); err != nil {
		t.Fatal(err)
	}

	reader, closed := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	f.printTo = closed
	if v := refused("a report that cannot be printed", "report-not-printed", line...); !strings.Contains(v.Hint, "run saasy publish --dry-run") || !strings.Contains(v.Hint, first[:10]) {
		t.Errorf("a report that cannot be printed: %+v", v)
	}
	if v := refused("a dry run's report that cannot be printed", "report-not-printed", "--dry-run"); !strings.Contains(v.Hint, "the same command with --dry-run") {
		t.Errorf("a dry run's report that cannot be printed: %+v", v)
	}
	f.printTo = nil
	if f.publicMain() == "" || len(f.publications()) != 1 {
		t.Fatal("the publication whose report was not printed was not made")
	}
	if stdout, stderr, status := f.run("--dry-run"); status != 0 || !strings.Contains(stdout, first[:10]+" is published as "+f.publicMain()[:10]) {
		t.Errorf("the dry run that the hint names does not show the publication: exit %d, %q, %q", status, stdout, stderr)
	}

	f.write("README.md", "the code, again\n", "")
	merge := f.merge("a second merge")
	lock := filepath.Join(f.p.Records("proj"), ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	before := f.publicMain()
	unrecorded("a record not written after the push", merge, "the next saasy publish", line...)
	pushed := f.publicMain()
	unrecorded("a record not written for a tree the public side holds", merge, "the next saasy publish", line...)
	if _, stderr, status := f.run(line...); status != 2 || !strings.HasPrefix(stderr, "error: ") || strings.Contains(stderr, "is published as") {
		t.Errorf("the same without --json: exit %d, %q, want the cause alone", status, stderr)
	}
	if pushed == before || f.publicMain() != pushed || len(f.publications()) != 1 {
		t.Error("the merge was not pushed once, or it was recorded")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, stderr, status := f.run(line...); status != 0 || len(f.publications()) != 2 {
		t.Fatalf("the merge held was not recorded: exit %d, %q", status, stderr)
	}

	f.write("README.md", "the code, a third time\n", "")
	f.merge("a third merge")
	f.write("README.md", "the code, mended\n", "")
	named := f.merge("a merge over the third")
	kept := filepath.Join(f.p.Mirror("proj"), ".git", "refs", "remotes", "origin", "main.lock")
	if err := os.WriteFile(kept, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	unrecorded("a copy that could not take the pushed commit", named, "run saasy publish --through "+named[:10]+" again, with the same --line and --kind", append([]string{"--through", named}, line...)...)
	if f.publicMain() == pushed || len(f.publications()) != 2 {
		t.Error("the named merge was not pushed, or it was recorded")
	}
	if err := os.Remove(kept); err != nil {
		t.Fatal(err)
	}

	f.write("README.md", "the code, a fourth time\n", "")
	f.merge("a fourth merge")
	if v := refused("a public side the records do not know", "publication-not-made", "--through", f.merge("a fifth merge"), "--kind", "changed", "--line", "Change the code"); !strings.Contains(v.Message, "a publication's record is missing") || !strings.Contains(v.Hint, "until the Chief has looked") {
		t.Errorf("a public side the records do not know: %+v", v)
	}
}

func TestAPublicationThatCouldNotBeMadeSaysItsCodeAndItsHintAndNoSecret(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	f.write("README.md", "the code, again\n", "")
	stopped := f.merge(ticketMerge("a merge", builderToken))
	stdout, stderr, status := f.run("--json")
	var got struct{ Error cli.ErrorValues }
	if err := json.Unmarshal([]byte(stderr), &got); err != nil || strings.Count(stderr, "\n") != 1 || stdout != "" || status != exitNotMade {
		t.Fatalf("not one line of JSON on standard error alone: %v, exit %d, %q, %q", err, status, stdout, stderr)
	}
	removed := "[the GitHub token (" + run.EnvGitHubToken + ") removed]"
	if v := got.Error; v.Code != "publication-not-made" || !strings.Contains(v.Message, stopped[:10]) || !strings.Contains(v.Message, removed) || !strings.Contains(v.Hint, "stops "+stopped[:10]+", saasy publish --through <that merge> publishes") {
		t.Errorf("the error: %+v", v)
	}
	_, text, status := f.run()
	if want := "error: " + got.Error.Message + ". " + got.Error.Hint + "\n"; text != want || status != exitNotMade {
		t.Errorf("without --json: exit %d, %q, want %q", status, text, want)
	}
	if strings.Contains(stderr+text, builderToken) {
		t.Errorf("the token is said:\n%s%s", stderr, text)
	}
}

// What the command prints and what its report gives pass the redactor: the
// charter's warning naming a file of its folder named for the Builder's
// token, a covered merge's trailer that is that token, said in its why, and
// an allow-list's problem quoting an Anthropic token by its form, in the text
// report and in --json alike, and the publishing App's bot named with that
// token, in a dry run's --json; a hit's text keeps the character that draws
// nothing the scan skipped inside it, in --json as it is and written out in
// the text report.
func TestWhatPublishPrintsPassesTheRedactor(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	if _, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 0 {
		t.Fatalf("%d %s", status, stderr)
	}
	if err := os.WriteFile(filepath.Join(f.p.Charter("proj"), builderToken), []byte("a stray file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	token := "sk-" + "ant-" + "api03-" + strings.Repeat("Q", 24)
	f.write("README.md", "the code, covered\n", "")
	covered := f.merge(ticketMerge("a covered merge", builderToken))
	f.write(scan.AllowFile, "[[entry]]\ntext = \""+token+"\"\nfile = \"notes.md\"\nwhy = \"kept\"\n", "")
	zw := "zorb" + string(rune(0x200b)) + "lax"
	f.write("notes.md", "on "+zw+"\n", "")
	named := f.merge("the named merge")
	removed := "[the GitHub token (" + run.EnvGitHubToken + ") removed]"
	args := []string{"--through", named[:12], "--kind", "changed", "--line", "Add the notes"}

	stdout, stderr, status := f.run(args...)
	if status != 1 || !strings.Contains(stdout, `zorb\u{200b}lax`) || !strings.Contains(stdout, "covers  "+covered[:10]) || !strings.Contains(stdout, "`"+removed+"`") || !strings.Contains(stdout, `entry for "[an Anthropic token removed]"`) || !strings.Contains(stderr, "uncommitted changes ("+removed+")") {
		t.Errorf("the text report: %d\n%s%s", status, stdout, stderr)
	}
	if strings.Contains(stdout+stderr, builderToken) || strings.Contains(stdout+stderr, token) {
		t.Errorf("the text report holds a secret:\n%s%s", stdout, stderr)
	}

	stdout, stderr, status = f.run(append(args, "--json")...)
	var rep Report
	if status != 1 || json.Unmarshal([]byte(stdout), &rep) != nil || len(rep.Hits) != 1 || rep.Hits[0].Text != zw || len(rep.Covered) != 1 || !strings.Contains(rep.Covered[0].Why, removed) || len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "[an Anthropic token removed]") {
		t.Errorf("the report in --json: %d %+v\n%s%s", status, rep, stdout, stderr)
	}
	if strings.Contains(stdout+stderr, builderToken) || strings.Contains(stdout+stderr, token) {
		t.Errorf("the report in --json holds a secret:\n%s%s", stdout, stderr)
	}

	f.pub.bot = "pub-" + builderToken + "[bot]"
	f.remove(scan.AllowFile)
	f.write("notes.md", "the notes\n", "")
	mended := f.merge("the mend")
	stdout, stderr, status = f.run("--through", mended[:12], "--kind", "changed", "--line", "Add the notes", "--dry-run", "--json")
	rep = Report{}
	if status != 0 || json.Unmarshal([]byte(stdout), &rep) != nil || rep.Outcome != WouldPublish || rep.Bot != "pub-"+removed+"[bot]" || strings.Contains(stdout+stderr, builderToken) {
		t.Errorf("a dry run's report in --json, its bot named with the Builder's token: %d %+v\n%s%s", status, rep, stdout, stderr)
	}
}
