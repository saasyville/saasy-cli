//go:build integration

package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// While the studio's last synced commit, here its own, holds no tracks'
// folder, a task with no track passes its claim. Once it holds one, the claim
// and `saasy spec check --ticket` refuse a task with no track, the mend the
// update that sets it, bugs and upkeep going to a standing track; a task with
// a track passes, and still passes once that track is closed and its folder
// removed. Under a charter whose [mirror] publishes the Builder's repository,
// `spec check --ticket` refuses the task without its public line too.
func TestTheClaimHoldsATaskToATrackOnceTracksAreSynced(t *testing.T) {
	p := home(t)
	withRecords(t, p)
	studio := p.Studio("proj")
	testutil.Git(t, studio, "init", "-q", "-b", "main")
	testutil.Git(t, studio, "add", "-A")
	testutil.Git(t, studio, "commit", "-q", "-m", "no tracks")
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := charter.At(p, "proj", cfg.Projects["proj"]).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	claim := func(tk *ticket.Ticket) []Problem {
		t.Helper()
		s, err := ClaimStudio(t.Context(), p, "", ch)
		if err != nil {
			t.Fatal(err)
		}
		_, problems := s.CheckTicket(tk)
		return problems
	}
	untracked, tracked := task("api", goodBody), task("api", goodBody)
	tracked.Track = "finished"
	if problems := claim(untracked); len(problems) != 0 {
		t.Errorf("a task with no track before the studio has tracks: %v", problems)
	}

	writeStudio(t, studio, "tracks/daily/track.md", "---\ntitle: Upkeep\nstatus: opened\nowner: chief\ncreated: 2026-11-01\nopened: 2026-11-01\nstanding: yes\n---\n# Upkeep\n")
	writeStudio(t, studio, "tracks/finished/track.md", "---\ntitle: Done\nstatus: opened\nowner: chief\ncreated: 2026-11-01\nopened: 2026-11-01\n---\n# Done\n")
	testutil.Git(t, studio, "add", "-A")
	testutil.Git(t, studio, "commit", "-q", "-m", "tracks")
	if problems := claim(untracked); len(problems) != 1 || !strings.Contains(problems[0].What, "it has no track, and the studio's last commit (") ||
		!strings.Contains(problems[0].What, "`saasy ticket update ex-3f9a1c2 --track <id>` sets it, bugs and upkeep going to a standing track") {
		t.Errorf("a task with no track once tracks are synced: %v", problems)
	}
	if problems := claim(tracked); len(problems) != 0 {
		t.Errorf("a task with a track: %v", problems)
	}
	testutil.Git(t, studio, "rm", "-q", "-r", "tracks/finished")
	testutil.Git(t, studio, "commit", "-q", "-m", "finished closed")
	if problems := claim(tracked); len(problems) != 0 {
		t.Errorf("a task whose track was closed and its folder removed since: %v", problems)
	}

	svc, err := ticket.OpenService(t.Context(), &cli.Output{}, "proj")
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Index.Close()
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	filed, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "a task", Body: goodBody, Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := saasy(t, "spec", "check", "--ticket", filed.ID); err == nil || !strings.Contains(out, "it has no track, and the studio's last commit (") || strings.Contains(out, "public line") {
		t.Errorf("spec check --ticket of a task with no track: %v\n%s", err, out)
	}
	// The charter's [mirror], taken by the check as the claim takes it.
	testutil.CharterCommit(t, p.Charter("proj"), map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", "git@github.com:org/api.git", "go") +
		"\n[mirror]\nremote = \"git@github.com:org/public.git\"\nbuilder = \"api\"\n"}, "mirror")
	if out, err := saasy(t, "spec", "check", "--ticket", filed.ID); err == nil || !strings.Contains(out, "ticket "+filed.ID+" has no public line, and its Builder api's repository is published by the charter's [mirror]") {
		t.Errorf("spec check --ticket of a published repository's task with no line: %v\n%s", err, out)
	}
}
