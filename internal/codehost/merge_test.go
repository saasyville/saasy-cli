package codehost

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const gitPath = "/repos/saasyville/example/git/"

var treeSHA = strings.Repeat("c", 40)

// The verdicts are every submitted review in the order of their submission,
// a dismissed one among them, from the one list and no other call. One under a
// minute old by the host's clock is left out and said, and so is a list longer
// than is read.
func TestTheVerdictsAreReadFromTheListOfReviewsAlone(t *testing.T) {
	t.Parallel()
	review := func(id, state, at string) string {
		return `{"id":` + id + `,"user":{"login":"mayor","id":5},"state":"` + state + `","submitted_at":"2026-10-12T` + at + `Z","commit_id":"` + headSHA + `"}`
	}
	dated := "HTTP/2.0 200 OK\r\nDate: Mon, 12 Oct 2026 10:00:00 GMT\r\n\r\n"
	full := strings.TrimSuffix(strings.Repeat(review("1", "COMMENTED", "08:00:00")+",", perPage), ",")
	const first, second = pulls + "/reviews?per_page=100", pulls + "/reviews?page=2&per_page=100"
	for name, c := range map[string]struct {
		answers  map[string]string
		verdicts []string
		want     ReviewList
	}{
		"none": {map[string]string{first: dated + "[]"}, []string{}, ReviewList{}},
		"one dismissed, and one drafted before it": {map[string]string{first: dated + "[" + review("3", "APPROVED", "09:30:00") + "," + review("2", "DISMISSED", "09:40:00") + "]"},
			[]string{"3 approved", "2 other"}, ReviewList{}},
		"one under a minute old": {map[string]string{first: dated + "[" + review("2", "APPROVED", "09:30:00") + "," + review("3", "CHANGES_REQUESTED", "09:59:30") + "]"},
			[]string{"2 approved"}, ReviewList{Young: true}},
		"more than are read": {map[string]string{first: dated + "[" + full + "]", second: dated + "[" + full + "]"}, nil, ReviewList{ForAPerson: true}},
	} {
		g, host := readHost(t, c.answers)
		got, err := g.Verdicts(t.Context(), hall, 7)
		said := []string{}
		for _, r := range got.Reviews {
			said = append(said, r.ID+" "+r.Verdict)
		}
		if err != nil || got.Young != c.want.Young || got.ForAPerson != c.want.ForAPerson || c.verdicts != nil && !slices.Equal(said, c.verdicts) || len(host.asked()) != len(c.answers) {
			t.Errorf("%s: %q, young %v, for a person %v, %v, asked %q", name, said, got.Young, got.ForAPerson, err, pathsAsked(host))
		}
	}
}

func TestWhereABranchStandsIsReadFromItsRef(t *testing.T) {
	t.Parallel()
	ref := func(name, kind, sha string) string {
		return ok200 + `{"ref":"` + name + `","object":{"type":"` + kind + `","sha":"` + sha + `"}}`
	}
	const main = gitPath + "ref/heads/main"
	for name, c := range map[string]struct{ answer, refused string }{
		"its commit":                  {ref("refs/heads/main", "commit", headSHA), ""},
		"a ref of another name":       {ref("refs/heads/main-2", "commit", headSHA), "no commit of the branch"},
		"a ref that is no commit's":   {ref("refs/heads/main", "tag", headSHA), "no commit of the branch"},
		"a commit that is no ID":      {ref("refs/heads/main", "commit", "HEAD"), "no commit of the branch"},
		"a body that is no JSON":      {ok200 + "<html>", "cannot read: it is no JSON at byte 1 of it"},
		"a field of another type":     {ok200 + `{"object":{"sha":777}}`, "cannot read: its object.sha is of another type, at byte 20 of it"},
		"a body that is no object":    {ok200 + `["<html>"]`, "cannot read: it is no JSON object"},
		"a branch that is not there":  {"HTTP/2.0 404 Not Found\r\n\r\n{}", "404: the branch is not there"},
		"a host that is out of order": {"HTTP/2.0 503 Service Unavailable\r\n\r\n", "GitHub answered 503"},
	} {
		g, _ := readHost(t, map[string]string{main: c.answer})
		got, err := g.BranchHead(t.Context(), hall, "main")
		if c.refused == "" && (err != nil || got != headSHA) || c.refused != "" && (err == nil || got != "" || !strings.Contains(err.Error(), c.refused)) {
			t.Errorf("%s: %q, %v; want the refusal %q", name, got, err, c.refused)
		}
		if err != nil && (strings.Contains(err.Error(), "<") || strings.Contains(err.Error(), "777")) {
			t.Errorf("%s: the error repeats what the host sent: %v", name, err)
		}
	}
	g, host := readHost(t, nil)
	if _, err := g.BranchHead(t.Context(), hall, "../main"); err == nil || len(host.asked()) != 0 {
		t.Errorf("a name that is no branch's: %v, asked %+v", err, host.asked())
	}
}

func TestACommitIsReadWithItsTreeAndItsParents(t *testing.T) {
	t.Parallel()
	commit := func(sha, tree string, parents ...string) string {
		of := []map[string]string{}
		for _, p := range parents {
			of = append(of, map[string]string{"sha": p})
		}
		body, err := json.Marshal(map[string]any{"sha": sha, "tree": map[string]string{"sha": tree}, "parents": of})
		if err != nil {
			t.Fatal(err)
		}
		return ok200 + string(body)
	}
	for name, c := range map[string]struct {
		answer, refused string
		parents         []string
	}{
		"one parent":              {commit(mergeSHA, treeSHA, headSHA), "", []string{headSHA}},
		"two parents, in order":   {commit(mergeSHA, treeSHA, headSHA, treeSHA), "", []string{headSHA, treeSHA}},
		"another commit":          {commit(headSHA, treeSHA, headSHA), "no commit that saasy can read", nil},
		"no tree":                 {commit(mergeSHA, "", headSHA), "no commit that saasy can read", nil},
		"a parent that is no ID":  {commit(mergeSHA, treeSHA, "main"), "no commit that saasy can read", nil},
		"a commit not there, yet": {"HTTP/2.0 404 Not Found\r\n\r\n{}", "404: the commit is not there", nil},
	} {
		g, _ := readHost(t, map[string]string{gitPath + "commits/" + mergeSHA: c.answer})
		got, err := g.CommitObject(t.Context(), hall, mergeSHA)
		switch {
		case c.refused == "":
			if err != nil || got.Tree != treeSHA || !slices.Equal(got.Parents, c.parents) {
				t.Errorf("%s: %+v, %v", name, got, err)
			}
		case err == nil || !reflect.DeepEqual(got, CommitObject{}) || !strings.Contains(err.Error(), c.refused):
			t.Errorf("%s: %+v, %v; want the refusal %q", name, got, err, c.refused)
		}
	}
	g, host := readHost(t, nil)
	if _, err := g.CommitObject(t.Context(), hall, "main"); err == nil || len(host.asked()) != 0 {
		t.Errorf("a name in place of an ID: %v, asked %+v", err, host.asked())
	}
}

// The merge is a PUT of exactly the head, the method, and the two texts.
func TestAMergeAsksForASquashAtTheHeadItIsGiven(t *testing.T) {
	t.Parallel()
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, ok200+`{"sha":"`+mergeSHA+`","merged":true}`)
	})
	squash := Squash{Head: headSHA, Title: "Add the \"thing\" (#7)", Message: "A-Trailer: one\nAnother: two"}
	if err := g.Merge(t.Context(), hall, 7, squash); err != nil {
		t.Fatal(err)
	}
	asked := host.asked()
	if len(asked) != 1 || asked[0].Method != http.MethodPut || asked[0].Path != pulls+"/merge" || asked[0].Header.Get("Authorization") != "Bearer tok-123" {
		t.Fatalf("the host was asked %+v", asked)
	}
	var sent map[string]string
	want := map[string]string{"sha": headSHA, "merge_method": "squash", "commit_title": squash.Title, "commit_message": squash.Message}
	if err := json.Unmarshal(asked[0].Body, &sent); err != nil || !reflect.DeepEqual(sent, want) {
		t.Errorf("the host was sent %s, want %v", asked[0].Body, want)
	}

	for name, s := range map[string]Squash{
		"no head":               {Title: squash.Title, Message: squash.Message},
		"a branch for a head":   {Head: "main", Title: squash.Title, Message: squash.Message},
		"no title":              {Head: headSHA, Title: " ", Message: squash.Message},
		"a title of two lines":  {Head: headSHA, Title: "one\ntwo", Message: squash.Message},
		"no message of its own": {Head: headSHA, Title: squash.Title},
	} {
		if err := g.Merge(t.Context(), hall, 7, s); err == nil || len(host.asked()) != 1 {
			t.Errorf("%s: %v, asked %d times", name, err, len(host.asked()))
		}
	}
}

// A refusal gives its status by the error's type, a rate limit apart, and
// repeats nothing that the host said. An accepted ask that has not merged is
// a refusal too.
func TestARefusedMergeGivesItsStatusByType(t *testing.T) {
	t.Parallel()
	const text = "TEXT-FROM-THE-HOST"
	for answer, want := range map[string]struct {
		throttled bool
		status    int
	}{
		"HTTP/2.0 202 Accepted\r\n\r\n{}":                                       {false, 202},
		"HTTP/2.0 403 Forbidden\r\n\r\n{\"message\":\"" + text + "\"}":          {false, 403},
		"HTTP/2.0 405 Method Not Allowed\r\n\r\n{\"message\":\"" + text + "\"}": {false, 405},
		"HTTP/2.0 409 Conflict\r\n\r\n{\"message\":\"" + text + "\"}":           {false, 409},
		"HTTP/2.0 502 Bad Gateway\r\n\r\n" + text:                               {false, 502},
		"HTTP/2.0 403 Forbidden\r\nX-RateLimit-Remaining: 0\r\n\r\n{}":          {true, 403},
		"HTTP/2.0 429 Too Many Requests\r\nRetry-After: 60\r\n\r\n{}":           {true, 429},
	} {
		g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) { replay(t, w, answer) })
		err := g.Merge(t.Context(), hall, 7, Squash{Head: headSHA, Title: "t", Message: "m"})
		var throttled *ThrottledError
		var refused *AnswerError
		if err == nil || strings.Contains(err.Error(), text) {
			t.Errorf("answered %q: %v", answer, err)
			continue
		}
		if errors.As(err, &throttled) != want.throttled || errors.As(err, &refused) == want.throttled ||
			want.throttled && throttled.Status != want.status || !want.throttled && refused.Status != want.status {
			t.Errorf("answered %q: %#v, want %+v", answer, err, want)
		}
	}
	g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) { noAnswer(w) })
	var throttled *ThrottledError
	var refused *AnswerError
	if err := g.Merge(t.Context(), hall, 7, Squash{Head: headSHA, Title: "t", Message: "m"}); err == nil || errors.As(err, &throttled) || errors.As(err, &refused) {
		t.Errorf("no answer: %#v", err)
	}
}

// The time of an ask for a review is the Date of the host's own answer,
// whatever this machine's clock says.
func TestAnAskForAReviewIsTimedByTheHostsClock(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 12, 9, 30, 0, 0, time.UTC)
	for _, off := range []time.Duration{-time.Hour, 0, time.Hour} {
		g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
			replay(t, w, "HTTP/2.0 201 Created\r\nDate: "+at.Format(http.TimeFormat)+"\r\n\r\n{}")
		})
		g.now = func() time.Time { return at.Add(off) }
		if got, err := g.RequestReview(t.Context(), hall, 7, "mayor"); err != nil || !got.Equal(at) {
			t.Errorf("with this machine's clock %s off: asked at %s, %v; want %s", off, got, err, at)
		}
	}
	for _, date := range []string{"", "soon"} {
		g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
			replay(t, w, "HTTP/2.0 201 Created\r\nDate: "+date+"\r\n\r\n{}")
		})
		if got, err := g.RequestReview(t.Context(), hall, 7, "mayor"); err != nil || !got.IsZero() {
			t.Errorf("with the host's time %q: asked at %s, %v; want no time", date, got, err)
		}
	}
}

func TestThePullRequestsTitleAndDraftMarkAreRead(t *testing.T) {
	t.Parallel()
	for extra, want := range map[string]PullState{
		`,"title":"Add the thing","draft":true`:  {Title: "Add the thing", Draft: true},
		`,"title":"Add the thing","draft":false`: {Title: "Add the thing"},
	} {
		g, _ := readHost(t, map[string]string{pulls: pullAnswer("open", false, extra)})
		if got, err := g.PullRequest(t.Context(), hall, 7); err != nil || got.Title != want.Title || got.Draft != want.Draft {
			t.Errorf("answered %s: %+v, %v", extra, got, err)
		}
	}
}
