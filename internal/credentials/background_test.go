package credentials

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/chatgpt"
)

// cutAt has keepIn fail where it writes the file of ending, as a write cut
// short does, until the test ends.
func cutAt(t *testing.T, ending string) {
	t.Helper()
	was := keepIn
	keepIn = func(dir *os.Root, name string, content []byte) error {
		if strings.HasSuffix(name, ending) {
			return errors.New("cut short")
		}
		return was(dir, name, content)
	}
	t.Cleanup(func() { keepIn = was })
}

// The one reader admits a Builder on an openai subscription account to the
// background only with its sign-in recorded and readable, its tokens kept and
// readable now, plan usage granted, and its consent given; each refusal names
// its reason and its way out, and the words the lists say name it too. A
// record read in part admits nothing, its consent unread; tokens sealed in a
// folder closed to the reader are a refusal of their own, which the lists say
// is not judged there.
func TestOneReaderAdmitsAPlanAccountToTheBackground(t *testing.T) {
	no := false
	agreeWait = 0
	t.Cleanup(func() { agreeWait = 25 * time.Millisecond })
	for _, row := range []struct {
		what  string
		ready func(t *testing.T, f *Folder)
		says  string
	}{
		{"admitted", nil, ""},
		{"no sign-in", func(t *testing.T, f *Folder) {
			if err := os.RemoveAll(f.chatgptPath("")); err != nil {
				t.Fatal(err)
			}
		}, "it has no sign-in recorded: `saasy login chatgpt plan` signs it in"},
		{"signed out", func(t *testing.T, f *Folder) {
			if err := f.ForgetChatGPT(t.Context(), "plan", ChatGPTSignIn{ClientID: "oaiapp_0123", Subject: "sub-1", SignedOut: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}, "it is signed out, no tokens kept: `saasy login chatgpt plan` signs it in"},
		{"plan usage not granted", func(t *testing.T, f *Folder) {
			rec := signedIn
			rec.PlanUsage = false
			keep(t, f, rec)
		}, "its sign-in did not grant plan usage: `saasy login chatgpt plan` signs it in again and asks for it"},
		{"no consent recorded", func(t *testing.T, f *Folder) {
			rec := signedIn
			rec.BackgroundUse = nil
			keep(t, f, rec)
		}, "no consent to background use is recorded: `saasy login chatgpt plan` signs it in again and asks for it; answer yes"},
		{"consent refused", func(t *testing.T, f *Folder) {
			rec := signedIn
			rec.BackgroundUse = &no
			keep(t, f, rec)
		}, "background use was refused at its sign-in: `saasy login chatgpt plan` signs it in again and asks for it; answer yes"},
		{"a record read in part", func(t *testing.T, f *Folder) {
			record, _ := f.ChatGPTFiles("plan")
			put(t, record, `{"client_id":"oaiapp_0123","subject":"sub-1","plan_usage":true,"background_use":true,"signed_in":"2026-11-18T09:00:00Z","access_expires_at":5}`)
		}, "is not a sign-in as saasy writes one"},
		{"tokens unreadable", func(t *testing.T, f *Folder) {
			_, kept := f.ChatGPTFiles("plan")
			put(t, kept, `{"access_token":"a"}`)
		}, "holds no sign-in's tokens as saasy writes them"},
		{"the two files disagreeing", func(t *testing.T, f *Folder) {
			cutAt(t, ".json")
			_ = f.KeepChatGPT(t.Context(), "plan", signedIn, tokens)
		}, "its two files disagree"},
		{"sealed and closed", func(t *testing.T, f *Folder) {
			if err := f.Encrypt([]byte(testPass), nil); err != nil {
				t.Fatal(err)
			}
			f.Key = nil
		}, closedWhy},
	} {
		t.Run(row.what, func(t *testing.T) {
			f := sealable(t)
			keep(t, &f, signedIn)
			if row.ready != nil {
				row.ready(t, &f)
			}
			st := f.MayRunInBackground(t.Context(), "plan")
			said := st.Said("plan")
			switch {
			case row.says == "" && (st.Refused != "" || !strings.HasSuffix(said, "; the sign-in lets its Builders run on the plan in the background") || strings.Contains(said, "; its Builders run")):
				t.Errorf("refused: %q; said %q", st.Refused, said)
			case row.says != "" && !strings.Contains(st.Refused, row.says):
				t.Errorf("refused %q, want %q", st.Refused, row.says)
			case row.says == closedWhy && !strings.Contains(said, "closed to this command, so whether they open is not judged here"):
				t.Errorf("the lists say a closed folder's sign-in as %q", said)
			case row.says != "" && row.says != closedWhy && strings.Contains(said, "its Builders run on the plan"):
				t.Errorf("the lists say a refused sign-in as admitted: %q", said)
			}
			if row.what == "a record read in part" {
				if rec, found, err := f.ChatGPTRecord(t.Context(), "plan"); err == nil || found || rec.BackgroundUse != nil || rec.ClientID != "" || st.BackgroundUse != nil {
					t.Errorf("a record read in part: %+v, %v, %v; the state's consent %v", rec, found, err, st.BackgroundUse)
				}
			}
		})
	}
}

// keep keeps rec and the test's tokens as the account plan's.
func keep(t *testing.T, f *Folder, rec ChatGPTSignIn) {
	t.Helper()
	if err := f.KeepChatGPT(t.Context(), "plan", rec, tokens); err != nil {
		t.Fatal(err)
	}
}

// A sign-in's write cut before its tokens leaves the sign-in before whole and
// agreeing; one cut between its tokens and its record leaves the record
// before beside tokens it does not govern, which the reader refuses, whose
// consent and identity it never reads with them, and which the next sign-in
// mends. A renewal cut between its two writes leaves its times beside tokens
// they do not describe, refused too, and the next renewal mends it; tokens of
// a sign-in other than the record's, which the renewal does not govern, are
// never renewed.
func TestACutBetweenTheSignInsTwoWritesLeavesNoConsentBesideOtherTokens(t *testing.T) {
	f := sealable(t)
	agreeWait = 0
	t.Cleanup(func() { agreeWait = 25 * time.Millisecond })
	ctx := t.Context()
	keep(t, &f, signedIn)
	no := false
	refused := signedIn
	refused.BackgroundUse, refused.Subject = &no, "sub-1"
	other := ChatGPTTokens{Access: "access-of-the-second", Refresh: "refresh-of-the-second", ID: "id.of.the-second"}

	cutAt(t, ".tokens")
	if err := f.KeepChatGPT(ctx, "plan", refused, other); err == nil {
		t.Fatal("a write cut at its tokens kept the sign-in")
	}
	keepIn = writeIn
	if st := f.MayRunInBackground(ctx, "plan"); st.Refused != "" {
		t.Errorf("a sign-in cut before its tokens left the one before refused: %q", st.Refused)
	}
	if got, _, _ := f.ChatGPTTokens(ctx, "plan"); got != tokens {
		t.Error("a sign-in cut before its tokens changed them")
	}

	cutAt(t, ".json")
	if err := f.KeepChatGPT(ctx, "plan", refused, other); err == nil {
		t.Fatal("a write cut at its record kept the sign-in")
	}
	keepIn = writeIn
	st := f.MayRunInBackground(ctx, "plan")
	if got, _, _ := f.ChatGPTTokens(ctx, "plan"); got != other || !strings.Contains(st.Refused, "its two files disagree") {
		t.Errorf("a sign-in cut between its writes: refused %q", st.Refused)
	}
	renew := func(context.Context, string, string) (chatgpt.Tokens, error) {
		return chatgpt.Tokens{Access: "access-renewed", ExpiresIn: 3600}, nil
	}
	if _, renewed, err := f.RenewChatGPT(ctx, "plan", renew, nil, time.Now()); renewed || err == nil || !strings.Contains(err.Error(), "its tokens of another sign-in than its record's") {
		t.Errorf("a renewal of tokens another sign-in made: %v, %v", renewed, err)
	}
	keep(t, &f, refused)
	if st := f.MayRunInBackground(ctx, "plan"); !strings.HasPrefix(st.Refused, "background use was refused") {
		t.Errorf("the next sign-in did not mend the cut: %q", st.Refused)
	}

	keep(t, &f, signedIn)
	before, _, _ := f.ChatGPTRecord(ctx, "plan")
	cutAt(t, ".json")
	if _, renewed, err := f.RenewChatGPT(ctx, "plan", renew, nil, time.Now()); renewed || err == nil {
		t.Fatalf("a renewal cut at its record: %v, %v", renewed, err)
	}
	keepIn = writeIn
	if st := f.MayRunInBackground(ctx, "plan"); !strings.Contains(st.Refused, "its two files disagree") {
		t.Errorf("a renewal cut between its writes: refused %q", st.Refused)
	}
	rec, renewed, err := f.RenewChatGPT(ctx, "plan", renew, nil, time.Now())
	if err != nil || !renewed || rec.SignIn != before.SignIn {
		t.Errorf("the next renewal: %v, %v", renewed, err)
	}
	if st := f.MayRunInBackground(ctx, "plan"); st.Refused != "" {
		t.Errorf("the next renewal did not mend the cut: %q", st.Refused)
	}
}

// A renewal holds the account's lock alone, and is refused at once while a
// sign-in holds it; it sends the kept refresh token of the record's issued
// client, keeps the new access token and the refresh and ID tokens OpenAI
// gives, and only those, sets the access token's expiry, the earliest
// renewal, and its own time, and keeps every other field of the record, the
// consent and the sign-in's time among them; one no longer due sends nothing;
// the broker's token source then reads the new access token.
func TestARenewalKeepsEveryOtherFieldOfTheRecord(t *testing.T) {
	f := sealable(t)
	ctx := t.Context()
	keep(t, &f, signedIn)
	before, _, _ := f.ChatGPTRecord(ctx, "plan")
	held, err := f.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	renew := func(_ context.Context, client, refresh string) (chatgpt.Tokens, error) {
		sent = append(sent, client+" "+refresh)
		return chatgpt.Tokens{Access: "access-renewed", ID: "id.renewed.x", ExpiresIn: 3600, EarliestRefresh: time.Date(2026, 11, 20, 9, 54, 0, 0, time.UTC)}, nil
	}
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	if _, _, err := f.RenewChatGPT(ctx, "plan", renew, nil, at); !errors.Is(err, ErrAccountLocked) || len(sent) != 0 {
		t.Errorf("a renewal while a sign-in holds the lock: %v, sent %d", err, len(sent))
	}
	held()
	if _, renewed, err := f.RenewChatGPT(ctx, "plan", renew, func(ChatGPTSignIn) bool { return false }, at); renewed || err != nil || len(sent) != 0 {
		t.Errorf("a renewal no longer due: %v, %v, sent %d", renewed, err, len(sent))
	}
	rec, renewed, err := f.RenewChatGPT(ctx, "plan", renew, nil, at)
	if err != nil || !renewed || len(sent) != 1 || sent[0] != "oaiapp_0123 "+tokens.Refresh {
		t.Fatalf("a renewal: %v, %v, sent %q", renewed, err, sent)
	}
	read, _, _ := f.ChatGPTRecord(ctx, "plan")
	want := before
	want.AccessExpires, want.EarliestRefresh, want.Renewed = at.Add(time.Hour), time.Date(2026, 11, 20, 9, 54, 0, 0, time.UTC), at
	want.Generation = read.Generation
	if read.Generation == before.Generation || *read.BackgroundUse != true || read.SignedIn != before.SignedIn || read.ClientID != before.ClientID || read.Subject != before.Subject || read.Email != before.Email || !read.PlanUsage || read.SignIn != before.SignIn || read.ConsentAt != before.ConsentAt || read.AccessExpires != want.AccessExpires || read.EarliestRefresh != want.EarliestRefresh || read.Renewed != at || rec.Renewed != at {
		t.Errorf("the record after a renewal:\n%+v\nwant\n%+v", read, want)
	}
	if got, _, _ := f.ChatGPTTokens(ctx, "plan"); got != (ChatGPTTokens{Access: "access-renewed", Refresh: tokens.Refresh, ID: "id.renewed.x"}) {
		t.Error("the tokens after a renewal are not the new access and ID tokens beside the kept refresh token")
	}
	if access, err := (ChatGPTAccess{Folder: f, Account: "plan"}).AccessToken(ctx); err != nil || access != "access-renewed" {
		t.Errorf("the broker's token source after a renewal: %v", err)
	}
	if _, err := (ChatGPTAccess{Folder: f, Account: "team"}).AccessToken(ctx); err == nil || !strings.Contains(err.Error(), "`saasy login chatgpt team` signs it in") {
		t.Errorf("the broker's token source of an account never signed in: %v", err)
	}
}
