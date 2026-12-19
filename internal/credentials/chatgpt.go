package credentials

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/config"
)

// Sign in with ChatGPT's sign-ins are kept in the folder's chatgpt/, 0700,
// beside secrets/: the machine's one host ID (hostIDFile), plain, which OpenAI
// asks an app to keep for the host across every sign-out; and for each openai
// account of kind subscription what may be shown of its sign-in,
// <account>.json, plain and holding no token (ChatGPTSignIn), its three
// tokens, <account>.tokens, kept as a secret is, sealed to the folder's public
// half where the folder is sealed (ChatGPTTokens), and its lock,
// <account>.lock, which a sign-in, a removal, and the daemon's renewal hold
// alone (LockChatGPT). Every file is written whole by a temporary file, a
// sync, and a rename, under the folder's lock shared, as every other read and
// write of the folder.
//
// The .tokens are written before the .json, so a write cut between the two
// leaves the new tokens beside the record before them. Both carry the sign-in
// they are of (SignIn, made at each sign-in and kept by its renewals) and the
// write that made them (Generation, made at each): a reader that finds them
// disagree takes the sign-in as unreadable (MayRunInBackground), so that no
// consent or identity is read beside tokens of another sign-in, nor a
// renewal's times beside tokens they do not describe. The next sign-in mends
// either; a renewal mends a cut renewal, its tokens of the record's own
// sign-in, and refuses tokens of another (RenewChatGPT).
const (
	chatgptDir = "chatgpt"
	hostIDFile = "host-id"
	// maxChatGPT bounds a sign-in's .json and its plain .tokens: the three
	// tokens are JWTs of a few kibibytes.
	maxChatGPT = 64 << 10
)

// ChatGPTSignIn is what may be shown of an openai subscription account's
// sign-in, its <account>.json: the issued client, the ChatGPT identity (the
// ID token's sub and email), whether the grant holds plan usage
// (chatgpt.tokens.use.direct), the consent to background use and its time,
// the sign-in's time, the access token's expiry and the earliest renewal as
// the token answer gave them, a sign-out's time, the last renewal's time, and
// the sign-in and the write its .tokens must carry too. It never holds a
// token.
type ChatGPTSignIn struct {
	ClientID        string    `json:"client_id"`
	Subject         string    `json:"subject"`
	Email           string    `json:"email,omitempty"`
	PlanUsage       bool      `json:"plan_usage"`
	BackgroundUse   *bool     `json:"background_use,omitempty"`
	ConsentAt       time.Time `json:"consent_at,omitzero"`
	SignedIn        time.Time `json:"signed_in,omitzero"`
	AccessExpires   time.Time `json:"access_expires_at,omitzero"`
	EarliestRefresh time.Time `json:"earliest_refresh_at,omitzero"`
	SignedOut       time.Time `json:"signed_out,omitzero"`
	Renewed         time.Time `json:"renewed_at,omitzero"`
	SignIn          string    `json:"sign_in,omitempty"`
	Generation      string    `json:"generation,omitempty"`
}

// The daemon's renewal of a sign-in: RenewEvery after its last sign-in or
// renewal whatever uses it, and RenewBefore its access token's expiry while a
// run uses the account or the pick is about to start one.
const (
	RenewEvery  = 7 * 24 * time.Hour
	RenewBefore = 15 * time.Minute
)

// LastRenewal is the later of the sign-in's time and its last renewal's.
func (s ChatGPTSignIn) LastRenewal() time.Time {
	if s.Renewed.After(s.SignedIn) {
		return s.Renewed
	}
	return s.SignedIn
}

// ChatGPTTokens are a sign-in's access, refresh, and ID tokens, its
// <account>.tokens. They print as their name alone.
type ChatGPTTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	ID      string `json:"id_token"`
}

// keptTokens are <account>.tokens as written: the tokens, with the sign-in
// and the write they are of, which the record carries too. They print as
// their name alone, as the tokens do.
type keptTokens struct {
	ChatGPTTokens
	SignIn     string `json:"sign_in,omitempty"`
	Generation string `json:"generation,omitempty"`
}

func (ChatGPTTokens) String() string                  { return "[a sign-in's tokens]" }
func (t ChatGPTTokens) GoString() string              { return t.String() }
func (t ChatGPTTokens) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, t.String()) }

// hostIDRe is a host ID as saasy makes one: urn:uuid: and a version-4 UUID.
var hostIDRe = regexp.MustCompile(`^urn:uuid:[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// chatgptIn opens the folder's root and its chatgpt/, made 0700 where create
// is set and it is not there; the caller closes both.
func (f Folder) chatgptIn(create bool) (*os.Root, *os.Root, error) {
	root, err := f.open()
	if err != nil {
		return nil, nil, err
	}
	dir, err := f.dirIn(root, chatgptDir, create)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, dir, nil
}

// chatgptPath is the path of name in chatgpt/, as a refusal names it.
func (f Folder) chatgptPath(name string) string { return filepath.Join(f.Dir, chatgptDir, name) }

// ChatGPTFiles are the paths of the account's sign-in, its .json and its
// .tokens, as a result names them.
func (f Folder) ChatGPTFiles(account string) (record, tokens string) {
	return f.chatgptPath(account + ".json"), f.chatgptPath(account + ".tokens")
}

// accountFile is the file of the openai account's of what ending, its name
// held to an account's first.
func accountFile(account, ending string) (string, error) {
	if !config.ValidAccountName(account) {
		return "", fmt.Errorf("%q is not an account's name", account)
	}
	return account + ending, nil
}

// sharing runs do under the folder's lock shared (Share), the folder f held so.
func (f Folder) sharing(ctx context.Context, do func(Folder) error) error {
	f, release, err := f.Share(ctx)
	if err != nil {
		return err
	}
	defer release()
	return do(f)
}

// ChatGPTHostID is the machine's host ID, chatgpt/host-id: made where it is
// not there, urn:uuid: and a random version-4 UUID, written whole and put in
// place only where no other is (a link, which never replaces a name), so that
// two first sign-ins keep one; and never removed. One that is not as saasy
// makes one is refused, naming it.
func (f Folder) ChatGPTHostID(ctx context.Context) (string, error) {
	var id string
	err := f.sharing(ctx, func(f Folder) error {
		root, dir, err := f.chatgptIn(true)
		if err != nil {
			return err
		}
		defer root.Close()
		defer dir.Close()
		path := f.chatgptPath(hostIDFile)
		raw, _, err := f.readIn(dir, path, 128)
		if errors.Is(err, fs.ErrNotExist) {
			tmp, _, serr := stage(dir, hostIDFile, []byte(newHostID()+"\n"))
			if serr != nil {
				return serr
			}
			lerr := dir.Link(tmp, hostIDFile)
			_ = dir.Remove(tmp)
			if lerr != nil && !errors.Is(lerr, fs.ErrExist) {
				return lerr
			}
			syncDir(dir)
			raw, _, err = f.readIn(dir, path, 128)
		}
		if err != nil {
			return err
		}
		if id = strings.TrimSpace(string(raw)); !hostIDRe.MatchString(id) {
			return fmt.Errorf("%s holds no host ID as saasy makes one (urn:uuid: and a version-4 UUID); saasy mends nothing in the folder: remove it, and the next sign-in makes another, which OpenAI takes for another machine", written(path))
		}
		return nil
	})
	return id, writtenOr(err)
}

// newHostID is urn:uuid: and a random version-4 UUID.
func newHostID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// syncDir syncs the folder dir, so that a rename or a removal in it lasts.
func syncDir(dir *os.Root) {
	if d, err := dir.Open("."); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// writtenOr is err written out (writtenErr), nil where it is.
func writtenOr(err error) error {
	if err == nil {
		return nil
	}
	return writtenErr{err}
}

// ChatGPTState is what saasy shows of an openai subscription account's
// sign-in: its .json file, found or not or why it could not be read, and
// whether its .tokens file is there, by its entry alone, never a value; and,
// as the one reader judged it (MayRunInBackground), whether its tokens are
// sealed in a folder closed to the reader, and why no Builder runs on it in
// the background, "" where one may, and that refusal's kind (RefusedKind).
type ChatGPTState struct {
	ChatGPTSignIn
	Found   bool   `json:"recorded"`
	Tokens  bool   `json:"signed_in_now"`
	Unread  string `json:"unread,omitempty"`
	Closed  bool   `json:"tokens_closed,omitempty"`
	Refused string `json:"background_refused,omitempty"`
	// RefusedKind is Refused's kind, one of the Background* kinds, "" where
	// a Builder may run: what code goes by, never Refused's words.
	RefusedKind string `json:"-"`
}

// The kinds of a refusal of background use (ChatGPTState.RefusedKind): the
// sign-in could not be read; none is recorded; it is signed out; plan usage
// was not granted; no consent is recorded; consent was refused; and its
// tokens are sealed in a folder closed to the reader.
const (
	BackgroundUnread    = "unread"
	BackgroundNoSignIn  = "no_sign_in"
	BackgroundSignedOut = "signed_out"
	BackgroundNoPlan    = "no_plan_usage"
	BackgroundNoConsent = "no_consent"
	BackgroundRefused   = "consent_refused"
	BackgroundClosed    = "closed"
)

// refusedKind is the kind of the refusal of background use, "" where a
// Builder may run: the sign-in recorded and readable, its two files
// agreeing; its tokens kept; plan usage granted; consent to background use
// given; and its tokens open to the reader, the folder open where they are
// sealed.
func (st ChatGPTState) refusedKind() string {
	switch {
	case st.Unread != "":
		return BackgroundUnread
	case !st.Found:
		return BackgroundNoSignIn
	case !st.Tokens:
		return BackgroundSignedOut
	case !st.PlanUsage:
		return BackgroundNoPlan
	case st.BackgroundUse == nil:
		return BackgroundNoConsent
	case !*st.BackgroundUse:
		return BackgroundRefused
	case st.Closed:
		return BackgroundClosed
	}
	return ""
}

// refusal is why no Builder on the account runs in the background, by its
// kind (refusedKind), with the way out, or "" where one may.
func (st ChatGPTState) refusal(account string) string {
	login := "`saasy login chatgpt " + account + "`"
	switch st.refusedKind() {
	case BackgroundUnread:
		return "its sign-in could not be read (" + st.Unread + "): " + login + " signs it in again"
	case BackgroundNoSignIn:
		return "it has no sign-in recorded: " + login + " signs it in"
	case BackgroundSignedOut:
		return "it is signed out, no tokens kept: " + login + " signs it in"
	case BackgroundNoPlan:
		return "its sign-in did not grant plan usage: " + login + " signs it in again and asks for it; allow Saasyville to use the plan"
	case BackgroundNoConsent:
		return "no consent to background use is recorded: " + login + " signs it in again and asks for it; answer yes"
	case BackgroundRefused:
		return "background use was refused at its sign-in: " + login + " signs it in again and asks for it; answer yes"
	case BackgroundClosed:
		return closedWhy
	}
	return ""
}

// closedWhy is refusal's words for tokens sealed in a folder closed to the
// reader.
const closedWhy = "its tokens are sealed and the credentials folder is closed: start saasy serve at a terminal, which asks the folder's passphrase and opens it"

// Said is the state in words, as `saasy credentials list` and `saasy serve
// status` say it of the account: who it is signed in as and when, whether
// plan usage was granted, the consent to background use and its time, its
// last renewal and the next one due, and whether the sign-in lets its
// Builders run on it in the background, why not and the way out where it
// does not (refusal); or that it is not signed in, and how to sign it in.
// Whether they run is the daemon's, which may hold the account, and is not
// said: the files cannot tell it. Tokens sealed in a folder closed to the
// command that says it are said so, not judged. Never a value.
func (st ChatGPTState) Said(account string) string {
	again := "; `saasy login chatgpt " + account + "` signs it in"
	who := st.Subject
	if st.Email != "" {
		who = st.Email + " (" + st.Subject + ")"
	}
	switch {
	case st.Unread != "":
		return "its sign-in could not be read (" + st.Unread + ")" + again
	case !st.Found:
		return "not signed in, no sign-in recorded" + again
	case !st.Tokens:
		said := "not signed in"
		if !st.SignedOut.IsZero() {
			said += ", signed out " + st.SignedOut.Format(time.RFC3339)
		}
		return said + ", the ChatGPT account " + who + again
	}
	said := "signed in " + st.SignedIn.Format(time.RFC3339) + " as " + who + ", plan usage "
	if st.PlanUsage {
		said += "granted"
	} else {
		said += "not granted"
	}
	switch {
	case st.BackgroundUse == nil:
		said += ", no consent to background use recorded"
	case *st.BackgroundUse:
		said += ", background use consented " + st.ConsentAt.Format(time.RFC3339)
	default:
		said += ", background use refused " + st.ConsentAt.Format(time.RFC3339)
	}
	if st.Renewed.IsZero() {
		said += ", not renewed since its sign-in"
	} else {
		said += ", last renewed " + st.Renewed.Format(time.RFC3339)
	}
	said += ", its next renewal due " + st.LastRenewal().Add(RenewEvery).Format(time.RFC3339)
	if !st.AccessExpires.IsZero() {
		said += ", or sooner while a run uses it, its access token expiring " + st.AccessExpires.Format(time.RFC3339)
	}
	why := st.refusal(account)
	switch {
	case why == closedWhy:
		return said + "; its tokens are sealed, and the credentials folder is closed to this command, so whether they open is not judged here: saasy serve started at a terminal opens it, and started with none passes the account's Builders over"
	case why != "":
		return said + "; no Builder runs on it in the background: " + why
	}
	return said + "; the sign-in lets its Builders run on the plan in the background"
}

// MayRunInBackground is the one reader of whether a Builder on the openai
// subscription account may run with no one at the terminal, the pick's, the
// run's gate before its claim, charter status's, and the lists': the
// account's state (LookAtChatGPT), its tokens read now with f.Key where they
// are sealed, held to the record's sign-in and write, and why not with the
// way out where it may not (Refused). A pair of files a write between them
// left disagreeing is read again a few times, a writer's second write being
// a moment behind its first, before it is taken as unreadable. A refused
// sign-in's tokens are not read.
func (f Folder) MayRunInBackground(ctx context.Context, account string) ChatGPTState {
	var st ChatGPTState
	for try := 1; ; try++ {
		st = f.LookAtChatGPT(ctx, account)
		if st.Unread != "" || !st.Found || !st.Tokens || st.refusal(account) != "" {
			break
		}
		tokens, found, err := f.keptTokens(ctx, account)
		switch {
		case errors.Is(err, ErrClosed):
			st.Closed = true
		case err != nil:
			st.Unread = err.Error()
		case !found:
			st.Tokens = false
		case tokens.SignIn != st.SignIn || tokens.Generation != st.Generation:
			st.Unread = "its two files disagree, the tokens of one write beside the record of another, as a write cut between them leaves"
		}
		if !strings.HasPrefix(st.Unread, "its two files disagree") || try == agreeTries {
			break
		}
		time.Sleep(agreeWait)
	}
	st.Refused, st.RefusedKind = st.refusal(account), st.refusedKind()
	return st
}

// agreeTries and agreeWait are how often, and how far apart, the one reader
// reads a sign-in's two files found disagreeing; a test shortens the wait.
var (
	agreeTries = 3
	agreeWait  = 25 * time.Millisecond
)

// LookAtChatGPT is the account's ChatGPTState as its record alone says it,
// under the folder's lock shared: none found where the folder or chatgpt/ is
// not there. Its tokens are not read: MayRunInBackground reads them.
func (f Folder) LookAtChatGPT(ctx context.Context, account string) ChatGPTState {
	var st ChatGPTState
	err := f.sharing(ctx, func(f Folder) error {
		var err error
		st.ChatGPTSignIn, st.Found, err = f.chatgptRecord(account)
		if err != nil {
			return err
		}
		root, dir, err := f.chatgptIn(false)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer root.Close()
		defer dir.Close()
		name, _ := accountFile(account, ".tokens")
		info, err := dir.Lstat(name)
		st.Tokens = err == nil && info.Mode().IsRegular()
		return nil
	})
	if err != nil {
		st.Unread = writtenOr(err).Error()
	}
	return st
}

// ChatGPTRecord is the account's <account>.json, under the folder's lock
// shared; found is false where it, chatgpt/, or the folder is not there.
func (f Folder) ChatGPTRecord(ctx context.Context, account string) (rec ChatGPTSignIn, found bool, err error) {
	err = f.sharing(ctx, func(f Folder) error {
		rec, found, err = f.chatgptRecord(account)
		return err
	})
	return rec, found, writtenOr(err)
}

func (f Folder) chatgptRecord(account string) (ChatGPTSignIn, bool, error) {
	var rec ChatGPTSignIn
	name, err := accountFile(account, ".json")
	if err != nil {
		return rec, false, err
	}
	root, dir, err := f.chatgptIn(false)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	defer root.Close()
	defer dir.Close()
	raw, _, err := f.readIn(dir, f.chatgptPath(name), maxChatGPT)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, false, nil
	}
	if err == nil {
		if err = json.Unmarshal(raw, &rec); err != nil {
			err = fmt.Errorf("%s is not a sign-in as saasy writes one: %v", f.chatgptPath(name), err)
		}
	}
	if err != nil {
		// Never a record read in part: a field read before the fault, a
		// consent among them, is no word of the sign-in's.
		return ChatGPTSignIn{}, false, err
	}
	return rec, true, nil
}

// ChatGPTTokens are the account's <account>.tokens, opened with the folder's
// key where they are sealed (readPlain), under the folder's lock shared;
// found is false where the file is not there. A sealed file read with no key
// is ErrClosed, and a plain one in a sealed folder is refused, naming
// `saasy credentials encrypt`.
func (f Folder) ChatGPTTokens(ctx context.Context, account string) (ChatGPTTokens, bool, error) {
	kept, found, err := f.keptTokens(ctx, account)
	return kept.ChatGPTTokens, found, err
}

// keptTokens is ChatGPTTokens with the sign-in and the write they are of.
func (f Folder) keptTokens(ctx context.Context, account string) (tokens keptTokens, found bool, err error) {
	name, err := accountFile(account, ".tokens")
	if err != nil {
		return tokens, false, err
	}
	err = f.sharing(ctx, func(f Folder) error {
		root, dir, err := f.chatgptIn(false)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer root.Close()
		defer dir.Close()
		raw, _, err := f.readPlain(dir, f.chatgptPath(name), maxChatGPT)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer clear(raw)
		if err := json.Unmarshal(raw, &tokens); err != nil || tokens.Refresh == "" {
			return fmt.Errorf("%s holds no sign-in's tokens as saasy writes them (saasy mends nothing in the folder)", f.chatgptPath(name))
		}
		found = true
		return nil
	})
	return tokens, found, writtenOr(err)
}

// KeepChatGPT keeps a sign-in of the account, under the folder's lock
// shared: its tokens first, sealed where the folder is (sealFor), then what
// may be shown of it, each written whole (writeIn), both carrying rec's
// sign-in, a new one where rec names none, as a sign-in's does not, and a
// new write's mark, so that a write cut short between them leaves the record
// before beside tokens it does not agree with (MayRunInBackground).
func (f Folder) KeepChatGPT(ctx context.Context, account string, rec ChatGPTSignIn, tokens ChatGPTTokens) error {
	if rec.SignIn == "" {
		rec.SignIn = randomHex(16)
	}
	rec.Generation = randomHex(16)
	return writtenOr(f.sharing(ctx, func(f Folder) error {
		plain, err := json.Marshal(keptTokens{tokens, rec.SignIn, rec.Generation})
		if err != nil {
			return err
		}
		defer clear(plain)
		content, err := f.sealFor(plain)
		if err != nil {
			return err
		}
		return f.writeChatGPT(account, map[string][]byte{".tokens": content}, rec)
	}))
}

// ForgetChatGPT removes the account's tokens and writes rec, a sign-out's,
// under the folder's lock shared: the .tokens file removed first, so that no
// record says a sign-out while the tokens stay.
func (f Folder) ForgetChatGPT(ctx context.Context, account string, rec ChatGPTSignIn) error {
	return writtenOr(f.sharing(ctx, func(f Folder) error {
		return f.writeChatGPT(account, map[string][]byte{".tokens": nil}, rec)
	}))
}

// writeChatGPT writes, in chatgpt/, made where it is not there, the account's
// file of each ending in files, a nil content removing it, and then rec as
// its .json.
func (f Folder) writeChatGPT(account string, files map[string][]byte, rec ChatGPTSignIn) error {
	root, dir, err := f.chatgptIn(true)
	if err != nil {
		return err
	}
	defer root.Close()
	defer dir.Close()
	for ending, content := range files {
		name, err := accountFile(account, ending)
		if err != nil {
			return err
		}
		if content == nil {
			if err := dir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("removing %s: %w", f.chatgptPath(name), err)
			}
			syncDir(dir)
			continue
		}
		if err := keepIn(dir, name, content); err != nil {
			return fmt.Errorf("writing %s: %w", f.chatgptPath(name), err)
		}
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	name, err := accountFile(account, ".json")
	if err == nil {
		err = keepIn(dir, name, append(raw, '\n'))
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", f.chatgptPath(name), err)
	}
	return nil
}

// keepIn is writeChatGPT's write of one file whole (writeIn); a test cuts
// it short.
var keepIn = writeIn

// Renew is a renewal's call to OpenAI (chatgpt.Client.Refresh).
type Renew func(ctx context.Context, clientID, refresh string) (chatgpt.Tokens, error)

// RenewChatGPT renews the account's sign-in at now, holding its lock alone
// (LockChatGPT), ErrAccountLocked and never a wait while a sign-in, a
// removal, or another renewal holds it, so that one renewal of it goes at a
// time on the machine. Under the lock its record and its tokens are read
// again, with f.Key where they are sealed (ErrClosed where the folder is
// closed): a sign-in signed out, or tokens of another sign-in than the
// record's, which only a sign-in mends, are refused; due, given the record,
// says whether the renewal is due still, another daemon of the machine having
// perhaps renewed it since it was looked at, and where it is not nothing is
// sent. The new access token, the refresh and ID tokens where OpenAI gives
// them, and the record's times (the access token's expiry, the earliest
// renewal, and the renewal's own) are kept by KeepChatGPT, the record's sign-in
// kept and every other field of it as it was, its consent among them; a
// renewal cut short between its two writes is so mended by the next. It
// reports the record kept, and whether it renewed.
func (f Folder) RenewChatGPT(ctx context.Context, account string, renew Renew, due func(ChatGPTSignIn) bool, now time.Time) (ChatGPTSignIn, bool, error) {
	release, err := f.LockChatGPT(account)
	if err != nil {
		return ChatGPTSignIn{}, false, err
	}
	defer release()
	rec, found, err := f.ChatGPTRecord(ctx, account)
	if err != nil {
		return rec, false, err
	}
	tokens, held, err := f.keptTokens(ctx, account)
	switch {
	case err != nil:
		return rec, false, err
	case !found || !held:
		return rec, false, fmt.Errorf("account %s holds no sign-in in the credentials folder's chatgpt/, so nothing is renewed: `saasy login chatgpt %s` signs it in", account, account)
	case tokens.SignIn != rec.SignIn:
		return rec, false, fmt.Errorf("account %s's sign-in is unreadable, its tokens of another sign-in than its record's, as a sign-in cut between its two writes leaves, so nothing is renewed: `saasy login chatgpt %s` signs it in again", account, account)
	case due != nil && !due(rec):
		return rec, false, nil
	}
	got, err := renew(ctx, rec.ClientID, tokens.Refresh)
	if err != nil {
		return rec, false, err
	}
	tokens.Access = got.Access
	if got.Refresh != "" {
		tokens.Refresh = got.Refresh
	}
	if got.ID != "" {
		tokens.ID = got.ID
	}
	at := now.UTC().Truncate(time.Second)
	rec.AccessExpires, rec.EarliestRefresh, rec.Renewed = time.Time{}, got.EarliestRefresh, at
	if got.ExpiresIn > 0 {
		rec.AccessExpires = at.Add(time.Duration(got.ExpiresIn) * time.Second)
	}
	if err := f.KeepChatGPT(ctx, account, rec, tokens.ChatGPTTokens); err != nil {
		return rec, false, err
	}
	return rec, true, nil
}

// ChatGPTAccess is a run's broker's way to the account's sign-in
// (runner.AccountTokens): its current access token, read afresh from
// <account>.tokens at each call, with the folder's key where they are sealed,
// which the run's process holds from its pipe. It never renews.
type ChatGPTAccess struct {
	Folder  Folder
	Account string
}

// AccessToken is the account's current access token.
func (a ChatGPTAccess) AccessToken(ctx context.Context) (string, error) {
	tokens, found, err := a.Folder.ChatGPTTokens(ctx, a.Account)
	switch {
	case err != nil:
		return "", err
	case !found || tokens.Access == "":
		return "", fmt.Errorf("account %s holds no sign-in's tokens in the credentials folder's chatgpt/: `saasy login chatgpt %s` signs it in", a.Account, a.Account)
	}
	return tokens.Access, nil
}

// LockChatGPT takes the openai account's lock, chatgpt/<account>.lock, made
// 0600 where it is not there, alone, as a sign-in, a removal, and the
// daemon's renewal of it hold it for their whole length: ErrAccountLocked,
// never a wait, while another holds it. release lets it go.
func (f Folder) LockChatGPT(account string) (release func(), err error) {
	name, err := accountFile(account, ".lock")
	if err != nil {
		return nil, err
	}
	root, dir, err := f.chatgptIn(true)
	if err != nil {
		return nil, writtenOr(err)
	}
	defer root.Close()
	defer dir.Close()
	file, err := f.lockIn(dir, f.chatgptPath(name))
	if err != nil {
		return nil, writtenOr(err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAccountLocked
		}
		return nil, err
	}
	return func() { file.Close() }, nil
}

// ChatGPTLockHeld reports whether a sign-in, a removal, or a renewal holds
// the openai account's lock, as the daemon's pick asks it before it reads the
// sign-in: the lock tried alone and let go at once, with nothing made where
// the credentials folder, chatgpt/, or the lock is not there, which no one
// then holds.
func (f Folder) ChatGPTLockHeld(account string) (bool, error) {
	name, err := accountFile(account, ".lock")
	if err != nil {
		return false, err
	}
	root, dir, err := f.chatgptIn(false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, writtenOr(err)
	}
	defer root.Close()
	defer dir.Close()
	if _, err := dir.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	file, _, err := f.openIn(dir, f.chatgptPath(name), os.O_RDWR)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, writtenOr(err)
	}
	defer file.Close()
	switch err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return true, nil
	case err != nil:
		return false, err
	}
	return false, nil
}

// chatgptTokenNames opens chatgpt/ and names its files of an account's
// tokens, in order; nil and none where it is not there. The caller closes it.
func (f Folder) chatgptTokenNames(root *os.Root) (*os.Root, []string, error) {
	return f.named(root, chatgptDir, func(name string) bool {
		account, ok := strings.CutSuffix(name, ".tokens")
		return ok && config.ValidAccountName(account)
	})
}

// chatgptStaged is what a temporary file of chatgpt/ staged for of is, as
// the leftovers' lines say it, or "" for a name saasy does not write there.
func chatgptStaged(of, _ string) string {
	account, ending := of, ""
	for _, e := range []string{".json", ".tokens"} {
		if a, ok := strings.CutSuffix(of, e); ok {
			account, ending = a, e
		}
	}
	switch {
	case of == hostIDFile:
		return "the staged host ID of a sign-in that was cut short"
	case ending != "" && config.ValidAccountName(account):
		return "the staged " + of + " of a sign-in's write that was cut short"
	}
	return ""
}
