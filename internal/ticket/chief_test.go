package ticket

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// oldChief is how a refusal of the Chief's old name begins.
const oldChief = `"mayor" is the Chief's old name, and the Chief is now "chief"`

// oldForm rewrites the record file at path as a saasy before the rename wrote
// it: the bytes this one writes, the Chief's value in field named by its old
// name. It returns the bytes it wrote. The daemon's, run's, and review's tests
// of the old name make their old records the same way.
func oldForm(t *testing.T, path, field string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := bytes.Replace(raw, []byte(`"`+field+`": "chief"`), []byte(`"`+field+`": "mayor"`), 1)
	if bytes.Equal(old, raw) {
		t.Fatalf("%s names no %s chief:\n%s", path, field, raw)
	}
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	return old
}

// The Chief is chief wherever a person types it. A note is filed to chief,
// and a task or a note to its old name, mayor, is refused, naming chief, with
// nothing written; every command that takes --to refuses --to mayor the same
// way before it opens anything, as it refuses --builder. The bridge's half is
// the bridge package's test of this name.
func TestTheChiefIsChiefAndItsOldNameIsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SAASY_HOME", home)
	for name, args := range map[string][]string{
		"create": {"create", "--type", "note", "--to", "mayor", "--title", "t"},
		"update": {"update", "ex-1234567", "--to", "mayor"},
		"list":   {"list", "--to", "mayor"},
		"ready":  {"ready", "--to", "mayor"},
		"note":   {"note", "--to", "mayor", "--title", "t"},
	} {
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard})
		cmd, _, _ := root.Find([]string{"ticket", name})
		if f := cmd.Flags().Lookup("to"); f == nil || strings.Contains(f.Usage, "mayor") {
			t.Errorf("%s's --to: %+v", name, f)
		}
		root.SetArgs(append([]string{"ticket"}, args...))
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), oldChief) {
			t.Errorf("%s --to mayor: %v", name, err)
		}
	}
	if left, err := os.ReadDir(home); err != nil || len(left) > 0 {
		t.Errorf("the refusals wrote under the config root: %v, %v", left, err)
	}

	svc := newTestService(t, "p")
	for _, tk := range []Ticket{{Type: TypeNote, To: "mayor", Title: "a note"}, {Type: TypeTask, To: "mayor", Title: "a task", Level: 2}} {
		if _, err := svc.Create(t.Context(), tk); err == nil || !strings.Contains(err.Error(), oldChief+": name chief instead") {
			t.Errorf("a %s to mayor: %v", tk.Type, err)
		}
	}
	if tickets, _, _, err := svc.Store.Scan(); err != nil || len(tickets) != 0 {
		t.Errorf("the refusals wrote %d tickets: %v", len(tickets), err)
	}
	note, err := svc.Create(t.Context(), Ticket{Type: TypeNote, To: "chief", Title: "for the Chief"})
	if err != nil || note.To != config.RoleChief {
		t.Fatalf("a note to chief: %+v, %v", note, err)
	}
	if notes, err := svc.Index.List(Filter{Project: "p", To: "chief"}); err != nil || len(notes) != 1 || notes[0].Ticket.ID != note.ID {
		t.Errorf("the notes for the Chief: %d, %v", len(notes), err)
	}
}

// The old name: a ticket whose to is mayor and a run record whose failed gate
// check's mend is mayor, records of the current version with the old value in
// place of chief, are read as chief by every reader in this package: a
// ticket's read (`saasy ticket get`), the index's list for chief (`saasy
// ticket list --to chief`) and its get, the run's read, and the export (`saasy
// records export`); an index an older saasy built at the same commit, which
// holds mayor, is read so too; the files on disk are unchanged by the reads,
// and a later write of the ticket writes chief. The daemon's judgement and
// retry, a round's words, and `saasy review` are their packages' tests of this
// name.
func TestAnOldValueIsReadAsTheNew(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	note := mustCreate(t, svc, Ticket{Type: TypeNote, To: "chief", Title: "for the Chief"})
	task := mustCreate(t, svc, Ticket{Title: "gated"})
	rec := tallyRun("000000000d01", task.ID, 0, 5, "", 1, func(r *RunRecord) {
		r.Status, r.Failure, r.VerifiedCommit = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, headA
		r.Gate = []GateResult{{Check: "lint", Mend: MendWork}, {Check: "diff-size", Mend: MendChief}}
	})
	if err := svc.Store.WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	oldTicket := oldForm(t, svc.Store.TicketPath(note.ID), "to")
	oldRun := oldForm(t, svc.Store.RunPath(rec.RunID), "mend")
	if _, err := svc.Index.Rebuild("p", "c0ffee0000000000000000000000000000000000", svc.Store); err != nil {
		t.Fatal(err)
	}
	chief := func(what string, tk *Ticket) {
		t.Helper()
		if tk == nil || tk.To != config.RoleChief {
			t.Errorf("%s: %+v", what, tk)
		}
	}
	read, err := svc.Store.ReadTicket(note.ID)
	if err != nil {
		t.Fatal(err)
	}
	chief("the ticket's read", read)
	got, err := svc.Get(note.ID)
	if err != nil {
		t.Fatal(err)
	}
	chief("the index's get", got.Ticket)
	listed, err := svc.Index.List(Filter{Project: "p", To: "chief"})
	if err != nil || len(listed) != 1 {
		t.Fatalf("the list for chief: %d, %v", len(listed), err)
	}
	chief("the list for chief", listed[0].Ticket)
	run, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || run.Gate[1].Mend != MendChief || run.Gate[0].Mend != MendWork {
		t.Errorf("the run's read: %+v, %v", run, err)
	}
	var out bytes.Buffer
	if err := svc.ExportRows(&out, true); err != nil {
		t.Fatal(err)
	}
	if exported := out.String(); !strings.Contains(exported, `"check":"diff-size","passed":false,"mend":"chief"`) || strings.Contains(exported, "mayor") {
		t.Errorf("the export:\n%s", exported)
	}

	// An index an older saasy built at this commit holds the old values,
	// until a commit moves the records.
	old := *got.Ticket
	old.To = config.OldRoleChief
	if err := upsertTicket(svc.Index.db, &old, false); err != nil {
		t.Fatal(err)
	}
	oldRec := *run
	oldRec.Gate = []GateResult{{Check: "lint", Mend: MendWork}, {Check: "diff-size", Mend: config.OldRoleChief}}
	if err := upsertRun(svc.Index.db, &oldRec); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Get(note.ID); err != nil {
		t.Fatal(err)
	} else {
		chief("an older index's get", got.Ticket)
	}
	if listed, err := svc.Index.List(Filter{Project: "p", To: "chief"}); err != nil || len(listed) != 1 {
		t.Errorf("an older index's list for chief: %d, %v", len(listed), err)
	} else {
		chief("an older index's list for chief", listed[0].Ticket)
	}
	out.Reset()
	if err := svc.ExportRows(&out, true); err != nil || strings.Contains(out.String(), "mayor") || !strings.Contains(out.String(), `"mend":"chief"`) {
		t.Errorf("an older index's export: %v\n%s", err, out.String())
	}

	for path, was := range map[string][]byte{svc.Store.TicketPath(note.ID): oldTicket, svc.Store.RunPath(rec.RunID): oldRun} {
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, was) {
			t.Errorf("the reads changed %s:\n%s", path, now)
		}
	}
	if _, err := svc.Comment(t.Context(), note.ID, "read"); err != nil {
		t.Fatal(err)
	}
	if now, err := os.ReadFile(svc.Store.TicketPath(note.ID)); err != nil || !bytes.Contains(now, []byte(`"to": "chief"`)) || bytes.Contains(now, []byte("mayor")) {
		t.Errorf("a later write of the ticket:\n%s", now)
	}
}

// The run schema's mend takes chief, and mayor, the old value, which a
// record before the rename holds; a record this saasy writes names chief.
func TestTheGatesMendIsChief(t *testing.T) {
	t.Parallel()
	if MendChief != "chief" || !contains(mends, "chief") || contains(mends, "mayor") {
		t.Errorf("the mends are %v, MendChief %q", mends, MendChief)
	}
	rec := tallyRun("000000000d02", "ex-1234567", 0, 5, "", 1, func(r *RunRecord) {
		r.Status, r.Failure = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}
		r.Gate = []GateResult{{Check: "diff-size", Mend: MendChief}}
	})
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"mend": "chief"`)) {
		t.Fatalf("the record: %s", raw)
	}
	for _, mend := range []string{"chief", "mayor"} {
		r, err := ValidateRunJSON(bytes.Replace(raw, []byte(`"mend": "chief"`), []byte(`"mend": "`+mend+`"`), 1))
		if err != nil || r.Gate[0].Mend != MendChief {
			t.Errorf("a mend of %s: %+v, %v", mend, r, err)
		}
	}
	if _, err := ValidateRunJSON(bytes.Replace(raw, []byte(`"mend": "chief"`), []byte(`"mend": "Chief"`), 1)); err == nil {
		t.Error("a mend of Chief was taken")
	}
}
