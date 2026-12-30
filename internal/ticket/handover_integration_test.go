//go:build integration

package ticket

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Through the command, `ticket update --to` of a task whose latest record
// names a branch at origin says, on standard error, that its next run goes on
// with that branch under the Builder named, with that Builder's model,
// account, limits, and threshold, where the charter registers it on the
// repository; it says nothing of it to a Builder of another repository, to the
// Builder the task has already, or at another field's update.
func TestUpdateToSaysTheBranchTheNextRunGoesOnWith(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1)+testutil.CharterBuilder("second", "git@example.invalid:org/web.git", "go"))
	tk := ticketOut(t, "ticket", "create", "--to", "web", "--title", "handed over", "--level", "2")
	svc, err := OpenService(t.Context(), &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "p")
	if err != nil {
		t.Fatal(err)
	}
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6903"
	branch := "agent/web/" + tk.ID + "-handed-over"
	rec := &RunRecord{RunID: run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst,
		BuilderPart: BuilderPart{Builder: "web", Branch: branch, BaseCommit: strings.Repeat("b", 40), VerifiedCommit: strings.Repeat("a", 40), Pushed: true, PRURL: "https://example.invalid/org/web/pull/7"}}
	_, err = svc.As(config.ActorSaasy, run).Transition(t.Context(), tk.ID, []string{StatusReady}, StatusInReview, "Run opened its pull request.", rec)
	if err != nil {
		t.Fatal(err)
	}
	// One with its branch at origin and no pull request, which alone may go to
	// another repository.
	unopened := ticketOut(t, "ticket", "create", "--to", "web", "--title", "handed on", "--level", "2")
	const pushed = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6904"
	of := *rec
	of.RunID, of.Ticket, of.Branch, of.PRURL, of.Failure = pushed, unopened.ID, "agent/web/"+unopened.ID+"-handed-on", "", &RunFailure{Stage: "pull-request", Reason: "the pull request was not opened"}
	_, err = svc.As(config.ActorSaasy, pushed).Transition(t.Context(), unopened.ID, []string{StatusReady}, StatusFailed, "Run failed.", &of)
	svc.Index.Close()
	if err != nil {
		t.Fatal(err)
	}

	const said = "'s next run goes on with"
	for _, c := range []struct {
		name string
		args []string
		want []string // nil where nothing is said of it
	}{
		{"another Builder of the repository", []string{"--to", "second"}, []string{
			"ticket " + tk.ID, branch, "where origin still holds it", "https://example.invalid/org/web/pull/7", "builder second",
			"that Builder's model", "account", "limits", "rounds_before_approval"}},
		{"the Builder it has", []string{"--to", "second"}, nil},
		{"another field", []string{"--priority", "1"}, nil},
		{"a Builder of another repository", []string{"--to", "api"}, nil},
		{"back to the first", []string{"--to", "web"}, []string{"ticket " + tk.ID, branch, "builder web"}},
	} {
		id := tk.ID
		if slices.Contains(c.args, "api") {
			id = unopened.ID
		}
		out, warned, err := command(t, true, append([]string{"ticket", "update", id}, c.args...)...)
		line := ""
		for _, l := range strings.Split(warned, "\n") {
			if strings.Contains(l, said) {
				line = l
			}
		}
		if err != nil || strings.Contains(out, said) || (line != "") != (c.want != nil) {
			t.Errorf("%s: %v; said %q on standard error and %q on standard output", c.name, err, warned, out)
		}
		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Errorf("%s: said %q; want it to hold %q", c.name, line, want)
			}
		}
	}
}
