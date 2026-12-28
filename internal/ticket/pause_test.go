package ticket

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The project's pause: the file being there is the pause. One that cannot be
// read, is no JSON, or is not a pause by the schema still pauses the project,
// and says so in its reason; a link at its place is a pause and is not
// followed.
func TestAnUnreadablePauseFileIsStillAPause(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	if got, err := svc.Store.ReadPause(); got != nil || err != nil {
		t.Fatalf("a project never paused: %+v, %v", got, err)
	}
	good := `{"schema_version": 1, "by": "mayor", "machine": "host-b", "at": "2026-10-08T12:00:00Z", "reason": "the vendor is down"}`
	cases := map[string]string{
		"empty":                    "",
		"not JSON":                 "paused",
		"an empty object":          "{}",
		"no reason":                `{"schema_version": 1, "by": "mayor", "machine": "host-b", "at": "2026-10-08T12:00:00Z"}`,
		"an empty reason":          strings.Replace(good, "the vendor is down", "", 1),
		"a reason of 501":          strings.Replace(good, "the vendor is down", strings.Repeat("x", 501), 1),
		"a reason of two lines":    strings.Replace(good, "the vendor is down", `two\nlines`, 1),
		"an escape in by":          strings.Replace(good, `"mayor"`, `"may\u001b[31mor"`, 1),
		"a field it does not have": strings.Replace(good, `"by"`, `"extra": true, "by"`, 1),
		"a later schema":           strings.Replace(good, `"schema_version": 1`, fmt.Sprintf(`"schema_version": %d`, SchemaVersion+1), 1),
		"a date that is none":      strings.Replace(good, "2026-10-08T12:00:00Z", "yesterday", 1),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(svc.Store.PausePath(), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := svc.Store.ReadPause()
			if err != nil || got == nil || got.By != "unknown" || !strings.Contains(got.Reason, "pause.json is there and could not be read") {
				t.Errorf("%+v, %v", got, err)
			}
			if got != nil && strings.ContainsAny(got.Reason, "\n\x1b") {
				t.Errorf("the reason does not print as one line: %q", got.Reason)
			}
		})
	}

	// The control: the good file reads as itself.
	if err := os.WriteFile(svc.Store.PausePath(), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Store.ReadPause()
	if err != nil || got == nil || got.By != "mayor" || got.Machine != "host-b" || got.Reason != "the vendor is down" || !got.At.Equal(time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("a good pause: %+v, %v", got, err)
	}

	// A link to a good pause is a pause, and what it points at is not read.
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(svc.Store.PausePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, svc.Store.PausePath()); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Store.ReadPause(); err != nil || got == nil || got.By != "unknown" {
		t.Errorf("a link at the pause's place: %+v, %v", got, err)
	}
	// A folder at its place is a pause too.
	if err := os.Remove(svc.Store.PausePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(svc.Store.PausePath(), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Store.ReadPause(); err != nil || got == nil || got.By != "unknown" {
		t.Errorf("a folder at the pause's place: %+v, %v", got, err)
	}
}

// A pause's reason is one line of at most 500 characters, and a pause says
// why; the record carries the service's actor and machine and the time in UTC;
// a second pause keeps the first and names it; the lift removes the file, and
// lifts one that cannot be read as well.
func TestAPauseSaysWhyInALineAndASecondKeepsTheFirst(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	ctx := t.Context()
	for _, reason := range []string{"", " \n\t "} {
		if _, err := svc.Pause(ctx, reason); err == nil || !strings.Contains(err.Error(), "--reason") {
			t.Errorf("a pause with reason %q: %v", reason, err)
		}
	}
	if _, err := svc.Pause(ctx, strings.Repeat("é", 501)); err == nil || !strings.Contains(err.Error(), "500 characters") {
		t.Errorf("a reason of 501 characters: %v", err)
	}
	if _, err := os.Lstat(svc.Store.PausePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused pause left a file: %v", err)
	}
	pause, err := svc.Pause(ctx, strings.Repeat("é", 480)+" the vendor\nis\x1b down ")
	if err != nil {
		t.Fatal(err)
	}
	if pause.Reason != strings.Repeat("é", 480)+" the vendor is down" || pause.By != "tester" || pause.Machine != "m1" || pause.At.Location() != time.UTC || pause.SchemaVersion != SchemaVersion {
		t.Errorf("the pause: %+v", pause)
	}
	if got, err := svc.Store.ReadPause(); err != nil || !samePause(got, pause) {
		t.Errorf("read back: %+v, %v", got, err)
	}

	_, err = svc.Pause(ctx, "another reason")
	var paused *PausedError
	if !errors.As(err, &paused) || paused.Project != "p" || !strings.Contains(err.Error(), "already paused by tester@m1") || !strings.Contains(err.Error(), "the vendor is down") || !strings.Contains(err.Error(), "`saasy unpause --project p`") {
		t.Errorf("a second pause: %v", err)
	}
	if got, _ := svc.Store.ReadPause(); got == nil || got.Reason != pause.Reason {
		t.Errorf("the first pause was replaced: %+v", got)
	}

	if was, err := svc.Unpause(ctx); err != nil || !samePause(was, pause) {
		t.Errorf("unpause: %+v, %v", was, err)
	}
	if got, err := svc.Store.ReadPause(); got != nil || err != nil {
		t.Errorf("still paused after unpause: %+v, %v", got, err)
	}
	if was, err := svc.Unpause(ctx); was != nil || err != nil {
		t.Errorf("unpausing a project that is not paused: %+v, %v", was, err)
	}
	if err := os.WriteFile(svc.Store.PausePath(), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if was, err := svc.Unpause(ctx); err != nil || was == nil || was.By != "unknown" {
		t.Errorf("unpausing an unreadable pause: %+v, %v", was, err)
	}
	if _, err := os.Lstat(svc.Store.PausePath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unreadable pause is still there: %v", err)
	}
}

// samePause reports whether two pauses say the same, the time as an instant.
func samePause(a, b *ProjectPause) bool {
	return a != nil && b != nil && a.SchemaVersion == b.SchemaVersion && a.By == b.By && a.Machine == b.Machine && a.Reason == b.Reason && a.At.Equal(b.At)
}

// The store's scan reads tickets/ and runs/ only, so the index and
// doctor-state neither count the pause nor report it invalid, whatever it
// holds.
func TestTheReindexIgnoresThePause(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "a ticket"})
	for _, content := range []string{"", "not json", `{"schema_version": 1}`} {
		if err := os.WriteFile(svc.Store.PausePath(), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		invalid, err := svc.Index.Rebuild("p", "h", svc.Store)
		if err != nil || len(invalid) != 0 {
			t.Errorf("a rebuild over pause.json %q: invalid %+v, %v", content, invalid, err)
		}
		if _, err := svc.Index.Get("p", tk.ID); err != nil {
			t.Errorf("the ticket after the rebuild: %v", err)
		}
		rep, err := svc.Doctor(t.Context())
		if err != nil || len(rep.Invalid) != 0 || rep.Tickets != 1 || rep.Runs != 0 {
			t.Errorf("doctor-state over pause.json %q: %+v, %v", content, rep, err)
		}
	}
	if os.Remove(svc.Store.PausePath()) != nil {
		t.Fatal("the pause was not there to remove")
	}
	if _, err := svc.Pause(t.Context(), "held"); err != nil {
		t.Fatal(err)
	}
	if invalid, err := svc.Index.Rebuild("p", "h2", svc.Store); err != nil || len(invalid) != 0 {
		t.Errorf("a rebuild over a good pause: invalid %+v, %v", invalid, err)
	}
}
