package credentialscmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// syncBuffer is the command's output, which the test's person reads as it
// is written.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// world is a machine whose OpenAI is a fake, with a terminal, a screen, the
// browser's opener and the listener stood in for, and the clock at at.
type world struct {
	p      config.Paths
	folder credentials.Folder
	f      *testutil.FakeOpenAI
	at     time.Time
	mu     sync.Mutex
	opened []string
	ln     *testutil.PipeListener
}

func chatgptWorld(t *testing.T, accounts config.Accounts) *world {
	t.Helper()
	p, folder := machine(t, accounts)
	w := &world{p: p, folder: folder, f: testutil.NewFakeOpenAI(t), at: time.Now().UTC().Truncate(time.Second)}
	wasTerminal, wasInput, wasListen, wasOpen, wasAI, wasNow := terminal, input, listen, openBrowser, openAI, now
	t.Cleanup(func() {
		terminal, input, listen, openBrowser, openAI, now = wasTerminal, wasInput, wasListen, wasOpen, wasAI, wasNow
	})
	terminal, now = func() bool { return true }, func() time.Time { return w.at }
	listen = func(string) (net.Listener, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.ln = testutil.NewPipeListener()
		return w.ln, nil
	}
	openBrowser = func(address string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.opened = append(w.opened, address)
		return nil
	}
	openAI = func() chatgpt.Client {
		return chatgpt.Client{HTTP: w.f.HTTP(), Pause: func(context.Context, time.Duration) error { return nil }}
	}
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	return w
}

// play is how the person answers: the browser's answer or a paste, the
// answer edited first where edit is set, and the consent's line typed where
// it is not "-".
type play struct {
	paste   bool
	edit    func(url.Values)
	consent string
}

// signIn runs saasy with args while the person plays: once the address is
// shown, the answer to it, then the consent's line once it is asked. It
// returns what was said, the address, and the error.
func (w *world) signIn(t *testing.T, how play, args ...string) (string, *url.URL, error) {
	t.Helper()
	r, typed := io.Pipe()
	input = func() io.Reader { return r }
	out := &syncBuffer{}
	done := make(chan struct{})
	shown := make(chan *url.URL, 1)
	go func() {
		defer close(shown)
		line := waitFor(out, done, chatgpt.AuthorizeURL+"?")
		if line == "" {
			return
		}
		u, _ := url.Parse(line)
		shown <- u
		q := u.Query()
		w.f.Edit(func(f *testutil.FakeOpenAI) { f.Nonce = q.Get("nonce") })
		answer := url.Values{"code": {"the-code-" + testutil.Mark}, "state": {q.Get("state")}, "scope": {chatgpt.Scope}}
		if q.Get("client_id") == chatgpt.DynamicClient {
			answer.Set("client_id", w.f.Client)
		}
		if how.edit != nil {
			how.edit(answer)
		}
		callback := q.Get("redirect_uri") + "?" + answer.Encode()
		if how.paste {
			_, _ = typed.Write([]byte("http://127.0.0.1:1/a-line-not-the-answer\n" + callback + "\n"))
		} else {
			w.mu.Lock()
			ln := w.ln
			w.mu.Unlock()
			if resp, err := (&http.Client{Transport: &http.Transport{DialContext: ln.Dial}}).Get(callback); err == nil {
				resp.Body.Close()
			}
		}
		if how.consent != "-" && waitFor(out, done, "Type yes to consent") != "" {
			_, _ = typed.Write([]byte(how.consent + "\n"))
		}
	}()
	err := saasyOn(t, out, args...)
	close(done)
	typed.Close()
	return out.String(), <-shown, err
}

// waitFor is the line of out holding mark once it is written, "" where done
// closes or ten seconds pass first.
func waitFor(out *syncBuffer, done <-chan struct{}, mark string) string {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		for line := range strings.Lines(out.String()) {
			if i := strings.Index(line, mark); i >= 0 {
				return strings.TrimSpace(line[i:])
			}
		}
		select {
		case <-done:
			return ""
		default:
		}
	}
	return ""
}

// saasyOn is saasy with its output on out.
func saasyOn(t *testing.T, out io.Writer, args ...string) error {
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	o := &cli.Output{Stdout: out, Stderr: out}
	root.PersistentFlags().BoolVar(&o.JSON, "json", false, "")
	RegisterCommands(root, o)
	root.SetArgs(args)
	root.SetContext(t.Context())
	return root.Execute()
}

// record is the account's sign-in as its .json holds it, and its raw text.
func (w *world) record(t *testing.T, account string) (credentials.ChatGPTSignIn, string) {
	t.Helper()
	path, _ := w.folder.ChatGPTFiles(account)
	raw, err := os.ReadFile(path)
	var rec credentials.ChatGPTSignIn
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	if err != nil {
		t.Fatalf("the record of %s: %v", account, err)
	}
	return rec, string(raw)
}

// kept reports whether the account's .json or .tokens is there.
func (w *world) kept(account string) bool {
	record, tokens := w.folder.ChatGPTFiles(account)
	_, rerr := os.Lstat(record)
	_, terr := os.Lstat(tokens)
	return rerr == nil || terr == nil
}

var openaiPlan = config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}}}

// `saasy login chatgpt` is refused from a session, with no terminal, for an
// account the config lacks on openai or of another kind, on a port out of
// range or in use, naming --port, and while a run on the account goes; each
// keeps nothing.
func TestAChatGPTSignInIsRefusedBeforeItStarts(t *testing.T) {
	w := chatgptWorld(t, config.Accounts{
		config.ServerOpenAI:    {"plan": {Kind: config.AccountSubscription}, "keyed": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}},
		config.ServerAnthropic: {"claude": {Kind: config.AccountSubscription}},
	})
	refused := func(what, want string, args ...string) {
		t.Helper()
		if said, _, err := w.signIn(t, play{consent: "yes"}, append([]string{"login", "chatgpt"}, args...)...); err == nil || !strings.Contains(err.Error(), want) || w.kept("plan") {
			t.Errorf("%s: %v\n%s", what, err, said)
		}
	}
	t.Setenv(config.EnvSession, "architect")
	refused("from a session", "is not run from a session", "plan")
	t.Setenv(config.EnvSession, "")
	terminal = func() bool { return false }
	refused("with no terminal", "saasy login chatgpt is run in your own terminal", "plan")
	terminal = func() bool { return true }
	refused("an account the config lacks", "has no [accounts.openai.nobody]: write it, with kind = \"subscription\" and no secret", "nobody")
	refused("an api_key account", "account openai.keyed is of kind api_key; Sign in with ChatGPT is an openai account of kind subscription", "keyed")
	refused("a Claude account of the name alone", "has no [accounts.openai.claude]", "claude")
	refused("a port out of range", "--port 70000 is no port", "plan", "--port", "70000")
	wasListen := listen
	listen = func(string) (net.Listener, error) {
		return nil, &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	refused("a port in use", "port 1999 on 127.0.0.1 is in use, so the browser's answer cannot come to saasy there: name another with --port", "plan", "--port", "1999")
	// The real listener, where this machine lets a test bind a port.
	if held, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Logf("no port can be bound here (%v): the real listener's refusal is not tried", err)
	} else {
		listen = func(address string) (net.Listener, error) { return net.Listen("tcp", address) }
		refused("a port the real listener finds in use", "is in use", "plan", "--port", strings.TrimPrefix(held.Addr().String(), "127.0.0.1:"))
		held.Close()
	}
	listen = wasListen

	cfg, _ := config.Read(w.p)
	cfg.Projects = map[string]config.Project{"town": {}}
	if err := config.Save(w.p, cfg); err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e34"
	heldRun(t, w.p, runID, "plan")
	path := filepath.Join(w.p.Run(runID), "record.json")
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"server":"anthropic"`), []byte(`"server":"openai"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a run on the account going", "a run on account plan may be going on this machine, so the account is neither signed in nor removed", "plan")
}

// A first sign-in, with a screen: the browser opened at the address printed,
// registering through dynamic_agent_client under Saasyville with the host ID
// made, on 127.0.0.1:1456; the code exchanged by its form; the browser's
// answer taken; the consent typed; and the sign-in kept: host-id, the record
// holding no token, and the tokens plain in a plain folder, each 0600 and no
// staged copy left. A second, over SSH, on another port: the tunnel's command
// printed and a pasted answer taken, the issued client, the ID token, and the
// email sent, the host ID and the client kept, and the earlier refresh token
// revoked; a third after a grant without the plan's usage asks consent again.
func TestASignInIsKeptAndASecondReusesItsClient(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	said, u, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan")
	if err != nil {
		t.Fatalf("a first sign-in: %v\n%s", err, said)
	}
	q := u.Query()
	host, _ := os.ReadFile(filepath.Join(w.folder.Dir, "chatgpt", "host-id"))
	form := w.f.Forms("/api/accounts/oauth/token")[0]
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	switch {
	case len(w.opened) != 1 || w.opened[0] != u.String():
		t.Errorf("the browser opened %q, the address printed %s", w.opened, u)
	case q.Get("client_id") != chatgpt.DynamicClient || q.Get("agent_name_hint") != "Saasyville" || q.Has("id_token_hint") || q.Has("login_hint") || q.Has("prompt"):
		t.Errorf("a first sign-in's client: %s", u)
	case q.Get("ext_agent_host_id") != strings.TrimSpace(string(host)) || q.Get("redirect_uri") != "http://127.0.0.1:1456/auth/callback" || !strings.Contains(u.RawQuery, "scope=openid%20profile%20email%20offline_access%20resource.invoke%20chatgpt.tokens.use.direct"):
		t.Errorf("a first sign-in's host, redirect, and scope: %s", u)
	case form.Get("client_id") != w.f.Client || form.Get("code") != "the-code-"+testutil.Mark || form.Get("redirect_uri") != q.Get("redirect_uri") || form.Get("resource") != chatgpt.Resource || form.Has("client_secret") || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge"):
		t.Errorf("the exchange's form: %v", form)
	}
	rec, raw := w.record(t, "plan")
	if rec.ClientID != w.f.Client || rec.Subject != "sub-1" || rec.Email != "person@example.com" || !rec.PlanUsage || rec.BackgroundUse == nil || !*rec.BackgroundUse || !rec.ConsentAt.Equal(w.at) || !rec.SignedIn.Equal(w.at) || !rec.AccessExpires.Equal(w.at.Add(time.Hour)) || rec.EarliestRefresh.IsZero() || strings.Contains(raw, testutil.Mark) {
		t.Errorf("the record:\n%s", raw)
	}
	record, tokens := w.folder.ChatGPTFiles("plan")
	first, _ := os.ReadFile(tokens)
	_, refresh1 := testutil.Tokens(1)
	if !strings.Contains(string(first), refresh1) || bytes.HasPrefix(first, []byte("age-encryption.org")) {
		t.Errorf("the tokens of a plain folder: %s", first)
	}
	entries, _ := os.ReadDir(filepath.Dir(tokens))
	for _, e := range entries {
		if info, _ := e.Info(); info.Mode() != 0o600 || !strings.Contains(" host-id plan.json plan.tokens plan.lock ", " "+e.Name()+" ") {
			t.Errorf("chatgpt/ holds %s, %v", e.Name(), info.Mode())
		}
	}
	for _, want := range []string{"account openai.plan is signed in as person@example.com (sub-1)", "plan usage granted", "background use consented", record, "plain, in " + tokens, "Set an app limit in ChatGPT's Settings, Usage"} {
		if !strings.Contains(said, want) {
			t.Errorf("the sign-in does not say %q:\n%s", want, said)
		}
	}

	t.Setenv("SSH_CONNECTION", "203.0.113.9 52144 198.51.100.4 22")
	w.f.Edit(func(f *testutil.FakeOpenAI) { f.Scope = "openid profile email offline_access resource.invoke" })
	said, u, err = w.signIn(t, play{paste: true, consent: "-"}, "login", "chatgpt", "plan", "--port", "1999", "--no-background-use")
	if err != nil {
		t.Fatalf("a second sign-in: %v\n%s", err, said)
	}
	q = u.Query()
	var firstTokens credentials.ChatGPTTokens
	_ = json.Unmarshal(first, &firstTokens)
	again, _ := os.ReadFile(filepath.Join(w.folder.Dir, "chatgpt", "host-id"))
	revoked := w.f.Forms("/oauth/revoke")
	switch {
	case len(w.opened) != 1 || !strings.Contains(said, "ssh -L 1999:127.0.0.1:1999 ") || !strings.Contains(said, "paste here the address the browser shows and fails to open, http://127.0.0.1:1999/auth/callback"):
		t.Errorf("over SSH:\n%s", said)
	case q.Get("client_id") != w.f.Client || q.Has("agent_name_hint") || q.Get("id_token_hint") != firstTokens.ID || q.Get("login_hint") != "person@example.com" || q.Has("prompt") || q.Get("redirect_uri") != "http://127.0.0.1:1999/auth/callback":
		t.Errorf("a later sign-in's address: %s", u)
	case string(again) != string(host) || len(revoked) != 1 || revoked[0].Get("token") != refresh1 || revoked[0].Get("client_id") != w.f.Client:
		t.Errorf("the host ID %q then %q, the revocations %v", host, again, revoked)
	case !strings.Contains(said, "warning: the line typed is not the address of the sign-in's answer") || !strings.Contains(said, "no Builder runs on account openai.plan until it is signed in again with consent"):
		t.Errorf("a pasted answer and no consent:\n%s", said)
	}
	if rec, _ := w.record(t, "plan"); rec.ClientID != w.f.Client || rec.PlanUsage || *rec.BackgroundUse {
		t.Errorf("the second record: %+v", rec)
	}
	_, u, err = w.signIn(t, play{consent: "-"}, "login", "chatgpt", "plan", "--consent-background-use")
	if err != nil || u.Query().Get("prompt") != "consent" {
		t.Errorf("a sign-in after a grant without the plan's usage: %v, %s", err, u)
	}
}

// Each answer or token refused keeps nothing: another state, an error, a
// first sign-in's answer with no issued client or the dynamic one, an
// exchange refused, and an ID token of another key, issuer, audience, or
// nonce, or expired. A sign-in as another ChatGPT account than the
// account's is refused, its new tokens revoked and the earlier kept.
func TestAnAnswerOrATokenRefusedKeepsNothing(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	other := testutil.NewFakeOpenAI(t).Key
	for _, c := range []struct {
		what string
		edit func(url.Values)
		fake func(*testutil.FakeOpenAI)
		says string
	}{
		{"another state", func(q url.Values) { q.Set("state", "another") }, nil, "does not carry this sign-in's state"},
		{"an error", func(q url.Values) { q.Del("code"); q.Set("error", "access_denied") }, nil, "OpenAI answered the sign-in with access_denied"},
		{"no issued client", func(q url.Values) { q.Del("client_id") }, nil, "its registration is incomplete"},
		{"the dynamic client", func(q url.Values) { q.Set("client_id", chatgpt.DynamicClient) }, nil, "its registration is incomplete"},
		{"an exchange refused", nil, func(f *testutil.FakeOpenAI) { f.TokenStatus, f.TokenBody = 400, `{"error":"invalid_grant"}` }, "invalid_grant; the code is spent or stale: run the command again; nothing was kept"},
		{"another key", nil, func(f *testutil.FakeOpenAI) { f.SignWith = other }, "the sign-in's ID token is refused: the ID token's signature is not one of OpenAI's keys; nothing was kept"},
		{"another issuer", nil, func(f *testutil.FakeOpenAI) {
			f.Claims = func(c map[string]any) { c["iss"] = "https://auth.example.com" }
		}, "issuer"},
		{"another audience", nil, func(f *testutil.FakeOpenAI) { f.Claims = func(c map[string]any) { c["aud"] = "oaiapp_another" } }, "audience"},
		{"another nonce", nil, func(f *testutil.FakeOpenAI) { f.Claims = func(c map[string]any) { c["nonce"] = "another" } }, "nonce"},
		{"an expired one", nil, func(f *testutil.FakeOpenAI) {
			f.Claims = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }
		}, "expired"},
	} {
		w.f.Edit(func(f *testutil.FakeOpenAI) { f.TokenStatus, f.SignWith, f.Claims = 0, nil, nil })
		if c.fake != nil {
			w.f.Edit(c.fake)
		}
		said, _, err := w.signIn(t, play{edit: c.edit, consent: "yes"}, "login", "chatgpt", "plan")
		if err == nil || !strings.Contains(err.Error(), c.says) || w.kept("plan") {
			t.Errorf("%s: %v, kept %v\n%s", c.what, err, w.kept("plan"), said)
		}
	}
	w.f.Edit(func(f *testutil.FakeOpenAI) { f.TokenStatus, f.SignWith, f.Claims = 0, nil, nil })
	if _, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan"); err != nil {
		t.Fatal(err)
	}
	_, tokens := w.folder.ChatGPTFiles("plan")
	before, _ := os.ReadFile(tokens)
	w.f.Edit(func(f *testutil.FakeOpenAI) { f.Subject, f.Email = "sub-2", "another@example.com" })
	_, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan")
	var kept credentials.ChatGPTTokens
	_ = json.Unmarshal(before, &kept)
	revoked := w.f.Forms("/oauth/revoke")
	if err == nil || !strings.Contains(err.Error(), "the sign-in is as the ChatGPT account another@example.com (sub-2), and account openai.plan was signed in as person@example.com (sub-1), so nothing was kept and its new tokens were revoked: use another account name for another ChatGPT account") || len(revoked) != 1 || revoked[0].Get("token") == kept.Refresh || !strings.HasPrefix(revoked[0].Get("token"), "refresh-token-") {
		t.Errorf("a sign-in as another ChatGPT account: %v, revoked %v", err, revoked)
	}
	if after, _ := os.ReadFile(tokens); string(after) != string(before) {
		t.Error("a sign-in as another ChatGPT account changed the tokens kept")
	}
	if rec, _ := w.record(t, "plan"); rec.Subject != "sub-1" {
		t.Errorf("the record after: %+v", rec)
	}
}

// The consent to background use is no unless yes is typed, whatever else
// is, and each flag answers it with no question; the answer is kept with its
// time; both flags at once are refused.
func TestTheConsentIsNoUnlessYesIsTyped(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	for _, c := range []struct {
		typed string
		flags []string
		yes   bool
	}{{"", nil, false}, {"y", nil, false}, {"no", nil, false}, {" yes ", nil, true}, {"-", []string{"--consent-background-use"}, true}, {"-", []string{"--no-background-use"}, false}} {
		w.at = w.at.Add(time.Minute)
		said, _, err := w.signIn(t, play{consent: c.typed}, append([]string{"login", "chatgpt", "plan"}, c.flags...)...)
		rec, _ := w.record(t, "plan")
		if asked := strings.Contains(said, "May saasy's daemon use this ChatGPT plan for Builder runs it starts on its own, from tickets you schedule"); err != nil || asked != (c.flags == nil) || rec.BackgroundUse == nil || *rec.BackgroundUse != c.yes || !rec.ConsentAt.Equal(w.at) {
			t.Errorf("%q %v: %v, asked %v, %+v\n%s", c.typed, c.flags, err, asked, rec, said)
		}
	}
	if _, err := saasy(t, "login", "chatgpt", "plan", "--consent-background-use", "--no-background-use"); err == nil {
		t.Error("both answers at once are taken")
	}
}

// --remove revokes the refresh token at the discovery document's endpoint,
// removes the tokens, and keeps the client, the identity, and the host ID,
// with the sign-out's time and no consent; an endpoint outside
// https://auth.openai.com/ is sent nothing, and a revocation that fails is
// said, the tokens removed either way; with no sign-in it is refused.
func TestASignOutRevokesAndKeepsTheClientAndIdentity(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	if _, err := saasy(t, "login", "chatgpt", "plan", "--remove"); err == nil || !strings.Contains(err.Error(), "account openai.plan has no sign-in on this machine") {
		t.Errorf("a removal with no sign-in: %v", err)
	}
	host := filepath.Join(w.folder.Dir, "chatgpt", "host-id")
	for _, c := range []struct {
		what, endpoint string
		status         []int
		says           string
	}{
		{"revoked", "https://auth.openai.com/oauth/revoke", nil, "its refresh token was revoked"},
		{"an endpoint elsewhere", "https://elsewhere.example.com/elsewhere/revoke", nil, "which is not under https://auth.openai.com/, so the token was not sent there"},
		{"OpenAI failing", "https://auth.openai.com/oauth/revoke", []int{503, 503, 503, 503}, "the revocation, tried four times, was refused, HTTP 503"},
	} {
		w.f.Edit(func(f *testutil.FakeOpenAI) {
			f.Revocation, f.RevokeStatus = "https://auth.openai.com/oauth/revoke", nil
		})
		if _, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan"); err != nil {
			t.Fatal(err)
		}
		hostID, _ := os.ReadFile(host)
		_, tokens := w.folder.ChatGPTFiles("plan")
		var held credentials.ChatGPTTokens
		raw, _ := os.ReadFile(tokens)
		_ = json.Unmarshal(raw, &held)
		w.f.Edit(func(f *testutil.FakeOpenAI) { f.Revocation, f.RevokeStatus = c.endpoint, c.status })
		sent := len(w.f.Forms("/oauth/revoke"))
		said, err := saasy(t, "login", "chatgpt", "plan", "--remove")
		forms := w.f.Forms("/oauth/revoke")
		rec, _ := w.record(t, "plan")
		_, gone := os.Lstat(tokens)
		after, _ := os.ReadFile(host)
		if err != nil || !strings.Contains(said, c.says) || !os.IsNotExist(gone) || string(after) != string(hostID) || rec.ClientID != w.f.Client || rec.Subject != "sub-1" || rec.Email != "person@example.com" || !rec.SignedOut.Equal(w.at) || rec.BackgroundUse != nil {
			t.Errorf("%s: %v, %+v\n%s", c.what, err, rec, said)
		}
		switch {
		case c.status == nil && c.endpoint == "https://auth.openai.com/oauth/revoke" && (len(forms) != sent+1 || forms[sent].Encode() != (url.Values{"token": {held.Refresh}, "token_type_hint": {"refresh_token"}, "client_id": {w.f.Client}}).Encode()):
			t.Errorf("%s: the revocation's form %v", c.what, forms)
		case c.status == nil && c.endpoint != "https://auth.openai.com/oauth/revoke" && len(w.f.Forms("/elsewhere/revoke")) != 0:
			t.Errorf("%s: the token was sent elsewhere", c.what)
		case c.status != nil && !strings.Contains(said, "warning: the refresh token's revocation was not confirmed") && !strings.Contains(said, "ChatGPT's Settings, Security and login, Sign in with ChatGPT"):
			t.Errorf("%s: not said:\n%s", c.what, said)
		}
	}
}

// No output, log, error, or record of the command holds a token, the code,
// the verifier, or a pasted line: a sign-in by a pasted answer, a sign-in
// over it, a refused exchange whose description quotes them, and a removal,
// each read whole, its JSON too; the earlier ID token is in the address
// alone, as its id_token_hint.
func TestNoOutputOfASignInHoldsASecret(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	var logged syncBuffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(was) })
	var all []string
	run := func(how play, args ...string) {
		said, u, err := w.signIn(t, how, args...)
		all = append(all, said, u.String())
		if err != nil {
			all = append(all, err.Error())
		}
	}
	run(play{paste: true, consent: "yes"}, "login", "chatgpt", "plan")
	run(play{paste: true, consent: "-"}, "login", "chatgpt", "plan", "--json", "--no-background-use")
	_, tokens := w.folder.ChatGPTFiles("plan")
	raw, _ := os.ReadFile(tokens)
	var held credentials.ChatGPTTokens
	_ = json.Unmarshal(raw, &held)
	secrets := []string{held.Access, held.Refresh, held.ID, testutil.Mark}
	for _, form := range w.f.Forms("/api/accounts/oauth/token") {
		secrets = append(secrets, form.Get("code_verifier"))
	}
	w.f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = 400, `{"error":"invalid_request","error_description":"the code the-code-`+testutil.Mark+` and the token `+held.ID+` are not taken"}`
	})
	run(play{paste: true, consent: "yes"}, "login", "chatgpt", "plan")
	said, err := saasy(t, "login", "chatgpt", "plan", "--remove", "--json")
	record, _ := w.record(t, "plan")
	all = append(all, said, logged.String(), record.ClientID, record.Subject)
	if err != nil || len(all) < 8 || !strings.Contains(all[6], "the code's exchange was refused, HTTP 400: invalid_request") {
		t.Fatalf("the runs: %v\n%s", err, strings.Join(all, "\n"))
	}
	_, recordRaw := w.record(t, "plan")
	all = append(all, recordRaw)
	// The earlier ID token is the address's id_token_hint, which OpenAI asks
	// a later sign-in to send by the browser, and is nowhere else.
	hint := regexp.MustCompile(`id_token_hint=[A-Za-z0-9_.-]*`)
	for _, secret := range secrets {
		for _, text := range all {
			if text = hint.ReplaceAllString(text, "id_token_hint=…"); secret != "" && strings.Contains(text, secret) {
				t.Errorf("a secret, %.12s…, is in:\n%s", secret, text)
			}
		}
	}
}

// credentials list and serve status say an openai subscription account's
// sign-in from its record, with no passphrase, in a sealed folder its
// tokens sealed, and never a value; a sign-in over one in a sealed folder
// asks the passphrase, to revoke the earlier, once.
func TestTheListSaysASignInWithNoPassphrase(t *testing.T) {
	w := chatgptWorld(t, config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}, "spare": {Kind: config.AccountSubscription}}})
	if err := w.folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	work, can, open := credentials.WorkFactor, canAsk, unlock
	t.Cleanup(func() { credentials.WorkFactor, canAsk, unlock = work, can, open })
	asked := 0
	credentials.WorkFactor, canAsk = 10, func() bool { return false }
	unlock = func(f credentials.Folder) (*credentials.Key, error) { asked++; return f.OpenKey([]byte(oldPass)) }
	if err := w.folder.Encrypt([]byte(oldPass), nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan"); err != nil {
			t.Fatal(err)
		}
	}
	_, tokens := w.folder.ChatGPTFiles("plan")
	if !sealed(t, tokens) || asked != 1 || len(w.f.Forms("/oauth/revoke")) != 1 {
		t.Errorf("a sign-in in a sealed folder: sealed %v, asked %d times", sealed(t, tokens), asked)
	}
	said, err := saasy(t, "credentials", "list")
	at := w.at.Format(time.RFC3339)
	for _, want := range []string{"sealed and closed", "plan             openai subscription: signed in " + at + " as person@example.com (sub-1), plan usage granted, background use consented " + at, "spare            openai subscription: not signed in, no sign-in recorded; `saasy login chatgpt spare` signs it in"} {
		if err != nil || !strings.Contains(said, want) {
			t.Errorf("the list lacks %q: %v\n%s", want, err, said)
		}
	}
	asJSON, err := saasy(t, "credentials", "list", "--json")
	if err != nil || !strings.Contains(asJSON, `"recorded": true`) || !strings.Contains(asJSON, `"signed_in_now": true`) || strings.Contains(said+asJSON, testutil.Mark) || asked != 1 {
		t.Errorf("the list's JSON, asked %d times: %v\n%s", asked, err, asJSON)
	}
}

// A sign-in or a removal while the account's lock is held, by the daemon's
// renewal among others, is refused naming it, keeping nothing; and the list
// says, by the sign-in's one reader, whether the account's Builders run on
// the plan in the background, and why not with the way out.
func TestASignInRefusedForTheLockNamesTheDaemonsRenewal(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	if err := w.folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	release, err := w.folder.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan"); err == nil || !strings.Contains(err.Error(), "another sign-in or removal of account openai.plan, or the daemon's renewal of it, holds its lock") || w.kept("plan") {
		t.Errorf("a sign-in while the lock is held: %v", err)
	}
	release()
	if _, _, err := w.signIn(t, play{consent: "no"}, "login", "chatgpt", "plan"); err != nil {
		t.Fatal(err)
	}
	if said, err := saasy(t, "credentials", "list"); err != nil || !strings.Contains(said, "no Builder runs on it in the background: background use was refused at its sign-in: `saasy login chatgpt plan` signs it in again and asks for it; answer yes") {
		t.Errorf("the list of a sign-in refused background use: %v\n%s", err, said)
	}
	if _, _, err := w.signIn(t, play{consent: "yes"}, "login", "chatgpt", "plan"); err != nil {
		t.Fatal(err)
	}
	if said, err := saasy(t, "credentials", "list"); err != nil || !strings.Contains(said, "; the sign-in lets its Builders run on the plan in the background") || strings.Contains(said, "; its Builders run") {
		t.Errorf("the list of a sign-in consented: %v\n%s", err, said)
	}
}
