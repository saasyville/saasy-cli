//go:build integration

package publish

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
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
