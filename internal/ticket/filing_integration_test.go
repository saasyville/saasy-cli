//go:build integration

package ticket

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// mirroredCharter registers api, helper on api's repository under another
// spelling of its remote, and web, and publishes api's repository.
func mirroredCharter() string {
	return testutil.CharterHead("tw") +
		testutil.CharterBuilder("api", "git@github.com:org/api.git", "go") +
		testutil.CharterBuilder("helper", "https://github.com/org/api", "go") +
		testutil.CharterBuilder("web", "git@github.com:org/web.git", "go") +
		"\n[mirror]\nremote = \"git@github.com:org/public.git\"\nbuilder = \"api\"\n"
}

// A task whose Builder's repository the charter's [mirror] publishes is
// refused by create without its public line, the refusal giving the two
// flags, and taken with one; a second Builder on that repository is held the
// same, and another repository's task, or any task under a charter with no
// [mirror], is taken without one. Both flags or neither, each part's refusal
// naming both; update replaces the pair, given together; get shows the line
// with its kind, and --json carries it. The line's rules row by row are
// TestThePublicLineAndTheTrackAreHeldToTheirRules; the bootstrap's are
// templatescmd's TestTheBootstrapIsFiledUnderCreatesRules.
func TestTheLineIsRequiredWhereTheMirrorPublishes(t *testing.T) {
	charterHome(t, mirroredCharter())
	create := func(to string, more ...string) []string {
		return append([]string{"ticket", "create", "--to", to, "--title", "a task", "--level", "2"}, more...)
	}
	for _, to := range []string{"api", "helper"} {
		if _, _, err := command(t, true, create(to)...); err == nil || !strings.Contains(err.Error(), "whose repository the charter's [mirror] publishes") ||
			!strings.Contains(err.Error(), `--public-line "<sentence>" and --public-kind <kind>`) || !strings.Contains(err.Error(), "Nothing was filed") {
			t.Errorf("%s's task with no line: %v", to, err)
		}
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"the text without the kind": {[]string{"--public-line", "Added the thing."}, "the public line's text is given without its kind: a line has both: give --public-line \"<sentence>\" and --public-kind <kind>, both"},
		"the kind without the text": {[]string{"--public-kind", "added"}, `the public line's kind "added" is given without its text: a line has both: give --public-line`},
		"an empty line":             {[]string{"--public-line", " ", "--public-kind", "added"}, "the public line is empty"},
		"73 characters":             {[]string{"--public-line", strings.Repeat("x", 73), "--public-kind", "added"}, "the public line is 73 characters"},
		"an unknown kind":           {[]string{"--public-line", "Added the thing.", "--public-kind", "feature"}, `kind "feature" is not one of`},
		"a note's line":             {[]string{"--type", "note", "--public-line", "Added the thing.", "--public-kind", "added"}, "a task's, which is run and published; a note takes none"},
	} {
		args := create("web", c.args...)
		if slices.Contains(c.args, "note") {
			args = []string{"ticket", "create", "--to", "web", "--title", "a note", "--type", "note", "--public-line", "Added the thing.", "--public-kind", "added"}
		}
		if _, _, err := command(t, true, args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v\nwant an error holding %q", name, err, c.want)
		}
	}
	lined := ticketOut(t, create("helper", "--public-line", "Added the thing.", "--public-kind", "added")...)
	if lined.PublicLine != (PublicLine{Text: "Added the thing.", Kind: "added"}) {
		t.Errorf("a task filed with its line: %+v", lined.PublicLine)
	}
	if web := ticketOut(t, create("web")...); web.PublicLine != (PublicLine{}) {
		t.Errorf("another repository's task: %+v", web)
	}

	if _, _, err := command(t, true, "ticket", "update", lined.ID, "--public-kind", "fixed"); err == nil || !strings.Contains(err.Error(), "--public-line and --public-kind are given together") {
		t.Errorf("an update of the kind alone: %v", err)
	}
	updated := ticketOut(t, "ticket", "update", lined.ID, "--public-line", "Fixed the thing.", "--public-kind", "fixed")
	if updated.PublicLine != (PublicLine{Text: "Fixed the thing.", Kind: "fixed"}) {
		t.Errorf("the line replaced: %+v", updated.PublicLine)
	}
	if got := ticketOut(t, "ticket", "get", lined.ID); got.PublicLine != updated.PublicLine {
		t.Errorf("get --json: %+v", got.PublicLine)
	}
	if shown, _, err := command(t, false, "ticket", "get", lined.ID); err != nil || !strings.Contains(shown, "line      Fixed the thing.  (fixed, its public commit's message)") {
		t.Errorf("get: %v\n%s", err, shown)
	}

	charterHome(t, strings.Replace(mirroredCharter(), "\n[mirror]\nremote = \"git@github.com:org/public.git\"\nbuilder = \"api\"\n", "", 1))
	if api := ticketOut(t, create("api")...); api.PublicLine != (PublicLine{}) {
		t.Errorf("a task under a charter with no [mirror]: %+v", api)
	}
}

// trackFile is a track.md of status, with its other fields.
func trackFile(status, more string) string {
	return "---\ntitle: A track\nstatus: " + status + "\nowner: chief\ncreated: 2026-11-01\n" + more + "---\n# A track\n"
}

// commitStudio writes files into the studio at dir and commits them, and
// pushes them to its origin where push is set.
func commitStudio(t *testing.T, dir string, files map[string]string, push bool) {
	t.Helper()
	for rel, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "tracks")
	if push {
		testutil.Git(t, dir, "push", "-q", "origin", "main")
	}
}

// gitFolder is every entry of dir's git folder, by its path, with its mode,
// size, time, and bytes, so that a write of any of them is seen.
func gitFolder(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(filepath.Join(dir, ".git"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var raw []byte
		if d.Type().IsRegular() {
			if raw, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		entries[path] = fmt.Sprintf("%v %d %d %x", info.Mode(), info.Size(), info.ModTime().UnixNano(), sha256.Sum256(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// A track given at filing is held to the studio's last synced commit,
// origin's: taken where track.md there says opened, a standing track among
// them, and refused, naming the track, origin's last commit, and what was
// found, where it says exploratory, roadmapped, staged, closed, or dropped,
// where the folder or its track.md is missing, where track.md is empty, told
// apart from one that is a link, where its front matter does not read, and
// where only the studio's own commit, never pushed, holds it. Before origin
// holds a commit there is no synced commit, and while that commit holds no
// tracks' folder, --track is refused, and a task is filed without one, as it
// is once tracks are synced. update holds its --track the same, and refuses
// --track "" as a clear. A filing writes nothing in the studio's git folder.
// The studio with no remote is held to its own last commit.
func TestATrackGivenAtFilingIsHeldToAnOpenedTrackOfTheSyncedStudio(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	remote := testutil.BareRemote(t)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["p"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	studio := p.Studio("p")
	if err := os.MkdirAll(filepath.Dir(studio), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, studio); err != nil {
		t.Fatal(err)
	}
	create := func(more ...string) []string {
		return append([]string{"ticket", "create", "--to", "api", "--title", "a task", "--level", "2"}, more...)
	}
	// Before origin holds a commit, there is no synced commit at all.
	if _, _, err := command(t, true, create("--track", "daily")...); err == nil || !strings.Contains(err.Error(), "--track daily: the studio has no synced commit yet, origin's last commit not found, so it has no tracks") {
		t.Errorf("a track before the studio has a synced commit: %v", err)
	}
	commitStudio(t, studio, map[string]string{"blueprints/index.md": "# Studio\n"}, true)
	if _, _, err := command(t, true, create("--track", "daily")...); err == nil || !strings.Contains(err.Error(), "--track daily: the studio has no tracks yet, origin's last commit (") || !strings.Contains(err.Error(), "a task is filed without --track") {
		t.Errorf("a track before the studio has tracks: %v", err)
	}
	ticketOut(t, create()...)

	opened := "opened: 2026-11-02\n"
	// A track.md that is a link, beside one that is a plain file and empty.
	if err := os.MkdirAll(filepath.Join(studio, "tracks", "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../daily/track.md", filepath.Join(studio, "tracks", "linked", "track.md")); err != nil {
		t.Fatal(err)
	}
	commitStudio(t, studio, map[string]string{
		"tracks/blank/track.md":     "",
		"tracks/daily/track.md":     trackFile("opened", opened+"standing: yes\n"),
		"tracks/build-out/track.md": trackFile("opened", opened),
		"tracks/someday/track.md":   trackFile("exploratory", ""),
		"tracks/planned/track.md":   trackFile("roadmapped", ""),
		"tracks/next-up/track.md":   trackFile("staged", ""),
		"tracks/finished/track.md":  trackFile("closed", opened),
		"tracks/abandoned/track.md": trackFile("dropped", ""),
		"tracks/hollow/notes.md":    "# Notes\n",
		"tracks/garbled/track.md":   "---\ntitle: \"A track\"\nstatus: opened\n---\n# A track\n",
	}, true)
	commitStudio(t, studio, map[string]string{"tracks/fresh/track.md": trackFile("opened", opened)}, false)

	before := gitFolder(t, studio)
	for _, id := range []string{"daily", "build-out"} {
		if tk := ticketOut(t, create("--track", id)...); tk.Track != id {
			t.Errorf("a task on opened track %s: %+v", id, tk)
		}
	}
	if after := gitFolder(t, studio); !maps.Equal(before, after) {
		t.Errorf("a filing changed the studio's git folder")
	}
	for id, want := range map[string]string{
		"someday":   "tracks/someday/track.md at origin's last commit (",
		"planned":   "says status `roadmapped`: a task is filed on an opened track alone",
		"next-up":   "says status `staged`",
		"finished":  "says status `closed`",
		"abandoned": "says status `dropped`",
		"nowhere":   "holds no track nowhere, no folder tracks/nowhere/",
		"hollow":    "holds the folder tracks/hollow/ with no track.md",
		"blank":     "holds tracks/blank/track.md empty, so its status is not known",
		"linked":    "holds tracks/linked/track.md as no plain file, so its status is not known",
		"garbled":   "the front matter of tracks/garbled/track.md at origin's last commit (",
		"fresh":     "--track fresh: origin's last commit (",
		"Daily":     "--track `Daily` is not a track's ID",
	} {
		if _, _, err := command(t, true, create("--track", id)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--track %s: %v\nwant an error holding %q", id, err, want)
		}
	}
	plain := ticketOut(t, create()...)
	if plain.Track != "" {
		t.Errorf("a task filed with no track while tracks are synced: %+v", plain)
	}
	if tk := ticketOut(t, "ticket", "update", plain.ID, "--track", "build-out"); tk.Track != "build-out" {
		t.Errorf("update --track: %+v", tk)
	}
	if _, _, err := command(t, true, "ticket", "update", plain.ID, "--track", "finished"); err == nil || !strings.Contains(err.Error(), "says status `closed`") {
		t.Errorf("update --track of a closed track: %v", err)
	}
	if _, _, err := command(t, true, "ticket", "update", plain.ID, "--track", ""); err == nil || !strings.Contains(err.Error(), `--track "": a task's track is replaced, never cleared`) || strings.Contains(err.Error(), "is not a track's ID") {
		t.Errorf("update --track \"\": %v", err)
	}

	// With no remote, the studio's own last commit is what is synced.
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, studio, "remote", "remove", "origin")
	if tk := ticketOut(t, create("--track", "fresh")...); tk.Track != "fresh" {
		t.Errorf("a track the studio's own last commit holds, with no remote: %+v", tk)
	}
	if err := os.MkdirAll(filepath.Join(studio, "tracks", "unsaved"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(studio, "tracks", "unsaved", "track.md"), []byte(trackFile("opened", opened)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := command(t, true, create("--track", "unsaved")...); err == nil || !strings.Contains(err.Error(), "--track unsaved: the studio's last commit (") {
		t.Errorf("a track the working copy alone holds: %v", err)
	}
}

// The public line's characters are held at create and at update as
// CheckPublicLine holds them: each class of character that draws nothing, at
// its first code point, and an edge space are refused, naming the
// character's number and its place; a line with an inner space and letters
// past ASCII is taken by both. The rule's own rows are
// TestThePublicLineHoldsNoCharacterThatDrawsNothingNorAnEdgeSpace.
func TestTheLinesCharactersAreRefusedAtCreateAndUpdate(t *testing.T) {
	charterHome(t, mirroredCharter())
	file := []string{"ticket", "create", "--to", "web", "--title", "a task", "--level", "2"}
	tk := ticketOut(t, file...)
	refused := func(what, text, want string) {
		t.Helper()
		if _, _, err := command(t, true, append(file, "--public-line", text, "--public-kind", "added")...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("create, %s: %v\nwant an error holding %q", what, err, want)
		}
		if _, _, err := command(t, true, "ticket", "update", tk.ID, "--public-line", text, "--public-kind", "added"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("update, %s: %v\nwant an error holding %q", what, err, want)
		}
	}
	for _, c := range unseenClasses {
		refused(c.name, lineWith(c.lo), fmt.Sprintf("%U at character 8", c.lo))
	}
	refused("a leading space", " Added a line.", "the public line holds a space at character 1")
	refused("a trailing space", "Added a line. ", "the public line holds a space at character 14, its last")
	const text = "Gave the café's menu a résumé"
	if got := ticketOut(t, append(file, "--public-line", text, "--public-kind", "added")...); got.PublicLine.Text != text {
		t.Errorf("create, a line with inner spaces and letters past ASCII: %+v", got.PublicLine)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--public-line", text, "--public-kind", "changed"); got.PublicLine.Text != text {
		t.Errorf("update, a line with inner spaces and letters past ASCII: %+v", got.PublicLine)
	}
}

// The claim's line rule is asked before the claim: a schedule, a move to
// ready, and an update --to of a ready task refuse a task with no public line
// whose Builder's repository the charter's [mirror] publishes, naming the
// update that mends it and writing nothing, and take such a task of a
// repository it does not publish. update refuses to clear a published task's
// line, and clears another's, saying so.
func TestTheClaimsLineRuleIsAskedBeforeTheClaim(t *testing.T) {
	charterHome(t, mirroredCharter())
	create := func(to string, more ...string) *Ticket {
		return ticketOut(t, append([]string{"ticket", "create", "--to", to, "--title", "a task", "--level", "2"}, more...)...)
	}
	// A backlog task readdressed to a published Builder while it waits, which
	// nothing refuses there.
	parked := create("web", "--backlog")
	ticketOut(t, "ticket", "update", parked.ID, "--to", "api")
	want := "ticket " + parked.ID + " has no public line, and its Builder api's repository is published by the charter's [mirror], whose commit carries the line: `saasy ticket update " + parked.ID + " --public-line"
	for name, args := range map[string][]string{
		"a schedule":      {"ticket", "schedule", parked.ID},
		"a move to ready": {"ticket", "update", parked.ID, "--status", "ready"},
	} {
		if _, _, err := command(t, true, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s of a published task with no line: %v", name, err)
		}
	}
	if got := ticketOut(t, "ticket", "get", parked.ID); got.Status != StatusBacklog || got.Version != 2 {
		t.Errorf("a refused move wrote %+v", got)
	}
	ready := create("web")
	if _, _, err := command(t, true, "ticket", "update", ready.ID, "--to", "helper"); err == nil || !strings.Contains(err.Error(), "ticket "+ready.ID+" has no public line, and its Builder helper's repository is published") {
		t.Errorf("a ready task readdressed to a published Builder: %v", err)
	}
	if got := ticketOut(t, "ticket", "update", ready.ID, "--to", "helper", "--public-line", "Added it.", "--public-kind", "added"); got.To != "helper" {
		t.Errorf("a ready task readdressed with its line: %+v", got)
	}

	// A task of a repository [mirror] does not publish is taken by each.
	if got := ticketOut(t, "ticket", "update", parked.ID, "--to", "web", "--status", "ready"); got.Status != StatusReady {
		t.Errorf("a move to ready of an unpublished task: %+v", got)
	}
	if _, _, err := command(t, true, "ticket", "schedule", create("web", "--backlog").ID); err != nil {
		t.Errorf("a schedule of an unpublished task: %v", err)
	}
	if got := ticketOut(t, "ticket", "update", create("web").ID, "--to", "web", "--priority", "1"); got.Status != StatusReady {
		t.Errorf("a ready unpublished task readdressed: %+v", got)
	}

	// A published task's line is replaced, never cleared; another's is
	// cleared, and the command says so.
	lined := create("api", "--public-line", "Added it.", "--public-kind", "added")
	if _, _, err := command(t, true, "ticket", "update", lined.ID, "--public-line", "", "--public-kind", ""); err == nil || !strings.Contains(err.Error(), "ticket "+lined.ID+" is for api, whose repository the charter's [mirror] publishes, so its public line, its public commit's message, is required: it is replaced, never cleared") {
		t.Errorf("a published task's line cleared: %v", err)
	}
	web := create("web", "--public-line", "Added it.", "--public-kind", "added")
	out, said, err := command(t, true, "ticket", "update", web.ID, "--public-line", "", "--public-kind", "")
	var e Entry
	if err != nil || json.Unmarshal([]byte(out), &e) != nil || e.Ticket.PublicLine != (PublicLine{}) || !strings.Contains(said, "ticket "+web.ID+"'s public line is cleared") {
		t.Errorf("an unpublished task's line cleared: %v %s %s", err, out, said)
	}
}

// An update --to of a ready task asks what a move to ready asks of its level
// and warns as it does: a task with no level, as one a Builder filed, is
// refused, naming the update that sets it, with nothing written, and taken
// with its level in the same command; once the studio's last synced commit
// holds tracks, a task with no track is warned of, naming the update that
// sets one, and one with a track is not; a backlog task readdressed is
// neither refused nor warned of.
func TestAReadyTasksReaddressAsksItsLevelAndWarnsOfNoTrack(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	studio := syncedStudio(t, p)
	commitStudio(t, studio, map[string]string{"tracks/daily/track.md": trackFile("opened", "opened: 2026-11-02\nstanding: yes\n")}, true)
	create := func(more ...string) *Ticket {
		return ticketOut(t, append([]string{"ticket", "create", "--to", "api", "--title", "a task", "--level", "2"}, more...)...)
	}
	readdressed := func(id string, more ...string) string {
		t.Helper()
		_, warned, err := command(t, true, append([]string{"ticket", "update", id, "--to", "web"}, more...)...)
		if err != nil {
			t.Fatalf("update --to of %s: %v", id, err)
		}
		return warned
	}

	store := Store{Dir: p.Records("p")}
	unleveled := create("--track", "daily")
	held, err := store.ReadTicket(unleveled.ID)
	if err != nil {
		t.Fatal(err)
	}
	held.Level, held.Version = 0, held.Version+1
	if err := store.WriteTicket(held); err != nil {
		t.Fatal(err)
	}
	if _, _, err := command(t, true, "ticket", "update", held.ID, "--to", "web"); err == nil || !strings.Contains(err.Error(), "ticket "+held.ID+" has no level") || !strings.Contains(err.Error(), "`saasy ticket update "+held.ID+" --level <n>`") {
		t.Errorf("update --to of a ready task with no level: %v", err)
	}
	if got, err := store.ReadTicket(held.ID); err != nil || got.To != "api" || got.Version != held.Version {
		t.Errorf("the refused update wrote the ticket: %+v, %v", got, err)
	}
	readdressed(held.ID, "--level", "3")
	if got, err := store.ReadTicket(held.ID); err != nil || got.To != "web" || got.Level != 3 {
		t.Errorf("update --to with the level: %+v, %v", got, err)
	}

	untracked := create()
	if said := readdressed(untracked.ID); !strings.Contains(said, "ticket "+untracked.ID+" has no track, and origin's last commit (") || !strings.Contains(said, "`saasy ticket update "+untracked.ID+" --track <id>` sets it") {
		t.Errorf("update --to of a ready task with no track: %q", said)
	}
	if said := readdressed(create("--track", "daily").ID); strings.Contains(said, "has no track") {
		t.Errorf("update --to of a ready task with a track: %q", said)
	}
	parked := create("--backlog")
	held, err = store.ReadTicket(parked.ID)
	if err != nil {
		t.Fatal(err)
	}
	held.Level, held.Version = 0, held.Version+1
	if err := store.WriteTicket(held); err != nil {
		t.Fatal(err)
	}
	if said := readdressed(parked.ID); strings.Contains(said, "has no track") {
		t.Errorf("update --to of a backlog task: %q", said)
	}
}

// syncedStudio makes project p's studio a clone of a remote of its own, with
// one commit pushed, and returns its folder.
func syncedStudio(t *testing.T, p config.Paths) string {
	t.Helper()
	remote := testutil.BareRemote(t)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["p"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	studio := p.Studio("p")
	if err := os.MkdirAll(filepath.Dir(studio), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, studio); err != nil {
		t.Fatal(err)
	}
	commitStudio(t, studio, map[string]string{"blueprints/index.md": "# Studio\n"}, true)
	return studio
}

// A ready task with no track is warned of once the studio's last synced
// commit holds its tracks, at a ready filing, a schedule, and a move to
// ready, the warning naming the update that sets one, and nothing is
// refused; before that commit holds tracks, and for a task with a track,
// nothing is warned; where whether it holds them cannot be read, the warning
// says so.
func TestATaskWithNoTrackIsWarnedOfWhenItIsMadeReady(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	studio := syncedStudio(t, p)
	create := func(more ...string) []string {
		return append([]string{"ticket", "create", "--to", "api", "--title", "a task", "--level", "2"}, more...)
	}
	warned := func(args ...string) string {
		t.Helper()
		_, warned, err := command(t, true, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return warned
	}
	readied := func() map[string][]string {
		return map[string][]string{
			"a ready filing":  create(),
			"a schedule":      {"ticket", "schedule", ticketOut(t, create("--backlog")...).ID},
			"a move to ready": {"ticket", "update", ticketOut(t, create("--backlog")...).ID, "--status", "ready"},
		}
	}
	for name, args := range readied() {
		if said := warned(args...); strings.Contains(said, "has no track") {
			t.Errorf("%s before the studio has tracks: %s", name, said)
		}
	}

	commitStudio(t, studio, map[string]string{"tracks/daily/track.md": trackFile("opened", "opened: 2026-11-02\nstanding: yes\n")}, true)
	for name, args := range readied() {
		said := warned(args...)
		if !strings.Contains(said, "has no track, and origin's last commit (") || !strings.Contains(said, "holds the studio's tracks, so the claim will refuse it: `saasy ticket update ") || !strings.Contains(said, " --track <id>` sets it") {
			t.Errorf("%s once the studio has tracks: %q", name, said)
		}
	}
	if said := warned(create("--track", "daily")...); strings.Contains(said, "has no track") {
		t.Errorf("a ready filing with a track: %s", said)
	}

	// origin's commit made one the studio cannot read.
	refs := filepath.Join(studio, ".git", "refs", "remotes", "origin")
	if err := os.MkdirAll(refs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refs, "main"), []byte(strings.Repeat("0", 39)+"1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if said := warned(create()...); !strings.Contains(said, "has no track, and whether the studio's last synced commit holds tracks could not be read") || !strings.Contains(said, "nothing is refused here") {
		t.Errorf("a ready filing where the tracks cannot be read: %q", said)
	}
}
