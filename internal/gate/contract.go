package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// ContractChange is a change to a repo's contract files that passed the
// gate: what the pull request's contract section and the notes to the
// consumers are written from.
type ContractChange struct {
	// Producer is the Builder whose repo changed; Consumers the Builders the
	// dependency map lists for it.
	Producer  string
	Consumers []string
	// Files are the changed files under a contract path (Report.ContractFiles).
	Files []string
	// Ticket and RunID are the run that made the change; PR is the pull
	// request's URL, known once it is open. Settled is what the host answered
	// of a pull request the run found no longer open into its base (merged,
	// closed without merging, or open into another base), "" for one the run
	// opened or kept open, which is in review.
	Ticket  string
	RunID   string
	PR      string
	Settled string
}

// shownFiles bounds how many files a note or a section lists.
const shownFiles = 40

// fileList is the change's files as a Markdown list, Builder-written names
// made printable and the list bounded.
func (c ContractChange) fileList() string {
	var b strings.Builder
	for i, f := range c.Files {
		if i == shownFiles {
			fmt.Fprintf(&b, "- and %d more\n", len(c.Files)-shownFiles)
			break
		}
		fmt.Fprintf(&b, "- `%s`\n", strings.ReplaceAll(printable(f), "`", "'"))
	}
	return b.String()
}

// Section is the "Contract change" part of a pull request's body: empty when
// the run changed no contract file.
func (c ContractChange) Section() string {
	if len(c.Files) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Contract change\n\nThis pull request changes contract files of `%s`, which other repos depend on. The contract check passed in the gate.\n\n%s\n", c.Producer, c.fileList())
	if len(c.Consumers) == 0 {
		b.WriteString("No consumer is registered for this repo, so no note was filed.\n")
	} else {
		fmt.Fprintf(&b, "Each consumer's Builder is sent a note when this pull request opens: %s.\n", strings.Join(c.Consumers, ", "))
	}
	return b.String()
}

// Notify files one note per consumer, naming the files and the pull request.
// It is called after a passing gate, once the pull request is open, or once
// the run found it settled (Settled), which the note says in place of "the
// change is in review". svc is the project's ticket service as the run uses
// it; the notes carry its actor. A consumer whose note could not be filed
// does not stop the others: the notes that were filed are returned with the
// errors joined.
func (c ContractChange) Notify(ctx context.Context, svc *ticket.Service) ([]*ticket.Ticket, error) {
	if len(c.Files) == 0 {
		return nil, nil
	}
	noun := "files"
	if len(c.Files) == 1 {
		noun = "file"
	}
	state := "the change is in review"
	if c.Settled != "" {
		state = "its pull request is " + c.Settled
	}
	body := fmt.Sprintf("A run of `%s` changed its contract, which your repo depends on. The contract check passed in the gate; %s.\n\nChanged contract %s:\n\n%s\n", c.Producer, state, noun, c.fileList())
	if c.PR != "" {
		body += "Pull request: " + c.PR + "\n"
	}
	body += fmt.Sprintf("Ticket: %s, run %s\n\nRegenerate your types from the new contract once it is merged, and adjust what uses them. If that is more than a small change, say so to the Architect in a note: it becomes a task.\n", c.Ticket, c.RunID)

	var filed []*ticket.Ticket
	var errs []error
	for _, consumer := range c.Consumers {
		t, err := svc.Create(ctx, ticket.Ticket{
			Type:  ticket.TypeNote,
			To:    consumer,
			Title: fmt.Sprintf("Contract change in %s (%d %s)", c.Producer, len(c.Files), noun),
			Body:  body,
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("the contract note to %s was not filed: %w", consumer, err))
			continue
		}
		filed = append(filed, t)
	}
	return filed, errors.Join(errs...)
}
