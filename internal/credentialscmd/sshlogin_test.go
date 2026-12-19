package credentialscmd

import (
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Over SSH the login prints the sign-in's address, then the paste way first,
// the browser's last page at 127.0.0.1 failing to load said as expected and
// its whole address pasted here, then the tunnel's command as the other way;
// with no answer after a while it says the paste way once more, and an
// answer pasted then signs the account in. Its help says the same order, and
// the wait's end of 15 minutes.
func TestOverSSHTheLoginLeadsWithThePasteWayAndSaysItAgain(t *testing.T) {
	w := chatgptWorld(t, openaiPlan)
	t.Setenv("SSH_CONNECTION", "203.0.113.9 52144 198.51.100.4 22")
	was, bound := chatgpt.RemindAfter, chatgpt.WaitBound
	chatgpt.RemindAfter, chatgpt.WaitBound = 50*time.Millisecond, 5*time.Second
	t.Cleanup(func() { chatgpt.RemindAfter, chatgpt.WaitBound = was, bound })
	r, typed := io.Pipe()
	input = func() io.Reader { return r }
	out := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		line := waitFor(out, done, chatgpt.AuthorizeURL+"?")
		if line == "" || waitFor(out, done, "No answer yet.") == "" {
			return
		}
		u, _ := url.Parse(line)
		q := u.Query()
		w.f.Edit(func(f *testutil.FakeOpenAI) { f.Nonce = q.Get("nonce") })
		answer := url.Values{"code": {"the-code-" + testutil.Mark}, "state": {q.Get("state")}, "scope": {chatgpt.Scope}}
		if q.Get("client_id") == chatgpt.DynamicClient {
			answer.Set("client_id", w.f.Client)
		}
		_, _ = typed.Write([]byte(q.Get("redirect_uri") + "?" + answer.Encode() + "\n"))
		if waitFor(out, done, "Type yes to consent") != "" {
			_, _ = typed.Write([]byte("yes\n"))
		}
	}()
	err := saasyOn(t, out, "login", "chatgpt", "plan")
	close(done)
	typed.Close()
	said := out.String()
	paste := strings.Index(said, "Once signed in, the browser's last page, at 127.0.0.1:1456, fails to load, which is expected: paste here the address the browser shows and fails to open, http://127.0.0.1:1456/auth/callback?…, whole")
	tunnel := strings.Index(said, "ssh -L 1456:127.0.0.1:1456 ")
	again := strings.Index(said, "No answer yet. Once signed in, the browser's last page, at 127.0.0.1:1456, fails to load")
	if err != nil || !w.kept("plan") || paste < 0 || tunnel < paste || again < tunnel || len(w.opened) != 0 {
		t.Errorf("a sign-in over SSH answered after the reminder: %v, kept %v; the paste way at %d, the tunnel at %d, the reminder at %d:\n%s", err, w.kept("plan"), paste, tunnel, again, said)
	}

	text := strings.Join(strings.Fields(chatgptCmd(nil).Long), " ")
	first := strings.Index(text, "Over SSH it prints the address, then the paste way first: once signed in, the browser's last page, at 127.0.0.1, fails to load, which is expected, and its whole address is pasted here; then the tunnel's command")
	if first < 0 || !strings.Contains(text[first:], "after two minutes with no answer, the paste way once more") || !strings.Contains(text, "The wait ends after 15 minutes") {
		t.Errorf("the login's help:\n%s", text)
	}
}
