package ticket

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// Two words' IDs, and when the daemon asked by one.
const (
	wordA = "mr-0123456789abcdef"
	wordB = "mr-00000000000000b2"
)

var (
	askedAt     = time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	otherCommit = strings.Repeat("d", 40)
)

// changed is ticket id after fn, written as a hand would.
func changed(t *testing.T, svc *Service, id string, fn func(*Ticket)) *Ticket {
	t.Helper()
	tk, err := svc.Update(t.Context(), id, "by hand", func(x *Ticket) error { fn(x); return nil })
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// gatedPull is inReviewWithPull with the run's gate passed and its comment on
// the ticket.
func gatedPull(t *testing.T, svc *Service, run string, rounds int, rec func(*RunRecord)) *Ticket {
	t.Helper()
	tk := inReviewWithPull(t, svc, run, rounds, func(r *RunRecord) {
		r.Gate = []GateResult{{Check: "test", Passed: true}}
		if rec != nil {
			rec(r)
		}
	})
	said, err := svc.As(config.ActorSaasy, run).Comment(t.Context(), tk.ID, "Run opened its pull request.")
	if err != nil {
		t.Fatal(err)
	}
	return said
}

// requestOn is a request for changes on commit in round.
func requestOn(commit string, round int) *ReviewRequest {
	return &ReviewRequest{ID: "rq-0123456789abcdef", Text: "Rename it.", Commit: commit, Round: round}
}

// without are the facts that said does not hold.
func without(said string, facts ...string) []string {
	return slices.DeleteFunc(facts, func(fact string) bool { return strings.Contains(said, fact) })
}

// The word holds a new ID, the latest run's verified commit, and the ticket's
// round, and takes the place of the one before, while whom the daemon asked
// stays.
func TestTheWordIsOfTheVerifiedCommitInTheTicketsRound(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := gatedPull(t, svc, requestRun, 2, nil)
	first, err := svc.SayReadyToMerge(t.Context(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := first.MergeReady; r == nil || !wordIDRe.MatchString(r.ID) || r.Commit != requestCommit || r.Round != 2 || first.Version != tk.Version+1 {
		t.Fatalf("the word: %+v at version %d", r, first.Version)
	}
	ask := &MergeAsk{ID: first.MergeReady.ID, Commit: requestCommit, Login: "mayor", AskedAt: askedAt}
	changed(t, svc, tk.ID, func(x *Ticket) { x.MergeAsk = ask })
	second, err := svc.SayReadyToMerge(t.Context(), tk.ID)
	if err != nil || second.MergeReady.ID == first.MergeReady.ID || second.MergeReady.Commit != requestCommit || !sameAsk(second.MergeAsk, ask) {
		t.Errorf("a second word: %+v, asked %+v, %v", second.MergeReady, second.MergeAsk, err)
	}
}

func TestARequestThatIsPostedOrOfEarlierWorkStopsNoWord(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for i, c := range []struct {
		name    string
		request *ReviewRequest
		post    *ReviewPost
	}{
		{"of an earlier round", requestOn(requestCommit, 1), nil},
		{"of an earlier commit", requestOn(otherCommit, 2), nil},
		{"posted", requestOn(requestCommit, 2), &ReviewPost{Request: "rq-0123456789abcdef", PostingAt: askedAt, Review: "5551", PostedAt: askedAt}},
	} {
		id := gatedPull(t, svc, approvalRun(600+i), 2, nil).ID
		changed(t, svc, id, func(x *Ticket) { x.ReviewRequest, x.ReviewPost = c.request, c.post })
		if got, err := svc.SayReadyToMerge(t.Context(), id); err != nil || got.MergeReady == nil {
			t.Errorf("a request %s: %v", c.name, err)
		}
	}
}

// Each refusal leaves the ticket as it was and has the code of its cause, no
// two causes the same, and a hint where the Architect can mend it.
func TestAWordRefusedWritesNothingAndHasItsCausesCode(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	runs := 700
	wordless := func(rec func(*RunRecord), fn func(*Ticket)) string {
		runs++
		id := gatedPull(t, svc, approvalRun(runs), 1, rec).ID
		if fn != nil {
			changed(t, svc, id, fn)
		}
		return id
	}
	type row struct {
		name, id string
		takeBack bool
		code     cli.ErrorCode
		hint     string
	}
	request := func(post *ReviewPost) func(*Ticket) {
		return func(x *Ticket) { x.ReviewRequest, x.ReviewPost = requestOn(requestCommit, 1), post }
	}
	commentOf := func(run string) func(*Ticket) {
		return func(x *Ticket) {
			x.Comments = append(x.Comments, Comment{Author: config.ActorSaasy, At: askedAt, Text: "another run", Run: run})
		}
	}
	const rq = "rq-0123456789abcdef"
	commentOnly := mustCreate(t, svc, Ticket{Title: "a run with no record", Status: StatusInReview}).ID
	changed(t, svc, commentOnly, commentOf(approvalRun(1)))
	rows := []row{
		{name: "a note", id: mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote, To: "chief"}).ID, code: CodeNotATask},
		{name: "a dispute", id: mustCreate(t, svc, Ticket{Title: "a dispute", Type: TypeDispute}).ID, code: CodeNotATask},
		{name: "no run", id: mustCreate(t, svc, Ticket{Title: "no run", Status: StatusInReview}).ID, code: CodeNeverRun},
		{name: "a run whose record is not there", id: commentOnly, code: CodeLatestRunInDoubt},
		{name: "a newest record of another run than the comments'", id: wordless(nil, commentOf(approvalRun(1))), code: CodeLatestRunInDoubt},
		{name: "a record of a run that no comment names", id: inReviewWithPull(t, svc, approvalRun(699), 1, nil).ID, code: CodeLatestRunInDoubt},
		{name: "no pull request", id: wordless(func(r *RunRecord) { r.PRURL = "" }, nil), code: CodeRunWithoutPull},
		{name: "no verified commit", id: wordless(func(r *RunRecord) { r.VerifiedCommit = "" }, nil), code: CodeRunWithoutCommit},
		{name: "a gate that failed", id: wordless(func(r *RunRecord) { r.Gate = append(r.Gate, GateResult{Check: "lint", Mend: MendWork}) }, nil), code: CodeGateNotPassed},
		{name: "a gate that judged nothing", id: wordless(func(r *RunRecord) { r.Gate = []GateResult{} }, nil), code: CodeGateNotPassed},
		{name: "a request that waits", id: wordless(nil, request(nil)), code: CodeRequestWaiting, hint: "saasy ticket get"},
		{name: "a request that waits after another's post", id: wordless(nil, request(&ReviewPost{Request: "rq-00000000000000a1", PostingAt: askedAt, Review: "5551", PostedAt: askedAt})), code: CodeRequestWaiting, hint: "a review on the pull request"},
		{name: "a request that is posting", id: wordless(nil, request(&ReviewPost{Request: rq, PostingAt: askedAt})), code: CodeRequestPosting, hint: "a review on the pull request"},
		{name: "a request left to a person", id: wordless(nil, request(&ReviewPost{Request: rq, PostingAt: askedAt, Left: "not read whole"})), code: CodeRequestLeft, hint: " --body "},
		{name: "no word to take back", id: wordless(nil, nil), takeBack: true, code: CodeWordMissing},
		{name: "a note's word taken back", id: mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote, To: "chief"}).ID, takeBack: true, code: CodeNotATask},
	}
	for i, status := range StatusesFor(TypeTask) {
		if status == StatusInReview {
			continue
		}
		id := gatedPull(t, svc, approvalRun(800+i), 1, nil).ID
		changed(t, svc, id, func(x *Ticket) {
			x.Status, x.MergeReady = status, &MergeReady{ID: wordA, Commit: requestCommit, Round: 1}
		})
		rows = append(rows, row{name: "a task at " + status, id: id, code: CodeNotInReview}, row{name: "the word taken back at " + status, id: id, takeBack: true, code: CodeNotInReview})
	}
	for _, c := range rows {
		before, err := svc.Store.ReadTicket(c.id)
		if err != nil {
			t.Fatal(err)
		}
		if c.takeBack {
			_, _, err = svc.TakeBackReadyToMerge(t.Context(), c.id)
		} else {
			_, err = svc.SayReadyToMerge(t.Context(), c.id)
		}
		var refused *RefusedError
		if !errors.As(err, &refused) {
			t.Errorf("%s: %v; want a refusal", c.name, err)
			continue
		}
		if v := cli.ValuesOf(err); v.Code != c.code || (v.Hint == "") != (c.hint == "") || !strings.Contains(v.Hint, c.hint) {
			t.Errorf("%s: code %q, hint %q; want %q, %q", c.name, v.Code, v.Hint, c.code, c.hint)
		}
		if after, err := svc.Store.ReadTicket(c.id); err != nil || !slices.Equal(encoded(t, *after), encoded(t, *before)) {
			t.Errorf("%s: the refusal wrote the ticket, %v", c.name, err)
		}
	}
}

// --take-back takes the word away, whatever the ticket's run, and says which
// it was, leaves whom the daemon asked, and refuses a second time. A request
// for changes takes the word away in its own write.
func TestTheWordIsTakenAwayByATakeBackAndByARequestForChanges(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	runless := mustCreate(t, svc, Ticket{Title: "no run", Status: StatusInReview}).ID
	said := changed(t, svc, runless, func(x *Ticket) {
		x.MergeReady, x.MergeAsk = &MergeReady{ID: wordA, Commit: requestCommit, Round: 1}, &MergeAsk{ID: wordA, Commit: requestCommit, Login: "mayor", AskedAt: askedAt}
	})
	got, word, err := svc.TakeBackReadyToMerge(t.Context(), runless)
	if err != nil || word != wordA || got.MergeReady != nil || !sameAsk(got.MergeAsk, said.MergeAsk) {
		t.Fatalf("taken back: %q, %+v, asked %+v, %v", word, got.MergeReady, got.MergeAsk, err)
	}
	if _, _, err := svc.TakeBackReadyToMerge(t.Context(), runless); cli.ValuesOf(err).Code != CodeWordMissing {
		t.Errorf("taken back twice: %v", err)
	}

	tk := gatedPull(t, svc, requestRun, 1, nil)
	said, err = svc.SayReadyToMerge(t.Context(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = svc.FileRequest(t.Context(), tk.ID, "Rename it."); err != nil || got.MergeReady != nil || got.ReviewRequest == nil || got.Version != said.Version+1 {
		t.Errorf("a request for changes: the word %+v at version %d after %d, %v", got.MergeReady, got.Version, said.Version, err)
	}
	project := ""
	if long := strings.Join(strings.Fields(newRequestChangesCmd(&cli.Output{}, &project).Long), " "); !strings.Contains(long, "takes away the word") {
		t.Errorf("the help of request-changes does not say that it takes the word away:\n%s", long)
	}
}

// The daemon's write of a word sets merge_ask, with its comment where it has
// one, and writes nothing where the ticket, its word, or its merge_ask is no
// longer what the daemon read.
func TestTheDaemonsWriteOfAWordIsMadeOnlyWhereTheTicketStands(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	ctx := t.Context()
	tk := gatedPull(t, svc, requestRun, 1, nil)
	own := svc.As(config.ActorSaasy, requestRun)
	word := MergeReady{ID: wordA, Commit: requestCommit, Round: 1}
	changed(t, svc, tk.ID, func(x *Ticket) { x.MergeReady = &word })
	waits := MergeAsk{ID: wordA, Commit: requestCommit, Waits: WaitProjectPaused}
	got, err := own.WriteMergeAsk(ctx, tk.ID, word, nil, waits, "paused")
	if last := got.Comments[len(got.Comments)-1]; err != nil || !sameAsk(got.MergeAsk, &waits) || last.Run != requestRun || len(without(last.Text, wordA, "paused")) != 0 {
		t.Fatalf("a wait's write: %+v, %+v, %v", got.MergeAsk, last, err)
	}
	said := len(got.Comments)
	asked := MergeAsk{ID: wordA, Commit: requestCommit, Login: "mayor", AskedAt: askedAt}
	got, err = own.WriteMergeAsk(ctx, tk.ID, word, &waits, asked, "")
	if err != nil || !sameAsk(got.MergeAsk, &asked) || len(got.Comments) != said {
		t.Fatalf("a write that says nothing: %+v, %v", got, err)
	}
	version := got.Version
	for name, write := range map[string]func() error{
		"another word": func() error {
			_, err := own.WriteMergeAsk(ctx, tk.ID, MergeReady{ID: wordB, Commit: requestCommit, Round: 1}, &asked, waits, "late")
			return err
		},
		"the word of another commit": func() error {
			_, err := own.WriteMergeAsk(ctx, tk.ID, MergeReady{ID: wordA, Commit: otherCommit, Round: 1}, &asked, waits, "late")
			return err
		},
		"another ask": func() error { _, err := own.WriteMergeAsk(ctx, tk.ID, word, &waits, waits, "late"); return err },
		"another run": func() error {
			_, err := svc.As(config.ActorSaasy, approvalRun(1)).WriteMergeAsk(ctx, tk.ID, word, &asked, waits, "late")
			return err
		},
	} {
		var moved *MovedOnError
		if err := write(); !errors.As(err, &moved) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Version != version {
		t.Errorf("a write refused wrote the ticket: version %d after %d, %v", got.Version, version, err)
	}
	changed(t, svc, tk.ID, func(x *Ticket) { x.Status = StatusChangesRequested })
	var moved *MovedOnError
	if _, err := own.WriteMergeAsk(ctx, tk.ID, word, &asked, waits, "late"); !errors.As(err, &moved) {
		t.Errorf("at changes_requested: %v", err)
	}
}

// `saasy ticket get` shows the word with its round and its commit, and whom
// the daemon asked, when, and of which commit. An ask of another word, or of
// another commit under the same ID, is not shown as the word's.
func TestTicketGetShowsTheWordAndWhomTheDaemonAskedOfWhichCommit(t *testing.T) {
	t.Parallel()
	word := &MergeReady{ID: wordA, Commit: requestCommit, Round: 2}
	asked := func(id, commit string, waits MergeWait) *MergeAsk {
		return &MergeAsk{ID: id, Commit: commit, Login: "mayor", AskedAt: askedAt, Waits: waits}
	}
	const at = "mayor for their review of "
	for _, c := range []struct {
		name         string
		word         *MergeReady
		ask          *MergeAsk
		asked, waits string
	}{
		{"asked nobody", word, nil, "nobody", ""},
		{"waits, and asked nobody", word, &MergeAsk{ID: wordA, Commit: requestCommit, Waits: WaitTokenMode}, "nobody", "token-mode"},
		{"asked by the word", word, asked(wordA, requestCommit, ""), at + requestCommit + " at 2027-01-01T09:00:00Z", ""},
		{"asked by the word, which went stale", word, asked(wordA, requestCommit, WaitAnotherHead), at + requestCommit, "another-head"},
		{"asked by an earlier word", word, asked(wordB, requestCommit, WaitAnotherHead), "nobody for their review yet; before that, by the word " + wordB + ", " + at + requestCommit, ""},
		{"asked of another commit", word, asked(wordA, otherCommit, ""), "nobody for their review yet; before that, by the word " + wordA + ", " + at + otherCommit, ""},
		{"the word taken away", nil, asked(wordA, requestCommit, ""), at + requestCommit, ""},
		{"neither", nil, nil, "", ""},
	} {
		var shown strings.Builder
		printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusInReview, MergeReady: c.word, MergeAsk: c.ask}, nil, nil)
		// field is what the line of a label holds, "" where there is none.
		field := func(label string) string {
			for l := range strings.Lines(shown.String()) {
				if rest, ok := strings.CutPrefix(l, "  "+label+" "); ok {
					return strings.TrimSpace(rest)
				}
			}
			return ""
		}
		if got := field("asked"); !strings.HasPrefix(got, c.asked) || (got == "") != (c.asked == "") || field("waits") != c.waits {
			t.Errorf("%s: asked %q, waits %q; want %q, %q", c.name, got, field("waits"), c.asked, c.waits)
		}
		if c.word != nil && (field("word") != wordA || field("round") != "2" || field("commit") != requestCommit) || c.word == nil && field("word") != "" {
			t.Errorf("%s: shown\n%s", c.name, shown.String())
		}
	}
}

// Both fields are read back as they were written, with each kind of wait, and
// each part of another form is refused by the schema and by Validate. A
// note's are refused with every other field a task alone holds.
func TestTheWordAndTheAskAreHeldToTheirForm(t *testing.T) {
	t.Parallel()
	with := func(fn func(*MergeReady, *MergeAsk)) Ticket {
		x := validTicket()
		x.MergeReady, x.MergeAsk = &MergeReady{ID: wordA, Commit: requestCommit, Round: 1}, &MergeAsk{ID: wordA, Commit: requestCommit, Login: "jane_acme", AskedAt: askedAt}
		fn(x.MergeReady, x.MergeAsk)
		return x
	}
	for _, kind := range append([]MergeWait{""}, mergeWaits...) {
		for _, login := range []string{"", "jane_acme"} {
			whole := with(func(_ *MergeReady, a *MergeAsk) {
				if a.Waits = kind; login == "" {
					a.Login, a.AskedAt = "", time.Time{}
				}
			})
			if kind == "" && login == "" {
				if whole.Validate() == nil {
					t.Error("an ask of nobody that waits for nothing: valid")
				}
				continue
			}
			back, err := ValidateTicketJSON(encoded(t, whole))
			if err != nil || *back.MergeReady != *whole.MergeReady || !sameAsk(back.MergeAsk, whole.MergeAsk) {
				t.Errorf("waits %q, asked %q: read back as %+v, %v", kind, login, back, err)
			}
		}
	}
	for name, c := range map[string]struct {
		fn     func(*MergeReady, *MergeAsk)
		schema bool
	}{
		"a word's ID with a request's lead": {func(r *MergeReady, _ *MergeAsk) { r.ID = "rq-0123456789abcdef" }, true},
		"a word's ID in capitals":           {func(r *MergeReady, _ *MergeAsk) { r.ID = strings.ToUpper(wordA) }, true},
		"a word of no commit's ID":          {func(r *MergeReady, _ *MergeAsk) { r.Commit = "main" }, true},
		"a word of round 0":                 {func(r *MergeReady, _ *MergeAsk) { r.Round = 0 }, true},
		"an ask of no word's ID":            {func(_ *MergeReady, a *MergeAsk) { a.ID = "mr-0123" }, true},
		"an ask of no commit's ID":          {func(_ *MergeReady, a *MergeAsk) { a.Commit = "main" }, true},
		"an ask of a bot":                   {func(_ *MergeReady, a *MergeAsk) { a.Login = "saasy[bot]" }, true},
		"an ask at no time":                 {func(_ *MergeReady, a *MergeAsk) { a.AskedAt = time.Time{} }, false},
		"a time with nobody asked":          {func(_ *MergeReady, a *MergeAsk) { a.Login = "" }, false},
		"a wait that is no reason":          {func(_ *MergeReady, a *MergeAsk) { a.Waits = MayAsk }, true},
	} {
		x := with(c.fn)
		if err := x.Validate(); err == nil {
			t.Errorf("%s: valid", name)
		}
		_, err := ValidateTicketJSON(encoded(t, x))
		if bySchema := err != nil && strings.HasPrefix(err.Error(), "schema: "); err == nil || bySchema != c.schema {
			t.Errorf("%s: read with %v; want it refused, by the schema %v", name, err, c.schema)
		}
	}
}

func TestReadyToMergesHelpSaysWhatTheWordDoesAndWhenItGoesStale(t *testing.T) {
	project := ""
	long := strings.Join(strings.Fields(newReadyToMergeCmd(&cli.Output{}, &project).Long), " ")
	if lacks := without(long,
		"approver", "[merge_queue]", "once for each word", "where the charter names another", "its own App",
		"the ticket says why", "the daemon's log alone", "under a minute old",
		"goes stale with a new round or a new verified commit: say it again", "no gate passed", "by hand, or the branch goes back",
		"A request for changes that is filed takes the word away", "--take-back, which needs a task at in_review that holds a word, and nothing of its run",
		"a gate that did not pass", "still merges by hand", "saasy ticket get <id>",
	); len(lacks) != 0 {
		t.Errorf("the help does not say %q:\n%s", lacks, long)
	}
}
