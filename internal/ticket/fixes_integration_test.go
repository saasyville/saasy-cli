//go:build integration

package ticket

import (
	"strings"
	"testing"
)

// A task's fixes, through the commands. `ticket create --fixes` takes a task
// of the project by a prefix of its ID and holds its full ID; `ticket get`
// prints it; `update --fixes` sets it and `--no-fixes` clears it, the two at
// once refused; and it is refused, nothing written, for another project's
// ticket, for a note's own fixes, for a note named as the ticket fixed, and
// for the ticket itself.
func TestATasksFixesIsSetThroughTheCommands(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	tierCharter(t, p, "")
	first := ticketOut(t, "ticket", "create", "--to", "api", "--title", "the first", "--level", "2")
	fix := ticketOut(t, "ticket", "create", "--to", "api", "--title", "its fix", "--level", "2", "--fixes", first.ID[:6])
	if fix.Fixes != first.ID {
		t.Errorf("create --fixes: %+v", fix)
	}
	if out, _, err := command(t, false, "ticket", "get", fix.ID); err != nil || !strings.Contains(out, "fixes") || !strings.Contains(out, first.ID) {
		t.Errorf("get shows no fixes: %q, %v", out, err)
	}
	note := ticketOut(t, "ticket", "create", "--type", "note", "--to", "chief", "--title", "a note")
	// Another project's ticket, in the one index all projects share.
	ix, err := OpenIndex(p.Index())
	if err != nil {
		t.Fatal(err)
	}
	theirs := *first
	theirs.ID, theirs.Project = "ex-0ffbeef", "q"
	if err := ix.Upsert(&theirs, false); err != nil {
		t.Fatal(err)
	}
	ix.Close()
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"another project's ticket": {[]string{"ticket", "create", "--to", "api", "--title", "t", "--level", "2", "--fixes", theirs.ID}, "a fix answers a task of project p"},
		"a note's fixes":           {[]string{"ticket", "create", "--type", "note", "--to", "chief", "--title", "t", "--fixes", first.ID}, "a note fixes none"},
		"a note fixed":             {[]string{"ticket", "update", fix.ID, "--fixes", note.ID}, "it is a note, and only a task has a pull request"},
		"the ticket itself":        {[]string{"ticket", "update", fix.ID, "--fixes", fix.ID}, "fixes names the ticket itself"},
		"both flags":               {[]string{"ticket", "update", fix.ID, "--fixes", first.ID, "--no-fixes"}, "say opposite things"},
	} {
		if _, _, err := command(t, true, c.args...); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := ticketOut(t, "ticket", "get", fix.ID); got.Fixes != first.ID || got.Version != fix.Version {
		t.Errorf("a refused update wrote %+v", got)
	}
	if got := ticketOut(t, "ticket", "update", fix.ID, "--no-fixes"); got.Fixes != "" {
		t.Errorf("update --no-fixes: %+v", got)
	}
	if got := ticketOut(t, "ticket", "update", fix.ID, "--fixes", first.ID); got.Fixes != first.ID {
		t.Errorf("update --fixes: %+v", got)
	}
}
