package vcs

import (
	"slices"
	"strings"
	"testing"
)

// In the fast tier, the log's records, apart by NUL, are read one a commit. A
// record longer than the read holds is read through and its subject not kept,
// a subject past its bound is marked long with no text, and a line that does
// not start with a commit's ID is an error.
func TestTheLogsRecordsAreReadOneACommit(t *testing.T) {
	id := func(c byte) string { return strings.Repeat(string(c), 40) }
	fits := strings.Repeat("é", SubjectMax)
	stream := strings.Join([]string{
		id('1') + " first change",
		id('a') + " " + strings.Repeat("x", subjectRead+100),
		id('2') + " " + fits,
		id('3') + " " + fits + "é",
		"\n" + id('4') + " last\x1b change",
	}, "\x00") + "\x00"
	got, err := readSubjects(strings.NewReader(stream))
	want := []Subject{
		{Commit: id('1'), Text: "first change"},
		{Commit: id('a'), Long: true},
		{Commit: id('2'), Text: fits},
		{Commit: id('3'), Long: true},
		{Commit: id('4'), Text: "last change"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readSubjects = %+v, %v; want %+v", got, err, want)
	}

	if _, err := readSubjects(strings.NewReader(id('1') + " first change\x00not a commit's line\x00")); err == nil || !strings.Contains(err.Error(), "does not start with a commit's ID") {
		t.Errorf("a line with no commit's ID: %v", err)
	}
}
