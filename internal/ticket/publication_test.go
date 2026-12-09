package ticket

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A publication's record holds the public repository it went to, the private
// merge, the public commit, the public line, the bot, and the time, under
// publications/ named for the repository and the merge, outside the index; a
// merge is recorded once for each public repository, its record of another
// beside it; a record with no remote, or one the schema refuses, is refused
// naming what is wrong; a file the schema refuses, or named for another merge
// or another repository than it names, refuses the read whole; the export
// carries each record and the import writes it back as it was.
func TestAPublicationIsRecordedOutsideTheIndexAndCarriedByTheExport(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "proj")
	const remote, staging = "github.com/org/api-public", "github.com/org/api-staging"
	merge, public := strings.Repeat("a1", 20), strings.Repeat("b2", 20)
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	p := &Publication{Remote: remote, Merge: merge, Public: public, Line: "The scan reads every file's bytes", Kind: "added", Bot: "pub-app[bot]", At: at}
	if err := svc.WritePublication(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Store.ReadPublications()
	want := &Publication{SchemaVersion: SchemaVersion, Remote: remote, Merge: merge, Public: public, Line: p.Line, Kind: "added", Bot: p.Bot, At: at}
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("read back: %+v, %v", got, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(svc.Store.Dir, "publications", "github.com", "org", "api-public", merge+".json")); !bytes.Contains(raw, []byte(`"remote": "`+remote+`"`)) || !bytes.Contains(raw, []byte(`"public": "`+public+`"`)) {
		t.Errorf("the record's file: %s", raw)
	}
	if entries, _ := svc.Index.List(Filter{Project: "proj"}); len(entries) != 0 {
		t.Errorf("the index lists %d entries", len(entries))
	}
	if err := svc.WritePublication(t.Context(), &Publication{Remote: remote, Merge: merge, Public: public, Line: "again", Kind: "fixed", Bot: p.Bot, At: at}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a merge recorded twice: %v", err)
	}
	if err := svc.WritePublication(t.Context(), &Publication{Remote: staging, Merge: merge, Public: strings.Repeat("e5", 20), Line: "Staged", Kind: "internal", Bot: p.Bot, At: at}); err != nil {
		t.Fatalf("the merge recorded for another public repository: %v", err)
	}
	staged := &Publication{SchemaVersion: SchemaVersion, Remote: staging, Merge: merge, Public: strings.Repeat("e5", 20), Line: "Staged", Kind: "internal", Bot: p.Bot, At: at}
	if got, err := svc.Store.ReadPublications(); err != nil || len(got) != 2 || !reflect.DeepEqual(got[0], want) || !reflect.DeepEqual(got[1], staged) {
		t.Fatalf("the merge's two records: %+v, %v", got, err)
	}
	for name, c := range map[string]struct {
		bad  *Publication
		want string
	}{
		"no remote":                 {&Publication{Merge: strings.Repeat("c3", 20), Public: public, Line: "x", Kind: "added", Bot: p.Bot, At: at}, `refusing to write the publication of "` + strings.Repeat("c3", 20) + `" with no remote`},
		"a remote of no repository": {&Publication{Remote: "github.com/org/..", Merge: strings.Repeat("c3", 20), Public: public, Line: "x", Kind: "added", Bot: p.Bot, At: at}, "at '/remote'"},
		"a remote in capitals":      {&Publication{Remote: "github.com/Org/api", Merge: strings.Repeat("c3", 20), Public: public, Line: "x", Kind: "added", Bot: p.Bot, At: at}, "at '/remote'"},
		"a line past 72 characters": {&Publication{Remote: remote, Merge: strings.Repeat("c3", 20), Public: public, Line: strings.Repeat("x", 73), Kind: "added", Bot: p.Bot, At: at}, "at '/line'"},
		"a line of two lines":       {&Publication{Remote: remote, Merge: strings.Repeat("c3", 20), Public: public, Line: "one\ntwo", Kind: "added", Bot: p.Bot, At: at}, "at '/line'"},
		"a merge that is no commit": {&Publication{Remote: remote, Merge: "../x", Public: public, Line: "x", Kind: "added", Bot: p.Bot, At: at}, "at '/merge'"},
		"a bot that is no bot":      {&Publication{Remote: remote, Merge: strings.Repeat("c3", 20), Public: public, Line: "x", Kind: "added", Bot: "someone", At: at}, "at '/bot'"},
	} {
		err := svc.WritePublication(t.Context(), c.bad)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error holding %q", name, err, c.want)
		}
		if strings.HasPrefix(c.want, "at '") && !strings.Contains(err.Error(), "refusing to write the publication of") {
			t.Errorf("%s: %v, want the schema's refusal of the write", name, err)
		}
	}
	if got, err := svc.Store.ReadPublications(); err != nil || len(got) != 2 {
		t.Fatalf("after the refusals: %+v, %v", got, err)
	}

	var export bytes.Buffer
	if err := svc.Export(&export); err != nil || !strings.Contains(export.String(), `{"kind":"publication","record":{"schema_version":6,"remote":"`+remote+`","merge":"`+merge+`"`) || !strings.Contains(export.String(), `"remote":"`+staging+`"`) {
		t.Fatalf("the export: %v\n%s", err, export.String())
	}
	other := newTestService(t, "proj")
	if n, err := other.Import(t.Context(), &export); err != nil || n != 2 {
		t.Fatalf("the import: %d, %v", n, err)
	}
	if again, err := other.Store.ReadPublications(); err != nil || len(again) != 2 || !reflect.DeepEqual(again[0], want) || !reflect.DeepEqual(again[1], staged) {
		t.Errorf("imported: %+v, %v", again, err)
	}
	if _, err := os.Stat(other.Store.PublicationPath(staging, merge)); err != nil {
		t.Errorf("the imported record's file: %v", err)
	}

	raw, _ := os.ReadFile(svc.Store.PublicationPath(remote, merge))
	for name, stray := range map[string]string{
		"another merge's":            svc.Store.PublicationPath(remote, strings.Repeat("d4", 20)),
		"another repository's":       svc.Store.PublicationPath("github.com/org/elsewhere", merge),
		"the folder's, by its merge": filepath.Join(svc.Store.Publications(), merge+".json"),
	} {
		if err := os.MkdirAll(filepath.Dir(stray), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stray, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Store.ReadPublications(); err == nil || !strings.Contains(err.Error(), "names the merge "+merge+" published to "+remote+", and its file is not named for them") {
			t.Errorf("a record under %s name: %v", name, err)
		}
		if err := os.Remove(stray); err != nil {
			t.Fatal(err)
		}
	}
	stray := svc.Store.PublicationPath(remote, strings.Repeat("d4", 20))
	if err := os.WriteFile(stray, []byte(`{"schema_version": 6}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.ReadPublications(); err == nil {
		t.Error("a record the schema refuses was read")
	}
	if err := svc.Export(&bytes.Buffer{}); err == nil {
		t.Error("an export past a record that cannot be read")
	}
}

// The publications of one public commit, the named merge's and those of the
// merges it covers, are written together or not at all: one with no kind is
// refused before any file is written, and a record of one of them already
// there refuses the write part way, the files written before it taken out
// again; written, each is a record of its own naming the one commit.
func TestThePublicationsOfOneCommitAreWrittenTogetherOrNotAtAll(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "proj")
	const remote = "github.com/org/api-public"
	public, at := strings.Repeat("b2", 20), time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	of := func(merge, kind string) *Publication {
		return &Publication{Remote: remote, Merge: merge, Public: public, Line: "Added a thing", Kind: kind, Bot: "pub-app[bot]", At: at}
	}
	named, newer, oldest := strings.Repeat("a1", 20), strings.Repeat("c3", 20), strings.Repeat("d4", 20)
	if err := svc.WritePublications(t.Context(), []*Publication{of(named, "added"), of(newer, "")}); err == nil || !strings.Contains(err.Error(), "with no kind") {
		t.Errorf("one with no kind: %v", err)
	}
	if err := svc.WritePublication(t.Context(), of(oldest, "fixed")); err != nil {
		t.Fatal(err)
	}
	if err := svc.WritePublications(t.Context(), []*Publication{of(named, "added"), of(newer, "changed"), of(oldest, "fixed")}); err == nil || !strings.Contains(err.Error(), "the records hold a publication of the merge "+oldest+" to "+remote+" already") {
		t.Errorf("one recorded already: %v", err)
	}
	if got, err := svc.Store.ReadPublications(); err != nil || len(got) != 1 || got[0].Merge != oldest {
		t.Fatalf("after the refusals the records hold %+v, %v", got, err)
	}
	if err := svc.WritePublications(t.Context(), []*Publication{of(named, "added"), of(newer, "changed")}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Store.ReadPublications()
	if err != nil || len(got) != 3 {
		t.Fatalf("written: %+v, %v", got, err)
	}
	for _, p := range got {
		if p.Public != public || p.Remote != remote {
			t.Errorf("the record of %s: %+v", p.Merge, p)
		}
	}
}

// The publications of one commit are written the named merge's first: a
// write that fails after it finds the named merge's file standing alone. The
// put-back takes the files out newest written first, the named merge's last;
// where a removal fails it goes on past it and keeps the named merge's file,
// so that no older merge stands as the newest recorded, and the error names
// every file left.
func TestTheNamedMergesPublicationIsWrittenFirstAndTakenOutLast(t *testing.T) {
	t.Cleanup(func() { writePublicationFile, removePublicationFile = writeAtomic, os.Remove })
	const remote = "github.com/org/api-public"
	named, newer, oldest := strings.Repeat("a1", 20), strings.Repeat("c3", 20), strings.Repeat("d4", 20)
	of := func(merge string) *Publication {
		return &Publication{Remote: remote, Merge: merge, Public: strings.Repeat("b2", 20), Line: "Added a thing", Kind: "added", Bot: "pub-app[bot]", At: time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)}
	}
	for _, c := range []struct {
		name                    string
		failWrite               int
		failRemove              string
		atFailure, removed, are []string
	}{
		{"a write that fails after the named merge's", 2, "", []string{named}, []string{named}, nil},
		{"a write that fails after two", 3, "", []string{named, newer}, []string{newer, named}, nil},
		{"a removal that fails", 3, newer, []string{named, newer}, []string{newer}, []string{named, newer}},
	} {
		svc := newTestService(t, "proj")
		standing := func() []string {
			var merges []string
			pubs, err := svc.Store.ReadPublications()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range pubs {
				merges = append(merges, p.Merge)
			}
			return merges
		}
		writes, removed := 0, []string(nil)
		var atFailure []string
		writePublicationFile = func(path string, raw []byte) error {
			if writes++; writes == c.failWrite {
				atFailure = standing()
				return errors.New("the disk is full")
			}
			return writeAtomic(path, raw)
		}
		removePublicationFile = func(path string) error {
			merge := strings.TrimSuffix(filepath.Base(path), ".json")
			removed = append(removed, merge)
			if merge == c.failRemove {
				return errors.New("the folder is read-only")
			}
			return os.Remove(path)
		}
		err := svc.WritePublications(t.Context(), []*Publication{of(named), of(newer), of(oldest)})
		if err == nil || !strings.Contains(err.Error(), "the disk is full") {
			t.Errorf("%s: %v", c.name, err)
		}
		if !slices.Equal(atFailure, c.atFailure) || !slices.Equal(removed, c.removed) || !slices.Equal(standing(), c.are) {
			t.Errorf("%s: at the failure %q stood, %q were taken out, and %q are left", c.name, atFailure, removed, standing())
		}
		for _, merge := range c.are {
			if left := svc.Store.Rel(svc.Store.PublicationPath(remote, merge)) + " is left"; !strings.Contains(err.Error(), left) {
				t.Errorf("%s: the error does not say %q: %v", c.name, left, err)
			}
		}
	}
}

// A publication written now holds its line's kind, and one with none or a
// kind of no name is refused; a record with no kind that names its remote,
// written here by hand since none written before the kind was kept names
// one, is read, and the import writes it back as it was.
func TestAPublicationRecordsItsKindAndOneWithNoKindThatNamesItsRemoteIsRead(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "proj")
	const remote = "github.com/org/api-public"
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	for name, kind := range map[string]string{"no kind": "", "a kind of no name": "feature"} {
		if err := svc.WritePublication(t.Context(), &Publication{Remote: remote, Merge: strings.Repeat("a1", 20), Public: strings.Repeat("b2", 20), Line: "Added a thing", Kind: kind, Bot: "pub-app[bot]", At: at}); err == nil {
			t.Errorf("a publication with %s was written", name)
		}
	}
	if err := svc.WritePublication(t.Context(), &Publication{Remote: remote, Merge: strings.Repeat("a1", 20), Public: strings.Repeat("b2", 20), Line: "Added a thing", Kind: "security", Bot: "pub-app[bot]", At: at}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(svc.Store.PublicationPath(remote, strings.Repeat("a1", 20))); !bytes.Contains(raw, []byte(`"kind": "security"`)) {
		t.Errorf("the record's file: %s", raw)
	}
	kindless := strings.Repeat("c3", 20)
	raw := `{"schema_version": 6, "remote": "` + remote + `", "merge": "` + kindless + `", "public": "` + strings.Repeat("d4", 20) + `", "line": "Published the code", "bot": "pub-app[bot]", "at": "2026-11-09T09:30:00Z"}` + "\n"
	if err := os.WriteFile(svc.Store.PublicationPath(remote, kindless), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	pubs, err := svc.Store.ReadPublications()
	if err != nil || len(pubs) != 2 {
		t.Fatalf("the records with a publication of no kind: %v %+v", err, pubs)
	}
	var export bytes.Buffer
	if err := svc.Export(&export); err != nil {
		t.Fatal(err)
	}
	other := newTestService(t, "proj")
	if n, err := other.Import(t.Context(), &export); err != nil || n != 2 {
		t.Fatalf("the import: %d, %v", n, err)
	}
	again, err := other.Store.ReadPublications()
	if err != nil || len(again) != 2 {
		t.Fatalf("imported: %+v, %v", again, err)
	}
	for _, p := range again {
		want := "security"
		if p.Merge == kindless {
			want = ""
		}
		if p.Kind != want {
			t.Errorf("imported %s with kind %q, want %q", p.Merge, p.Kind, want)
		}
	}
}

// doctor-state counts the publications' records, of every public repository
// they went to; a record that cannot be read puts their folder among its
// invalid files, and none is counted.
func TestDoctorStateCountsThePublications(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "proj")
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	for _, p := range []*Publication{
		{Remote: "github.com/org/api-staging", Merge: strings.Repeat("a1", 20), Public: strings.Repeat("b2", 20)},
		{Remote: "github.com/org/api-staging", Merge: strings.Repeat("c3", 20), Public: strings.Repeat("d4", 20)},
		{Remote: "github.com/org/api-public", Merge: strings.Repeat("c3", 20), Public: strings.Repeat("e5", 20)},
	} {
		p.Line, p.Kind, p.Bot, p.At = "Added a thing", "added", "pub-app[bot]", at
		if err := svc.WritePublication(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := svc.Doctor(t.Context())
	if err != nil || rep.Publications != 3 || len(rep.Invalid) != 0 {
		t.Fatalf("three publications: %+v, %v", rep, err)
	}
	if err := os.WriteFile(svc.Store.PublicationPath("github.com/org/api-public", strings.Repeat("f6", 20)), []byte(`{"schema_version": 6}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err = svc.Doctor(t.Context())
	if err != nil || rep.Publications != 0 || len(rep.Invalid) != 1 || rep.Invalid[0].Path != svc.Store.Publications() {
		t.Errorf("a publication that cannot be read: %+v, %v", rep, err)
	}
}

// The import refuses a malformed publication, naming the line it is on, and
// writes nothing of it: a merge that is no commit, which its schema refuses,
// whose file would be outside the folder, and a record with no public
// repository, which an export of the records before the remote was kept would
// hold and the schema, which cannot require the remote, takes.
func TestTheImportRefusesAMalformedPublication(t *testing.T) {
	t.Parallel()
	const fields = `"public": "` + "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2" + `", "line": "Added a thing", "kind": "added", "bot": "pub-app[bot]", "at": "2026-11-10T09:30:00Z"`
	for name, c := range map[string]struct{ record, want string }{
		"a merge that is no commit": {`{"schema_version": 6, "remote": "github.com/org/api-public", "merge": "../../../../../x", ` + fields + `}`, "line 2: schema"},
		"no remote":                 {`{"schema_version": 6, "merge": "` + strings.Repeat("a1", 20) + `", ` + fields + `}`, "line 2: " + noRemote(strings.Repeat("a1", 20))},
	} {
		svc := newTestService(t, "proj")
		n, err := svc.Import(t.Context(), strings.NewReader("\n"+`{"kind":"publication","record":`+c.record+"}\n"))
		if err == nil || n != 0 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %d, %v, want an error holding %q", name, n, err, c.want)
		}
		if pubs, err := svc.Store.ReadPublications(); err != nil || len(pubs) != 0 {
			t.Errorf("%s: the records hold %+v, %v", name, pubs, err)
		}
		if _, err := os.Lstat(svc.Store.Publications()); err == nil {
			t.Errorf("%s: the publications' folder was made", name)
		}
		if _, err := os.Lstat(filepath.Join(filepath.Dir(svc.Store.Dir), "x.json")); err == nil {
			t.Errorf("%s: a file was written outside the records", name)
		}
	}
}

// A record with no public repository refuses the read of the publications,
// even in the one file its fields name, publications/<merge>.json: the
// schema takes it, and a publication that went by the records would pass it
// over and publish its merge again.
func TestARecordWithNoRemoteRefusesTheReadOfThePublications(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "proj")
	merge := strings.Repeat("a1", 20)
	raw := `{"schema_version": 6, "merge": "` + merge + `", "public": "` + strings.Repeat("b2", 20) + `", "line": "Added a thing", "kind": "added", "bot": "pub-app[bot]", "at": "2026-11-10T09:30:00Z"}` + "\n"
	path := svc.Store.PublicationPath("", merge)
	if path != filepath.Join(svc.Store.Publications(), merge+".json") {
		t.Fatalf("a record with no remote is named %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	want := noRemote(merge)
	if pubs, err := svc.Store.ReadPublications(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the read: %+v, %v, want an error holding %q", pubs, err, want)
	}
	if err := svc.Export(&bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the export: %v, want an error holding %q", err, want)
	}
}

// noRemote is the refusal of merge's record with no remote, whole: what
// wrote it, and the way on.
func noRemote(merge string) string {
	return `the publication of "` + merge + `" names no public repository, which every publication holds as its remote, by its key, <host>/<owner>/<name>: it was written by an older saasy or by hand. Install this saasy on every machine that publishes, then give the record the remote of the public repository it went to and move its file to the path its fields name, publications/<remote>/<merge>.json, or remove it where the records hold a record of that merge to that repository already`
}
