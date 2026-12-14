package review

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// `saasy review` shows the reviewer App's review of the request the
// ticket's review_post names with its standing confirmed, as the poll judges
// it, by the charter's [reviewer], where the host confirms none; the App's
// review of another request, and a bot of another user ID, are shown
// unconfirmed.
func TestReviewShowsTheReviewerAppsReviewOfTheTicketsRequestWithItsStanding(t *testing.T) {
	const request = "rq-0123456789abcdef"
	w := newReviewWorld(t)
	id := w.inReview("the App's request", pullURL)
	at := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	if _, err := w.svc.Update(t.Context(), id, "posted", func(x *ticket.Ticket) error {
		x.ReviewPost = &ticket.ReviewPost{Request: request, PostingAt: at, Review: "1003", PostedAt: at}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	byApp := func(id int, userID int64, request string) string {
		body, _ := json.Marshal(ticket.RequestBody(request, "Rename it."))
		return fmt.Sprintf(`{"id":%d,"user":{"login":"saasy-reviewer[bot]","id":%d},"body":%s,"state":"CHANGES_REQUESTED","submitted_at":"2026-10-12T09:%02d:00Z","commit_id":%q}`, id, userID, body, id-1000, headSHA)
	}
	w.answers[pulls7+"/reviews?per_page=100"] = "[" + byApp(1003, 4242, request) + "," + byApp(1004, 4242, "rq-00000000000000ff") + "," + byApp(1005, 4243, request) + "]"
	wd := w.world()
	records := wd.records
	wd.records = func(ctx context.Context, out *cli.Output, project string) (*ticket.Service, *charter.Charter, error) {
		svc, ch, err := records(ctx, out, project)
		if ch != nil {
			ch.Reviewer = charter.Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242, UnseenRequests: true}
		}
		return svc, ch, err
	}
	show := func(args ...string) string {
		t.Helper()
		for _, name := range run.EnvNames {
			t.Setenv(name, w.env[name])
		}
		var o, e bytes.Buffer
		out := &cli.Output{Stdout: &o, Stderr: &e}
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
		root.AddCommand(newCmd(out, wd))
		root.SetArgs(append([]string{"review"}, args...))
		if err := root.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, e.String())
		}
		return o.String()
	}
	var got shown
	if err := json.Unmarshal([]byte(show("--json", id)), &got); err != nil || len(got.Reviews) != 3 {
		t.Fatalf("the reviews shown: %+v, %v", got.Reviews, err)
	}
	for i, want := range []bool{true, false, false} {
		if r := got.Reviews[i]; r.Standing != want || r.ReviewerApp != want || r.Permission != "" {
			t.Errorf("review %s: standing %v, the reviewer App's %v, permission %q; want %v", r.ID, r.Standing, r.ReviewerApp, r.Permission, want)
		}
	}
	text := show(id)
	for _, line := range []string{"  1003  saasy-reviewer[bot]  reviewer App  changes_requested", "  1004  saasy-reviewer[bot]  unconfirmed   changes_requested"} {
		if !strings.Contains(text, line) {
			t.Errorf("the view does not hold %q:\n%s", line, text)
		}
	}
}

// The help says that the reviewer App's post of the ticket's request is
// shown with its standing as the charter and the request vouch for it.
func TestReviewsHelpSaysTheReviewerAppsStanding(t *testing.T) {
	long := strings.Join(strings.Fields(newCmd(&cli.Output{}, world{}).Long), " ")
	if want := "saasy's reviewer App's post of the ticket's request for changes, by the bot the charter's [reviewer] names, whose last line names the request the ticket's review_post records, is shown with its standing as the charter and the request vouch for it"; !strings.Contains(long, want) {
		t.Errorf("the help does not say %q:\n%s", want, long)
	}
}
