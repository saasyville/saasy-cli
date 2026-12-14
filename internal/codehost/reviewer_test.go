package codehost

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
)

const (
	reviewsPath = "/repos/saasyville/example/pulls/7/reviews"
	mintPath    = "/app/installations/42/access_tokens"
	usersPath   = "/users/example-test%5Bbot%5D"
	reviewHead  = "0123456789abcdef0123456789abcdef01234567"
)

// newReviewerWorld is the reviewer App over the test's GitHub (appWorld).
func newReviewerWorld(t *testing.T) (*GitHubReviewer, *appWorld, *testHost) {
	t.Helper()
	g, w, host := newAppWorldAs(t, reviewerApp)
	return &GitHubReviewer{g: g}, w, host
}

// minted are the permissions each mint the host was asked for named.
func mintedWith(t *testing.T, host *testHost) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, a := range host.asked() {
		if a.Path == mintPath {
			var body struct {
				Repositories []string       `json:"repositories"`
				Permissions  map[string]any `json:"permissions"`
			}
			if err := json.Unmarshal(a.Body, &body); err != nil || !slices.Equal(body.Repositories, []string{"example"}) {
				t.Fatalf("a mint's body: %s", a.Body)
			}
			out = append(out, body.Permissions)
		}
	}
	return out
}

// The reviewer App's every token is minted for the one repository with
// exactly Pull requests write and Metadata read, on an installation that
// holds more, and never Workflows, however asked: the other two roles' rows
// are TestEachAppsTokenIsAskedWithItsOwnPermissionsAlone. A registration short
// of Pull requests, a key GitHub refuses, and no client ID are each said by
// the reviewer's own names.
func TestTheReviewerAppsTokenIsAskedWithPullRequestsAndMetadataAlone(t *testing.T) {
	two := map[string]any{"pull_requests": "write", "metadata": "read"}
	r, w, host := newReviewerWorld(t)
	w.granted = map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read", "workflows": "write"}
	cred, err := r.g.Credential(t.Context(), hall)
	if err != nil || cred.Token.Reveal() != w.tokens()[0] {
		t.Fatalf("the reviewer's token: %v", err)
	}
	if got := mintedWith(t, host); !reflect.DeepEqual(got, []map[string]any{two}) {
		t.Errorf("the reviewer's token was asked with %v, want %v alone", got, two)
	}
	if !reflect.DeepEqual(reviewerApp.asked(true), reviewerApp.asked(false)) || reviewerApp.workflows {
		t.Errorf("the reviewer asks %v when Workflows is asked of it", reviewerApp.asked(true))
	}
	if _, err := r.g.PublicationCredential(t.Context(), hall, true); err == nil {
		t.Error("the reviewer minted a publication's token")
	}

	r, w, _ = newReviewerWorld(t)
	w.granted = map[string]string{"contents": "write", "metadata": "read"}
	if _, err := r.g.Credential(t.Context(), hall); err == nil || !strings.Contains(err.Error(), "the reviewer App's registration is short of pull_requests: write (it holds none), which the reviewer App's token is asked with. The reviewer App holds exactly Pull requests write and Metadata read") {
		t.Errorf("a registration short of Pull requests: %v", err)
	}
	r, w, _ = newReviewerWorld(t)
	w.answers["/app"] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`
	if _, err := r.Bot(t.Context()); !errors.As(err, new(*KeyRefusedError)) || !strings.Contains(err.Error(), "the reviewer App with client ID "+testClientID) || !strings.Contains(err.Error(), "Give SAASY_GITHUB_REVIEWER_KEY, or the file SAASY_GITHUB_REVIEWER_KEY_FILE names") {
		t.Errorf("the reviewer's key refused: %v", err)
	}
	key := runner.Secret(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey())}))
	if _, err := NewGitHubReviewer("", key, "1.2.3"); !errors.As(err, new(*ConfigError)) || !strings.Contains(err.Error(), "set reviewer_app_client_id") {
		t.Errorf("no client ID: %v", err)
	}
	if made, err := NewGitHubReviewer(testClientID, key, "1.2.3"); err != nil || made.g.App.role.idKey != "reviewer_app_client_id" || made.g.Client == nil {
		t.Errorf("NewGitHubReviewer: %v", err)
	}
}

// At the daemon's start the reviewer App is asked GET /app with a JSON Web
// Token, then its bot's user with no credential, and never its installation:
// its bot's login and user ID, and its permissions, nil where GitHub names
// none; those beyond Pull requests and Metadata are each named. Contents write
// is refused by a type of its own, before the bot's user is asked.
func TestTheReviewerAppIsAskedAtStartAndRefusedWithContentsWrite(t *testing.T) {
	app := func(permissions string) string {
		return "HTTP/2.0 200 OK\r\n\r\n" + `{"slug":"example-test","permissions":` + permissions + `}`
	}
	for _, c := range []struct {
		name, permissions string
		want              map[string]string
		beyond            []string
	}{
		{"exactly its two", `{"metadata":"read","pull_requests":"write"}`, map[string]string{"metadata": "read", "pull_requests": "write"}, nil},
		{"more beside them", `{"metadata":"read","pull_requests":"write","issues":"write","contents":"read"}`, map[string]string{"metadata": "read", "pull_requests": "write", "issues": "write", "contents": "read"}, []string{"contents: read", "issues: write"}},
		{"none named", `null`, nil, nil},
		{"none in a form saasy reads", `["pull_requests"]`, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, host := newReviewerWorld(t)
			w.answers["/app"] = app(c.permissions)
			seen, err := r.AtStart(t.Context())
			if err != nil || seen.Bot != (BotUser{Login: "example-test[bot]", ID: 4242}) || !reflect.DeepEqual(seen.Permissions, c.want) || !slices.Equal(seen.Beyond(), c.beyond) {
				t.Fatalf("%+v, %v; want %v beyond %v", seen, err, c.want, c.beyond)
			}
			var asked []string
			for _, a := range host.asked() {
				asked = append(asked, a.Path)
				if a.Path == usersPath && a.Header.Get("Authorization") != "" {
					t.Error("the bot's user was asked with a credential")
				}
			}
			if !slices.Equal(asked, []string{"/app", usersPath}) {
				t.Errorf("asked %q", asked)
			}
		})
	}
	for _, level := range []string{"write", "admin"} {
		r, w, host := newReviewerWorld(t)
		w.answers["/app"] = app(`{"contents":"` + level + `","metadata":"read","pull_requests":"write"}`)
		_, err := r.AtStart(t.Context())
		if !errors.As(err, new(*ContentsWriteError)) || !strings.Contains(err.Error(), "the reviewer App example-test[bot] (client ID "+testClientID+") holds Contents "+level+" as GitHub says it is registered (GET /app): an App with it could merge, and its approval could count toward a merge") || !strings.Contains(err.Error(), "Take Contents off on the App's settings page") {
			t.Errorf("Contents %s: %v", level, err)
		}
		if len(host.asked()) != 1 {
			t.Errorf("Contents %s: asked %v after GET /app", level, host.asked())
		}
	}
}

// One judge refuses the reviewer App holding Contents at any level but read,
// at the start and on its installation alike: its key and its level in any
// letter case, a level that is no string, and another permission of a form
// saasy does not read beside it. Contents read, in any case, passes both.
func TestTheReviewerIsRefusedContentsAtAnyLevelButRead(t *testing.T) {
	judge := func(permissions string) []error {
		t.Helper()
		r, w, _ := newReviewerWorld(t)
		w.answers["/app"] = "HTTP/2.0 200 OK\r\n\r\n" + `{"slug":"example-test","permissions":` + permissions + `}`
		w.answers["/repos/saasyville/example/installation"] = "HTTP/2.0 200 OK\r\n\r\n" + `{"id":42,"permissions":` + permissions + `}`
		_, err := r.AtStart(t.Context())
		return []error{err, r.InstallationAllows(t.Context(), hall)}
	}
	unread := "Contents at a level saasy cannot read"
	for permissions, held := range map[string]string{
		`{"contents":"write","metadata":"read","x":{}}`: "Contents write",
		`{"Contents":"write"}`:                          "Contents write",
		`{"contents":"Write"}`:                          "Contents Write",
		`{"contents":"admin"}`:                          "Contents admin",
		`{"contents":2}`:                                unread,
		`{"contents":"maintain"}`:                       "Contents maintain",
		`{"contents":null}`:                             unread,
	} {
		errs := judge(permissions)
		for i, where := range []string{" as GitHub says it is registered (GET /app)", " on its installation on saasyville/example"} {
			if !errors.As(errs[i], new(*ContentsWriteError)) || !strings.Contains(errs[i].Error(), "holds "+held+where+": ") {
				t.Errorf("%s: %v", permissions, errs[i])
			}
		}
	}
	for _, permissions := range []string{`{"contents":"read","pull_requests":"write"}`, `{"Contents":"READ"}`} {
		if errs := judge(permissions); errs[0] != nil || errs[1] != nil {
			t.Errorf("%s: %v", permissions, errs)
		}
	}
}

// The start's Contents check stands where GET /app's slug does not read:
// permissions holding Contents write are refused by their own type, with
// nothing more asked, beside no slug, a null one, one of another type, and
// one of no slug's form. Permissions that pass leave the slug's error as it
// was, of none of the types that stop the daemon.
func TestTheReviewersContentsCheckStandsWhereItsSlugDoesNotRead(t *testing.T) {
	writes := `"permissions":{"contents":"write"}`
	for _, body := range []string{`{` + writes + `}`, `{"slug":null,` + writes + `}`, `{"slug":5,` + writes + `}`, `{"slug":"not a slug!",` + writes + `}`} {
		r, w, host := newReviewerWorld(t)
		w.answers["/app"] = "HTTP/2.0 200 OK\r\n\r\n" + body
		_, err := r.AtStart(t.Context())
		if !errors.As(err, new(*ContentsWriteError)) || !strings.Contains(err.Error(), "the reviewer App with client ID "+testClientID+" holds Contents write as GitHub says it is registered (GET /app): ") {
			t.Errorf("%s: %v", body, err)
		}
		if len(host.asked()) != 1 {
			t.Errorf("%s: asked %v after GET /app", body, host.asked())
		}
	}
	r, w, _ := newReviewerWorld(t)
	w.answers["/app"] = "HTTP/2.0 200 OK\r\n\r\n" + `{"slug":null,"permissions":{"contents":"read","pull_requests":"write"}}`
	_, err := r.AtStart(t.Context())
	if err == nil || errors.As(err, new(*ContentsWriteError)) || errors.As(err, new(*KeyRefusedError)) || errors.As(err, new(*ConfigError)) || !strings.Contains(err.Error(), "GET /app answered 200 with no slug saasy can read") {
		t.Errorf("a null slug beside permissions that pass: %v", err)
	}
}

// RequestChanges sends REQUEST_CHANGES with the commit and the body, under the
// reviewer's token for the one repository, and answers the review's ID on a
// 200 or a 201; no text in the body changes the event. A commit that is not
// one, and a body blank or over MaxBody, are refused with the host asked
// nothing. Any other answer is an error that says its status and nothing
// GitHub said, and a 2xx with no ID says the review may stand unrecorded.
func TestTheReviewerRequestsChangesAndNoOtherEvent(t *testing.T) {
	for _, status := range []string{"200 OK", "201 Created"} {
		r, w, host := newReviewerWorld(t)
		w.answers[reviewsPath] = "HTTP/2.0 " + status + "\r\n\r\n" + `{"id":5551,"state":"CHANGES_REQUESTED"}`
		body := "Rename it.\",\"event\":\"APPROVE"
		id, err := r.RequestChanges(t.Context(), hall, 7, reviewHead, body)
		if err != nil || id != 5551 {
			t.Fatalf("%s: %d, %v", status, id, err)
		}
		var sent map[string]string
		for _, a := range host.asked() {
			if a.Path == reviewsPath {
				if a.Method != "POST" || json.Unmarshal(a.Body, &sent) != nil || a.Header.Get("Authorization") != "Bearer "+w.tokens()[0] {
					t.Errorf("%s: %s %s, %s", status, a.Method, a.Path, a.Body)
				}
			}
		}
		if want := map[string]string{"event": "REQUEST_CHANGES", "commit_id": reviewHead, "body": body}; !reflect.DeepEqual(sent, want) {
			t.Errorf("%s: sent %v, want %v", status, sent, want)
		}
		if got := mintedWith(t, host); len(got) != 1 || len(got[0]) != 2 {
			t.Errorf("%s: minted with %v", status, got)
		}
	}
	for _, c := range []struct{ name, commit, body, want string }{
		{"a blank body", reviewHead, " \n\t", "the request's text is blank"},
		{"a body over the bound", reviewHead, strings.Repeat("é", MaxBody+1), "the request's text is 65537 characters and GitHub takes at most 65536"},
		{"no commit", "main", "Rename it.", "the commit is not a commit's ID"},
	} {
		r, _, host := newReviewerWorld(t)
		if _, err := r.RequestChanges(t.Context(), hall, 7, c.commit, c.body); err == nil || !strings.Contains(err.Error(), c.want) || len(host.asked()) != 0 {
			t.Errorf("%s: %v, asked %v", c.name, err, host.asked())
		}
	}
	if _, err := (&GitHubReviewer{g: &GitHub{}}).RequestChanges(t.Context(), hall, 7, reviewHead, strings.Repeat("é", MaxBody)); err == nil || strings.Contains(err.Error(), "characters") {
		t.Errorf("a body of the bound is refused for its length: %v", err)
	}
	for _, c := range []struct{ answer, want string }{
		{"HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"words of the host's"}`, "requesting changes on pull request 7 of saasyville/example: GitHub answered 422"},
		{"HTTP/2.0 202 Accepted\r\n\r\n" + `{"id":5551}`, "GitHub answered 202"},
		{"HTTP/2.0 201 Created\r\n\r\n" + `{"state":"CHANGES_REQUESTED"}`, "GitHub answered 201 with no review ID saasy can read, so a review may stand on the pull request that saasy did not record"},
	} {
		r, w, _ := newReviewerWorld(t)
		w.answers[reviewsPath] = c.answer
		if id, err := r.RequestChanges(t.Context(), hall, 7, reviewHead, "Rename it."); err == nil || id != 0 || err.Error() != c.want && !strings.HasSuffix(err.Error(), c.want) || strings.Contains(err.Error(), "words of the host's") {
			t.Errorf("%q: %d, %v", c.answer, id, err)
		}
	}
}

// No code of saasy's names a review's event but REQUEST_CHANGES: GitHub's
// APPROVE and COMMENT are written nowhere outside a test, so the reviewer App
// can neither approve nor comment through saasy.
func TestNoCodeOfSaasysSendsAnApprovalOrAComment(t *testing.T) {
	for _, top := range []string{"..", "../../cmd"} {
		err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, event := range []string{`"APPROVE"`, `"COMMENT"`} {
				if strings.Contains(string(raw), event) {
					t.Errorf("%s names the review event %s", path, event)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// ReviewsWhole is every review, pending and new ones among them, each with
// its author's login and user ID, its state, its commit, and its body, under
// the reviewer's token; a list longer than two pages, or a page cut at the
// client's bound, is not whole and holds no review. The poll's reviews carry
// their authors' user IDs too.
func TestReviewsWholeReadsEveryReviewOrSaysItIsNotWhole(t *testing.T) {
	r, w, host := newReviewerWorld(t)
	// Review 12 is thirty seconds old by the host's clock, which Reviews
	// would leave for later.
	w.answers[reviewsPath] = "HTTP/2.0 200 OK\r\nDate: Mon, 12 Oct 2026 09:00:30 GMT\r\n\r\n" + `[` +
		`{"id":11,"user":{"login":"mayor","id":7001},"body":"Old.","state":"COMMENTED","submitted_at":"2026-10-12T08:00:00Z","commit_id":"` + reviewHead + `"},` +
		`{"id":12,"user":{"login":"example-test[bot]","id":4242},"body":"New.","state":"CHANGES_REQUESTED","submitted_at":"2026-10-12T09:00:00Z","commit_id":"` + reviewHead + `"},` +
		`{"id":13,"user":{"login":"mayor","id":"7001"},"body":"Draft.","state":"PENDING","commit_id":"main"}]`
	got, err := r.ReviewsWhole(t.Context(), hall, 7)
	want := WholeReviews{Whole: true, Reviews: []WholeReview{
		{ID: 11, Author: "mayor", AuthorID: 7001, State: "COMMENTED", Commit: reviewHead, Body: "Old."},
		{ID: 12, Author: "example-test[bot]", AuthorID: 4242, State: "CHANGES_REQUESTED", Commit: reviewHead, Body: "New."},
		{ID: 13, Author: "mayor", State: "PENDING", Body: "Draft."},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, a := range host.asked() {
		if a.Path == reviewsPath && a.Header.Get("Authorization") != "Bearer "+w.tokens()[0] {
			t.Error("the reviews were read with another credential than the reviewer's token")
		}
	}

	page := make([]string, perPage)
	for i := range page {
		page[i] = `{"id":` + string(rune('1'+i%9)) + `,"state":"COMMENTED"}`
	}
	cut := `[{"id":1,"body":"` + strings.Repeat("x", MaxAnswer) + `"}]`
	for name, answer := range map[string]string{"a third page": "[" + strings.Join(page, ",") + "]", "a cut page": cut} {
		r, w, _ := newReviewerWorld(t)
		w.answers[reviewsPath] = "HTTP/2.0 200 OK\r\n\r\n" + answer
		if got, err := r.ReviewsWhole(t.Context(), hall, 7); err != nil || got.Whole || got.Reviews != nil {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}

	// The poll's own read, through the Builders' App, carries the IDs.
	g, w, _ := newAppWorld(t)
	w.answers[reviewsPath] = "HTTP/2.0 200 OK\r\n\r\n" + `[{"id":12,"user":{"login":"example-test[bot]","id":4242},"body":"New.","state":"CHANGES_REQUESTED","submitted_at":"2026-10-12T09:00:00Z","commit_id":"` + reviewHead + `"}]`
	w.answers["/repos/saasyville/example/pulls/7/comments"] = "HTTP/2.0 200 OK\r\n\r\n[]"
	if list, err := g.Reviews(t.Context(), hall, 7, ""); err != nil || len(list.Reviews) != 1 || list.Reviews[0].AuthorID != 4242 || list.Reviews[0].Author != "example-test[bot]" {
		t.Errorf("the poll's reviews: %+v, %v", list, err)
	}
}

// Private reads the repository's private under the reviewer's token, true or
// false, and refuses an answer holding neither; InstallationAllows reads the
// installation as the App itself and refuses Contents write by its type, and
// an installation naming no permissions; Bot is the bot's login and user ID,
// the user asked with no credential.
func TestTheReviewerReadsPrivateItsInstallationAndItsBot(t *testing.T) {
	const repoPath = "/repos/saasyville/example"
	for answer, want := range map[string]bool{`{"private":true}`: true, `{"private":false}`: false} {
		r, w, host := newReviewerWorld(t)
		w.answers[repoPath] = "HTTP/2.0 200 OK\r\n\r\n" + answer
		if got, err := r.Private(t.Context(), hall); err != nil || got != want {
			t.Errorf("%s: %v, %v", answer, got, err)
		}
		if asked := host.asked(); asked[len(asked)-1].Header.Get("Authorization") != "Bearer "+w.tokens()[0] {
			t.Errorf("%s: private was read with another credential", answer)
		}
	}
	for answer, want := range map[string]string{
		"HTTP/2.0 200 OK\r\n\r\n" + `{"full_name":"saasyville/example"}`: "GitHub answered 200 with no private saasy can read",
		"HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`:     "asking whether saasyville/example is private: GitHub answered 404",
	} {
		r, w, _ := newReviewerWorld(t)
		w.answers[repoPath] = answer
		if _, err := r.Private(t.Context(), hall); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%q: %v", answer, err)
		}
	}

	r, w, host := newReviewerWorld(t)
	if err := r.InstallationAllows(t.Context(), hall); !errors.As(err, new(*ContentsWriteError)) || !strings.Contains(err.Error(), "holds Contents write on its installation on saasyville/example") {
		t.Errorf("an installation holding Contents write: %v", err)
	}
	w.granted = map[string]string{"pull_requests": "write", "metadata": "read"}
	if err := r.InstallationAllows(t.Context(), hall); err != nil {
		t.Errorf("an installation of the two: %v", err)
	}
	w.granted = nil
	w.answers["/repos/saasyville/example/installation"] = "HTTP/2.0 200 OK\r\n\r\n" + `{"id":42}`
	if err := r.InstallationAllows(t.Context(), hall); err == nil || errors.As(err, new(*ContentsWriteError)) || !strings.Contains(err.Error(), "whether it holds Contents write is not known") {
		t.Errorf("an installation naming no permissions: %v", err)
	}
	for _, a := range host.asked() {
		if a.Path == mintPath {
			t.Error("the installation's check minted a token")
		}
	}

	r, _, host = newReviewerWorld(t)
	for range 2 {
		if bot, err := r.Bot(t.Context()); err != nil || bot != (BotUser{Login: "example-test[bot]", ID: 4242}) {
			t.Fatalf("the bot: %+v, %v", bot, err)
		}
	}
	if asked := host.asked(); len(asked) != 2 || asked[1].Path != usersPath || asked[1].Header.Get("Authorization") != "" {
		t.Errorf("the bot was asked %v", asked)
	}
}
