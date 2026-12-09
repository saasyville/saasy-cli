package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// signedIn is a sign-in's record and its tokens, as the test keeps them.
var (
	yes      = true
	signedIn = ChatGPTSignIn{ClientID: "oaiapp_0123", Subject: "sub-1", Email: "person@example.com", PlanUsage: true, BackgroundUse: &yes,
		ConsentAt: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC), SignedIn: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)}
	tokens = ChatGPTTokens{Access: "access-token-of-the-test-0123", Refresh: "refresh-token-of-the-test-0123", ID: "id.token.of-the-test"}
)

// The host ID is made once, urn:uuid: and a version-4 UUID, in chatgpt/,
// 0700, its file 0600 and written whole, and the same at every later ask; one
// that is not as saasy makes one is refused, naming it.
func TestTheHostIDIsMadeOnceAndKept(t *testing.T) {
	f := sealable(t)
	id, err := f.ChatGPTHostID(t.Context())
	if err != nil || !hostIDRe.MatchString(id) {
		t.Fatalf("the host ID: %q, %v", id, err)
	}
	again, err := f.ChatGPTHostID(t.Context())
	if err != nil || again != id {
		t.Errorf("the host ID asked again: %q, %v", again, err)
	}
	path := filepath.Join(f.Dir, chatgptDir, hostIDFile)
	if mode(t, filepath.Dir(path)) != os.ModeDir|0o700 || mode(t, path) != 0o600 || string(read(t, path)) != id+"\n" {
		t.Errorf("chatgpt/ and its host-id: %v, %v", mode(t, filepath.Dir(path)), mode(t, path))
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("chatgpt/ holds more than its host ID: %v", entries)
	}
	put(t, path, "a host of the test's\n")
	if _, err := f.ChatGPTHostID(t.Context()); err == nil || !strings.Contains(err.Error(), path+" holds no host ID as saasy makes one") {
		t.Errorf("a host ID saasy did not make: %v", err)
	}
}

// A sign-in is kept in chatgpt/: its record plain and holding no token, its
// tokens plain in a plain folder and sealed in a sealed one, each 0600 and no
// staged copy left; encrypt seals the tokens and decrypt opens them, each
// first clearing the staged copies a write cut short left in chatgpt/, said;
// a sealed folder's tokens are read with its key alone, and plain tokens in a
// sealed folder are refused at their read, naming encrypt; a sign-out
// removes the tokens and writes its record.
func TestASignInsTokensAreKeptAsASecretIs(t *testing.T) {
	f := sealable(t)
	ctx := t.Context()
	if err := f.KeepChatGPT(ctx, "plan", signedIn, tokens); err != nil {
		t.Fatal(err)
	}
	record, kept := f.ChatGPTFiles("plan")
	for _, path := range []string{record, kept} {
		if mode(t, path) != 0o600 {
			t.Errorf("%s: %v", path, mode(t, path))
		}
	}
	if raw := string(read(t, record)); strings.Contains(raw, "token-of-the-test") || !strings.Contains(raw, `"subject": "sub-1"`) || !strings.Contains(raw, `"background_use": true`) {
		t.Errorf("the record:\n%s", raw)
	}
	if raw := read(t, kept); isSealed(raw) || !strings.Contains(string(raw), tokens.Refresh) {
		t.Errorf("the tokens of a plain folder: %s", raw)
	}
	if got, found, err := f.ChatGPTTokens(ctx, "plan"); err != nil || !found || got != tokens {
		t.Errorf("the tokens read: %v, %v", found, err)
	}
	if rec, found, err := f.ChatGPTRecord(ctx, "plan"); err != nil || !found || rec.Subject != "sub-1" || !*rec.BackgroundUse {
		t.Errorf("the record read: %+v, %v", rec, err)
	}

	staged := filepath.Join(f.Dir, chatgptDir, ".plan.tokens.tmp-0123456789abcdef")
	other := filepath.Join(f.Dir, chatgptDir, ".notes.tmp-0123456789abcdef")
	put(t, staged, tokens.Refresh)
	put(t, other, "a file of the person's")
	var said []string
	say := func(s string) { said = append(said, s) }
	if err := f.Encrypt([]byte(testPass), say); err != nil {
		t.Fatal(err)
	}
	if !isSealed(read(t, kept)) || strings.Contains(string(read(t, kept)), tokens.Refresh) || isSealed(read(t, record)) {
		t.Error("encrypt left the tokens plain, or sealed the record")
	}
	if _, err := os.Lstat(staged); !errors.Is(err, os.ErrNotExist) || len(said) != 1 || !strings.Contains(said[0], "removed "+staged+", the staged plan.tokens of a sign-in's write that was cut short") || string(read(t, other)) != "a file of the person's" {
		t.Errorf("encrypt's leftovers: %v, said %q", err, said)
	}
	if _, _, err := f.ChatGPTTokens(ctx, "plan"); !errors.Is(err, ErrClosed) {
		t.Errorf("sealed tokens read with no key: %v", err)
	}
	if st := f.LookAtChatGPT(ctx, "plan"); !st.Found || !st.Tokens || st.Unread != "" || st.Subject != "sub-1" {
		t.Errorf("a sealed folder's sign-in looked at with no key: %+v", st)
	}
	if err := f.KeepChatGPT(ctx, "team", signedIn, tokens); err != nil {
		t.Fatal(err)
	}
	_, teamTokens := f.ChatGPTFiles("team")
	if !isSealed(read(t, teamTokens)) {
		t.Error("a sign-in kept in a sealed folder with no key open is not sealed")
	}
	key, err := f.OpenKey([]byte(testPass))
	if err != nil {
		t.Fatal(err)
	}
	f.Key = key
	if got, found, err := f.ChatGPTTokens(ctx, "team"); err != nil || !found || got != tokens {
		t.Errorf("sealed tokens read with the key: %v, %v", found, err)
	}
	put(t, kept, `{"refresh_token": "a plain one"}`)
	if _, _, err := f.ChatGPTTokens(ctx, "plan"); err == nil || !strings.Contains(err.Error(), kept+" is not sealed, and the credentials folder") || !strings.Contains(err.Error(), "`saasy credentials encrypt` seals it") {
		t.Errorf("plain tokens in a sealed folder: %v", err)
	}
	if err := f.KeepChatGPT(ctx, "plan", signedIn, tokens); err != nil {
		t.Fatal(err)
	}

	said = nil
	put(t, staged, tokens.Refresh)
	if err := f.Decrypt(say); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept, teamTokens} {
		if raw := read(t, path); isSealed(raw) || !strings.Contains(string(raw), tokens.Refresh) {
			t.Errorf("decrypt left %s sealed", path)
		}
	}
	if _, err := os.Lstat(staged); !errors.Is(err, os.ErrNotExist) || len(said) != 1 {
		t.Errorf("decrypt's leftovers: %v, said %q", err, said)
	}

	out := ChatGPTSignIn{ClientID: signedIn.ClientID, Subject: "sub-1", SignedOut: time.Now().UTC()}
	if err := f.ForgetChatGPT(ctx, "plan", out); err != nil {
		t.Fatal(err)
	}
	if st := f.LookAtChatGPT(ctx, "plan"); !st.Found || st.Tokens || st.ClientID != signedIn.ClientID || st.BackgroundUse != nil || !strings.HasPrefix(st.Said("plan"), "not signed in, signed out ") {
		t.Errorf("a sign-out: %+v", st)
	}
	if _, err := os.Lstat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a sign-out kept the tokens: %v", err)
	}
}

// An account's sign-in lock is held alone: a second sign-in or removal of
// the account is refused at once while one holds it, another account's is
// not, and it is taken again once let go.
func TestAnAccountsSignInLockIsHeldAlone(t *testing.T) {
	f := sealable(t)
	release, err := f.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.LockChatGPT("plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a second hold: %v", err)
	}
	other, err := f.LockChatGPT("team")
	if err != nil {
		t.Errorf("another account's: %v", err)
	} else {
		other()
	}
	release()
	if again, err := f.LockChatGPT("plan"); err != nil {
		t.Errorf("taken again: %v", err)
	} else {
		again()
	}
	if mode(t, filepath.Join(f.Dir, chatgptDir, "plan.lock")) != 0o600 {
		t.Error("the lock is not 0600")
	}
}
