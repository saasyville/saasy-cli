package credentialscmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
)

// chatgptLong is `saasy login chatgpt`'s help.
const chatgptLong = `Sign one of the machine's [accounts.openai.<name>] of kind subscription in
with Sign in with ChatGPT, under the app's name, Saasyville, so that its
Codex Builders run on your ChatGPT plan: the daemon picks their tickets only
while the sign-in is kept and readable, plan usage granted, and your consent
to background use given, and says which is missing otherwise. Run it in your
own terminal: it is refused with no terminal and from a session, and while a
run on the account is in progress.

It listens on 127.0.0.1 alone, port 1456 unless --port names another, for the
browser's answer at http://127.0.0.1:<port>/auth/callback; a port in use is
refused. With a screen it opens the sign-in's address in your browser and
prints it; or, once signed in, paste here the address the browser shows and
fails to open. Over SSH it prints the address, then the paste way first: once
signed in, the browser's last page, at 127.0.0.1, fails to load, which is
expected, and its whole address is pasted here; then the tunnel's command,
ssh -L <port>:127.0.0.1:<port> <user>@<this machine>, the other way, to run
on the machine whose browser you use before you sign in; and after two
minutes with no answer, the paste way once more. Whichever answer comes first
is taken. The wait ends after 15 minutes. The code and a pasted line are
never printed or logged.

The first sign-in on this machine registers Saasyville's client with OpenAI
under the machine's host ID, kept in the credentials folder's chatgpt/host-id
for every account and every later sign-in; a later sign-in reuses the client.
The ID token's signature, issuer, audience, nonce, and expiry are checked
against OpenAI's keys before anything is kept, and a sign-in as another
ChatGPT account than the one the account was signed in as is refused, its new
tokens revoked: use another account name for another ChatGPT account.

Once signed in, it asks whether saasy's daemon may use this ChatGPT plan for
Builder runs it starts on its own, from tickets you schedule. The answer is
no unless you type yes; --consent-background-use answers yes and
--no-background-use no, without the question. The answer and its time are
kept, and with no, no Builder runs on the account until it is signed in again
with consent. Set an app limit in ChatGPT's Settings, Usage, so that
unattended Builders cannot spend the whole plan.

The sign-in is kept in the credentials folder's chatgpt/: <account>.json,
what may be shown and never a token, and <account>.tokens, its access,
refresh, and ID tokens, sealed as a secret is where the folder is sealed.
Where the folder is sealed and the account holds tokens already, it asks the
passphrase first. A sign-in over an earlier one revokes the earlier refresh
token. A sign-in and --remove hold the account's lock, chatgpt/<account>.lock,
alone for their whole length, as the daemon's renewal of the sign-in does,
each refused while another holds it. saasy serve renews the sign-in 15
minutes before its access token expires while a run it started uses the
account, at once after such a run ended on a stale access token, and 7 days
after its last sign-in or renewal otherwise. A run started by hand is not
renewed, whether saasy serve is serving or not: past its access token's
expiry OpenAI refuses its requests and the run ends. A sign-in lifts a hold
on the account's Builders for a sign-in OpenAI refused or for the plan's
usage limit.

--remove revokes the refresh token at the revocation endpoint OpenAI's
discovery document names, and removes the tokens, keeping the issued client,
the identity, and the host ID for a later sign-in. A revocation not confirmed
is said, and the tokens are removed all the same: remove the app's access
yourself in ChatGPT's Settings, Security and login, Sign in with ChatGPT.
The result is printed last, and as JSON with --json.`

// chatgptOptions are the flags of `saasy login chatgpt`.
type chatgptOptions struct {
	port            int
	remove, yes, no bool
}

// The seams of `saasy login chatgpt` the tests stand in for: the terminal's
// input, the loopback listener, the browser's opener, and OpenAI.
var (
	input  = func() io.Reader { return os.Stdin }
	listen = func(address string) (net.Listener, error) { return net.Listen("tcp", address) }
	// openBrowser opens address in the person's browser: open on macOS,
	// xdg-open elsewhere.
	openBrowser = func(address string) error {
		name := "xdg-open"
		if runtime.GOOS == "darwin" {
			name = "open"
		}
		cmd := exec.Command(name, address)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	openAI = chatgpt.NewClient
)

// chatgptCmd is `saasy login chatgpt`.
func chatgptCmd(out *cli.Output) *cobra.Command {
	var o chatgptOptions
	cmd := &cobra.Command{
		Use:   "chatgpt <account>",
		Short: "Sign an openai subscription account in with Sign in with ChatGPT",
		Long:  chatgptLong,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return loginChatGPT(cmd.Context(), out, args[0], o)
		},
	}
	cmd.Flags().IntVar(&o.port, "port", chatgpt.DefaultPort, "the port on 127.0.0.1 the browser's answer comes to")
	cmd.Flags().BoolVar(&o.remove, "remove", false, "revoke the account's refresh token and remove its tokens, keeping its client and identity")
	cmd.Flags().BoolVar(&o.yes, "consent-background-use", false, "answer yes to the daemon's use of the plan for Builder runs, without the question")
	cmd.Flags().BoolVar(&o.no, "no-background-use", false, "answer no to the daemon's use of the plan for Builder runs, without the question")
	cmd.MarkFlagsMutuallyExclusive("consent-background-use", "no-background-use")
	cmd.MarkFlagsMutuallyExclusive("remove", "consent-background-use")
	cmd.MarkFlagsMutuallyExclusive("remove", "no-background-use")
	return cmd
}

// chatgptSignedIn is a sign-in's result: what is kept of it, never a token;
// where; whether its tokens are sealed; and what came of the earlier refresh
// token's revocation, where there was one.
type chatgptSignedIn struct {
	Account string `json:"account"`
	credentials.ChatGPTSignIn
	Record         string `json:"record_path"`
	Tokens         string `json:"tokens_path"`
	Sealed         bool   `json:"tokens_sealed"`
	EarlierRevoked string `json:"earlier_revocation,omitempty"`
}

// chatgptRemoved is a removal's result: whether the refresh token's
// revocation was confirmed, why not where it was not, and what is kept.
type chatgptRemoved struct {
	Account      string `json:"account"`
	Revoked      bool   `json:"revoked"`
	NotConfirmed string `json:"revocation_not_confirmed,omitempty"`
	Record       string `json:"record_path"`
	Tokens       string `json:"tokens_path"`
	credentials.ChatGPTSignIn
}

// loginChatGPT is `saasy login chatgpt`: refused from a session, with no
// terminal, for an account the config lacks among its openai accounts or of
// another kind than subscription, and on a port out of range; the folder made
// for a sign-in, and judged again; then, under the folder's lock shared and
// the account's lock alone, refused while busyOn finds a run on the account,
// the passphrase asked where the folder is sealed and the account holds
// tokens, and the account signed in, or with remove signed out.
func loginChatGPT(ctx context.Context, out *cli.Output, account string, o chatgptOptions) error {
	p, cfg, err := start(ctx, "login", nil)
	if err != nil {
		return err
	}
	if !terminal() {
		return errors.New("saasy login chatgpt is run in your own terminal, its standard input and output a terminal: it shows the sign-in's address and asks for your consent there")
	}
	key := config.AccountKey{Server: config.ServerOpenAI, Name: account}
	acct, ok := cfg.Account(key)
	switch {
	case !ok:
		return fmt.Errorf("the machine's config has no [accounts.%s]: write it, with kind = %q and no secret, then run this again", key, config.AccountSubscription)
	case acct.Kind != config.AccountSubscription:
		return fmt.Errorf("account %s is of kind %s; Sign in with ChatGPT is an openai account of kind %s", key, acct.Kind, config.AccountSubscription)
	case o.port < 1 || o.port > 65535:
		return fmt.Errorf("--port %d is no port: name one from 1 to 65535", o.port)
	}
	folder := credentials.For(p, cfg)
	say := func(s string) { fmt.Fprintln(out.Stderr, out.Color.Dim(s)) }
	if o.remove {
		if there, err := folder.Check(); err != nil || !there {
			return cmp.Or(err, fmt.Errorf("account %s has no sign-in on this machine: the credentials folder %s is not there, so nothing was removed", key, cli.WrittenOut(folder.Dir)))
		}
	} else {
		if err := folder.Make(say); err != nil {
			return err
		}
		// The start's refusals again, a folder Make has just made judged as itself.
		if err := charter.CheckCredentials(ctx, p, cfg); err != nil {
			return err
		}
	}
	folder, release, err := folder.Share(ctx)
	if err != nil {
		return err
	}
	defer release()
	unlockAccount, err := folder.LockChatGPT(account)
	if errors.Is(err, credentials.ErrAccountLocked) {
		return fmt.Errorf("another sign-in or removal of account %s, or the daemon's renewal of it, holds its lock in the credentials folder's chatgpt/, so nothing was signed in or out: run this again once it has ended, a renewal within a minute", key)
	}
	if err != nil {
		return err
	}
	defer unlockAccount()
	if err := busyOn(p, cfg, key); err != nil {
		return err
	}
	s := chatgptSession{out: out, folder: folder, key: key, client: openAI(), say: say}
	if err := s.readEarlier(ctx); err != nil {
		return err
	}
	if o.remove {
		return s.remove(ctx)
	}
	return s.signIn(ctx, o)
}

// chatgptSession is one run of `saasy login chatgpt` on the account key,
// holding its locks: the account's sign-in before it, its record and its
// tokens where it has them.
type chatgptSession struct {
	out     *cli.Output
	folder  credentials.Folder
	key     config.AccountKey
	client  chatgpt.Client
	say     func(string)
	earlier credentials.ChatGPTSignIn
	found   bool
	tokens  credentials.ChatGPTTokens
	held    bool
}

// readEarlier reads the account's sign-in before this one: its record, and
// its tokens where it holds them, the passphrase asked first where the
// folder is sealed.
func (s *chatgptSession) readEarlier(ctx context.Context) error {
	st := s.folder.LookAtChatGPT(ctx, s.key.Name)
	if st.Unread != "" {
		return errors.New(st.Unread)
	}
	s.earlier, s.found = st.ChatGPTSignIn, st.Found
	if !st.Tokens {
		return nil
	}
	sealing, err := s.folder.Sealing()
	if err != nil {
		return err
	}
	if sealing == credentials.Sealed {
		if s.folder.Key, err = unlock(s.folder); err != nil {
			return err
		}
	}
	s.tokens, s.held, err = s.folder.ChatGPTTokens(ctx, s.key.Name)
	return err
}

// signIn signs the account in: the host ID, OpenAI's discovery document, the
// loopback listener, the address shown, the answer taken and checked, the
// code exchanged, the ID token checked, the identity held to the account's,
// the consent asked, the sign-in kept, and the earlier refresh token revoked.
func (s *chatgptSession) signIn(ctx context.Context, o chatgptOptions) error {
	host, err := s.folder.ChatGPTHostID(ctx)
	if err != nil {
		return err
	}
	disc, err := s.client.Discover(ctx)
	if err != nil {
		return fmt.Errorf("%v, so no sign-in was started", err)
	}
	a := chatgpt.NewAttempt(o.port)
	ln, err := listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(o.port)))
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Errorf("port %d on 127.0.0.1 is in use, so the browser's answer cannot come to saasy there: name another with --port", o.port)
	case err != nil:
		return fmt.Errorf("listening on 127.0.0.1:%d for the browser's answer: %v; name another port with --port", o.port, err)
	}
	address := a.AuthorizeURL(host, chatgpt.Earlier{
		ClientID: s.earlier.ClientID, IDToken: s.tokens.ID, Email: s.earlier.Email,
		AskConsent: s.earlier.ClientID != "" && !s.earlier.SignedIn.IsZero() && !s.earlier.PlanUsage,
	})
	lines := readLines(input())
	q, err := a.WaitReminding(ctx, ln, lines, func(said string) { s.out.Warnf("%s", said) }, s.show(address, o.port))
	if err != nil {
		return err
	}
	ans, err := a.Take(q, s.earlier.ClientID)
	if err != nil {
		return err
	}
	got, err := s.client.Exchange(ctx, a, ans)
	if err != nil {
		return fmt.Errorf("%v; nothing was kept", err)
	}
	at := now().UTC().Truncate(time.Second)
	id, err := s.client.Verify(ctx, disc, got.ID, ans.ClientID, a.Nonce, at)
	if err != nil {
		return fmt.Errorf("the sign-in's ID token is refused: %v; nothing was kept", err)
	}
	if s.found && s.earlier.Subject != "" && id.Subject != s.earlier.Subject {
		revoked := "its new tokens were revoked"
		if err := s.client.Revoke(ctx, disc, got.Refresh, ans.ClientID); err != nil {
			revoked = "its new tokens' revocation was not confirmed (" + err.Error() + ")"
		}
		return fmt.Errorf("the sign-in is as the ChatGPT account %s, and account %s was signed in as %s, so nothing was kept and %s: use another account name for another ChatGPT account", who(id.Email, id.Subject), s.key, who(s.earlier.Email, s.earlier.Subject), revoked)
	}
	plan := chatgpt.PlanUsage(cmp.Or(got.Scope, ans.Scope))
	consent, err := s.consent(ctx, o, lines)
	if err != nil {
		return fmt.Errorf("%v; nothing was kept", err)
	}
	asked := now().UTC().Truncate(time.Second)
	rec := credentials.ChatGPTSignIn{
		ClientID: ans.ClientID, Subject: id.Subject, Email: id.Email, PlanUsage: plan,
		BackgroundUse: &consent, ConsentAt: asked, SignedIn: at, EarliestRefresh: got.EarliestRefresh,
	}
	if got.ExpiresIn > 0 {
		rec.AccessExpires = at.Add(time.Duration(got.ExpiresIn) * time.Second)
	}
	sealing, err := s.folder.Sealing()
	if err == nil {
		err = s.folder.KeepChatGPT(ctx, s.key.Name, rec, credentials.ChatGPTTokens{Access: got.Access, Refresh: got.Refresh, ID: got.ID})
	}
	if err != nil {
		return fmt.Errorf("the sign-in could not be kept (%v), and the one before, if any, stays: run this again", err)
	}
	done := chatgptSignedIn{Account: s.key.Name, ChatGPTSignIn: rec, Sealed: sealing == credentials.Sealed}
	done.Record, done.Tokens = s.folder.ChatGPTFiles(s.key.Name)
	if s.held {
		done.EarlierRevoked = "revoked"
		if err := s.client.Revoke(ctx, disc, s.tokens.Refresh, s.earlier.ClientID); err != nil {
			done.EarlierRevoked = "not confirmed: " + err.Error()
			s.out.Warnf("the earlier sign-in's refresh token was not revoked (%s); the new sign-in is kept: remove the earlier access yourself in ChatGPT's Settings, Security and login, Sign in with ChatGPT", err)
		}
	}
	return s.out.Emit(done, func(w io.Writer) { printSignedIn(w, s.out.Color, s.key, done) })
}

// who is a ChatGPT identity in words: its email and its subject.
func who(email, subject string) string {
	if email == "" {
		return subject
	}
	return email + " (" + subject + ")"
}

// printSignedIn is a sign-in's result for a person, never a value.
func printSignedIn(w io.Writer, c cli.Palette, key config.AccountKey, done chatgptSignedIn) {
	plan := c.Green("plan usage granted")
	if !done.PlanUsage {
		plan = c.Yellow("plan usage not granted") + ", which the next sign-in asks for again"
	}
	consent := c.Green("background use consented")
	if !*done.BackgroundUse {
		consent = c.Yellow("background use refused") + ", so no Builder runs on it until it is signed in again with consent"
	}
	kept := "plain"
	if done.Sealed {
		kept = "sealed"
	}
	fmt.Fprintf(w, "account %s is signed in as %s at %s: %s, %s. The sign-in is kept in %s and its tokens, %s, in %s\n", c.Bold(key.String()), cli.WrittenOut(who(done.Email, done.Subject)), done.SignedIn.Format(time.RFC3339), plan, consent, cli.WrittenOut(done.Record), kept, cli.WrittenOut(done.Tokens))
}

// show puts the sign-in's address before the person: with a screen, opened
// in the browser and printed, then the paste way as the other; over SSH,
// printed, then the paste way first, since the browser's last page fails to
// load there and is taken for a failure, then the tunnel's command as the
// other way. Either way a pasted address of the answer is taken. It returns
// the reminder the wait says after a while with no answer: over SSH, the
// paste way once more; with a screen, none.
func (s *chatgptSession) show(address string, port int) (remind func()) {
	p := fmt.Sprintf("%d", port)
	paste := "Or, once signed in, paste here the address the browser shows and fails to open, http://127.0.0.1:" + p + "/auth/callback?…"
	if os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == "" {
		s.say("Sign in, in the browser, with the ChatGPT account whose plan account " + s.key.String() + " stands for; the browser opens this address:")
		fmt.Fprintln(s.out.Stderr, address)
		if err := openBrowser(address); err != nil {
			s.out.Warnf("the browser could not be opened (%v): open the address yourself", err)
		}
		s.say(paste)
		return nil
	}
	name := "<you>"
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	s.say("Open this address in the browser of the machine you work at, and sign in with the ChatGPT account whose plan account " + s.key.String() + " stands for:")
	fmt.Fprintln(s.out.Stderr, address)
	paste = "Once signed in, the browser's last page, at 127.0.0.1:" + p + ", fails to load, which is expected: paste here the address the browser shows and fails to open, http://127.0.0.1:" + p + "/auth/callback?…, whole, and press Enter."
	s.say(paste)
	s.say("Or carry the browser's answer here with this tunnel, run on that machine before you sign in, the browser's answer then reaching saasy by itself:")
	fmt.Fprintf(s.out.Stderr, "ssh -L %s:127.0.0.1:%s %s@%s\n", p, p, name, config.Machine())
	return func() { s.say("No answer yet. " + paste) }
}

// consent is the answer to whether saasy's daemon may use the plan for
// Builder runs it starts on its own: a flag's, or the person's to the
// question, no unless yes is typed. Lines typed before the question are
// dropped first. A no is said with what it costs.
func (s *chatgptSession) consent(ctx context.Context, o chatgptOptions, lines <-chan string) (bool, error) {
	limit := "Set an app limit in ChatGPT's Settings, Usage, so that unattended Builders cannot spend the whole plan."
	yes := o.yes
	switch {
	case o.yes:
		s.say("Background use: yes, by --consent-background-use. " + limit)
	case o.no:
		s.say("Background use: no, by --no-background-use.")
	default:
		for drained := false; !drained; {
			select {
			case <-lines:
			default:
				drained = true
			}
		}
		fmt.Fprintf(s.out.Stderr, "May saasy's daemon use this ChatGPT plan for Builder runs it starts on its own, from tickets you schedule, with no one at the terminal? %s Type yes to consent; anything else is no: ", limit)
		select {
		case line, open := <-lines:
			yes = open && strings.EqualFold(strings.TrimSpace(line), "yes")
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if !yes {
		s.say("No: the sign-in is kept, and no Builder runs on account " + s.key.String() + " until it is signed in again with consent.")
	}
	return yes, nil
}

// readLines is the terminal's lines, one at a time, for as long as it has
// any: the answer pasted, then the consent's.
func readLines(r io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		scan := bufio.NewScanner(r)
		scan.Buffer(make([]byte, 4096), 64<<10)
		for scan.Scan() {
			lines <- scan.Text()
		}
	}()
	return lines
}

// remove signs the account out: its refresh token revoked at the discovery
// document's revocation endpoint, a revocation not confirmed said, and its
// tokens removed all the same; its record kept with its client, its
// identity, and the sign-out's time, and no consent.
func (s *chatgptSession) remove(ctx context.Context) error {
	if !s.found {
		return fmt.Errorf("account %s has no sign-in on this machine, so nothing was removed", s.key)
	}
	r := chatgptRemoved{Account: s.key.Name}
	r.Record, r.Tokens = s.folder.ChatGPTFiles(s.key.Name)
	if !s.held {
		r.ChatGPTSignIn = s.earlier
		return s.out.Emit(r, func(w io.Writer) {
			fmt.Fprintf(w, "account %s holds no tokens, signed out already, so nothing was revoked or removed; %s keeps its client and identity\n", s.out.Color.Bold(s.key.String()), cli.WrittenOut(r.Record))
		})
	}
	disc, err := s.client.Discover(ctx)
	if err == nil {
		err = s.client.Revoke(ctx, disc, s.tokens.Refresh, s.earlier.ClientID)
	}
	r.Revoked = err == nil
	if err != nil {
		r.NotConfirmed = err.Error()
		s.out.Warnf("the refresh token's revocation was not confirmed (%s); the tokens are removed all the same: remove the app's access yourself in ChatGPT's Settings, Security and login, Sign in with ChatGPT", err)
	}
	r.ChatGPTSignIn = credentials.ChatGPTSignIn{ClientID: s.earlier.ClientID, Subject: s.earlier.Subject, Email: s.earlier.Email, SignedOut: now().UTC().Truncate(time.Second)}
	if err := s.folder.ForgetChatGPT(ctx, s.key.Name, r.ChatGPTSignIn); err != nil {
		return err
	}
	return s.out.Emit(r, func(w io.Writer) {
		did := "its refresh token was revoked"
		if !r.Revoked {
			did = "its refresh token's revocation was not confirmed"
		}
		fmt.Fprintf(w, "account %s is signed out: %s, and %s is removed; %s keeps its client and identity, and chatgpt/host-id stays, for a later sign-in\n", s.out.Color.Bold(s.key.String()), did, cli.WrittenOut(r.Tokens), cli.WrittenOut(r.Record))
	})
}
