package ticket

import (
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// What a run is handed is the ticket's text: who builds it, what a person
// approved, and saasy's marks on its reviews are none of it, so that a change
// of any of these alone revises nothing; and every part of what the run works
// from does.
func TestWhoBuildsATicketAndWhatWasApprovedAreNoneOfItsText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		change  func(*Ticket)
		revised bool
	}{
		{"its Builder", func(x *Ticket) { x.To = "c" }, false},
		{"the round approved", func(x *Ticket) { x.Approved = 3 }, false},
		{"the Architect's request for changes", func(x *Ticket) { x.ReviewRequest = &ReviewRequest{ID: "r", Text: "Rename it."} }, false},
		{"the reviewer's post of it", func(x *Ticket) { x.ReviewPost = &ReviewPost{Request: "r"} }, false},
		{"the word that it is ready to merge", func(x *Ticket) { x.MergeReady = &MergeReady{ID: wordA} }, false},
		{"whom the daemon asked by it", func(x *Ticket) { x.MergeAsk = &MergeAsk{ID: wordA, Login: "mayor"} }, false},
		{"the merge that the daemon asked for", func(x *Ticket) { x.Merge = &mergeA }, false},
		{"its status", func(x *Ticket) { x.Status = StatusReady }, false},
		{"its title", func(x *Ticket) { x.Title = "another" }, true},
		{"its body", func(x *Ticket) { x.Body += "\nOne more line.\n" }, true},
		{"its model", func(x *Ticket) { x.Model = "claude-opus-5-5" }, true},
		{"its limits", func(x *Ticket) { x.Limits = &config.Limits{MaxDiffLines: 5} }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			was := Ticket{ID: "ex-3f9a1c2", To: "b", Title: "a task", Body: "the work", Status: StatusFailed}
			now := was
			c.change(&now)
			if revised, err := Revised(&was, &now); err != nil || revised != c.revised {
				t.Errorf("revised %v, %v; want %v", revised, err, c.revised)
			}
		})
	}
}
