// Package credentialscmd is `saasy login claude` and `saasy login chatgpt`,
// and `saasy credentials list`, `encrypt`, and `decrypt`, the commands of the
// machine's logins and
// of its credentials folder, which ask for its passphrase here (passphrase).
// It is apart from credentials because it opens every project's charter for
// the start's refusals and reads the run's secrets, and both charter and run
// import credentials, as templatescmd is apart from templates.
package credentialscmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/run"
)

// RegisterCommands adds `login claude` and `login chatgpt`, and `credentials
// list`, `encrypt`, and `decrypt`.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	// Every command here but the logins reads the secrets it lists at its
	// start (start), and carries the annotation itself: the root reads the
	// running command's own.
	own := map[string]string{cli.OwnSecrets: "read at its start"}
	var signOut bool
	// It reads no secret: the root takes every account's out before it starts.
	claude := &cobra.Command{
		Use:   "claude <account>",
		Short: "Sign a subscription account's folder in by Claude Code's own sign-in",
		Long: `Sign in the folder of one of the machine's [accounts.anthropic.<name>] of
kind subscription, logins/claude/<account>/ under saasy's root, which its
Claude Builders run on: made 0700, with each folder from saasy's root down to
it, where it is not there, and refused where any is a link or not a folder.

It is refused, and so is --remove, while logins/ holds a folder of the layout
before logins/claude/, which kept each account's folder directly in logins/:
a folder there holding Claude Code's own files at its top, .claude.json or
.credentials.json, logins/claude/ itself among them. saasy moves none: remove
it by hand, and remove its login on claude.ai (Settings > Account, "Where
you're logged in"), since a login left in it stays live at Anthropic until it
is signed out; saasy credentials list names each, and each leftover file of
its times or its lock.

Run it in your own terminal: it is refused with no terminal, and from a
session. It runs the pinned Claude Code's ` + "`claude auth login`" + ` with
CLAUDE_CONFIG_DIR the folder, inside the sandbox runtime, opening the folder
whole, the CLI's own folder to read, and a temporary folder of its own,
reaching api.anthropic.com, claude.ai, and platform.claude.com alone, with a
terminal and local listening for the browser's callback, and an environment
of its own. Open the address it prints, and sign in with the Claude account
the account's Builders run on; the browser may ask for claude.ai's own
sign-in first. The runtime refuses the keychain, so Claude Code keeps the
login in the folder's .credentials.json. The login ends about four weeks
after a sign-in, whatever its renewals, so the sign-in is a monthly one.

Over a login there already, the folder's login file a plain file, it first
signs that login out with ` + "`claude auth logout`" + `, inside a boundary opening the
login's names alone, so that the earlier login ends at Anthropic instead of
staying live on the Claude account; a sign-out that succeeds removes the
time recorded with it. A sign-out that fails is said, and the sign-in goes
on: the earlier login may then stay live until it ends or you remove it on
claude.ai (Settings > Account). The sign-out reads nothing and runs in a
session of its own, with no terminal, so the terminal cannot stop it and a
Ctrl-C during it stops saasy, which ends it and the command with no sign-in,
the earlier login perhaps ended and perhaps not; what it prints still shows.
A sign-in that fails after a sign-out leaves the account with no login until
a sign-in succeeds.

The sign-in and --remove hold the account's lock,
logins/claude/<account>.saasy-lock, alone from before they touch the
account's folder until they end, after the
command's checks of the config, the terminal, and the pins, and are refused
while a run on the account is in progress, its gate included, naming the run
where its lock says it, or while a run that has not yet claimed its ticket
holds the account's lock: each run on the account shares the lock until its
session has ended, since the sign-out ends the login the run uses. While
they hold it, no run on the account starts.

Once the folder holds a login file that is not the one it held as the
sign-in started, saasy writes the time the sign-in finished beside the
folder, logins/claude/<account>.signed-in, and never the login, which it never
opens: a sign-in stopped at the browser's wait records none. From 25 days
after that time, saasy serve status, saasy credentials list, and saasy
charter status say the account needs a sign-in, as they do of a folder with
no time recorded or no login file. A refused login holds the account's
Builders until a sign-in after the refusal is recorded.

--remove signs the folder out with ` + "`claude auth logout`" + `, inside a
boundary opening the login's names alone, where the folder holds its login
file as a plain file, and skips the sign-out where it holds none; then it
removes the folder, its sign-in time, and the time of a sign-out with no
sign-in after it. A sign-out that fails or that you stop with Ctrl-C keeps
them all, and a folder that cannot be removed whole keeps what is left of it
and its times. The result, the sign-in's or the removal's, is printed last,
and as JSON with --json.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return loginClaude(cmd.Context(), out, args[0], signOut)
		},
	}
	claude.Flags().BoolVar(&signOut, "remove", false, "remove the account's folder and its sign-in and sign-out times, its login signed out first where the folder holds one")
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Sign a named account in: Claude Code's own sign-in, or Sign in with ChatGPT",
		Long: `Sign one of the machine's named accounts of kind subscription in, in your own
terminal: claude, an anthropic account's folder by Claude Code's own sign-in;
chatgpt, an openai account by Sign in with ChatGPT, kept in the credentials
folder's chatgpt/.`,
	}
	loginCmd.AddCommand(claude, chatgptCmd(out))

	list := &cobra.Command{
		Use:         "list",
		Annotations: own,
		Short:       "List the secrets saasy finds and the accounts, by name and never by value",
		Long: `List each secret saasy can find, by its name and where it comes from: the
environment, its _FILE variable, or the credentials folder's secrets/, in that
order, the first found winning. Then it lists every account of the config, by
server and then by name, with its server and kind, and for an anthropic one
of kind subscription its folder, whether the folder holds its login file,
looked at and never opened, the sign-in saasy login claude last recorded or
none, and, from 25 days after that sign-in, with none recorded, with one that
cannot be read, or with no login file, that the account needs a sign-in. For
an openai one of kind subscription it says its Sign in with ChatGPT from the
credentials folder's chatgpt/: the ChatGPT account it is signed in as,
whether plan usage was granted, the consent to background use and its time,
the sign-in's time, its last renewal and the next one due, and whether the
sign-in lets its Builders run on the plan in the background, why not and how
to mend it where it does not, whether the daemon runs them being its own, which
saasy serve status says, its tokens read to judge it where the folder is plain or open,
and said sealed and not judged where it is closed; or "not signed in" where
it holds no tokens. Last, it warns
of each Claude login of the layout before logins/claude/ left directly in
logins/ under saasy's root, a folder holding Claude Code's own files or a
file of an account's times or lock, with how to clear it. It never prints a
value, a token, or any part of one.

The secrets it lists are those the hosts and the config's accounts name, and
saasy's reviewer App's key, SAASY_GITHUB_REVIEWER_KEY, found in the folder
alone, since saasy serve alone reads its variables, and no other file of
secrets/. It says whether the folder is plain, sealed and
open, or sealed and closed. Where it is sealed it asks for the passphrase on a
terminal; with none, it lists each of those secrets that the folder holds
sealed as such, by its name.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return listAll(cmd.Context(), out) },
	}
	var change bool
	encrypt := &cobra.Command{
		Use:         "encrypt",
		Annotations: own,
		Short:       "Seal the credentials folder under a passphrase, or seal what is plain in it",
		Long: `Turn encryption at rest on for the machine's credentials folder: make a random
age key of the hybrid kind, keep it at the folder's top sealed under a
passphrase you type twice, at least fifteen characters, as key.age, with its
public half beside it in plain, key.pub; then seal each file of secrets/ named
as a secret is (upper-case letters, digits, and underscores, at most 64, the
first a letter), and each sign-in's tokens of chatgpt/, <account>.tokens, to
the public half. A file of another name there is left as it is, and nothing
else in the folder is read or sealed.

From then on sealing a file needs the public half alone, and a read the
passphrase: saasy serve asks at its start, run and review for a sealed secret
they take, and credentials list.

Run again on a sealed folder, it asks nothing and seals what is plain, a file
added since or what a run cut short left. Every run first removes the files
saasy's writes left under their temporary names in secrets/, in chatgpt/, and
at the folder's top when they were cut short, each said. --change-passphrase asks
for the passphrase and then a new one, twice, and writes the key file alone
again.

It is run in your own terminal, never from a session. It holds the folder's
lock alone for its whole run, and is refused at once while saasy serve, which
holds it for as long as it runs, or another command reading or writing the
folder holds it; --change-passphrase shares it, and runs beside a daemon.
saasy never stores, makes, or prints a passphrase.

` + forgotten,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return encryptFolder(cmd.Context(), out, change) },
	}
	encrypt.Flags().BoolVar(&change, "change-passphrase", false, "ask for the passphrase and a new one, and seal the key under the new one")
	decrypt := &cobra.Command{
		Use:         "decrypt",
		Annotations: own,
		Short:       "Turn the credentials folder's encryption off",
		Long: `Turn encryption at rest off: ask for the passphrase, write every sealed
secret and sign-in's tokens back in plain, and only then remove the key's two
files, key.age and
key.pub. Run again after it was cut short, it finishes;
every run first removes the files saasy's writes left under their temporary
names, as encrypt does. It is run in your own terminal, never from a session,
and holds the folder's lock alone, as encrypt does.

` + forgotten,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return decryptFolder(cmd.Context(), out) },
	}
	creds := &cobra.Command{
		Use:   "credentials",
		Short: "Work with the machine's credentials folder",
		Long: `Work with the machine's credentials folder: the fixed secrets of its
secrets/, and the Sign in with ChatGPT sign-ins of its chatgpt/, which saasy
login chatgpt keeps; list them by name and never by value, and turn their
encryption at rest on or off.`,
	}
	creds.AddCommand(list, encrypt, decrypt)
	root.AddCommand(loginCmd, creds)
}

// forgotten is what a forgotten passphrase costs, for the help of encrypt and
// decrypt.
const forgotten = `A forgotten passphrase loses every sealed secret: nothing opens them without
it. Remove by hand key.age, key.pub, and each sealed file of secrets/; then
write each fixed secret again.`

// The seams the tests stand in for: whether standard input and output are a
// terminal, how the pinned Claude Code is run, the clock a sign-in's time is
// read from, and how the passphrase is asked: whether there is a terminal to
// ask at, the key opened (passphrase.Unlock), and a new passphrase
// (passphrase.AskNew).
var (
	terminal  = func() bool { return isTerminal(os.Stdin) && isTerminal(os.Stdout) }
	runClaude = func(b credentials.ClaudeBoundary) (signIn, signOut func(ctx context.Context, folder string) error) {
		return b.SignIn, b.SignOut
	}
	now    = time.Now
	canAsk = passphrase.Terminal
	unlock = func(f credentials.Folder) (*credentials.Key, error) { return passphrase.Unlock(f, passphrase.Tries) }
	askNew = passphrase.AskNew
)

// isTerminal asks the file whether it is a terminal, by its settings: a
// character device such as /dev/null has none.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	return err == nil
}

// start is what every command here opens with: refused from a session, the
// machine's config, read reading what it lists of the environment where it
// is not nil, every account's secret taken out of saasy's own environment
// with its _FILE variable before anything is started, and the start's
// refusals for the folder, which ask Time Machine's tool.
func start(ctx context.Context, what string, read func(*config.Config) error) (config.Paths, *config.Config, error) {
	if v := os.Getenv(config.EnvSession); v != "" {
		return config.Paths{}, nil, fmt.Errorf("saasy %s is not run from a session (%s is set): run it in your own terminal", what, config.EnvSession)
	}
	root, err := config.Root()
	if err != nil {
		return config.Paths{}, nil, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return p, nil, err
	}
	if read != nil {
		if err := read(cfg); err != nil {
			return p, cfg, err
		}
	}
	if err := run.ScrubAccounts(cfg.AccountSecrets()); err != nil {
		return p, cfg, err
	}
	return p, cfg, charter.CheckCredentials(ctx, p, cfg)
}

// loginClaude is `saasy login claude`: refused from a session, with no
// terminal, for an account the config lacks among its anthropic accounts or
// that is not of kind subscription, with no pin, and while the logins folder
// holds a login folder of the layout before logins/claude/
// (credentials.RefuseOldLogins); the pinned CLI and runtime verified; then,
// under the account's lock, refused while a run holds it or busyOn finds one,
// naming the runs it finds, the folder signed in, its earlier login signed
// out first where it holds its login file, or with remove removed, signed out
// first where it holds its login file.
func loginClaude(ctx context.Context, out *cli.Output, account string, remove bool) error {
	p, cfg, err := start(ctx, "login", nil)
	if err != nil {
		return err
	}
	if !terminal() {
		return errors.New("saasy login claude is run in your own terminal, its standard input and output a terminal: Claude Code's sign-in prints its address and asks for its code there")
	}
	key := config.AccountKey{Server: config.ServerAnthropic, Name: account}
	acct, ok := cfg.Account(key)
	switch {
	case !ok:
		return fmt.Errorf("the machine's config has no [accounts.%s]: write it, with kind = %q, then run this again", key, config.AccountSubscription)
	case acct.Kind != config.AccountSubscription:
		return fmt.Errorf("account %s is of kind %s; Claude Code's own login in an account's folder is an account of kind %s", account, acct.Kind, config.AccountSubscription)
	case cfg.Pin == nil:
		return errors.New("this machine has no pin: `saasy pin set` with Claude Code installed pins it, and a sign-in runs the pinned copy alone")
	}
	// A login of the layout before logins/claude/, which nothing moves, is
	// cleared by a person before any account is signed in or removed.
	if err := credentials.RefuseOldLogins(p); err != nil {
		return err
	}
	if err := pin.VerifyClaude(p, *cfg.Pin); err != nil {
		return err
	}
	if err := pin.VerifyRuntime(*cfg.Pin); err != nil {
		return err
	}
	at := map[string]string{}
	home, _ := os.UserHomeDir()
	for name, path := range map[string]string{"home": home, "root": p.Root, "folder": credentials.For(p, cfg).Dir} {
		if at[name], err = policy.TrueLocation(path); err != nil {
			return err
		}
	}
	who, err := user.Current()
	if err != nil {
		return fmt.Errorf("the user's login name, which Claude Code's sign-in is given: %w", err)
	}
	signIn, signOut := runClaude(credentials.ClaudeBoundary{
		Claude: cfg.Pin.Claude.Path, Runtime: policy.Runtime{Node: cfg.Pin.Node.Path, File: cfg.Pin.Runtime.Path},
		Home: at["home"], Root: at["root"], Credentials: at["folder"], User: who.Username,
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
	})
	c := credentials.ClaudeSignIn{
		Paths: p, Account: account, SignIn: signIn, SignOut: signOut, Now: now,
		Say:  func(s string) { fmt.Fprintln(out.Stderr, out.Color.Dim(s)) },
		Warn: func(s string) { out.Warnf("%s", s) },
	}
	busy := func() error { return busyOn(p, cfg, key) }
	if remove {
		r, err := c.Remove(ctx, busy)
		if err != nil {
			return err
		}
		return out.Emit(r, func(w io.Writer) {
			did := "held no login file, so nothing was signed out"
			if r.SignedOut {
				did = "was signed out"
			}
			fmt.Fprintf(w, "account %s's folder %s %s; it, its sign-in time %s, and its sign-out time %s are removed\n", out.Color.Bold(account), r.Folder, did, r.TimeFile, r.SignOutFile)
		})
	}
	done, err := c.Login(ctx, busy)
	if err != nil {
		return err
	}
	return out.Emit(done, func(w io.Writer) {
		before := ""
		switch {
		case done.SignedOut:
			before = " Its earlier login was signed out first."
		case done.SignOutFailed != "":
			before = " Its earlier login could not be signed out, and may stay live on the Claude account until it ends or you remove it on claude.ai (Settings > Account)."
		}
		fmt.Fprintf(w, "account %s is signed in: Claude Code keeps its login in %s, signed in %s.%s Its login ends about four weeks after a sign-in: sign in again by %s with `saasy login claude %s`\n", out.Color.Bold(account), done.Login, done.SignedIn.Format(time.RFC3339), before, done.AgainBy, account)
	})
}

// busyOn refuses, naming them, the runs on this machine that may be on the
// subscription account key: each that holds its own lock in any
// project of the config whose record, this machine's copy in its run
// directory, names the account on its server, a run on the other server's
// account of the same name being on another account, and each that holds one
// with no record that can be read yet, as before its claim, whose account is
// not known. A lock that cannot be probed or read, or whose line names another
// run than its file is named for, is taken for such a run's.
// It is asked every time, the account's lock held or not
// (credentials.ClaudeSignIn's lock): a run holds its own lock until its end
// is written, past the share of the account's lock it lets go when its
// launch returns.
func busyOn(p config.Paths, cfg *config.Config, key config.AccountKey) error {
	account := key.Name
	var going []string
	for _, project := range cfg.ProjectNames() {
		listed, err := run.RunLocks(p, project)
		if err != nil {
			return fmt.Errorf("the run locks of project %s could not be listed (%v), so whether a run on account %s is going is not known; nothing was signed out", project, err, account)
		}
		for _, lock := range listed {
			of := fmt.Sprintf("of builder %s of project %s", lock.Builder, project)
			who := "a run " + of
			if lock.RunID != "" {
				who = "run " + lock.RunID + " " + of
			}
			look := run.LookAtLock(lock.Path)
			switch look.State {
			case locks.Free:
				continue
			case locks.NotKnown:
				going = append(going, fmt.Sprintf("%s, whose lock could not be read (%v)", who, look.Err))
				continue
			case locks.Held:
			}
			holder, err := lock.Holder(look.Line)
			if err = cmp.Or(look.Err, err); err != nil {
				going = append(going, fmt.Sprintf("%s, whose lock's line could not be read (%v)", who, err))
				continue
			}
			who = "run " + holder.RunID + " " + of
			rec, err := run.Kept(p, holder.RunID)
			switch {
			case err != nil:
				going = append(going, who+", whose record names no account yet")
			case run.RecordAccount(rec) == key:
				going = append(going, who)
			}
		}
	}
	if len(going) == 0 {
		return nil
	}
	return fmt.Errorf("a run on account %s may be going on this machine, so the account is neither signed in nor removed, and nothing was signed out: %s. Run this again once it has ended", key.Name, strings.Join(going, "; "))
}

// turnStart is what encrypt and decrypt open with: start's, a credentials
// folder that holds key.pub alone taken (the start's last refusal, which a
// turn cut short leaves and the turn finishes), and a terminal to ask at.
func turnStart(ctx context.Context, what string) (config.Paths, *config.Config, credentials.Folder, error) {
	p, cfg, err := start(ctx, what, nil)
	if err := finishable(err); err != nil {
		return p, cfg, credentials.Folder{}, err
	}
	if !canAsk() {
		return p, cfg, credentials.Folder{}, fmt.Errorf("saasy %s is run in your own terminal, which it asks for the passphrase at: there is none here (/dev/tty cannot be opened)", what)
	}
	return p, cfg, credentials.For(p, cfg), nil
}

// finishable is the start's refusal err, nil where it is the one a turn
// finishes: a folder that holds key.pub alone, which the start says last.
func finishable(err error) error {
	var half *credentials.HalfKeyError
	if errors.As(err, &half) && half.Finishable() {
		return nil
	}
	return err
}

// encryptFolder is `credentials encrypt`: under the folder's lock alone,
// taken first and held to its end, which a daemon or another command holding
// it refuses at once.
func encryptFolder(ctx context.Context, out *cli.Output, change bool) error {
	p, cfg, folder, err := turnStart(ctx, "credentials encrypt")
	if err != nil {
		return err
	}
	say := func(s string) { fmt.Fprintln(out.Stderr, out.Color.Dim(s)) }
	if change {
		return changePassphrase(ctx, folder, say)
	}
	if err := folder.Make(say); err != nil {
		return err
	}
	// The start's refusals again, a folder Make has just made judged as itself.
	if err := finishable(charter.CheckCredentials(ctx, p, cfg)); err != nil {
		return err
	}
	folder, release, err := folder.Alone()
	if err != nil {
		return err
	}
	defer release()
	sealing, err := folder.Sealing()
	if err != nil {
		return err
	}
	if sealing == credentials.Sealed {
		// Asks nothing: what is plain is sealed with the public half alone.
		if err := folder.Encrypt(nil, say); err != nil {
			return err
		}
		say(fmt.Sprintf("every secret of the credentials folder %s is sealed", cli.WrittenOut(folder.Dir)))
		return nil
	}
	pass, err := askNew("Passphrase of the credentials folder")
	if err != nil {
		return err
	}
	defer clear(pass)
	if err := folder.Encrypt(pass, say); err != nil {
		return err
	}
	say(fmt.Sprintf("the credentials folder %s is sealed: its key is %s, sealed under the passphrase, and its public half %s; every secret in it is sealed to it", cli.WrittenOut(folder.Dir), cli.WrittenOut(filepath.Join(folder.Dir, "key.age")), cli.WrittenOut(filepath.Join(folder.Dir, "key.pub"))))
	return nil
}

// changePassphrase is `credentials encrypt --change-passphrase`: under the
// folder's lock, shared, so that it runs beside a daemon, the key opened with
// the passphrase and sealed under a new one asked twice, the key file alone
// written again.
func changePassphrase(ctx context.Context, folder credentials.Folder, say func(string)) error {
	folder, release, err := folder.Share(ctx)
	if err != nil {
		return err
	}
	defer release()
	sealing, err := folder.Sealing()
	if err != nil {
		return err
	}
	if sealing != credentials.Sealed {
		return fmt.Errorf("the credentials folder %s is not sealed, so it has no passphrase to change: `saasy credentials encrypt` seals it", cli.WrittenOut(folder.Dir))
	}
	if folder.Key, err = unlock(folder); err != nil {
		return err
	}
	pass, err := askNew("New passphrase")
	if err != nil {
		return err
	}
	defer clear(pass)
	if err := folder.Rekey(pass); err != nil {
		return err
	}
	say("the credentials folder's key is sealed under the new passphrase; every other file is as it was")
	return nil
}

// decryptFolder is `credentials decrypt`, under the folder's lock alone as
// encrypt is.
func decryptFolder(ctx context.Context, out *cli.Output) error {
	_, _, folder, err := turnStart(ctx, "credentials decrypt")
	if err != nil {
		return err
	}
	folder, release, err := folder.Alone()
	if err != nil {
		return err
	}
	defer release()
	sealing, err := folder.Sealing()
	if err != nil {
		return err
	}
	if sealing == credentials.Sealed {
		if folder.Key, err = unlock(folder); err != nil {
			return err
		}
	}
	say := func(s string) { fmt.Fprintln(out.Stderr, out.Color.Dim(s)) }
	if err := folder.Decrypt(say); err != nil {
		return err
	}
	say(fmt.Sprintf("the credentials folder %s is plain: every secret in it is, and it holds no key", cli.WrittenOut(folder.Dir)))
	return nil
}

// listing is what `credentials list` prints. Sealing is how the folder
// stands: plain, sealed and open, or sealed and closed.
type listing struct {
	Folder  string       `json:"folder"`
	Sealing string       `json:"sealing"`
	Secrets []run.Source `json:"secrets"`
	// Accounts are every account of the config, by server and then by name.
	Accounts []accountListed `json:"accounts"`
	// OldLogins are the warnings of the Claude logins of the layout before
	// logins/claude/ left in the logins folder (credentials.OldLogins).
	OldLogins []string `json:"old_logins"`
}

// accountListed is one account of the config: its server and kind, and for
// an anthropic subscription account where its sign-in stands, its folder and
// login file looked at and never opened (credentials.LookAtSignIn); for an
// openai one its Sign in with ChatGPT as its one reader judges it, its
// tokens read where the folder is plain or open and said sealed where it is
// closed (credentials.Folder.MayRunInBackground).
type accountListed struct {
	Name   string `json:"name"`
	Server string `json:"server"`
	Kind   string `json:"kind"`
	*credentials.SignInState
	ChatGPT *credentials.ChatGPTState `json:"chatgpt,omitempty"`
}

func listAll(ctx context.Context, out *cli.Output) error {
	// Where each secret is found in the environment, read before the start
	// takes every account's out: the hosts' (SecretsFromEnv), and the
	// accounts' by the names the config gives them, on either server, a
	// Builder's login among them.
	var sources []run.Source
	var secrets run.Secrets
	p, cfg, err := start(ctx, "credentials list", func(cfg *config.Config) error {
		sources = run.SecretSources()
		var err error
		if secrets, err = run.SecretsFromEnv(); err != nil {
			return err
		}
		return secrets.AccountsFromEnv(cfg.AccountSecrets(), &sources)
	})
	if err != nil {
		return err
	}
	// Read under the folder's lock, shared, so that no turn runs beside it.
	folder, release, err := credentials.For(p, cfg).Share(ctx)
	if err != nil {
		return err
	}
	defer release()
	l := listing{Folder: folder.Dir, Sealing: "plain", Accounts: []accountListed{}}
	// A sealed folder is opened on a terminal, and listed closed with none.
	sealing, err := folder.Sealing()
	if err != nil {
		return err
	}
	if sealing == credentials.Sealed {
		l.Sealing = "sealed and closed"
		if canAsk() {
			if folder.Key, err = unlock(folder); err != nil {
				return err
			}
			l.Sealing = "sealed and open"
		}
	}
	// The reviewer App's key from the folder alone: its variables are serve's
	// to read, and this command's start took them out unread.
	l.Secrets = append(sources, run.Source{Name: run.EnvGitHubReviewerKey, From: run.FromNowhere})
	if err := secrets.FromFolder(&folder, l.Secrets, nil); err != nil {
		return err
	}
	if reviewer := &l.Secrets[len(l.Secrets)-1]; reviewer.From == run.FromNowhere {
		reviewer.From = run.FromServeAlone
	}
	at := now()
	for _, key := range cfg.AccountKeys() {
		acct, _ := cfg.Account(key)
		listed := accountListed{Name: key.Name, Server: key.Server, Kind: acct.Kind}
		switch {
		case acct.Kind == config.AccountSubscription && key.Server == config.ServerAnthropic:
			st := credentials.LookAtSignIn(p, key.Name, at)
			listed.SignInState = &st
		case acct.Kind == config.AccountSubscription:
			st := folder.MayRunInBackground(ctx, key.Name)
			listed.ChatGPT = &st
		}
		l.Accounts = append(l.Accounts, listed)
	}
	l.OldLogins = credentials.OldLoginWarnings(p)
	return out.Emit(l, func(w io.Writer) { printListing(w, out.Color, l) })
}

func printListing(w io.Writer, c cli.Palette, l listing) {
	fmt.Fprintf(w, "%s %s, %s\n", c.Dim("folder"), l.Folder, l.Sealing)
	fmt.Fprintln(w, "secrets")
	for _, s := range l.Secrets {
		from := s.From
		if from == run.FromNowhere {
			from = c.Dim(from)
		}
		fmt.Fprintf(w, "  %s %s\n", c.Bold(fmt.Sprintf("%-28s", s.Name)), from)
	}
	fmt.Fprintln(w, "accounts")
	if len(l.Accounts) == 0 {
		fmt.Fprintln(w, "  "+c.Dim("none"))
	}
	for _, a := range l.Accounts {
		fmt.Fprintf(w, "  %s %s %s", c.Bold(fmt.Sprintf("%-16s", a.Name)), a.Server, a.Kind)
		if st := a.SignInState; st != nil {
			file, signed := c.Red("no login file"), c.Yellow("signed in: none recorded")
			if st.LoginFile {
				file = c.Green("its login file there")
			}
			if !st.SignedIn.IsZero() {
				signed = "signed in " + st.SignedIn.Format(time.RFC3339)
			}
			fmt.Fprintf(w, ": folder %s, %s, %s", cli.WrittenOut(st.Folder), file, signed)
			if st.Unread != "" {
				fmt.Fprintf(w, " (%s)", cli.WrittenOut(st.Unread))
			}
			if st.Warning != "" {
				fmt.Fprintf(w, "\n    %s %s", c.Yellow("warning:"), cli.WrittenOut(st.Warning))
			}
		}
		if st := a.ChatGPT; st != nil {
			fmt.Fprintf(w, ": %s", cli.WrittenOut(st.Said(a.Name)))
		}
		fmt.Fprintln(w)
	}
	for _, said := range l.OldLogins {
		fmt.Fprintf(w, "%s %s\n", c.Yellow("warning:"), cli.WrittenOut(said))
	}
}
