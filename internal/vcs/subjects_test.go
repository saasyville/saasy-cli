//go:build integration

package vcs

import (
	"slices"
	"strings"
	"testing"
)

// A round's input lists the branch's commits since its base by subject,
// oldest first, read in the daemon's checkout: the newest up to a bound, the
// rest counted; each subject one line through the filter, and one past its
// bound given not at all, never cut.
func TestTheBranchsCommitsAreListedBySubject(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	fits := strings.Repeat("é", SubjectMax)
	commits := []string{
		f.builderCommit(t, "one.txt", "first change", trailer(fixtureTicket)),
		f.builderCommit(t, "two.txt", "second\x1b[31m change\nover two lines", trailer(fixtureTicket)),
		f.builderCommit(t, "three.txt", fits, trailer(fixtureTicket)),
		f.builderCommit(t, "four.txt", fits+"é", trailer(fixtureTicket)),
		f.builderCommit(t, "five.txt", strings.Repeat("x", 3*subjectRead), trailer(fixtureTicket)),
		f.builderCommit(t, "six.txt", "last change", trailer(fixtureTicket)),
	}
	got, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	all, err := f.repo.Subjects(t.Context(), br.Base, got.Tip)
	if err != nil {
		t.Fatalf("Subjects: %v", err)
	}
	want := []Subject{
		{Commit: commits[0], Text: "first change"},
		// The control character is dropped, and git joins the subject's lines.
		{Commit: commits[1], Text: "second[31m change over two lines"},
		{Commit: commits[2], Text: fits},
		{Commit: commits[3], Long: true},
		{Commit: commits[4], Long: true},
		{Commit: commits[5], Text: "last change"},
	}
	if !slices.Equal(all.Listed, want) || all.Earlier != 0 {
		t.Errorf("Subjects = %+v, want %+v and none earlier", all, want)
	}

	// Past the bound, the newest are listed, oldest first, and the rest counted.
	newest, err := f.repo.subjects(t.Context(), br.Base, got.Tip, 2)
	if err != nil {
		t.Fatalf("subjects: %v", err)
	}
	if !slices.Equal(newest.Listed, want[4:]) || newest.Earlier != 4 {
		t.Errorf("subjects with a bound of 2 = %+v, want %+v and 4 earlier", newest, want[4:])
	}

	// An end that is not a commit's ID is refused before git runs.
	if _, err := f.repo.Subjects(t.Context(), "--output=/tmp/x", got.Tip); err == nil || !strings.Contains(err.Error(), "each end must be a commit's ID") {
		t.Errorf("an end that is an option: %v", err)
	}
}
