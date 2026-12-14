//go:build integration

package ticket

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// requestWorld is the hold's world whose run's ticket waits at in_review on
// its pull request, with a request for changes the session filed through
// its own command, which writes its clone alone until the daemon's take
// passes it, and which the daemon has begun to post: own writes as that run.
func requestWorld(t *testing.T) (w *holdWorld, own *Service, request string) {
	t.Helper()
	w = newHoldWorld(t)
	ctx, id := t.Context(), w.ran.ID
	own = w.daemon.As(config.ActorSaasy, thisRun)
	rec := claimRecord(own, thisRun, w.ran)
	rec.VerifiedCommit, rec.PRURL = strings.Repeat("c", 40), "https://github.com/o/api/pull/7"
	if _, err := own.Transition(ctx, id, []string{StatusClaimed}, StatusInReview, "Run opened its pull request.", rec); err != nil {
		t.Fatal(err)
	}
	refresh(t, w.session)
	records := head(t, w.daemon.Store.Dir)
	filed, err := w.session.FileRequest(ctx, id, "Rename it.")
	if err != nil {
		t.Fatal(err)
	}
	if head(t, w.daemon.Store.Dir) != records || testutil.GitOut(t, w.session.Store.Dir, "rev-list", "--count", "origin/main..HEAD") != "1" {
		t.Fatal("the session's request wrote other than one commit of its clone")
	}
	w.takes(t)
	request = filed.ReviewRequest.ID
	held, err := w.daemon.Store.ReadTicket(id)
	if err != nil || held.ReviewRequest == nil || held.ReviewRequest.ID != request || held.ReviewRequest.Commit != rec.VerifiedCommit {
		t.Fatalf("the records after the take of the session's request: %+v, %v", held, err)
	}
	if _, err := own.RequestPost(ctx, id, StatusInReview, request, nil, &ReviewPost{Request: request, PostingAt: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)}, ""); err != nil {
		t.Fatal(err)
	}
	return w, own, request
}

// `saasy ticket request-changes <id> --body -` from the Architect's session
// reads the request's text from standard input, its last line breaks taken
// off, and writes it into the session's records clone alone, with the
// latest record's verified commit and the ticket's round; it prints the
// request's ID, under --json with the ticket, the commit, and the round, and
// else with what the daemon does with it.
func TestRequestChangesFromTheSessionWritesItsClone(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	const id = "tw-e100001"
	sessionRecords(t, p, map[string]func(*Ticket){id: func(x *Ticket) { x.Status, x.Rounds = StatusInReview, 2 }})
	records, verified := p.Records("p"), strings.Repeat("c", 40)
	rec := &RunRecord{RunID: thisRun, SchemaVersion: SchemaVersion, Project: "p", Ticket: id, RunEntry: claude, Attempt: AttemptFirst, StartedAt: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), Machine: "host-a",
		BuilderPart: BuilderPart{Builder: "api", VerifiedCommit: verified, PRURL: "https://github.com/org/api/pull/7"}}
	if err := (Store{Dir: records}).WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "the run")
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")
	stdin, err := os.CreateTemp(t.TempDir(), "request")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.WriteString("Rename it.\nAnd this.\n\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	was := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = was })

	t.Setenv(config.EnvSession, config.SessionArchitect)
	out, _, err := command(t, true, "ticket", "request-changes", id, "--body", "-")
	var filed requestFiled
	if err != nil || json.Unmarshal([]byte(out), &filed) != nil || filed.Ticket != id || !requestIDRe.MatchString(filed.Request) || filed.Commit != verified || filed.Round != 2 {
		t.Fatalf("request-changes from the session: %v\n%s", err, out)
	}
	held, err := (Store{Dir: p.ArchitectRecords("p")}).ReadTicket(id)
	if err != nil || held.ReviewRequest == nil || held.ReviewRequest.ID != filed.Request || held.ReviewRequest.Text != "Rename it.\nAnd this." {
		t.Errorf("the clone's ticket: %+v, %v", held, err)
	}
	if got := testutil.GitOut(t, records, "rev-parse", "HEAD"); got != head {
		t.Error("the machine's records moved")
	}
	out, _, err = command(t, false, "ticket", "request-changes", id, "--body", "Rename it once more.")
	if err != nil || !strings.HasPrefix(out, "request rq-") || !strings.Contains(out, " filed on ticket "+id+", on commit cccccccccc in round 2\nThe daemon posts it as saasy's reviewer App within a few minutes where the project's charter allows, or says why it waits: on the ticket at its poll's ask of the pull request, and in its log alone where something keeps the poll from the post. `saasy ticket get "+id+"` shows the request and its post.\n") {
		t.Errorf("request-changes' words: %v\n%s", err, out)
	}
}

// heldRequest has the daemon take the clone and fails the test unless the
// take is refused for ticket id's request, rewrites or not, saying want and
// way, kept in no memory of the take's, and said the same at the next take.
func heldRequest(t *testing.T, w *holdWorld, id string, rewrites bool, want, way string) {
	t.Helper()
	before := head(t, w.daemon.Store.Dir)
	_, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) || refused.Request != id || refused.Rewrites != rewrites || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), way) {
		t.Fatalf("the take: %v\nwant a refusal of ticket %s's request, rewrites %v, holding %q and %q", err, id, rewrites, want, way)
	}
	if w.daemon.refusedTip != "" || head(t, w.daemon.Store.Dir) != before {
		t.Errorf("the refusal is kept by the branch's tip %q, or the records moved", w.daemon.refusedTip)
	}
	if _, again := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir); again == nil || again.Error() != err.Error() {
		t.Errorf("the next take of the same branch: %v", again)
	}
}

// From the clone, the take refuses a change of the request the records'
// review_post names, its text, its commit, or its round, or its removal,
// while it posts and once it is posted; a new request while it posts, until
// the daemon posts it or leaves it; a request filed again under that ID; and
// any change of review_post. Each refusal names its one way out and is judged
// again at every take; a new request once the one before is posted or left
// passes.
func TestTheTakeHoldsTheRequestItsReviewPostNames(t *testing.T) {
	t.Parallel()
	rewrites := "`saasy ticket request-changes "
	t.Run("a change of the request review_post names", func(t *testing.T) {
		t.Parallel()
		w, own, request := requestWorld(t)
		ctx, id, clone := t.Context(), w.ran.ID, w.session.Store.Dir
		path := "tickets/" + id + ".json"
		orig, err := os.ReadFile(filepath.Join(clone, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		taken := "which changes or takes away ticket " + id + "'s request for changes " + request + ", which the daemon has begun to post, and the request review_post names keeps its text, its commit, and its round"
		for name, change := range map[string]func(*ReviewRequest){
			"its text":   func(r *ReviewRequest) { r.Text = "Rename it twice." },
			"its commit": func(r *ReviewRequest) { r.Commit = strings.Repeat("d", 40) },
			"its round":  func(r *ReviewRequest) { r.Round = 2 },
		} {
			commitInClone(t, clone, map[string]string{path: edited(t, clone, id, func(x *Ticket) { change(x.ReviewRequest) })}, name)
			heldRequest(t, w, id, true, taken, rewrites+id+" --body -` in the Architect's session files a new request in place of the change")
			commitInClone(t, clone, map[string]string{path: string(orig)}, "back")
		}
		commitInClone(t, clone, map[string]string{path: edited(t, clone, id, func(x *Ticket) { x.ReviewRequest = nil })}, "away")
		heldRequest(t, w, id, true, taken, rewrites+id)
		commitInClone(t, clone, map[string]string{path: string(orig)}, "back")
		w.takes(t)

		posting, err := w.daemon.Store.ReadTicket(id)
		if err != nil {
			t.Fatal(err)
		}
		posted := *posting.ReviewPost
		posted.Review, posted.PostedAt = "5551", posted.PostingAt.Add(time.Second)
		if _, err := own.RequestPost(ctx, id, StatusInReview, request, posting.ReviewPost, &posted, "request `"+request+"` posted as review `5551`"); err != nil {
			t.Fatal(err)
		}
		commitInClone(t, clone, map[string]string{path: edited(t, clone, id, func(x *Ticket) { x.ReviewRequest.Text = "Rename it twice." })}, "posted")
		heldRequest(t, w, id, true, "request for changes "+request+", which the daemon posted as review 5551", rewrites+id)

		refresh(t, w.session)
		next, err := w.session.FileRequest(ctx, id, "Rename it twice.")
		if err != nil {
			t.Fatal(err)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(id); err != nil || got.ReviewRequest.ID != next.ReviewRequest.ID || got.ReviewRequest.Text != "Rename it twice." || got.ReviewPost.Review != "5551" {
			t.Errorf("the records after a new request once the one before is posted: %+v, %v", got, err)
		}
	})
	t.Run("a new request while one posts, until it is left", func(t *testing.T) {
		t.Parallel()
		w, own, request := requestWorld(t)
		ctx, id, clone := t.Context(), w.ran.ID, w.session.Store.Dir
		const second = "rq-00000000000000a2"
		commitInClone(t, clone, map[string]string{"tickets/" + id + ".json": edited(t, clone, id, func(x *Ticket) {
			x.ReviewRequest = &ReviewRequest{ID: second, Text: "Rename it twice.", Commit: x.ReviewRequest.Commit, Round: 1}
		})}, "a second request")
		heldRequest(t, w, id, false, "which files a new request for changes on ticket "+id+" while its request "+request+" is posting", "the daemon posts ticket "+id+"'s request, or leaves it to a person, at its next ask of the pull request, and the take judges the branch again at every take")
		posting, err := w.daemon.Store.ReadTicket(id)
		if err != nil {
			t.Fatal(err)
		}
		left := *posting.ReviewPost
		left.Left = "the host could not list the pull request's reviews whole"
		if _, err := own.RequestPost(ctx, id, StatusInReview, request, posting.ReviewPost, &left, "request `"+request+"` is left to a person to post"); err != nil {
			t.Fatal(err)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(id); err != nil || got.ReviewRequest.ID != second || got.ReviewPost.Left == "" {
			t.Errorf("the records after the take once the request is left: %+v, %v", got, err)
		}
		// A request filed again under the ID of the one left is refused.
		commitInClone(t, clone, map[string]string{"tickets/" + id + ".json": edited(t, clone, id, func(x *Ticket) { x.ReviewRequest.ID = request })}, "the ID again")
		heldRequest(t, w, id, true, "which files a request for changes on ticket "+id+" under the ID of request "+request+", which the daemon left to a person to post", rewrites+id)
	})
	t.Run("a change of review_post", func(t *testing.T) {
		t.Parallel()
		w, _, _ := requestWorld(t)
		id, clone := w.ran.ID, w.session.Store.Dir
		refresh(t, w.session)
		commitInClone(t, clone, map[string]string{"tickets/" + id + ".json": edited(t, clone, id, func(x *Ticket) { x.ReviewPost.Left = "by hand" })}, "left by hand")
		w.refuses(t, "which changes the ticket's review_post from")
		if _, err := w.daemon.TakeFrom(t.Context(), clone); err == nil || !strings.Contains(err.Error(), "a ticket's review_post is the daemon's post of its request for changes, written by the daemon alone") {
			t.Errorf("the refusal does not say why review_post is the daemon's: %v", err)
		}
	})
}
