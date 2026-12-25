package review

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The command's tests play GitHub on a host of their own, reached through a
// pipe (testutil.PipeHost) and asked through the real adapter in token mode,
// over records with no git, and stand in for gh with a program on a PATH of
// their own.

const (
	reviewRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61"
	otherRun  = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e62"
	pullURL   = "https://github.com/o/api/pull/7"
	pulls7    = "/repos/o/api/pulls/7"
	ghToken   = "github-token-of-twenty-chars"
	// hostDate is the host's clock in every answer, by which the reviews are
	// older than a minute.
	hostDate = "Tue, 13 Oct 2026 12:00:00 GMT"
	// reviewText is the first review's text: a control character, an escape,
	// and a C1 control in its first line, and a second line not shown.
	reviewText = "Please split the parser\x1b[2J\x07 before \u009b31mthe merge\r\nThe second line is not shown."
	shownLine  = "Please split the parser [2J  before  31mthe merge"
	diffBody   = "diff --git a/p.go b/p.go\n--- a/p.go\n+++ b/p.go\n@@ -1 +1 @@\n-old\n+new \x1b]0;owned\x07 line\r\n"
	shownDiff  = "diff --git a/p.go b/p.go\n--- a/p.go\n+++ b/p.go\n@@ -1 +1 @@\n-old\n+new  ]0;owned  line\n"
)

var (
	headSHA  = strings.Repeat("a", 40)
	mergeSHA = strings.Repeat("b", 40)
	// charterSHA is the commit the charter's clone is read at.
	charterSHA = "c0ffee" + strings.Repeat("c", 34)
)

// fakeGH stands in for GitHub's CLI: it writes its arguments, one a line, and
// its environment beside itself, and says nothing, as gh says nothing on
// success when its output is not a terminal; with SAASY_REVIEW_GH_FAILS set
// it fails as gh does when GitHub refuses a review.
const fakeGH = `#!/bin/sh
here=${0%/*}
for a in "$@"; do printf '%s\n' "$a"; done > "$here/args"
/usr/bin/env > "$here/env"
if [ -n "$SAASY_REVIEW_GH_FAILS" ]; then
	echo "posting a review on o/api#7"
	echo "failed to create review: HTTP 422" >&2
	exit 3
fi
`

// reviewWorld is the command over records of project p with no git, a
// charter at charterSHA that registers b with remote as its remote, and no
// builder when remote is "", the machine's hosts table, the run's secrets by
// name, the fake host, and a PATH that holds the stand-in gh alone.
type reviewWorld struct {
	t       *testing.T
	p       config.Paths
	svc     *ticket.Service
	remote  string
	hosts   map[string]config.Host
	env     map[string]string
	host    *testutil.PipeHost
	answers map[string]string
	// status, when it names a path, is the status its answer is given with.
	status map[string]int
	// wrap, when set, makes the stand-in adapter around the real one.
	wrap func(codehost.Host) codehost.Host
	diff []byte
	// diffStatus, when set, is the status the diff is answered with, and no
	// diff.
	diffStatus int
	bin        string
	// color is whether standard output is styled.
	color bool
	// tokens are the GitHub token each adapter was made with.
	tokens []string
	// architect marks the records' service as the Architect's clone's.
	architect bool
	// threshold is b's rounds_before_approval in the charter.
	threshold int
	// others are the Builders the charter registers beside b, each with its
	// remote.
	others map[string]string
	// head is the branch the host answers pull request 7's head as where an
	// answer names openedHead: the branch the run that opened it pushed
	// (inReview).
	head string
	// accounts are the machine's config's accounts.
	accounts config.Accounts
}

// openedHead stands in an answer for the branch its pull request was opened
// from (reviewWorld.head).
const openedHead = "OPENED-HEAD"

// jsonText is s as a JSON string.
func jsonText(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func newReviewWorld(t *testing.T) *reviewWorld {
	t.Helper()
	w := &reviewWorld{
		t: t, p: config.Paths{Root: testutil.TempHome(t)}, bin: t.TempDir(), remote: "git@github.com:o/api.git",
		hosts: map[string]config.Host{config.GitHubCom: {Kind: config.HostGitHub, Identity: config.IdentityToken}},
		env:   map[string]string{run.EnvGitHubToken: ghToken},
		answers: map[string]string{
			"/user": `{"login":"saasy-runner"}`,
			pulls7:  fmt.Sprintf(`{"number":7,"state":"closed","merged":true,"head":{"sha":%q,"ref":%q},"base":{"repo":{"id":1001}},"merge_commit_sha":%q,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}}`, headSHA, openedHead, mergeSHA),
			pulls7 + "/reviews?per_page=100": "[" + reviewJSON(1001, "mayor", "CHANGES_REQUESTED", "09:00", reviewText) + "," +
				reviewJSON(1002, "passer-by", "COMMENTED", "09:30", "looks fine to me") + "]",
			"/repos/o/api/collaborators/mayor/permission": `{"permission":"write"}`,
			pulls7 + "/comments?per_page=100":             `[]`,
		},
		diff: []byte(diffBody),
	}
	w.svc = w.service()
	t.Cleanup(func() { w.svc.Index.Close() })
	if err := os.WriteFile(filepath.Join(w.bin, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", w.bin)
	w.host = testutil.NewPipeHost(t, w.serve)
	return w
}

// reviewJSON is review id by login in state, submitted at hh:mm on
// 2026-10-12 with body as its text.
func reviewJSON(id int, login, state, at, body string) string {
	text, _ := json.Marshal(body)
	return fmt.Sprintf(`{"id":%d,"user":{"login":%q},"body":%s,"state":%q,"submitted_at":"2026-10-12T%s:00Z","commit_id":%q}`, id, login, text, state, at, headSHA)
}

// serve answers each GET by its path and query, 404 for one it has none for,
// and the pull request's diff to a request for its media type, with its
// length.
func (w *reviewWorld) serve(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Date", hostDate)
	key := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		key += "?" + r.URL.RawQuery
	}
	if key == pulls7 && strings.Contains(r.Header.Get("Accept"), "diff") {
		if w.diffStatus != 0 {
			rw.WriteHeader(w.diffStatus)
			io.WriteString(rw, `{"message":"Sorry, the diff exceeded the maximum number of lines (20000)"}`)
			return
		}
		rw.Header().Set("Content-Length", strconv.Itoa(len(w.diff)))
		rw.Write(w.diff)
		return
	}
	body, ok := w.answers[key]
	if !ok {
		rw.WriteHeader(http.StatusNotFound)
		io.WriteString(rw, `{"message":"Not Found"}`)
		return
	}
	body = strings.ReplaceAll(body, `"ref":"`+openedHead+`"`, `"ref":`+jsonText(w.head))
	rw.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if code := w.status[key]; code != 0 {
		rw.WriteHeader(code)
	}
	io.WriteString(rw, body)
}

// service is a service over the world's records, with no git and an index
// of its own.
func (w *reviewWorld) service() *ticket.Service {
	w.t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(w.t.TempDir(), "index.db"))
	if err != nil {
		w.t.Fatal(err)
	}
	svc := &ticket.Service{Project: "p", Prefix: "sv", Store: ticket.Store{Dir: w.p.Records("p")}, Index: ix, Actor: "mayor", Machine: "host-a", Builders: []string{"b"}, Architect: w.architect}
	if err := svc.Store.Ensure(); err != nil {
		w.t.Fatal(err)
	}
	return svc
}

func (w *reviewWorld) world() world {
	return world{
		records: func(context.Context, *cli.Output, string) (*ticket.Service, *charter.Charter, error) {
			builders := config.Builders{}
			if w.remote != "" {
				builders["b"] = config.Builder{Remote: w.remote, RoundsBeforeApproval: w.threshold}
			}
			for name, remote := range w.others {
				builders[name] = config.Builder{Remote: remote}
			}
			return w.service(), &charter.Charter{Project: "p", Commit: charterSHA, Builders: builders}, nil
		},
		config: func() (*config.Config, error) { return &config.Config{Hosts: w.hosts, Accounts: w.accounts}, nil },
		hostFor: func(_ string, secrets run.Secrets) func(string, config.Host) (codehost.Host, error) {
			return func(name string, h config.Host) (codehost.Host, error) {
				// The adapter is made for the pull request's host, by its
				// entry in the table.
				if name != config.GitHubCom || h != w.hosts[name] {
					w.t.Errorf("an adapter was made for %q by %+v; want github.com by %+v", name, h, w.hosts[config.GitHubCom])
				}
				w.tokens = append(w.tokens, secrets.GitHub.Reveal())
				c, err := codehost.NewClientThrough(w.host.Server.URL, "test", w.host.Dial, w.host.Roots())
				if err != nil {
					return nil, err
				}
				var host codehost.Host = &codehost.GitHub{Client: c, Token: secrets.GitHub}
				if h.Identity == config.IdentityApp {
					// The App's own adapter, asking through the pipe.
					app, err := codehost.NewGitHubApp(h.AppClientID, secrets.GitHubAppKey, "test")
					if err != nil {
						return nil, err
					}
					app.Client = c
					host = app
				}
				if w.wrap != nil {
					host = w.wrap(host)
				}
				return host, nil
			}
		},
		version: "test",
	}
}

// review runs `saasy review` with args, the run's secrets set in the
// environment from w.env and every other one of them unset.
func (w *reviewWorld) review(args ...string) (stdout, stderr string, err error) {
	w.t.Helper()
	for _, name := range run.EnvNames {
		w.t.Setenv(name, w.env[name])
	}
	var o, e bytes.Buffer
	out := &cli.Output{Stdout: &o, Stderr: &e, Color: cli.Palette{On: w.color}}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	root.AddCommand(newCmd(out, w.world()))
	root.SetArgs(append([]string{"review"}, args...))
	err = root.ExecuteContext(w.t.Context())
	return o.String(), e.String(), err
}

// task files a task of b, with no run.
func (w *reviewWorld) task(title string) string {
	w.t.Helper()
	tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: "b", Title: title})
	if err != nil {
		w.t.Fatal(err)
	}
	return tk.ID
}

// inReview files a task of b and writes what its run leaves when it has
// opened its pull request at url from the ticket's branch: the ticket at
// in_review with the run's record, and the host's head on that branch.
func (w *reviewWorld) inReview(title, url string) string {
	w.t.Helper()
	id := w.task(title)
	branch, err := vcs.BranchName("b", id, title)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: reviewRun, Ticket: id, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "", ""), Attempt: ticket.AttemptFirst, StartedAt: time.Now(),
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, Branch: branch, VerifiedCommit: headSHA, PRURL: url}}
	if _, err := w.svc.As(config.ActorSaasy, reviewRun).Transition(w.t.Context(), id, []string{ticket.StatusReady}, ticket.StatusInReview, "Run "+reviewRun+" opened its pull request.", rec); err != nil {
		w.t.Fatal(err)
	}
	w.head = branch
	return id
}

// record writes rec into the records' run files as it stands, its ticket
// untouched, as a person's edit or a run of another machine's that moved no
// ticket leaves one: a record of b's, of project p.
func (w *reviewWorld) record(rec *ticket.RunRecord) {
	w.t.Helper()
	rec.SchemaVersion, rec.Project, rec.Harness, rec.Machine, rec.Gate = ticket.SchemaVersion, "p", config.VendorClaudeCode, "host-b", []ticket.GateResult{}
	rec.Role, rec.Kind, rec.Attempt = config.RoleBuilder, config.KindCode, ticket.AttemptFirst
	if rec.Builder == "" {
		rec.Builder = "b"
	}
	if err := w.svc.Store.WriteRun(rec); err != nil {
		w.t.Fatal(err)
	}
}

// changes writes body to a file of its own and returns its path.
func (w *reviewWorld) changes(body string) string {
	w.t.Helper()
	file := filepath.Join(w.t.TempDir(), "changes.md")
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
	return file
}

// ghRan is what the stand-in gh wrote of its last run: its arguments, and
// its environment a variable a line; it fails the test when gh was not run.
func (w *reviewWorld) ghRan() (args, env []string) {
	w.t.Helper()
	for _, f := range []struct {
		name string
		into *[]string
	}{{"args", &args}, {"env", &env}} {
		raw, err := os.ReadFile(filepath.Join(w.bin, f.name))
		if err != nil {
			w.t.Fatalf("gh was not run: %v", err)
		}
		*f.into = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	return args, env
}

// asked are the requests the host was sent, each as its path and query, and
// the diff's as "diff".
func (w *reviewWorld) asked() []string {
	var out []string
	for _, a := range w.host.Asked() {
		switch {
		case strings.Contains(a.Header.Get("Accept"), "diff"):
			a.Path = "diff"
		case a.Query != "":
			a.Path += "?" + a.Query
		}
		out = append(out, a.Path)
	}
	return out
}

// inOrder fails the test unless text holds each of parts, each after the one
// before.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(text[at:], p)
		if i < 0 {
			t.Errorf("%q is not in the output after byte %d:\n%s", p, at, text)
			return
		}
		at += i + len(p)
	}
}

// `saasy review` says the ticket's round after the state, "round <n>", a
// ticket at no round counted at round 1, and where the ticket waits for the
// Chief's approval by its Builder's threshold, "waiting for the Chief's
// approval" beside it; --json carries the round and whether it waits.
func TestReviewShowsTheRoundAndTheWait(t *testing.T) {
	for _, c := range []struct {
		name              string
		status            string
		rounds, threshold int
		want              string
		waits             bool
	}{
		{"a round in review", ticket.StatusInReview, 2, 0, "  round     2\n", false},
		{"no round counted", ticket.StatusInReview, 0, 0, "  round     1\n", false},
		{"round 3 waiting at the default", ticket.StatusBlocked, 3, 0, "  round     3, waiting for the Chief's approval\n", true},
		{"round 3 blocked within the Builder's threshold", ticket.StatusBlocked, 3, 3, "  round     3\n", false},
	} {
		w := newReviewWorld(t)
		w.threshold = c.threshold
		id := w.inReview("its rounds", pullURL)
		if _, err := w.svc.Update(t.Context(), id, "rounds", func(x *ticket.Ticket) error {
			x.Rounds, x.Status = c.rounds, c.status
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, err := w.review(id)
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, stderr)
		}
		inOrder(t, stdout, "  state     ", c.want, "  read as  ")
		var got shown
		stdout, _, err = w.review("--json", id)
		if err != nil || json.Unmarshal([]byte(stdout), &got) != nil || got.Rounds != max(c.rounds, 1) || got.Waiting != c.waits || !strings.Contains(stdout, fmt.Sprintf(`"waiting_for_approval": %v`, c.waits)) {
			t.Errorf("%s, as JSON: %+v, %v\n%s", c.name, got, err, stdout)
		}
	}
}

// `saasy review` reads a run record whose failed gate check's mend is mayor,
// as an older saasy wrote it, as chief, and shows its pull request; the file
// is unchanged by the read. The ticket package's test of this name holds the
// other readers.
func TestAnOldValueIsReadAsTheNew(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("an old record", pullURL)
	path := w.svc.Store.RunPath(reviewRun)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := bytes.Replace(raw, []byte(`"gate": []`), []byte(`"gate": [{"check": "diff-size", "passed": false, "mend": "mayor"}]`), 1)
	if bytes.Equal(old, raw) {
		t.Fatalf("the record holds no empty gate:\n%s", raw)
	}
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := w.svc.Store.LatestRun(id); rec == nil || rec.Gate[0].Mend != ticket.MendChief {
		t.Fatalf("the latest run: %+v", rec)
	}
	stdout, stderr, err := w.review(id)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	inOrder(t, stdout, pullURL+"\n", "  state     ")
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, old) {
		t.Errorf("the review changed the record:\n%s", now)
	}
}

// `saasy review` says a ticket's mark that names no review of the pull
// request it read, as the poll clears it, and says nothing of a mark among
// them.
func TestReviewSaysAMarkThatNamesNoReview(t *testing.T) {
	for mark, says := range map[string]bool{"999": true, "1002": false, "": false} {
		w := newReviewWorld(t)
		id := w.inReview("its mark", pullURL)
		if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
			x.LastReview = mark
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := w.review(id)
		if err != nil || strings.Contains(stderr, "'s mark, review "+mark+", names no review of this pull request") != says {
			t.Errorf("a mark of %q: %v\n%s", mark, err, stderr)
		}
	}
}

// That the poll clears a mark naming no review of the pull request is said
// only of a ticket the poll asks of, in review or with changes requested and
// its latest record naming the pull request; of a ticket done, the warning
// says the poll asks nothing of it.
func TestReviewSaysThePollClearsAMarkOnlyWhereItAsks(t *testing.T) {
	const clears = "the daemon's poll clears it at its next ask"
	for status, polled := range map[string]bool{ticket.StatusInReview: true, ticket.StatusChangesRequested: true, ticket.StatusDone: false} {
		w := newReviewWorld(t)
		id := w.inReview("its mark at "+status, pullURL)
		if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
			x.Status, x.LastReview = status, "999"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := w.review(id)
		if err != nil || strings.Contains(stderr, clears) != polled || !strings.Contains(stderr, "names no review of this pull request") ||
			strings.Contains(stderr, "asks nothing of this one as it stands") == polled {
			t.Errorf("a ticket at %s: %v\n%s", status, err, stderr)
		}
	}
}

// Of a ticket in review that the poll passes over, for a conflict or for its
// records disagreeing (unheld), the mark's warning says that is why it is not
// cleared, and neither that the poll clears it nor that the ticket stands
// where the poll asks nothing.
func TestTheMarksWarningSaysThePollPassesTheTicketOver(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("its mark, its record another builder's", pullURL)
	rec, err := w.svc.Store.ReadRun(reviewRun)
	if err != nil {
		t.Fatal(err)
	}
	rec.Builder = "c"
	if err := w.svc.Store.WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
		x.LastReview = "999"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := w.review(id)
	if err != nil || !strings.Contains(stderr, "names no review of this pull request: another pull request of the ticket left it, and the daemon's poll passes over this ticket for what is said above") ||
		strings.Contains(stderr, "clears it at its next ask") || strings.Contains(stderr, "asks nothing of this one") {
		t.Errorf("%v\n%s", err, stderr)
	}
}

// Of a ticket the poll passes over at a status the poll asks nothing of, done
// here, the mark's warning says the poll clears the mark, once what it passes
// the ticket over for is settled, only for a ticket in review or with changes
// requested, as it asks of one.
func TestTheMarksWarningSaysThePollClearsItOnlyInReview(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("its mark, its record another builder's, done", pullURL)
	rec, err := w.svc.Store.ReadRun(reviewRun)
	if err != nil {
		t.Fatal(err)
	}
	rec.Builder = "c"
	if err := w.svc.Store.WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
		x.Status, x.LastReview = ticket.StatusDone, "999"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := w.review(id)
	if err != nil || !strings.Contains(stderr, "the daemon's poll passes over this ticket for what is said above, and clears the mark once that is settled only for a ticket in review or with changes requested") ||
		strings.Contains(stderr, "clears it at its next ask") {
		t.Errorf("%v\n%s", err, stderr)
	}
}

// `saasy review <ticket>` reads the ticket's latest run from the records and
// its pull request from the host with the run's identity, Identity first, and
// shows the URL, the state, the identity, each review, and the diff, every
// text of the host's through the filter; --json carries the facts without the
// diff and --diff-only the diff alone. --request-changes posts as the person
// through gh, with GH_TOKEN out of its environment, the body in the file and
// not on its line, and nothing asked of the host.
func TestReviewShowsAndRequestsAsThePerson(t *testing.T) {
	t.Run("the facts in order, the host's text filtered", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("show me", pullURL)
		stdout, stderr, err := w.review(id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		inOrder(t, stdout, pullURL+"\n",
			"merged as "+mergeSHA+" by mayor at 2026-10-12T10:00:00Z\n",
			"saasy-runner, the run's identity (token mode, the weaker mode)\n",
			"1001  mayor      write        changes_requested  2026-10-12T09:00:00Z  "+shownLine+"\n",
			"1002  passer-by  unconfirmed  commented          2026-10-12T09:30:00Z  looks fine to me\n",
			"\n"+shownDiff)
		if !strings.HasSuffix(stdout, shownDiff) {
			t.Errorf("the output does not end with the diff, uncut:\n%s", stdout)
		}
		if strings.ContainsAny(stdout, "\x1b\x07\r\u009b") || strings.Contains(stdout, "second line") {
			t.Errorf("the host's text reached the terminal raw, or beyond a review's first line:\n%q", stdout)
		}
		if first, _, _ := strings.Cut(stderr, "\n"); !strings.Contains(first, "as saasy-runner, the run's identity on github.com") {
			t.Errorf("the first line does not say who it reads as: %q", stderr)
		}
		want := []string{"/user", pulls7, pulls7 + "/reviews?per_page=100", "/repos/o/api/collaborators/mayor/permission",
			"/repos/o/api/collaborators/passer-by/permission", pulls7 + "/comments?per_page=100", "diff"}
		if got := w.asked(); !slices.Equal(got, want) {
			t.Errorf("the host was asked %q, want %q: Identity first", got, want)
		}
		for _, a := range w.host.Asked() {
			if a.Header.Get("Authorization") != "Bearer "+ghToken {
				t.Errorf("%s was asked with %q, not the run's GH_TOKEN", a.Path, a.Header.Get("Authorization"))
			}
		}
		if !slices.Equal(w.tokens, []string{ghToken}) {
			t.Errorf("the adapters were made with %q", w.tokens)
		}
	})

	t.Run("an open and a closed state", func(t *testing.T) {
		for _, c := range []struct{ state, want string }{
			{`"open"`, "  state     open, its head at " + headSHA + "\n"},
			{`"closed"`, "  state     closed without merging by mayor\n"},
		} {
			w := newReviewWorld(t)
			id := w.inReview("its state", pullURL)
			w.answers[pulls7] = fmt.Sprintf(`{"number":7,"state":%s,"merged":false,"head":{"sha":%q,"ref":%q},"base":{"repo":{"id":1001}}}`, c.state, headSHA, openedHead)
			w.answers["/repos/o/api/issues/7"] = `{"closed_by":{"login":"mayor"}}`
			if stdout, stderr, err := w.review(id); err != nil || !strings.Contains(stdout, c.want) {
				t.Errorf("a pull request %s: want %q, got %v\n%s%s", c.state, c.want, err, stdout, stderr)
			}
		}
	})

	t.Run("format characters and a raw byte are filtered", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("format characters", pullURL)
		// A right-to-left override, a zero-width space, and a raw 0x9B byte,
		// which is no UTF-8 and is read as U+FFFD.
		rlo, zwsp := string(rune(0x202e)), string(rune(0x200b))
		w.answers[pulls7+"/reviews?per_page=100"] = `[{"id":1003,"user":{"login":"mayor"},"body":"Rename` + rlo + ` the` + zwsp + ` stage ` + "\x9b" + `31m now","state":"COMMENTED","submitted_at":"2026-10-12T09:00:00Z","commit_id":"` + headSHA + `"}]`
		stdout, stderr, err := w.review(id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if !strings.Contains(stdout, "  2026-10-12T09:00:00Z  Rename  the  stage "+string(utf8.RuneError)+"31m now\n") || strings.ContainsAny(stdout, rlo+zwsp) || strings.Contains(stdout, "\x9b") {
			t.Errorf("the review's line is not filtered:\n%q", stdout)
		}
	})

	t.Run("a cut diff is said", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("a long diff", pullURL)
		w.diff = bytes.Repeat([]byte("+x\n"), codehost.MaxAnswer)[:codehost.MaxAnswer+1]
		stdout, stderr, err := w.review(id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n"); !strings.HasPrefix(lines[len(lines)-1], "[the diff was cut at 1048576 bytes") {
			t.Errorf("the last line does not say the diff was cut: %q", lines[len(lines)-1])
		}
		stdout, stderr, err = w.review("--diff-only", id)
		if err != nil || len(stdout) != codehost.MaxAnswer+1 || !strings.Contains(stderr, "the diff was cut") {
			t.Errorf("--diff-only of a cut diff: %d bytes out, %v\n%s", len(stdout), err, stderr)
		}
	})

	t.Run("too many reviews are said", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("a crowded pull request", pullURL)
		// A page one byte past the client's bound: the list holds more than
		// one read takes.
		w.answers[pulls7+"/reviews?per_page=100"] = strings.Repeat(" ", codehost.MaxAnswer+1)
		stdout, stderr, err := w.review(id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		inOrder(t, stdout, "reviews   0 (a review is listed once it is a minute old by the host's clock)\n", "the host holds more reviews or inline comments than one read takes", "\n\n"+shownDiff)
		if stdout, _, err = w.review("--json", id); err != nil || !strings.Contains(stdout, `"too_many": true`) {
			t.Errorf("--json does not say too many: %v\n%s", err, stdout)
		}
	})

	t.Run("--json carries the facts without the diff", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("as JSON", pullURL)
		stdout, stderr, err := w.review("--json", id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		var got shown
		var keys map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || json.Unmarshal([]byte(stdout), &keys) != nil {
			t.Fatalf("not one JSON object: %v\n%s", err, stdout)
		}
		if got.Ticket != id || got.Run != reviewRun || got.URL != pullURL || got.PullRequest.State != codehost.PullMerged || got.PullRequest.MergedBy != "mayor" ||
			got.ReadAs.Login != "saasy-runner" || got.TooMany || len(got.Reviews) != 2 {
			t.Fatalf("the facts: %+v", got)
		}
		if r := got.Reviews[0]; r.ID != "1001" || r.Author != "mayor" || !r.Standing || r.Permission != "write" || r.Verdict != codehost.VerdictChangesRequested || r.FirstLine != shownLine {
			t.Errorf("the first review: %+v", r)
		}
		if _, ok := keys["diff"]; ok || slices.Contains(w.asked(), "diff") || strings.Contains(stdout, "owned") {
			t.Errorf("--json read or carried the diff: %q\n%s", w.asked(), stdout)
		}
	})

	t.Run("--diff-only prints the diff alone", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("the diff", pullURL)
		stdout, stderr, err := w.review("--diff-only", id)
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if stdout != shownDiff {
			t.Errorf("--diff-only printed %q, want %q", stdout, shownDiff)
		}
		if got := w.asked(); !slices.Equal(got, []string{"/user", "diff"}) {
			t.Errorf("--diff-only asked %q", got)
		}
	})

	t.Run("--request-changes posts through gh as the person", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("send it back", pullURL)
		body := "Please split the parser before the merge.\nAnd name the stage it fails at.\n"
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "changes.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		file, err := filepath.Abs("changes.md")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("SAASY_REVIEW_PERSON", "the person's own")
		stdout, stderr, err := w.review(id, "--request-changes", "changes.md")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		raw, err := os.ReadFile(filepath.Join(w.bin, "args"))
		if err != nil {
			t.Fatalf("gh was not run: %v", err)
		}
		args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if want := []string{"pr", "review", "7", "--repo", "github.com/o/api", "--request-changes", "--body-file", file}; !slices.Equal(args, want) {
			t.Errorf("gh was run with %q, want %q", args, want)
		}
		for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
			if strings.Contains(string(raw), line) {
				t.Errorf("the body is on gh's line: %q", args)
			}
		}
		if posted, err := os.ReadFile(args[len(args)-1]); err != nil || string(posted) != body {
			t.Errorf("the file gh was given holds %q (%v)", posted, err)
		}
		env, err := os.ReadFile(filepath.Join(w.bin, "env"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(env), "\n")
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, run.EnvGitHubToken+"=") }) || strings.Contains(string(env), ghToken) {
			t.Errorf("gh was given the run's GH_TOKEN:\n%s", env)
		}
		if !slices.Contains(lines, "SAASY_REVIEW_PERSON=the person's own") {
			t.Errorf("gh was not given the person's environment:\n%s", env)
		}
		if !strings.HasPrefix(stdout, "requested changes on "+pullURL+", as your own gh login\n") || !strings.Contains(stdout, "within five minutes") {
			t.Errorf("the post is not reported:\n%s", stdout)
		}
		if !strings.Contains(stderr, "token mode") || !strings.Contains(stderr, "never acts on it") {
			t.Errorf("token mode is not warned of before the post:\n%s", stderr)
		}
		if len(w.host.Asked()) != 0 || len(w.tokens) != 0 {
			t.Errorf("the post asked the host as the run: %q", w.asked())
		}

		// In app mode the run is the App, and nothing is warned of.
		w.hosts = map[string]config.Host{config.GitHubCom: {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liclient"}}
		if _, stderr, err := w.review(id, "--request-changes", "changes.md", "--json"); err != nil || strings.Contains(stderr, "warning") {
			t.Errorf("a post in app mode: %v\n%s", err, stderr)
		}
	})

	t.Run("gh's failure is reported with its status and its last line", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("refused", pullURL)
		file := filepath.Join(t.TempDir(), "changes.md")
		if err := os.WriteFile(file, []byte("Please split the parser.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SAASY_REVIEW_GH_FAILS", "1")
		_, _, err := w.review(id, "--request-changes", file)
		if err == nil || !strings.Contains(err.Error(), "exited 3") || !strings.Contains(err.Error(), "failed to create review: HTTP 422") {
			t.Errorf("want gh's failure reported, got %v", err)
		}
	})

	for name, c := range map[string]struct {
		set  func(w *reviewWorld) (args []string)
		want string
	}{
		"an empty body": {func(w *reviewWorld) []string {
			file := filepath.Join(w.t.TempDir(), "changes.md")
			if err := os.WriteFile(file, []byte(" \n\t\n"), 0o644); err != nil {
				w.t.Fatal(err)
			}
			return []string{w.inReview("empty", pullURL), "--request-changes", file}
		}, "holds no text"},
		"no gh on the PATH": {func(w *reviewWorld) []string {
			file := filepath.Join(w.t.TempDir(), "changes.md")
			if err := os.WriteFile(file, []byte("Please split the parser.\n"), 0o644); err != nil {
				w.t.Fatal(err)
			}
			w.t.Setenv("PATH", w.t.TempDir())
			return []string{w.inReview("no gh", pullURL), "--request-changes", file}
		}, "gh is not on the PATH"},
		"a note": {func(w *reviewWorld) []string {
			tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "b", Title: "a note"})
			if err != nil {
				w.t.Fatal(err)
			}
			return []string{tk.ID}
		}, "is a note: only a task is run"},
		"a task with no run": {func(w *reviewWorld) []string { return []string{w.task("not run")} }, "has no run in the records"},
		"a run that names no pull request": {func(w *reviewWorld) []string {
			id := w.task("run, no pull request")
			if err := w.svc.WriteRun(w.t.Context(), &ticket.RunRecord{RunID: otherRun, Ticket: id, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "", ""), Attempt: ticket.AttemptFirst, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{Builder: "b"}}); err != nil {
				w.t.Fatal(err)
			}
			return []string{id}
		}, "names no pull request"},
		"a host the table does not name": {func(w *reviewWorld) []string {
			w.hosts = map[string]config.Host{"gitlab.com": {Kind: config.HostGitLab, Identity: config.IdentityToken}}
			return []string{w.inReview("unnamed host", pullURL)}
		}, "the pull request of run " + reviewRun + " is on github.com, which the hosts table of this machine's config does not name"},
		"a gitlab host": {func(w *reviewWorld) []string {
			w.hosts = map[string]config.Host{"gitlab.com": {Kind: config.HostGitLab, Identity: config.IdentityToken}}
			w.remote = "git@gitlab.com:o/api.git"
			return []string{w.inReview("on gitlab", "https://gitlab.com/o/api/pull/7")}
		}, "a gitlab host by this machine's config: saasy review reads and posts on GitHub alone until the GitLab adapter and its glab form are built"},
		"a github host other than github.com": {func(w *reviewWorld) []string {
			w.hosts = map[string]config.Host{"ghe.example.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}}
			w.remote = "git@ghe.example.com:o/api.git"
			return []string{w.inReview("on an Enterprise Server", "https://ghe.example.com/o/api/pull/7")}
		}, "the pull request of run " + reviewRun + " is on ghe.example.com: saasy review reads and posts on github.com alone, and a GitHub Enterprise Server is not built yet"},
		"a newer record naming another repository": {func(w *reviewWorld) []string {
			id := w.inReview("another repository", pullURL)
			w.record(&ticket.RunRecord{RunID: otherRun, Ticket: id, StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{VerifiedCommit: headSHA, PRURL: "https://github.com/x/other/pull/9"}})
			return []string{id}
		}, "the pull request of run " + otherRun + " is not on builder b's repository, which the charter names, and is neither read nor posted on: the host is asked of no other repository on a record's say-so, as the daemon's poll asks it of none (the record names a pull request of github.com/x/other, and builder b's remote is github.com/o/api)"},
		"a request for changes on a newer record naming another repository": {func(w *reviewWorld) []string {
			id := w.inReview("another repository", pullURL)
			w.record(&ticket.RunRecord{RunID: otherRun, Ticket: id, StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{VerifiedCommit: headSHA, PRURL: "https://github.com/x/other/pull/9"}})
			return []string{id, "--request-changes", w.changes("Please split the parser.\n")}
		}, "the pull request of run " + otherRun + " is not on builder b's repository"},
		// The charter is this machine's clone's, and the refusal says at
		// which commit.
		"a record naming another repository, held to the charter's commit": {func(w *reviewWorld) []string {
			id := w.inReview("another repository", pullURL)
			w.record(&ticket.RunRecord{RunID: otherRun, Ticket: id, StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{VerifiedCommit: headSHA, PRURL: "https://github.com/x/other/pull/9"}})
			return []string{id}
		}, "builder b's remote is github.com/o/api). The charter is this machine's clone of it at commit c0ffeecccc, read without a fetch, where the poll reads origin's: `saasy charter sync` brings the clone level"},
		"a builder the charter does not register": {func(w *reviewWorld) []string {
			w.remote = ""
			return []string{w.inReview("unregistered", pullURL)}
		}, "the pull request of run " + reviewRun + " is not read: ticket "},
		"--request-changes with --diff-only": {func(w *reviewWorld) []string {
			return []string{w.inReview("both", pullURL), "--request-changes", w.changes("Please split the parser.\n"), "--diff-only"}
		}, "give it without --diff-only"},
		"a body over 64 KiB": {func(w *reviewWorld) []string {
			return []string{w.inReview("too long", pullURL), "--request-changes", w.changes(strings.Repeat("x", 64<<10+1))}
		}, "a plain file of at most 64 KiB, and it is 65537 bytes, over the 65536 allowed"},
		"a body that is a link": {func(w *reviewWorld) []string {
			link := filepath.Join(w.t.TempDir(), "changes.md")
			if err := os.Symlink(w.changes("Please split the parser.\n"), link); err != nil {
				w.t.Fatal(err)
			}
			return []string{w.inReview("a link", pullURL), "--request-changes", link}
		}, "a link is refused"},
		"a body that is a directory": {func(w *reviewWorld) []string {
			return []string{w.inReview("a directory", pullURL), "--request-changes", w.t.TempDir()}
		}, "it is not a regular file"},
		"the host's secret not set": {func(w *reviewWorld) []string {
			w.env = map[string]string{}
			return []string{w.inReview("no secret", pullURL)}
		}, "GH_TOKEN is not set: host github.com is a github host in token mode by this machine's config"},
		"--json with --diff-only": {func(w *reviewWorld) []string {
			return []string{w.inReview("both", pullURL), "--json", "--diff-only"}
		}, "give one of them"},
		"the Architect's session": {func(w *reviewWorld) []string {
			w.t.Setenv(config.EnvSession, config.SessionArchitect)
			return []string{w.inReview("from a session", pullURL)}
		}, "run it from a terminal"},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			w := newReviewWorld(t)
			args := c.set(w)
			stdout, _, err := w.review(args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want it refused with %q, got %v\n%s", c.want, err, stdout)
			}
			if _, err := os.Stat(filepath.Join(w.bin, "args")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("gh was run: %v", err)
			}
			if len(w.host.Asked()) != 0 {
				t.Errorf("the host was asked %q", w.asked())
			}
		})
	}
}

// saasy review is refused wherever the session's marker is set to the
// Architect's value or another that is not empty, naming a terminal, a show
// and a request for changes alike, before the host is asked or gh run; with
// the marker empty the show goes on. Its help says so.
func TestReviewIsRefusedUnderAnySessionsMarker(t *testing.T) {
	for _, value := range []string{config.SessionArchitect, "builder"} {
		w := newReviewWorld(t)
		id := w.inReview("from a session", pullURL)
		t.Setenv(config.EnvSession, value)
		for _, args := range [][]string{{id}, {id, "--request-changes", w.changes("Please split the parser.\n")}} {
			_, _, err := w.review(args...)
			for _, want := range []string{config.EnvSession + " is set", "run it from a terminal"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s=%s, %q: %v; want it refused saying %q", config.EnvSession, value, args, err, want)
				}
			}
		}
		if _, err := os.Stat(filepath.Join(w.bin, "args")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s=%s: gh was run: %v", config.EnvSession, value, err)
		}
		if len(w.host.Asked()) != 0 {
			t.Errorf("%s=%s: the host was asked %q", config.EnvSession, value, w.asked())
		}
	}
	w := newReviewWorld(t)
	id := w.inReview("from a terminal", pullURL)
	t.Setenv(config.EnvSession, "")
	if stdout, _, err := w.review(id); err != nil || !strings.Contains(stdout, pullURL) {
		t.Errorf("a show with the marker empty: %v\n%s", err, stdout)
	}

	if help := strings.Join(strings.Fields(newCmd(&cli.Output{}, world{}).Long), " "); !strings.Contains(help, "refused wherever "+config.EnvSession+" is set to any value but the empty one") {
		t.Errorf("the help does not say the marker refuses it:\n%s", help)
	}
}

// gh is started with the person's environment as SecretsFromEnv leaves it,
// less every variable of gh's own that names an account, a host, or a
// repository, and with GH_CONFIG_DIR and XDG_CONFIG_HOME, which say where the
// stored login is; its --repo carries the host from the record's URL, so that
// GH_HOST picks nothing. The target is said on standard error, and what was
// asked of gh on standard output, gh itself saying nothing.
func TestGhPostsAsTheStoredLoginToTheHostOnItsLine(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("as the stored login", pullURL)
	file := w.changes("Please split the parser.\n")
	// GH_TOKEN is set too, as the run's own (w.env).
	for _, name := range []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_REPO"} {
		t.Setenv(name, "ghe.example.com")
	}
	t.Setenv("GH_CONFIG_DIR", "/home/person/.config/gh")
	t.Setenv("XDG_CONFIG_HOME", "/home/person/.config")
	stdout, stderr, err := w.review(id, "--request-changes", file)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	args, env := w.ghRan()
	if i := slices.Index(args, "--repo"); i < 0 || i+1 >= len(args) || args[i+1] != "github.com/o/api" {
		t.Errorf("gh's --repo is not the record's host, owner, and name: %q", args)
	}
	// Said by name alone: the environment is the person's.
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_REPO"} {
		if slices.ContainsFunc(env, func(l string) bool { return strings.HasPrefix(l, name+"=") }) {
			t.Errorf("gh was started with %s", name)
		}
	}
	for _, kept := range []string{"GH_CONFIG_DIR=/home/person/.config/gh", "XDG_CONFIG_HOME=/home/person/.config"} {
		if !slices.Contains(env, kept) {
			t.Errorf("gh was started without %s", kept)
		}
	}
	if !strings.Contains(stderr, "requesting changes on "+pullURL+" as your own gh login, never as the run: gh pr review 7 --repo github.com/o/api") {
		t.Errorf("the target is not said on standard error:\n%s", stderr)
	}
	if !strings.HasPrefix(stdout, "requested changes on "+pullURL+", as your own gh login\n") {
		t.Errorf("what was asked of gh is not said:\n%s", stdout)
	}
	for _, clause := range []string{"if the ticket is then at in_review", "among the builder's reviewers in the charter when it names any", "is not the run's own", "once the review is a minute old by the host's clock"} {
		if !strings.Contains(stdout, clause) {
			t.Errorf("the line after the post does not say %q:\n%s", clause, stdout)
		}
	}
}

// teamKey is an anthropic account's key, made of two parts so that this file
// holds no token as written.
const teamKey = "sk-ant-" + "api03-not-a-real-key-0123456789"

// `saasy review` takes the secrets the config's accounts name, and their
// _FILE variables, out of its own environment before anything starts, as
// serve and run do, so gh inherits none of them.
func TestReviewLeavesNoAccountsSecretToGh(t *testing.T) {
	w := newReviewWorld(t)
	w.accounts = config.Accounts{config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}}}
	id := w.inReview("an account's secret", pullURL)
	file := w.changes("Please split the parser.\n")
	t.Setenv("TEAM_CLAUDE_KEY", teamKey)
	t.Setenv("TEAM_CLAUDE_KEY_FILE", "/home/person/team-key")
	if _, stderr, err := w.review(id, "--request-changes", file); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	_, env := w.ghRan()
	for _, name := range []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE"} {
		if slices.ContainsFunc(env, func(l string) bool { return strings.HasPrefix(l, name+"=") }) {
			t.Errorf("gh was started with %s", name)
		}
	}
}

// With a config naming an anthropic account's secret and an openai api_key
// account's, each by a name outside run.EnvNames, gh is started with neither
// variable nor its _FILE variable, and the openai one is never read: a value
// that is no token and a _FILE that is no path, both set, each refused if it
// were. run's, daemon's, and architect's halves are their tests of this name.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	w := newReviewWorld(t)
	w.accounts = config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	id := w.inReview("every account's secret", pullURL)
	file := w.changes("Please split the parser.\n")
	names := []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE"}
	t.Setenv("TEAM_CLAUDE_KEY", teamKey)
	t.Setenv("TEAM_CLAUDE_KEY_FILE", "/home/person/team-key")
	t.Setenv("TEAM_OPENAI_KEY", "x")
	t.Setenv("TEAM_OPENAI_KEY_FILE", "not a path")
	if _, stderr, err := w.review(id, "--request-changes", file); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	_, env := w.ghRan()
	for _, name := range names {
		if slices.ContainsFunc(env, func(l string) bool { return strings.HasPrefix(l, name+"=") }) {
			t.Errorf("gh was started with %s", name)
		}
		if _, set := os.LookupEnv(name); set {
			t.Errorf("saasy's own environment still holds %s", name)
		}
	}
}

// `saasy review` takes a ticket's pull request by the rule the daemon's poll
// takes it by (ticket.LatestPull), before any read and before gh. A ticket
// whose comments name another run than its newest record, whose record is of a
// Builder that is neither the ticket's nor another the charter registers on
// its repository, or that is in conflict, is shown as its newest record names
// it, with the poll's own reason on standard error, --json included, and a
// request for changes on it is refused with that reason, gh not run. (A newer
// record naming another repository is refused whole: the refusals of
// TestReviewShowsAndRequestsAsThePerson.)
func TestReviewHoldsThePullRequestAsThePollDoes(t *testing.T) {
	recordedFor := func(builder string) func(w *reviewWorld, id string) {
		return func(w *reviewWorld, _ string) {
			w.others = map[string]string{"web": w.remote, "ops": "git@github.com:o/ops.git"}
			rec, err := w.svc.Store.ReadRun(reviewRun)
			if err != nil {
				w.t.Fatal(err)
			}
			rec.Builder = builder
			if err := w.svc.Store.WriteRun(rec); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name string
		set  func(w *reviewWorld, id string)
		why  string
	}{
		{"comments naming another run than the newest record", func(w *reviewWorld, id string) {
			w.record(&ticket.RunRecord{RunID: otherRun, Ticket: id, StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{VerifiedCommit: headSHA, PRURL: pullURL}})
		}, "its comments name run " + reviewRun + " as its latest, and its newest record in the run files is run " + otherRun + "; it is left alone until"},
		{"a record of a Builder not registered", recordedFor("c"),
			"its latest run " + reviewRun + " is recorded for another builder than the ticket's, b; " + ticket.RegisterAgain("c") + "; else it is left alone until"},
		{"a record of a Builder of another repository", recordedFor("ops"),
			"its latest run " + reviewRun + " is recorded for another builder than the ticket's, b; " + ticket.RegisterAgain("ops") + "; else it is left alone until"},
		// The poll passes over a ticket in conflict (watched).
		{"a ticket in conflict", func(w *reviewWorld, id string) {
			raw, err := os.ReadFile(w.svc.Store.TicketPath(id))
			if err != nil {
				w.t.Fatal(err)
			}
			if err := w.svc.Store.KeepConflict(id, raw); err != nil {
				w.t.Fatal(err)
			}
		}, "it is in conflict, edited on two machines, and is passed over until `saasy ticket resolve "},
		// A conflict the Architect's session's own pull made is said as that,
		// and not as two machines'.
		{"a ticket in conflict the session's pull made", func(w *reviewWorld, id string) {
			raw, err := os.ReadFile(w.svc.Store.TicketPath(id))
			if err != nil {
				w.t.Fatal(err)
			}
			if err := w.svc.Store.KeepConflict(id, raw); err != nil {
				w.t.Fatal(err)
			}
			w.architect = true
		}, "it is in conflict, this session and the records both changed it, and is passed over until `saasy ticket resolve "},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newReviewWorld(t)
			id := w.inReview(c.name, pullURL)
			c.set(w, id)
			stdout, stderr, err := w.review(id)
			if err != nil || !strings.HasPrefix(stdout, pullURL+"\n") || !strings.HasSuffix(stdout, shownDiff) {
				t.Fatalf("the pull request is not shown: %v\n%s%s", err, stdout, stderr)
			}
			if !strings.Contains(stderr, "its latest run is not one the daemon's poll acts on") || !strings.Contains(stderr, c.why) {
				t.Errorf("the poll's reason is not said on standard error:\n%s", stderr)
			}
			if _, stderr, err := w.review("--json", id); err != nil || !strings.Contains(stderr, c.why) {
				t.Errorf("--json: the poll's reason is not said on standard error: %v\n%s", err, stderr)
			}
			asked := len(w.host.Asked())
			_, _, err = w.review(id, "--request-changes", w.changes("Please split the parser.\n"))
			if err == nil || !strings.Contains(err.Error(), "--request-changes is refused on ticket "+id) || !strings.Contains(err.Error(), c.why) {
				t.Errorf("want the post refused with the poll's reason, got %v", err)
			}
			if _, err := os.Stat(filepath.Join(w.bin, "args")); !errors.Is(err, os.ErrNotExist) || len(w.host.Asked()) != asked {
				t.Errorf("the refused post ran gh (%v) or asked the host %q", err, w.asked()[asked:])
			}
		})
	}
}

// `saasy review` holds the head the host answers for the ticket's pull
// request as the daemon's poll holds it, by the one rule
// (ticket.LatestPull.OtherBranch). A head on another ticket's branch is said
// with the poll's reason on standard error, after the identity it reads as,
// in the full view and --json alike, and the pull request is shown as its
// newest record names it; the mark's warning then says the poll passes the
// ticket over. --json carries the head branch in pull_request, through the
// one-line filter. A head on the record's branch is said of nothing.
func TestReviewHoldsTheHeadBranchAsThePollDoes(t *testing.T) {
	t.Run("a head on another ticket's branch", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("its head elsewhere", pullURL)
		branch := w.head
		w.head = "agent/b/" + w.task("another ticket") + "-another-ticket"
		if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
			x.LastReview = "999"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		why := "the host answers the pull request's head as branch " + w.head + ", and the latest record's branch is " + branch + ": the head is no branch of ticket " + id + " under its builder b"
		stdout, stderr, err := w.review(id)
		if err != nil || !strings.HasPrefix(stdout, pullURL+"\n") || !strings.HasSuffix(stdout, shownDiff) {
			t.Fatalf("the pull request is not shown: %v\n%s%s", err, stdout, stderr)
		}
		inOrder(t, stderr, "as saasy-runner, the run's identity on github.com\n", "ticket "+id+": "+notActedOn+", and its pull request is shown as its newest record names it: "+why,
			"names no review of this pull request: another pull request of the ticket left it, and the daemon's poll passes over this ticket for what is said above")
		stdout, stderr, err = w.review("--json", id)
		var got shown
		if err != nil || json.Unmarshal([]byte(stdout), &got) != nil || got.PullRequest.HeadBranch != w.head || !strings.Contains(stdout, `"head_branch": "`+w.head+`"`) {
			t.Errorf("--json: %+v, %v\n%s", got.PullRequest, err, stdout)
		}
		if !strings.Contains(stderr, why) {
			t.Errorf("--json: the poll's reason is not said on standard error:\n%s", stderr)
		}
	})

	t.Run("a head on the record's branch", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("its head its own", pullURL)
		stdout, stderr, err := w.review("--json", id)
		var got shown
		if err != nil || json.Unmarshal([]byte(stdout), &got) != nil || got.PullRequest.HeadBranch != w.head || strings.Contains(stderr, notActedOn) {
			t.Errorf("%+v, %v\n%s%s", got.PullRequest, err, stdout, stderr)
		}
	})

	t.Run("a head with an escape and an override", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("its head odd", pullURL)
		rlo := string(rune(0x202e))
		branch := w.head
		w.head = branch + "-\x1b[2J" + rlo
		stdout, stderr, err := w.review("--json", id)
		var got shown
		if err != nil || json.Unmarshal([]byte(stdout), &got) != nil || got.PullRequest.HeadBranch != branch+"- [2J " {
			t.Fatalf("%+v, %v\n%s%s", got.PullRequest, err, stdout, stderr)
		}
		if !strings.Contains(stderr, "as branch "+branch+"-[2J ,") {
			t.Errorf("the head is not said, filtered, in the poll's reason:\n%s", stderr)
		}
		for _, unsaid := range []string{"\x1b", rlo, `\u001b`, strings.Trim(strconv.QuoteToASCII(rlo), `"`)} {
			if strings.Contains(stdout+stderr, unsaid) {
				t.Errorf("%q reached the terminal:\n%s%s", unsaid, stdout, stderr)
			}
		}
	})
}

// `saasy review` holds the repository the host answers the head's branch in,
// head.repo.id, to the pull request's own, base.repo.id, as the daemon's poll
// holds it. A fork's head on a branch of the ticket's own name is said with
// the poll's reason on standard error, in the full view and --json alike, the
// fork named through the filter, and --json carries it in
// pull_request.head_repo through the one-line filter; the mark's warning then
// says the poll passes the ticket over. The pull request's own repository, in
// another case or renamed since, and a head whose repository the host gives as
// null are said of nothing.
func TestReviewHoldsTheHeadsRepositoryAsThePollDoes(t *testing.T) {
	// withRepo is pull request 7's answer with its head's repository as repo,
	// raw JSON.
	withRepo := func(w *reviewWorld, repo string) {
		w.answers[pulls7] = strings.Replace(w.answers[pulls7], `"ref":`, `"repo":`+repo+`,"ref":`, 1)
	}
	t.Run("a fork's head on the ticket's own branch", func(t *testing.T) {
		w := newReviewWorld(t)
		id := w.inReview("its head in a fork", pullURL)
		withRepo(w, `{"id":2002,"full_name":"some\u001b[2Jone/api"}`)
		if _, err := w.svc.Update(t.Context(), id, "mark", func(x *ticket.Ticket) error {
			x.LastReview = "999"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		why := "the host answers the pull request's head as branch " + w.head + " of repository some[2Jone/api, another repository than the pull request's own: the head is a branch of the ticket's name in a fork"
		stdout, stderr, err := w.review(id)
		if err != nil || !strings.HasPrefix(stdout, pullURL+"\n") || !strings.HasSuffix(stdout, shownDiff) {
			t.Fatalf("the pull request is not shown: %v\n%s%s", err, stdout, stderr)
		}
		inOrder(t, stderr, "as saasy-runner, the run's identity on github.com\n", "ticket "+id+": "+notActedOn+", and its pull request is shown as its newest record names it: "+why,
			"names no review of this pull request: another pull request of the ticket left it, and the daemon's poll passes over this ticket for what is said above")
		stdout, stderr, err = w.review("--json", id)
		if err != nil || !strings.Contains(stdout, `"head_repo": "some [2Jone/api"`) || !strings.Contains(stderr, why) {
			t.Errorf("--json: %v\n%s%s", err, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "\x1b") || strings.Contains(stdout, `\u001b`) {
			t.Errorf("the head's repository reached the terminal raw:\n%q\n%q", stdout, stderr)
		}
	})
	for name, repo := range map[string]string{"its own repository, in another case": `{"id":1001,"full_name":"O/API"}`,
		"its own repository, renamed since": `{"id":1001,"full_name":"elsewhere/api-renamed"}`, "a head whose repository is deleted": `null`} {
		t.Run(name, func(t *testing.T) {
			w := newReviewWorld(t)
			id := w.inReview("its head at home", pullURL)
			withRepo(w, repo)
			stdout, stderr, err := w.review("--json", id)
			if err != nil || strings.Contains(stderr, notActedOn) || !strings.Contains(stdout, `"head_branch": "`+w.head+`"`) {
				t.Errorf("%v\n%s%s", err, stdout, stderr)
			}
		})
	}
}

// GitHub answers 406 to a diff past the size it renders. The full view prints
// the facts read, one line in the diff's place naming the status and the pull
// request's page, and exits non-zero after printing; --diff-only fails, as it
// did.
func TestADiffTheHostWillNotRenderIsALine(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("too long to render", pullURL)
	w.diffStatus = http.StatusNotAcceptable
	stdout, stderr, err := w.review(id)
	if err == nil || !strings.Contains(err.Error(), "406") {
		t.Errorf("want the command to fail after printing, got %v\n%s", err, stderr)
	}
	inOrder(t, stdout, pullURL+"\n", "merged as "+mergeSHA, "1001  mayor", "1002  passer-by",
		"\n[the diff is not shown: reading the diff of pull request 7 of o/api: GitHub answered 406; it is on the pull request's page, "+pullURL+"]\n")
	if strings.Count(stdout, "\n[") != 1 || !strings.HasSuffix(stdout, pullURL+"]\n") {
		t.Errorf("the diff's place does not hold one line, last:\n%s", stdout)
	}
	if _, _, err := w.review("--diff-only", id); err == nil || !strings.Contains(err.Error(), "GitHub answered 406") {
		t.Errorf("--diff-only of a diff the host will not render: %v", err)
	}
}

// The error the command returns goes through the one-line filter after the
// redaction, and a record's run_id is said through the take's filter
// (vcs.Printable, 80 runes) in every refusal that names it. Here the newest
// record, which names no pull request, is under a run_id, its file's name,
// with an escape, a right-to-left override, and a hundred more characters.
func TestAReviewsErrorsReachTheTerminalFiltered(t *testing.T) {
	w := newReviewWorld(t)
	id := w.task("an odd record")
	rlo := string(rune(0x202e))
	w.record(&ticket.RunRecord{RunID: "run\x1b[2J" + rlo + strings.Repeat("x", 100), Ticket: id, StartedAt: time.Now()})
	_, _, err := w.review(id)
	if err == nil || !strings.Contains(err.Error(), "names no pull request") {
		t.Fatalf("want the record refused, got %v", err)
	}
	if strings.ContainsAny(err.Error(), "\x1b"+rlo) || strings.Contains(err.Error(), strings.Repeat("x", 100)) || !strings.Contains(err.Error(), "run[2J "+strings.Repeat("x", 73)+"...,") {
		t.Errorf("the error is not filtered, or the run's ID not cut:\n%q", err)
	}
}

// The identity line on standard error is styled by standard error's own
// detection, as a warning is, and not by standard output's: here standard
// output is styled and standard error is no terminal, and the line holds no
// escape.
func TestTheIdentityLineIsStyledByStandardError(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("in colour", pullURL)
	w.color = true
	stdout, stderr, err := w.review(id)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "\x1b[") || strings.Contains(stderr, "\x1b") {
		t.Errorf("standard output styled %v; standard error:\n%q", strings.Contains(stdout, "\x1b["), stderr)
	}
}

// The help says what the command does: the host on gh's line, gh's own
// variables taken out and the two that say where the login is kept, the
// secrets read first for a post too, the conditions under which the poll acts
// on a review, and the minute; and that every failure of the diff takes its
// line, that the charter is this machine's clone's, read without a fetch,
// which saasy charter sync brings level, and that a ticket in conflict is
// left alone.
func TestTheReviewHelpSaysWhatIsTrue(t *testing.T) {
	long := strings.Join(strings.Fields(newCmd(&cli.Output{}, world{}).Long), " ")
	for _, said := range []string{
		"--repo <host>/<owner>/<name>",
		"with GH_TOKEN, GITHUB_TOKEN, GH_ENTERPRISE_TOKEN, GITHUB_ENTERPRISE_TOKEN, GH_HOST, and GH_REPO taken out of its environment",
		"GH_CONFIG_DIR and XDG_CONFIG_HOME stay",
		"a SAASY_GITHUB_APP_KEY_FILE that does not read refuses it too",
		"A review is listed once it is a minute old by the host's clock",
		"if the ticket is then at in_review",
		"among the builder's reviewers in the charter when it names any, and is not the run's own",
		"A record naming another repository is refused before the host is asked",
		"is one line in its place, after the facts, and the command exits non-zero",
		"whatever the failure (a 406, which GitHub answers past the size it renders, a 5xx, a throttle, a timeout)",
		"The charter is the one this machine's clone holds, read without a fetch, where the poll reads origin's: saasy charter sync brings the clone level",
		"the refusal naming the charter's commit",
		"or that is in conflict (saasy ticket resolve settles it)",
	} {
		if !strings.Contains(long, said) {
			t.Errorf("the help does not say %q:\n%s", said, long)
		}
	}
}

// The help says that the full view and --json hold the pull request's head,
// its branch and its repository, as the poll does, and that --request-changes
// reads no pull request state and is not checked against them, its URL said
// before gh runs; and where to see the head before a post: the full view and
// --json warn when it fails the hold, and --json carries its branch and
// repository.
func TestTheReviewHelpSaysThePostIsNotHeldToTheHead(t *testing.T) {
	long := strings.Join(strings.Fields(newCmd(&cli.Output{}, world{}).Long), " ")
	if strings.Contains(long, "show the pull request first to see them") {
		t.Errorf("the help sends a person to a show to see the head:\n%s", long)
	}
	for _, said := range []string{
		"The full view and --json hold the pull request's head, its branch and the repository the branch lives in, as the poll does",
		"or on a branch of another repository than the pull request's own, a fork's, is said with the poll's reason on standard error",
		"It reads no pull request state, so the post is not checked against the head branch or its repository as a show is",
		"the full view and --json warn when the pull request's head fails that hold, and --json carries the head's branch and repository",
		"read its URL, which is said on standard error before gh runs",
	} {
		if !strings.Contains(long, said) {
			t.Errorf("the help does not say %q:\n%s", said, long)
		}
	}
}

// diffFails is the real adapter but for Diff, which fails with err.
type diffFails struct {
	codehost.Host
	err error
}

func (d diffFails) Diff(context.Context, codehost.Repo, int) (codehost.PullDiff, error) {
	return codehost.PullDiff{}, d.err
}

// Every failure of Diff in the full view takes the line in the diff's place,
// here a 5xx whose error holds the run's GH_TOKEN and an escape, as an
// adapter's error may say what it was sent; the line is redacted by the
// secrets the show holds and then filtered, as the error the command returns
// is.
func TestTheLineInTheDiffsPlaceIsRedacted(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("a diff that fails", pullURL)
	w.wrap = func(h codehost.Host) codehost.Host {
		return diffFails{h, fmt.Errorf("reading the diff of pull request 7 of o/api: GitHub answered 502 to the token %s\x1b[2J", ghToken)}
	}
	stdout, stderr, err := w.review(id)
	if err == nil || !strings.Contains(err.Error(), "GitHub answered 502") {
		t.Errorf("want the command to fail after printing, got %v\n%s", err, stderr)
	}
	inOrder(t, stdout, pullURL+"\n", "1002  passer-by",
		"\n[the diff is not shown: reading the diff of pull request 7 of o/api: GitHub answered 502 to the token [the GitHub token (GH_TOKEN) removed] [2J; it is on the pull request's page, "+pullURL+"]\n")
	if strings.Contains(stdout+stderr, ghToken) || strings.Contains(stdout, "\x1b") || (err != nil && strings.Contains(err.Error(), ghToken)) {
		t.Errorf("the run's secret or the escape reached the terminal:\n%q\n%v", stdout, err)
	}
}

// --json's run field is the record's run_id through the take's filter
// (vcs.Printable, 80 runes), which drops controls alone, and then the
// one-line filter, since the JSON encoder escapes neither a bidirectional nor
// a zero-width character. Here the newest record, under its own name, holds a
// right-to-left override and a zero-width space in its run_id, and neither
// reaches the terminal.
func TestJSONsRunIDGoesThroughTheFilter(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("an odd run ID", pullURL)
	rlo, zwsp := string(rune(0x202e)), string(rune(0x200b))
	w.record(&ticket.RunRecord{RunID: "run" + rlo + "-" + zwsp + "odd", Ticket: id, StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{VerifiedCommit: headSHA, PRURL: pullURL}})
	stdout, stderr, err := w.review("--json", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	var got shown
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, stdout)
	}
	if got.Run != "run - odd" || strings.ContainsAny(stdout+stderr, rlo+zwsp) {
		t.Errorf("the run's ID is %q, or reached the terminal raw:\n%q\n%q", got.Run, stdout, stderr)
	}
}

// appKey is a GitHub App's private key, PEM, as the App's settings page
// gives one.
func appKey(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
}

// With the pull request's host in app mode, a show is refused before any read
// of the pull request, gh not run, and the refusal reaches the terminal
// through the filter: the App's key not set (CheckHost, no adapter made), and
// the key refused by the host, which answers the stand-in maker's app-mode
// adapter 401 with a message of its own holding an escape.
func TestAnAppModeRefusalStopsAShowBeforeAnyRead(t *testing.T) {
	for _, c := range []struct {
		name    string
		env     map[string]string
		want    string
		asked   []string
		adapter bool
	}{
		{"the App's key not set", map[string]string{}, "SAASY_GITHUB_APP_KEY is not set: host github.com is a github host in app mode by this machine's config", nil, false},
		{"the App's key refused by the host", map[string]string{run.EnvGitHubAppKey: appKey(t)}, "asking github.com who the run is there: GitHub did not take the JSON Web Token signed with the private key of", []string{"/app"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newReviewWorld(t)
			id := w.inReview("in app mode", pullURL)
			w.hosts = map[string]config.Host{config.GitHubCom: {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liclient"}}
			w.env = c.env
			w.answers["/app"] = `{"message":"A JSON web token could not be decoded \u001b]0;owned\u0007"}`
			w.status = map[string]int{"/app": http.StatusUnauthorized}
			_, _, err := w.review(id)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want the show refused with %q, got %v", c.want, err)
			}
			if strings.ContainsAny(err.Error(), "\x1b\x07") {
				t.Errorf("the refusal is not filtered: %q", err)
			}
			if got := w.asked(); !slices.Equal(got, c.asked) {
				t.Errorf("the host was asked %q, want %q: nothing of the pull request", got, c.asked)
			}
			if made := len(w.tokens) > 0; made != c.adapter {
				t.Errorf("an adapter was made: %v, want %v", made, c.adapter)
			}
			if _, err := os.Stat(filepath.Join(w.bin, "args")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("gh was run: %v", err)
			}
		})
	}
}

// A review whose first line is exactly 120 characters is shown whole, with
// nothing added.
func TestAReviewsFirstLineOfTheBoundIsShownWhole(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("a long first line", pullURL)
	line := strings.Repeat("Split it. ", 12)[:119] + "!"
	if n := utf8.RuneCountInString(line); n != 120 {
		t.Fatalf("the fixture's line is %d characters", n)
	}
	w.answers[pulls7+"/reviews?per_page=100"] = "[" + reviewJSON(1001, "mayor", "CHANGES_REQUESTED", "09:00", line+"\nThe second line.") + "]"
	stdout, stderr, err := w.review(id)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "  2026-10-12T09:00:00Z  "+line+"\n") || strings.Contains(stdout, "...") {
		t.Errorf("a first line of 120 characters is not shown whole:\n%s", stdout)
	}
}

// A request for changes from a file of exactly 65,536 bytes is posted.
func TestARequestForChangesOfTheBoundIsPosted(t *testing.T) {
	w := newReviewWorld(t)
	id := w.inReview("a long request", pullURL)
	body := strings.Repeat("Split the parser.\n", 3640) + "Split the parser"
	if len(body) != 65536 {
		t.Fatalf("the fixture's file is %d bytes", len(body))
	}
	file := w.changes(body)
	if _, stderr, err := w.review(id, "--request-changes", file); err != nil {
		t.Fatalf("a file of 65536 bytes: %v\n%s", err, stderr)
	}
	if args, _ := w.ghRan(); args[len(args)-1] != file {
		t.Errorf("gh was run with %q, want the file of 65536 bytes", args)
	}
}

// gh's post is bounded at 2 minutes: a stand-in gh that never ends, under the
// bound shortened, is stopped at it, and the error says it did not end within
// the bound.
func TestGhsPostIsStoppedAtItsBound(t *testing.T) {
	if ghBound != 2*time.Minute {
		t.Errorf("gh's post is bounded at %s, want 2m0s", ghBound)
	}
	was := ghBound
	ghBound = 300 * time.Millisecond
	t.Cleanup(func() { ghBound = was })
	w := newReviewWorld(t)
	if err := os.WriteFile(filepath.Join(w.bin, "gh"), []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := w.inReview("a gh that never ends", pullURL)
	started := time.Now()
	_, _, err := w.review(id, "--request-changes", w.changes("Please split the parser.\n"))
	if err == nil || !strings.Contains(err.Error(), "gh pr review did not end within 300ms and was stopped") {
		t.Errorf("a gh that never ends: %v, want it stopped at the bound", err)
	}
	if took := time.Since(started); took > 8*time.Second {
		t.Errorf("the post took %s, past its bound of %s", took, ghBound)
	}
}
