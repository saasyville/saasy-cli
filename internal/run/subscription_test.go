package run

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A Builder on a subscription account holds no login: before its claim its
// account's folder must be there, a folder and no link, holding Claude Code's
// login file as a plain file, which is looked at and never opened, read, or
// changed; a run the daemon handed a login is refused; and its session runs
// on the folder. The daemon's pick is the test of this name in daemon.
func TestASubscriptionAccountsRunHoldsNoLogin(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg := &config.Config{Accounts: config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}}
	b := config.Builder{Harness: config.VendorClaudeCode, Account: "plan"}
	folder, login := p.Login("plan"), filepath.Join(p.Login("plan"), ".credentials.json")
	refused := func(what, want string) {
		t.Helper()
		d := &Driver{Paths: p, Config: cfg}
		if err := d.claudeLogin("api", b); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), folder) {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("no folder", "which is not a folder there")
	if err := os.MkdirAll(p.ClaudeLogins(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), folder); err != nil {
		t.Fatal(err)
	}
	refused("a link at the folder", "which is not a folder there")
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	refused("a folder with no login file", "holds no .credentials.json")
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), login); err != nil {
		t.Fatal(err)
	}
	refused("a link at the login file", "holds no .credentials.json")
	if err := os.Remove(login); err != nil {
		t.Fatal(err)
	}
	// A stand-in no one may read: had anything opened it, it would have
	// failed, and its mode and its bytes are as they were after.
	if err := os.WriteFile(login, []byte("a stand-in"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(login, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(login, 0o600) })
	d := &Driver{Paths: p, Config: cfg}
	if err := d.claudeLogin("api", b); err != nil || d.Secrets.Login != "" || d.Secrets.LoginVar != "" || d.loginDir(b) != folder || LoginRefusal(p, "plan") != "" {
		t.Errorf("a signed-in folder: %v, the login %q in %q, the folder %q", err, d.Secrets.Login.Reveal(), d.Secrets.LoginVar, d.loginDir(b))
	}
	if info, err := os.Stat(login); err != nil || info.Mode().Perm() != 0 || info.Size() != int64(len("a stand-in")) {
		t.Errorf("the login file was changed: %v, %v", info, err)
	}
	piped := &Driver{Paths: p, Config: cfg, Secrets: Secrets{Login: "a-login-0123456789012345", LoginVar: EnvAPIKey}}
	if err := piped.claudeLogin("api", b); err == nil || !strings.Contains(err.Error(), "the daemon handed this run a secret as "+EnvAPIKey) {
		t.Errorf("a login handed to a subscription account's run: %v", err)
	}
	if dir := (&Driver{Paths: p, Config: cfg}).loginDir(config.Builder{Harness: config.VendorCodex, Account: "plan"}); dir != "" {
		t.Errorf("a Codex Builder runs on a Claude account's folder: %s", dir)
	}
}

// The gate-again's mark of a subscription account's login is its name and its
// folder's path, the same for the same account and folder and another when
// either changes, the folder of the layout before logins/claude/ among them;
// it is neither a token's mark nor the mark of no token.
func TestTheGateAgainsMarkOfASubscriptionAccountIsItsAccountAndFolder(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Accounts: config.Accounts{config.ServerAnthropic: {
		"plan": {Kind: config.AccountSubscription},
		"team": {Kind: config.AccountSubscription},
	}}}
	mark := func(root, account string) string {
		return (&Driver{Paths: config.Paths{Root: root}, Config: cfg}).sessionMark(config.Builder{Harness: config.VendorClaudeCode, Account: account})
	}
	same := mark("/home/mayor/.saasy", "plan")
	if mark("/home/mayor/.saasy", "plan") != same {
		t.Error("the mark of one account and folder changes")
	}
	for what, other := range map[string]string{
		"another account":     mark("/home/mayor/.saasy", "team"),
		"another folder":      mark("/srv/saasy", "plan"),
		"the layout's before": accountMark("plan", "/home/mayor/.saasy/logins/plan"),
		"no login":            loginMark(""),
		"a token of the run":  loginMark(testLogin),
	} {
		if other == same {
			t.Errorf("%s has the same mark", what)
		}
	}
}

// A run on a subscription account names the account and its kind on its
// record from its claim, keeps this machine's copy of it, and the gate-again
// reads the copy back (kept) with the kind. The store's write and read are
// ticket's test of this name.
func TestARunRecordNamesASubscriptionAccount(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	cfg := &config.Config{Accounts: config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}}
	account, server := accountOf(cfg, config.Builder{Harness: config.VendorClaudeCode, Account: "plan"})
	rec := &ticket.RunRecord{
		RunID: boundRun, Project: "proj", Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC), Machine: "host-a", SchemaVersion: ticket.SchemaVersion, Status: ticket.StatusInProgress,
		Account: account, Server: server,
	}
	(&attempt{dir: p.Run(boundRun), rec: rec, warn: t.Errorf}).keep("")
	back, err := kept(p, boundRun)
	if err != nil || back.Account == nil || *back.Account != (ticket.RunAccount{Name: "plan", Kind: config.AccountSubscription}) || back.Server != config.ServerAnthropic {
		t.Errorf("the gate-again's read of the kept record: %+v, %v", back, err)
	}
}

// A session whose account's folder was found holding what it must not ends
// as an account's error, which the ticket waits on with the account held,
// said as saasy's own finding and not the vendor's refusal.
func TestAnAccountsFolderErrorIsTheAccounts(t *testing.T) {
	t.Parallel()
	rec := &ticket.RunRecord{Status: ticket.StatusFailed, SessionEnd: ticket.SessionServer, APIError: runner.LoginFolderError, Failure: &ticket.RunFailure{Stage: StageSession}}
	if j := Judge(rec); j.Verdict != VerdictWait || !j.Account || !strings.Contains(j.Why, "saasy found the subscription account's folder") {
		t.Errorf("judged %+v", j)
	}
}

// A session that ended on the vendor's refused login, its account's folder
// then found holding what it must not, keeps both on its record: the
// folder's finding in a field of its own and the vendor's api_error; the
// ticket waits on the account, the folder's finding said first and the
// vendor's error after it.
func TestARunRecordKeepsTheFolderFindingBesideTheVendorsError(t *testing.T) {
	t.Parallel()
	rec := &ticket.RunRecord{Status: ticket.StatusFailed, SessionEnd: ticket.SessionServer, Failure: &ticket.RunFailure{Stage: StageSession}}
	recordSession(rec, runner.RunResult{Failed: true, LoginFolder: true, APIError: "authentication_failed", Duration: time.Second})
	if !rec.LoginFolder || rec.APIError != "authentication_failed" {
		t.Errorf("the record: login folder %v, api error %q", rec.LoginFolder, rec.APIError)
	}
	if j := Judge(rec); j.Verdict != VerdictWait || !j.Account || !strings.Contains(j.Why, "saasy found the subscription account's folder holding what Claude Code does not write there (login_folder), and the vendor's own error was authentication_failed") {
		t.Errorf("judged %+v", j)
	}
}

// A token by its form broken over lines, held by no one the run knows of, is
// taken out of every text a run makes one line before it says it: a session's
// action, the end of its standard error, and a code span of the round's
// input; and out of the session's last message, whose lines a run keeps. The
// failure's reason the daemon says on a retry is daemon's
// TestAgainFromTheBranchRedactsItsReason. The streaming search finds one
// whose first line ends in white space longer than a piece it reads.
func TestATokenBrokenOverLinesIsTakenOutOfTextMadeOneLine(t *testing.T) {
	t.Parallel()
	broken := "see " + testToken[:20] + "\n" + testToken[20:] + " there"
	stderr := filepath.Join(t.TempDir(), "stderr.log")
	if err := os.WriteFile(stderr, []byte("error: "+broken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var lane lines
	wait := &ciWait{d: &Driver{Say: lane.add}, a: &attempt{rec: &ticket.RunRecord{}, warn: lane.add}, warned: map[string]bool{}}
	wait.say("%s", broken)
	wait.warn("%s", broken)
	if len(lane.said) != 2 {
		t.Fatalf("a wait for a CI lane said %q", lane.said)
	}
	for name, said := range map[string]string{
		"a CI lane's line":    lane.said[0],
		"a CI lane's warning": lane.said[1],
		"an action":           actionLine(runner.Action{Tool: "Bash", What: "echo " + broken}, "", nil),
		"the standard error":  stderrTail(stderr, nil),
		"a span of a round":   span(func(s string) string { return redact(s, nil) }, broken),
		"the last message":    endedAs(runner.RunResult{Outcome: "success", Summary: broken}, nil),
	} {
		if strings.Contains(said, testToken[20:32]) || strings.Contains(said, testToken[13:20]) {
			t.Errorf("%s holds the token: %q", name, said)
		}
	}
	padded := testToken[:20] + strings.Repeat(" ", scanChunk) + "\n" + testToken[20:]
	if found, _ := search(strings.NewReader(padded), tokenNeedles()); !found[1] {
		t.Error("a token whose first line ends in long white space is not found over its lines")
	}
}

// testToken is a token of Anthropic's form that the run does not hold, made
// of parts so that this file holds none, with a dash and an underscore among
// its characters.
var testToken = tokenPrefix + "oat01-" + "Zq9_Xw-" + strings.Repeat("a1B2", 12)

// An Anthropic token by its form, held by no one the run knows of, fails the
// scan in every form a held secret is searched in, in a file, a file's name,
// a commit's text, and the pull request's title and body, naming no value;
// the redaction takes it out; a string that only starts like one is not one.
func TestATokenByItsFormFailsTheScanInEachForm(t *testing.T) {
	t.Parallel()
	const c1 = "1111111111111111111111111111111111111111"
	secrets := []held{{"the GitHub token", testGitHub}}
	b64 := func(enc *base64.Encoding, lead string) string {
		return enc.EncodeToString([]byte(lead + testToken + "!"))
	}
	for name, c := range map[string]struct{ path, content, form, in string }{
		"as written":                      {"a.env", "TOKEN=" + testToken + "\n", "as written", "the file"},
		"over two lines":                  {"b.txt", testToken[:25] + "  \n  " + testToken[25:], "as written, over more than one line", "the file"},
		"over lines in a JSON string":     {"b.json", `{"k": "` + testToken[:30] + `\n` + testToken[30:] + `"}`, "as written, over more than one line", "the file"},
		"base64":                          {"c.txt", b64(base64.StdEncoding, ""), "in base64", "the file"},
		"base64, one byte in":             {"d.txt", b64(base64.StdEncoding, "x"), "in base64", "the file"},
		"base64, two bytes in, URL's":     {"e.txt", b64(base64.URLEncoding, "xy"), "in base64", "the file"},
		"base64 in lines of 76":           {"f.txt", wrap(b64(base64.StdEncoding, "key="), 76), "in base64", "the file"},
		"hex":                             {"g.txt", hex.EncodeToString([]byte(testToken)), "in hex", "the file"},
		"hex in upper case, in lines":     {"h.txt", wrap(strings.ToUpper(hex.EncodeToString([]byte("k="+testToken))), 60), "in hex", "the file"},
		"in a file's name":                {"notes-" + testToken + ".md", "nothing here", "as written", "the name of a file"},
		"in a commit's message":           {"", "tree abc\n\nfix\n\ntoken " + testToken + "\n", "as written", "the commit's message or author"},
		"across the pieces it is read in": {"i.txt", strings.Repeat("a", scanChunk-10) + " " + testToken + " ", "as written", "the file"},
	} {
		repo := &fakeWritten{}
		repo.add(c1, c.path, c.content)
		hits, err := scanBranch(t.Context(), repo, vcs.Collected{}, secrets)
		said := describeHits(hits)
		if err != nil || len(hits) == 0 || hits[0].Secret != tokenName || hits[0].Form != c.form || hits[0].In != c.in {
			t.Errorf("%s: %v (%v)", name, said, err)
		}
		if strings.Contains(said, testToken[len(tokenPrefix):]) {
			t.Errorf("%s: the report names the token: %s", name, said)
		}
	}
	for _, text := range []string{"Fix " + testToken + "\n\nbody", "Fix\n\nI kept " + base64.StdEncoding.EncodeToString([]byte(testToken))} {
		if hits := scanText(text, secrets); len(hits) != 1 || hits[0].Secret != tokenName {
			t.Errorf("the pull request's text: %v", hits)
		}
	}

	// One character short of the 20 after its kind, it is no token.
	short := tokenPrefix + "oat01-" + strings.Repeat("x", 19)
	for _, text := range []string{short, short + " and more", base64.StdEncoding.EncodeToString([]byte(short)), hex.EncodeToString([]byte(short))} {
		if hits := scanText(text, secrets); len(hits) != 0 {
			t.Errorf("%q: %v", text, hits)
		}
	}

	if got := redact("env said T="+testToken+" end", secrets); got != "env said T=[an Anthropic token removed] end" {
		t.Errorf("a token as written: %q", got)
	}
	if got := redact("blob "+base64.StdEncoding.EncodeToString([]byte(testToken)), secrets); got != "[removed: this text held an Anthropic token]" {
		t.Errorf("a token in base64: %q", got)
	}
	if got := redact(short, secrets); got != short {
		t.Errorf("a string that only starts like a token: %q", got)
	}
	// Beside the run's own login, a token itself, its own name alone says it.
	if got := secretsIn("leaked "+testLogin, testSecrets()); got != "the login token" {
		t.Errorf("the run's own token: %q", got)
	}
	if found, _ := search(bytes.NewReader([]byte(testToken)), tokenNeedles()); !found[0] {
		t.Error("the search by form alone does not find a token")
	}
}
