package publish

import (
	"slices"
	"strings"
	"testing"
)

// --through by a prefix that names two commits of the base branch's
// first-parent history is refused, asking for more of the merge's ID; a
// longer prefix that names one of them covers every merge from the oldest
// not yet published to it.
func TestThroughByAPrefixOfTwoCommitsIsRefused(t *testing.T) {
	t.Parallel()
	id := func(head string) string { return head + strings.Repeat("0", 40-len(head)) }
	newer, later, oldest := id("abcdef13"), id("abcdef12"), id("5678")
	history := []string{newer, later, oldest, id("9abc")}
	if got, err := covering(history, oldest, "abcdef1", false); err == nil || !strings.Contains(err.Error(), "--through abcdef1 names 2 commits of the base branch's first-parent history: give more of the merge's ID. Nothing is published") {
		t.Errorf("a prefix of two commits: %q, %v", got, err)
	}
	if got, err := covering(history, oldest, "abcdef12", false); err != nil || !slices.Equal(got, []string{oldest, later}) {
		t.Errorf("a prefix of one: %q, %v", got, err)
	}
}
