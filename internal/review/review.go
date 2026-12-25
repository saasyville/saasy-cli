package review

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// pull is the pull request of a ticket's latest run as the records name it,
// and the entry of the machine's hosts table for its host. run is the
// record's run ID as it is said, through the filter the take says a record's
// ID through (vcs.Printable, 80 runes) and then the one-line filter
// (run.Printable): the first drops controls alone, and --json prints it with
// an encoder that escapes neither a bidirectional nor a zero-width character.
type pull struct {
	ticket, run, url string
	repo             codehost.Repo
	number           int
	host             config.Host
	// unheld is why the daemon's poll leaves the ticket alone: the ticket in
	// conflict, which the poll passes over, and ticket.LatestPull's Unheld or
	// OtherBuilder; "" when it does not. The pull request is shown with it said on standard
	// error, and no request for changes is posted on it.
	unheld string
	// held is the rule unheld was found by, which holds the pull request's
	// head once the host has answered it (ticket.LatestPull.OtherHead).
	held ticket.LatestPull
	// rounds is the ticket's round (ticket.Ticket.Round), round 1 its opening
	// pull request, and waits whether that round waits for the Chief's
	// approval by its Builder's threshold (ticket.Ticket.WaitsForApproval).
	rounds int
	waits  bool
	// mark is the ticket's mark, the last review the daemon's poll read;
	// polled is true when the poll asks of the ticket at all: in review or
	// with changes requested, its latest record naming this pull request, and
	// nothing in unheld.
	mark   string
	polled bool
	// app reports whether a review is saasy's reviewer App's post of the
	// request the ticket's review_post names, by the charter's [reviewer]
	// (ticket.Ticket.AppsReview): its standing confirmed, as the poll judges
	// it.
	app func(codehost.Review) bool
}

// notActedOn is what is said of a ticket whose pull request the daemon's
// poll leaves alone, before the poll's own reason.
const notActedOn = "its latest run is not one the daemon's poll acts on"

// pullOf reads ticket ref and its newest record from the project's records,
// as `saasy ticket get` reads a ticket, and holds the pull request the record
// names as the daemon's poll holds it, by the one rule both call
// (ticket.LatestPull), before any read of the host and before gh: the
// repository and number read out of the URL the run recorded
// (codehost.ParsePullURL), the repository held to the one the ticket's
// Builder's remote in the charter names, and why the poll would leave the
// ticket alone. The charter is the one this machine's clone holds, read
// without a fetch, where the poll reads origin's: a refusal for another
// repository names the commit it was read at.
// A ticket that is not a task, has no run, or whose newest record names no
// pull request is refused, and so is a record naming another repository than
// the Builder's or a Builder the charter does not register, a host the table
// does not name (run.HostIn), a gitlab host, whose adapter is not built yet,
// and a github host other than github.com.
func (w world) pullOf(ctx context.Context, out *cli.Output, project, ref string) (pull, error) {
	svc, ch, err := w.records(ctx, out, project)
	if err != nil {
		return pull{}, err
	}
	defer svc.Index.Close()
	if err := svc.Refresh(ctx); err != nil {
		return pull{}, err
	}
	e, err := svc.Get(ref)
	if err != nil {
		return pull{}, err
	}
	t := e.Ticket
	if t.Type != ticket.TypeTask {
		return pull{}, fmt.Errorf("ticket %s is a %s: only a task is run, and a pull request is a run's", t.ID, t.Type)
	}
	rec := svc.Store.LatestRun(t.ID)
	if rec == nil {
		return pull{}, fmt.Errorf("ticket %s has no run in the records, so no pull request to show: a run opens one (`saasy run %s`)", t.ID, t.ID)
	}
	runID := run.Printable(vcs.Printable(rec.RunID, 80))
	if rec.PRURL == "" {
		return pull{}, fmt.Errorf("ticket %s's latest run, %s, names no pull request: a run names its pull request once it has opened, kept, or found one for its branch, and a round's record at every end where its branch had one", t.ID, runID)
	}
	repo, number, err := codehost.ParsePullURL(rec.PRURL)
	if err != nil {
		return pull{}, fmt.Errorf("ticket %s's latest run, %s: %w", t.ID, runID, err)
	}
	what := "the pull request of run " + runID
	b, ok := ch.Builders[t.To]
	if !ok {
		return pull{}, fmt.Errorf("%s is not read: ticket %s's builder, %s, is not registered in the project's charter, whose remote for it names the one repository its pull requests are read of", what, t.ID, t.To)
	}
	held := ticket.LatestPull{Ticket: t, Record: rec, Project: svc.Project, On: ch.Builders.OnRepository(t.To)}
	if why := held.Elsewhere(b.Remote); why != "" {
		return pull{}, fmt.Errorf("%s is not on builder %s's repository, which the charter names, and is neither read nor posted on: the host is asked of no other repository on a record's say-so, as the daemon's poll asks it of none (%s). The charter is this machine's clone of it at commit %s, read without a fetch, where the poll reads origin's: `saasy charter sync` brings the clone level", what, t.To, why, shortCommit(ch.Commit))
	}
	// The poll passes over a ticket in conflict before it asks anything else
	// of it (watched).
	var unheld []string
	if e.Conflict {
		unheld = append(unheld, fmt.Sprintf("it is in conflict, %s, and is passed over until `saasy ticket resolve %s --keep local|remote` settles it", svc.ConflictOf(ctx, t.ID).Cause(), t.ID))
	}
	why := held.Unheld()
	if why == "" {
		why = held.OtherBuilder()
	}
	if why != "" {
		unheld = append(unheld, why)
	}
	cfg, err := w.config()
	if err != nil {
		return pull{}, err
	}
	h, err := run.HostIn(cfg.CodeHosts(), repo.Host, what)
	if err != nil {
		return pull{}, err
	}
	switch {
	case h.Kind == config.HostGitLab:
		return pull{}, fmt.Errorf("%s is on %s, a %s host by this machine's config: saasy review reads and posts on GitHub alone until the GitLab adapter and its glab form are built", what, repo.Host, h.Kind)
	case repo.Host != codehost.GitHubHost:
		return pull{}, fmt.Errorf("%s is on %s: saasy review reads and posts on %s alone, and a GitHub Enterprise Server is not built yet", what, repo.Host, codehost.GitHubHost)
	}
	polled := (t.Status == ticket.StatusInReview || t.Status == ticket.StatusChangesRequested) && len(unheld) == 0
	return pull{ticket: t.ID, run: runID, url: rec.PRURL, repo: repo, number: number, host: h, unheld: strings.Join(unheld, "; and "), held: held,
		rounds: t.Round(), waits: t.WaitsForApproval(b.Threshold()), mark: t.LastReview, polled: polled,
		app: func(r codehost.Review) bool { return t.AppsReview(r.Author, r.AuthorID, r.Body, ch.Reviewer) }}, nil
}

// shortCommit is a commit's ID as saasy says one, its first ten characters.
func shortCommit(id string) string {
	if len(id) > 10 {
		return id[:10]
	}
	return id
}

// shown is what the command shows of a pull request but its diff, and what
// --json prints. Every text of the host's in it has been through the one-line
// filter; the rest the adapter held to its forms (a login, a commit's ID).
type shown struct {
	Ticket      string             `json:"ticket"`
	Run         string             `json:"run"`
	URL         string             `json:"url"`
	PullRequest codehost.PullState `json:"pull_request"`
	// Rounds is the ticket's round, and Waiting whether it waits for the
	// Chief's approval, as the line "round <n>" says them.
	Rounds  int               `json:"rounds"`
	Waiting bool              `json:"waiting_for_approval"`
	ReadAs  codehost.Identity `json:"read_as"`
	Reviews []review          `json:"reviews"`
	// TooMany is the host's answer that the pull request holds more reviews
	// or inline comments than one read takes, or a page longer than the
	// client keeps (codehost.ReviewList.ForAPerson): Reviews are then what was
	// read before that was known, and the daemon's poll does not act on the
	// pull request until a person looks.
	TooMany bool `json:"too_many"`
}

// review is one review as it is shown: the first line of its text.
type review struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	// Standing is true when the host confirmed that the author may write to
	// the repository, or, for saasy's reviewer App's post of the ticket's
	// request (ReviewerApp), when the charter and the request vouch for it;
	// Permission is what the host answered, "" when it answered none or was
	// not asked.
	Standing   bool   `json:"standing"`
	Permission string `json:"permission"`
	// ReviewerApp is true for saasy's reviewer App's post of the request the
	// ticket's review_post names, whose standing the charter's [reviewer] and
	// the request confirm where the host confirms none.
	ReviewerApp bool      `json:"reviewer_app,omitempty"`
	Verdict     string    `json:"verdict"`
	SubmittedAt time.Time `json:"submitted_at"`
	FirstLine   string    `json:"first_line"`
}

// maxFirstLine bounds the first line of a review that is shown, in runes.
const maxFirstLine = 120

// show reads the pull request with the run's identity and shows it: Identity
// first, and the login it reads as said on standard error before anything
// else is read, then the poll's reason when the poll leaves the ticket alone;
// then the pull request, and the poll's reason again when its head is not
// the ticket's own branch, the record's, in the pull request's own
// repository, which the poll holds it to as well;
// then every review on it, and the diff, which --json leaves out and
// --diff-only shows alone. A Diff that fails in the full view, whatever its
// failure, is one line in its place, after the facts, and an error once they
// are printed.
func (w world) show(ctx context.Context, out *cli.Output, secrets run.Secrets, pr pull, diffOnly bool) error {
	if err := secrets.CheckHost(pr.repo.Host, pr.host); err != nil {
		return err
	}
	host, err := w.hostFor(w.version, secrets)(pr.repo.Host, pr.host)
	if err != nil {
		return fmt.Errorf("the pull request of run %s is on %s, %w", pr.run, pr.repo.Host, err)
	}
	id, err := host.Identity(ctx, pr.repo)
	if err != nil {
		return fmt.Errorf("asking %s who the run is there: %w", pr.repo.Host, err)
	}
	// Styled as standard error is, whatever standard output is (cli.Warnf).
	fmt.Fprintln(out.Stderr, cli.Palette{On: cli.DetectColor(out.Stderr)}.Dim(fmt.Sprintf("reading pull request %d of %s as %s, the run's identity on %s", pr.number, pr.repo, id.Login, pr.repo.Host)))
	if pr.unheld != "" {
		out.Warnf("%s", run.Printable(fmt.Sprintf("ticket %s: %s, and its pull request is shown as its newest record names it: %s", pr.ticket, notActedOn, pr.unheld)))
	}

	if diffOnly {
		diff, err := host.Diff(ctx, pr.repo, pr.number)
		if err != nil {
			return err
		}
		fmt.Fprint(out.Stdout, diffText(diff))
		if diff.Cut {
			out.Warnf("%s", cutLine)
		}
		return nil
	}
	state, err := host.PullRequest(ctx, pr.repo, pr.number)
	if err != nil {
		return err
	}
	// The head, its branch and its repository, is held as the poll holds it,
	// and said, in the warning and in --json alike, through the one-line
	// filter. A ticket the poll leaves alone for it keeps its mark, as for any
	// reason in unheld.
	if why := pr.held.OtherHead(state); why != "" {
		out.Warnf("%s", run.Printable(fmt.Sprintf("ticket %s: %s, and its pull request is shown as its newest record names it: %s", pr.ticket, notActedOn, why)))
		if pr.unheld != "" {
			pr.unheld += "; and "
		}
		pr.unheld += why
	}
	state.HeadBranch, state.HeadRepo = run.Printable(state.HeadBranch), run.Printable(state.HeadRepo)
	list, err := host.Reviews(ctx, pr.repo, pr.number, "")
	if err != nil {
		return err
	}
	// A mark that names no review of the pull request read whole is one an
	// earlier pull request left, which the poll clears when it asks of the
	// ticket at all, and only then: a ticket it passes over (unheld) keeps
	// its mark for the reason said above, and once that is settled the poll
	// asks of it only in review or with changes requested (polled).
	if pr.mark != "" && !list.ForAPerson && !slices.ContainsFunc(list.Reviews, func(r codehost.Review) bool { return r.ID == pr.mark }) {
		then := "the daemon's poll clears it at its next ask and reads the reviews from the start"
		switch {
		case pr.unheld != "":
			then = "the daemon's poll passes over this ticket for what is said above, and clears the mark once that is settled only for a ticket in review or with changes requested"
		case !pr.polled:
			then = "the daemon's poll clears a mark only for a ticket in review or with changes requested whose latest record names its pull request, and asks nothing of this one as it stands"
		}
		out.Warnf("%s", run.Printable(fmt.Sprintf("ticket %s's mark, review %s, names no review of this pull request: another pull request of the ticket left it, and %s", pr.ticket, pr.mark, then)))
	}
	facts := shown{Ticket: pr.ticket, Run: pr.run, URL: pr.url, PullRequest: state, Rounds: pr.rounds, Waiting: pr.waits, ReadAs: id, Reviews: []review{}, TooMany: list.ForAPerson}
	for _, r := range list.Reviews {
		app := pr.app != nil && pr.app(r)
		facts.Reviews = append(facts.Reviews, review{
			ID: r.ID, Author: r.Author, Standing: r.Standing || app, Permission: run.Printable(r.Permission), ReviewerApp: app,
			Verdict: r.Verdict, SubmittedAt: r.SubmittedAt, FirstLine: firstLine(r.Body),
		})
	}
	// --json carries every fact but the diff, which is not read for it.
	var diff codehost.PullDiff
	var unread error
	if !out.JSON {
		diff, unread = host.Diff(ctx, pr.repo, pr.number)
	}
	if err := out.Emit(facts, func(w io.Writer) {
		printShown(w, out.Color, facts)
		if unread != nil {
			// Every failure of Diff takes this line: a 406, which GitHub
			// answers for a diff past the size it renders, a 5xx, a throttle,
			// a timeout. The adapter's error is redacted and then filtered,
			// as RunE prints every other error.
			fmt.Fprintln(w, "\n"+out.Color.Red("["+run.Printable(secrets.Redact(fmt.Sprintf("the diff is not shown: %v; it is on the pull request's page, %s", unread, pr.url)))+"]"))
			return
		}
		fmt.Fprint(w, "\n"+diffText(diff))
		if diff.Cut {
			fmt.Fprintln(w, out.Color.Yellow("["+cutLine+"]"))
		}
	}); err != nil {
		return err
	}
	if unread != nil {
		return fmt.Errorf("the pull request's facts are shown and its diff is not: %w", unread)
	}
	return nil
}

// cutLine says that the diff shown is the first part of the host's.
var cutLine = fmt.Sprintf("the diff was cut at %d bytes, the most saasy reads of an answer: the host's is longer, and the rest is on the pull request's page", codehost.MaxAnswer)

// diffText is a diff as the terminal is shown it: every line through the
// filter (run.PrintableLines), so no control character and no escape of the
// host's reaches the terminal, and a line end at its end.
func diffText(d codehost.PullDiff) string {
	text := run.PrintableLines(string(d.Body))
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

// firstLine is the first line of a review's text that holds anything but
// white space, through the one-line filter (run.Printable), cut to
// maxFirstLine runes.
func firstLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if line = strings.TrimSpace(run.Printable(line)); line != "" {
			return clipped(line, maxFirstLine)
		}
	}
	return ""
}

// clipped is s cut to at most n runes, said with "...".
func clipped(s string, n int) string {
	if runes := []rune(s); len(runes) > n {
		return string(runes[:n]) + "..."
	}
	return s
}

// printShown prints the facts in their order: the URL, the state, the
// identity they were read as, then a line for each review.
func printShown(w io.Writer, c cli.Palette, s shown) {
	field := func(label, value string) { fmt.Fprintf(w, "  %s %s\n", c.Dim(fmt.Sprintf("%-9s", label)), value) }
	fmt.Fprintln(w, c.Bold(s.URL))
	field("state", stateLine(s.PullRequest))
	round := strconv.Itoa(s.Rounds)
	if s.Waiting {
		round += ", " + c.Yellow("waiting for the Chief's approval")
	}
	field("round", round)
	readAs := fmt.Sprintf("%s, the run's identity (%s mode", s.ReadAs.Login, s.ReadAs.Mode)
	if s.ReadAs.Weaker {
		readAs += ", the weaker mode"
	}
	field("read as", readAs+")")
	field("reviews", strconv.Itoa(len(s.Reviews))+" (a review is listed once it is a minute old by the host's clock)")
	if s.TooMany {
		field("", c.Yellow("the host holds more reviews or inline comments than one read takes, or a page longer than saasy keeps: these are what was read before that was known, and the daemon's poll does not act on this pull request until a person looks"))
	}
	// Widths on plain text, and color after the padding.
	author := func(r review) string {
		if r.Author == "" {
			return "(no login)"
		}
		return r.Author
	}
	standing := func(r review) string {
		if r.ReviewerApp {
			return "reviewer App"
		}
		if r.Permission == "" {
			return "unconfirmed"
		}
		return r.Permission
	}
	wID, wAuthor, wStanding, wVerdict := 0, 0, 0, 0
	for _, r := range s.Reviews {
		wID, wAuthor = max(wID, len(r.ID)), max(wAuthor, len(author(r)))
		wStanding, wVerdict = max(wStanding, len(standing(r))), max(wVerdict, len(r.Verdict))
	}
	for _, r := range s.Reviews {
		fmt.Fprintf(w, "  %s  %-*s  %-*s  %-*s  %s  %s\n", c.Bold(fmt.Sprintf("%-*s", wID, r.ID)), wAuthor, author(r), wStanding, standing(r), wVerdict, r.Verdict,
			r.SubmittedAt.UTC().Format(time.RFC3339), r.FirstLine)
	}
}

// stateLine is a pull request's state, and for a merged one the commit, the
// login, and the time, as far as the host said them.
func stateLine(p codehost.PullState) string {
	switch p.State {
	case codehost.PullMerged:
		s := "merged"
		if p.MergeCommit != "" {
			s += " as " + p.MergeCommit
		}
		if p.MergedBy != "" {
			s += " by " + p.MergedBy
		}
		if !p.MergedAt.IsZero() {
			s += " at " + p.MergedAt.UTC().Format(time.RFC3339)
		}
		return s
	case codehost.PullClosed:
		if p.ClosedBy != "" {
			return "closed without merging by " + p.ClosedBy
		}
		return "closed without merging"
	}
	return p.State + ", its head at " + p.Head
}

// maxChanges bounds the file a request for changes is posted from.
const maxChanges = 64 << 10

// ghBound bounds gh's post of a review. A variable for the tests, which
// shorten it.
var ghBound = 2 * time.Minute

// changesFile is the absolute path of the file a request for changes is
// posted from, the person's own: a plain file of at most maxChanges bytes
// that holds more than white space, judged on the file opened (safefs.Read).
// gh is handed the absolute path, which names the same file wherever it
// starts and never reads as one of its flags.
func changesFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("--request-changes names no file: give the path of a file that holds the review's text")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("--request-changes %q: %w", path, err)
	}
	raw, err := safefs.Read(abs, maxChanges)
	if err != nil {
		return "", fmt.Errorf("--request-changes names %q, whose text is posted as the review's body, a plain file of at most %d KiB, and %w", abs, maxChanges>>10, err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", fmt.Errorf("--request-changes names %q, which holds no text: a request for changes says what to change", abs)
	}
	return abs, nil
}

// posted is what a request for changes reports of gh's post.
type posted struct {
	Ticket     string `json:"ticket"`
	URL        string `json:"url"`
	ExitStatus int    `json:"exit_status"`
	LastLine   string `json:"last_line"`
}

// ghOwn are gh's own variables that name an account, a host, or a repository,
// each of which gh puts before or beside the login the person stored, or in
// place of the repository on its line.
var ghOwn = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_REPO"}

// ghEnv is env, the person's environment as run.SecretsFromEnv left it, less
// every variable of ghOwn: a list of what is taken out, and not an
// environment built from nothing, since gh's stored login needs HOME,
// GH_CONFIG_DIR and XDG_CONFIG_HOME, which say where it is, and on Linux its
// keyring's DBUS_SESSION_BUS_ADDRESS. Each child of saasy's has its own rule:
// a session's (the vendor CLI, srt, node) and a gate command's are built from
// nothing (runner.BaseEnv: PATH, HOME, and TMPDIR, then what the run sets);
// git gets the caller's environment less every GIT_* variable, then the
// settings saasy fixes (vcs.gitEnv); a `saasy run` the daemon starts gets the
// daemon's less SAASY_SESSION and the secrets' names, then each secret the
// daemon holds by its name (daemon.childEnv); and gh this.
func ghEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(ghOwn, name)
	})
}

// requestChanges posts a review that requests changes on the pull request,
// with file's text as its body, as the person and never as the run: gh,
// GitHub's own CLI, from the person's PATH, under the login the person stored
// with `gh auth login`. Its command line holds the number and the host and
// repository read from the URL saasy wrote, so that nothing of gh's own picks
// them, and the path the person gave; nothing of a Builder's. The target is
// said on standard error before gh runs. Nothing is read from the host here,
// and no secret of the run's is used, so the post is not held to the pull
// request's head as show holds it: the help says so.
func requestChanges(ctx context.Context, out *cli.Output, pr pull, file string) error {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return fmt.Errorf("gh is not on the PATH: --request-changes posts the review through GitHub's own CLI, under the login you stored with `gh auth login`, and never as the run. Install gh and log in, or request the changes on the pull request's page, %s", pr.url)
	}
	if pr.host.Identity == config.IdentityToken {
		out.Warnf("the run's identity on %s is a user's own token (GH_TOKEN, token mode), so it is a person's own login: when gh posts under that same login, the daemon's poll reads this review as the run's own and never acts on it", pr.repo.Host)
	}
	target := pr.repo.Host + "/" + pr.repo.String()
	fmt.Fprintln(out.Stderr, cli.Palette{On: cli.DetectColor(out.Stderr)}.Dim(run.Printable(fmt.Sprintf("requesting changes on %s as your own gh login, never as the run: gh pr review %d --repo %s --request-changes --body-file %s", pr.url, pr.number, target, file))))
	ctx, cancel := context.WithTimeout(ctx, ghBound)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, "pr", "review", strconv.Itoa(pr.number), "--repo", target, "--request-changes", "--body-file", file)
	// The person's environment as run.SecretsFromEnv left it, every secret of
	// the run's taken out, and gh's own variables taken out too (ghEnv), so
	// that gh posts under the login the person stored, to the repository on
	// its line, and never with a token of the run's or of the environment's.
	cmd.Env = ghEnv(os.Environ())
	cmd.WaitDelay = 2 * time.Second
	var said tail
	cmd.Stdout, cmd.Stderr = &said, &said
	err = cmd.Run()
	res := posted{Ticket: pr.ticket, URL: pr.url, LastLine: said.last()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		res.ExitStatus = exit.ExitCode()
	case err != nil:
		return fmt.Errorf("gh (%s) could not be run: %w", gh, err)
	}
	last := res.LastLine
	if last == "" {
		last = "(it printed nothing)"
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("gh pr review did not end within %s and was stopped; its last line was: %s. Look at the pull request's page, %s, before posting again", ghBound, last, pr.url)
	case res.ExitStatus != 0:
		return fmt.Errorf("gh pr review exited %d, and its last line was: %s", res.ExitStatus, last)
	}
	// gh says nothing on success when its output is not a terminal, as here:
	// the line is saasy's own, of what it asked gh to do.
	return out.Emit(res, func(w io.Writer) {
		fmt.Fprintf(w, "requested changes on %s, as your own gh login\n", pr.url)
		fmt.Fprintf(w, "The daemon reads pull request %d of %s within five minutes while it serves, and the review moves ticket %s to changes_requested if the ticket is then at in_review and your login is one the host confirms may write to the repository, is among the builder's reviewers in the charter when it names any, and is not the run's own, once the review is a minute old by the host's clock.\n", pr.number, pr.repo, pr.ticket)
	})
}

// tail keeps the end of what a process prints, at most tailKept bytes. A
// command started with it as both its outputs writes to it from one goroutine
// (exec.Cmd).
type tail struct{ b []byte }

const tailKept = 4 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - tailKept; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

// last is the last line kept that holds anything but white space, through
// the one-line filter, cut to 300 runes; "" for none.
func (t *tail) last() string {
	lines := strings.Split(string(t.b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(run.Printable(lines[i])); line != "" {
			return clipped(line, 300)
		}
	}
	return ""
}
