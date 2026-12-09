package run

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	// testLogin has the form of an Anthropic token, made of two parts so that
	// this file holds none as written.
	testLogin  = tokenPrefix + "oat01-not-a-real-login-token-0123456789"
	testGitHub = "github_pat_not-a-real-token-ABCDEFGHIJ"
	testBridge = "6f1d2c3b4a59687766554433221100ffeeddccbbaa998877665544332211abcd"
)

func testSecrets() []held {
	return []held{{"the login token", testLogin}, {"the GitHub token", testGitHub}, {"the bridge token", testBridge}}
}

// fakeWritten is a branch's commits and files, as the scan is handed them.
type fakeWritten struct {
	items []struct {
		w       vcs.Written
		content string
	}
	err error
}

func (f *fakeWritten) add(commit, path, content string) {
	f.items = append(f.items, struct {
		w       vcs.Written
		content string
	}{vcs.Written{Commit: commit, Path: path}, content})
}

func (f *fakeWritten) EachWritten(_ context.Context, _ vcs.Collected, visit func(vcs.Written, io.Reader) error) error {
	for _, item := range f.items {
		if err := visit(item.w, strings.NewReader(item.content)); err != nil {
			return err
		}
	}
	return f.err
}

// Each secret the run holds is found as written, in base64 wherever it sits in
// the encoded text, and in hex, in a file, a file's name, and a commit's own
// text. A hit names the place and never the value.
func TestScanFindsEachSecretInEachForm(t *testing.T) {
	t.Parallel()
	const c1, c2 = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	inBase64 := func(lead, secret, tail string) string {
		return base64.StdEncoding.EncodeToString([]byte(lead + secret + tail))
	}
	cases := []struct {
		name, path, content string
		commit              string
		want                string
	}{
		{"as written in a file", "config/dev.env", "TOKEN=" + testLogin + "\n", c1, "commit 1111111111 holds the login token (as written) in the file `config/dev.env`"},
		{"base64, at the start of a group", "a.txt", inBase64("", testGitHub, "rest"), c1, "the GitHub token (in base64)"},
		{"base64, one byte into a group", "b.txt", inBase64("x", testGitHub, ""), c1, "the GitHub token (in base64)"},
		{"base64, two bytes into a group", "c.txt", inBase64("xy", testGitHub, "z"), c1, "the GitHub token (in base64)"},
		{"base64 broken into lines of 76", "d.txt", wrap(inBase64("key=", testLogin, "\n"), 76), c1, "the login token (in base64)"},
		{"base64 broken into lines of 64, with carriage returns", "d2.txt", strings.ReplaceAll(wrap(inBase64("x", testLogin, ""), 64), "\n", "\r\n"), c1, "the login token (in base64)"},
		{"hex in lower case", "e.txt", "dump: " + hex.EncodeToString([]byte(testLogin)), c2, "commit 2222222222 holds the login token (in hex)"},
		{"hex in upper case", "f.txt", strings.ToUpper(hex.EncodeToString([]byte(testBridge))), c2, "the bridge token (in hex)"},
		{"hex in mixed case", "f2.txt", mixCase(hex.EncodeToString([]byte(testGitHub))), c2, "the GitHub token (in hex)"},
		{"a hex dump in lines of 60", "f3.txt", wrap(hex.EncodeToString([]byte("LOGIN="+testLogin)), 60), c2, "the login token (in hex)"},
		{"base64 in lines inside a JSON file", "h.json", `{"key": "` + strings.ReplaceAll(wrap(inBase64("x", testLogin, ""), 64), "\n", `\n`) + `"}`, c1, "the login token (in base64)"},
		{"base64 in lines, quoted twice", "h2.json", `{"cmd": "echo \"` + strings.ReplaceAll(wrap(inBase64("", testGitHub, ""), 20), "\n", `\\n`) + `\""}`, c1, "the GitHub token (in base64)"},
		{"as written, broken over two lines", "g.txt", "token:\n  " + testLogin[:20] + "\n  " + testLogin[20:] + "\n", c1, "the login token (as written, over more than one line)"},
		{"in a file's name", "notes-" + testBridge + ".md", "nothing here", c1, "commit 1111111111 holds the bridge token (as written) in the name of a file"},
		{"in a file whose name holds one too", "notes-" + testBridge + ".md", testLogin, c1, "holds the login token (as written) in a file whose name holds a secret too"},
		{"in a commit's message", "", "tree abc\nauthor a <a@b> 1 +0000\n\nfix\n\ntoken " + testGitHub + "\n", c2, "commit 2222222222 holds the GitHub token (as written) in the commit's message or author"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			repo := &fakeWritten{}
			repo.add(c1, "clean.go", "package clean\n")
			repo.add(c.commit, c.path, c.content)
			hits, err := scanBranch(t.Context(), repo, vcs.Collected{}, testSecrets())
			if err != nil || len(hits) == 0 {
				t.Fatalf("hits = %v, err = %v", hits, err)
			}
			said := describeHits(hits)
			if !strings.Contains(said, c.want) {
				t.Errorf("the scan said %q, want it to hold %q", said, c.want)
			}
			for _, s := range testSecrets() {
				if strings.Contains(said, s.value.Reveal()) {
					t.Errorf("the report holds a secret's value: %q", said)
				}
			}
		})
	}

	t.Run("a clean branch has no hit", func(t *testing.T) {
		t.Parallel()
		repo := &fakeWritten{}
		repo.add(c1, "main.go", "package main\n// sk-ant-oat01 is how a token starts\n")
		repo.add(c1, "", "tree abc\n\nan ordinary message\n")
		if hits, err := scanBranch(t.Context(), repo, vcs.Collected{}, testSecrets()); err != nil || len(hits) != 0 {
			t.Errorf("hits = %v, err = %v", hits, err)
		}
	})
	t.Run("a branch that cannot be read is an error, not a pass", func(t *testing.T) {
		t.Parallel()
		repo := &fakeWritten{err: errors.New("git said no")}
		if _, err := scanBranch(t.Context(), repo, vcs.Collected{}, testSecrets()); err == nil {
			t.Error("a scan that could not read the branch passed")
		}
	})
}

// wrap breaks s into lines of n characters, as base64 and xxd do.
func wrap(s string, n int) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + "\n")
		s = s[n:]
	}
	return b.String() + s + "\n"
}

// mixCase puts every third letter in upper case.
func mixCase(s string) string {
	out := []byte(s)
	for i := range out {
		if i%3 == 0 && 'a' <= out[i] && out[i] <= 'z' {
			out[i] -= 'a' - 'A'
		}
	}
	return string(out)
}

// A secret whose base64 holds the two characters the alphabets differ in is
// found in either alphabet. The secrets saasy holds are plain text, and plain
// text encodes to those characters too.
func TestScanFindsBase64InEitherAlphabet(t *testing.T) {
	t.Parallel()
	const odd = "tok>>>???~~~>>>???~~~>>>???~~~end"
	std := base64.StdEncoding.EncodeToString([]byte(odd))
	url := base64.URLEncoding.EncodeToString([]byte(odd))
	if std == url || !strings.ContainsAny(std, "+/") {
		t.Fatalf("fixture: the secret must encode differently in the two alphabets: %q, %q", std, url)
	}
	secrets := []held{{"the odd token", odd}}
	for name, text := range map[string]string{"the standard alphabet": std, "the URL alphabet": url} {
		if hits := scanText("value: "+text, secrets); len(hits) != 1 || hits[0].Form != "in base64" {
			t.Errorf("%s: hits = %v", name, hits)
		}
	}
}

// What goes into the records has the run's secrets taken out: one that
// stands in one piece is replaced by its name, and a text that holds one
// spread over lines is replaced whole.
func TestRedactTakesSecretsOutOfTextForTheRecords(t *testing.T) {
	t.Parallel()
	secrets := testSecrets()
	if got := redact("an ordinary reason", secrets); got != "an ordinary reason" {
		t.Errorf("a clean text was changed: %q", got)
	}
	got := redact("env said LOGIN="+testLogin+" and GH="+testGitHub+" end", secrets)
	if got != "env said LOGIN=[the login token removed] and GH=[the GitHub token removed] end" {
		t.Errorf("secrets as written: %q", got)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("x" + testLogin))
	bridgeHex := hex.EncodeToString([]byte(testBridge))
	// bare is a text as a reader could put it back together: line breaks,
	// spaces, and escaped line breaks gone, in lower case. The test judges
	// with it and not with the search under test.
	breaks := regexp.MustCompile(`\\+[nrt]|\s`)
	bare := func(s string) string { return strings.ToLower(breaks.ReplaceAllString(s, "")) }
	for name, c := range map[string]struct{ text, payload string }{
		"base64 in one piece":               {"blob " + encoded, encoded},
		"base64 in lines":                   {"blob\n" + wrap(encoded, 20), encoded},
		"base64 in lines, inside a quote":   {`said "` + strings.ReplaceAll(wrap(encoded, 20), "\n", `\n`) + `"`, encoded},
		"base64 in lines, quoted twice":     {`said "` + strings.ReplaceAll(wrap(encoded, 20), "\n", `\\n`) + `"`, encoded},
		"hex":                               {"dump " + bridgeHex, bridgeHex},
		"hex in mixed case":                 {"dump " + mixCase(bridgeHex), bridgeHex},
		"as written with a break inside":    {"value " + testGitHub[:9] + "\n" + testGitHub[9:], testGitHub},
		"as written with a carriage return": {"value " + testGitHub[:9] + "\r" + testGitHub[9:], testGitHub},
	} {
		if !strings.Contains(bare(c.text), bare(c.payload)) {
			t.Fatalf("fixture %s: the text does not hold its payload", name)
		}
		got := redact(c.text, secrets)
		if strings.Contains(bare(got), bare(c.payload)) {
			t.Errorf("%s: the secret is still in %q", name, got)
		}
		if !strings.Contains(got, "removed") {
			t.Errorf("%s: the redaction should say that it took something out: %q", name, got)
		}
	}
}

// A secret held with a character that draws nothing inside it (a zero-width
// space, a soft hyphen, a no-break space) is named by HeldIn and taken out by
// RedactWith, no half of it left, as one broken by white space is; a text
// with such a character and no secret is named by neither, and RedactWith
// gives it back as it came, the character kept.
func TestASecretBrokenByACharacterThatDrawsNothingIsHeldAndRedacted(t *testing.T) {
	t.Parallel()
	s := Secrets{GitHub: testGitHub}
	heldIn := s.HeldIn(nil)
	for _, r := range []rune{0x200b, 0x00ad, 0x00a0} {
		inside := string(r)
		text := "token " + testGitHub[:10] + inside + testGitHub[10:] + " end"
		if got := heldIn(text); got != "the GitHub token ("+EnvGitHubToken+")" {
			t.Errorf("U+%04X: HeldIn named %q", r, got)
		}
		if got := s.RedactWith(text, nil); !strings.Contains(got, "removed") || strings.Contains(got, testGitHub[:10]) || strings.Contains(got, testGitHub[10:]) {
			t.Errorf("U+%04X: RedactWith gave %q", r, got)
		}
		clean := "zorb" + inside + "lax"
		if got := heldIn(clean); got != "" {
			t.Errorf("U+%04X: HeldIn named %q in a text with no secret", r, got)
		}
		if got := s.RedactWith(clean, nil); got != clean {
			t.Errorf("U+%04X: RedactWith changed a text with no secret to %q", r, got)
		}
	}
}

// A bridge call whose arguments hold a secret is named for the broker to
// refuse, wherever in the arguments it is and however JSON wrote it.
func TestWithheldFindsASecretInABridgeCallsArguments(t *testing.T) {
	t.Parallel()
	secrets := testSecrets()
	wrapped := wrap(base64.StdEncoding.EncodeToString([]byte(testLogin)), 30)
	encodedArgs, err := json.Marshal(map[string]any{"id": "ex-3f9a1c2", "text": "see:\n" + wrapped})
	if err != nil {
		t.Fatal(err)
	}
	// Every character of the token as a JSON escape: nothing of it stands in
	// the arguments as they came, and the value the tool would write is the
	// token.
	var escaped strings.Builder
	for _, r := range testGitHub {
		escaped.WriteString(`\u` + hex.EncodeToString([]byte{0, byte(r)}))
	}
	for name, c := range map[string]struct{ args, want string }{
		"written as JSON escapes":       {`{"text":"token ` + escaped.String() + `"}`, "the GitHub token"},
		"clean":                         {`{"id":"ex-3f9a1c2","text":"a summary"}`, ""},
		"as written in a value":         {`{"text":"token ` + testGitHub + `"}`, "the GitHub token"},
		"in a nested value":             {`{"request":{"command":["curl","-H","` + testLogin + `"]}}`, "the login token"},
		"in a key":                      {`{"` + testBridge + `":1}`, "the bridge token"},
		"base64 in lines, JSON-escaped": {string(encodedArgs), "the login token"},
		"two secrets":                   {`{"a":"` + testLogin + `","b":"` + testGitHub + `"}`, "the login token and the GitHub token"},
		"arguments that are not JSON":   {`not json ` + testLogin, "the login token"},
	} {
		if got := withheld([]byte(c.args), secrets); got != c.want {
			t.Errorf("%s: withheld = %q, want %q", name, got, c.want)
		}
	}
}

// A secret is found wherever it lies in a large file, across the pieces the
// file is read in.
func TestSearchFindsAMatchAcrossPieces(t *testing.T) {
	t.Parallel()
	needles := needlesFor(testSecrets())
	for _, at := range []int{0, scanChunk - 10, scanChunk - 1, scanChunk, 3*scanChunk - len(testLogin)/2, 5 * scanChunk} {
		big := bytes.Repeat([]byte{'a'}, 6*scanChunk)
		copy(big[at:], testLogin)
		// One byte at a time and in large reads: the pieces a reader hands
		// over are not the scan's to choose.
		for _, r := range []io.Reader{bytes.NewReader(big), iotestOneByte{bytes.NewReader(big[max(0, at-100):min(len(big), at+200)])}} {
			found, err := search(r, needles)
			if err != nil || !found[0] {
				t.Errorf("a secret at offset %d was not found (%v)", at, err)
			}
		}
	}
	// The login one character short is not the login, and still a token by
	// its form, which the searches by form alone find.
	found, _ := search(strings.NewReader(testLogin[:len(testLogin)-1]), needles)
	for i := range found {
		if !needles[i].byForm {
			t.Errorf("a secret with its last character missing is not the secret: %v", found)
		}
	}
}

// iotestOneByte reads one byte per call.
type iotestOneByte struct{ r io.Reader }

func (o iotestOneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestScanTextFindsASecretInAPullRequestsBody(t *testing.T) {
	t.Parallel()
	body := "## Builder's summary\n\n```text\nI saved the token " + base64.StdEncoding.EncodeToString([]byte("k="+testLogin)) + " for later\n```\n"
	hits := scanText(body, testSecrets())
	if len(hits) != 1 || hits[0].String() != "the pull request's text holds the login token (in base64)" {
		t.Errorf("hits = %v", hits)
	}
	if hits := scanText("an ordinary summary", testSecrets()); len(hits) != 0 {
		t.Errorf("a clean body: %v", hits)
	}
}

// The two secrets come from saasy's environment and are taken out of it, so
// nothing saasy starts inherits them; a run without both is refused. The
// setup token's variable and its _FILE variable are taken out with them,
// unread.
func TestSecretsComeFromTheEnvironmentAndLeaveIt(t *testing.T) {
	t.Setenv(EnvAPIKey, testLogin)
	t.Setenv(EnvGitHubToken, testGitHub)
	t.Setenv(EnvSetupToken, testLogin+"-setup")
	t.Setenv(EnvSetupToken+fileSuffix, "/nowhere/setup-token")
	s, err := SecretsFromEnv()
	// The API key is an account's secret by its name.
	if err != nil || s.Accounts[EnvAPIKey].Reveal() != testLogin || s.GitHub.Reveal() != testGitHub {
		t.Fatalf("secrets = %v, err = %v", s, err)
	}
	if _, held := s.Accounts[EnvSetupToken]; held || len(s.Accounts) != 1 || len(s.loginFiles) != 0 {
		t.Errorf("the setup token's variable was read: %d secrets, %d files", len(s.Accounts), len(s.loginFiles))
	}
	for _, name := range []string{EnvAPIKey, EnvGitHubToken, EnvSetupToken, EnvSetupToken + fileSuffix} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is still in saasy's environment", name)
		}
	}
	// A config with no hosts table: github.com in token mode.
	github := config.Default().CodeHosts()
	if err := s.Check(github); err != nil {
		t.Errorf("both set: %v", err)
	}
	for name, c := range map[string]struct {
		s    Secrets
		want string
	}{
		"no GitHub token":             {Secrets{Login: testLogin}, EnvGitHubToken + " is not set"},
		"a short value":               {Secrets{Login: "hunter2", GitHub: testGitHub}, "that is not a token"},
		"white space":                 {Secrets{Login: testLogin, GitHub: runner.Secret(testGitHub + "\n")}, "that is not a token"},
		"an account's short secret":   {Secrets{Accounts: map[string]runner.Secret{"TEAM_KEY": "hunter2"}, GitHub: testGitHub}, "TEAM_KEY is 7 bytes long"},
		"an account's secret, spaced": {Secrets{Accounts: map[string]runner.Secret{"TEAM_KEY": testLogin + " x"}, GitHub: testGitHub}, "that is not a token"},
	} {
		if err := c.s.Check(github); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The login is its Builder's account's, wanted before the claim
	// (claudeLogin), not by Check: a Codex Builder's run holds none.
	if err := (Secrets{GitHub: testGitHub}).Check(github); err != nil {
		t.Errorf("no login token: %v", err)
	}
}

// The code-host tools' token variables are no secret saasy reads: none is
// among saasy's own names, which the daemon's children's environment drops
// too (daemon.childEnv), and a run's read of its secrets, serve's, the read of
// the accounts' secrets, and a command that publishes each leave every one in
// saasy's own environment as it was. The one start that leaves them out is
// internal/architect's TestArchitectHandsOverNoCodeHostToolsToken, which
// holds ToolTokenNames to these names.
func TestACodeHostToolsTokenIsNoSecretSaasyReads(t *testing.T) {
	tools := []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITHUB_PASSWORD", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN", "LAB_CORE_TOKEN", "CI_JOB_TOKEN"}
	for _, name := range tools {
		if slices.Contains(EnvNames, name) {
			t.Errorf("%s is among saasy's own secrets' names", name)
		}
	}
	set := func() {
		// saasy's own, which each read takes out, come back at the test's end.
		for _, name := range EnvNames {
			t.Setenv(name, "")
		}
		for _, name := range tools {
			t.Setenv(name, "value-of-"+name)
		}
	}
	kept := func(read string) {
		t.Helper()
		for _, name := range tools {
			if got, set := os.LookupEnv(name); !set || got != "value-of-"+name {
				t.Errorf("%s took %s out of saasy's environment", read, name)
			}
		}
	}
	set()
	s, err := SecretsFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	kept("SecretsFromEnv")
	set()
	t.Setenv("TEAM_KEY", testLogin)
	var sources []Source
	if err := s.AccountsFromEnv([]string{"TEAM_KEY"}, &sources); err != nil {
		t.Fatal(err)
	}
	kept("AccountsFromEnv")
	set()
	if _, _, err := PublisherFromEnv(config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken}); err != nil {
		t.Fatal(err)
	}
	kept("PublisherFromEnv")
}

const testGitLab = "glpat-not-a-real-token-0123456789"

// testKey is a key in the shape a GitHub App's settings page gives: one RSA
// PRIVATE KEY block, its body in lines of 64, of which the last is shorter
// than a line searched for on its own. Its bytes are not a key: nothing here
// parses one.
func testKey() string {
	der := make([]byte, 0, 1170)
	sum := sha256.Sum256([]byte("not a real key"))
	for len(der) < 1170 {
		der = append(der, sum[:]...)
		sum = sha256.Sum256(sum[:])
	}
	return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der[:1170]})))
}

// rsaKey is a real RSA key, made once, for what parses the App's key.
var rsaKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

// appKey is rsaKey in PEM, in PKCS#1 as the App's settings page gives it.
func appKey() string {
	return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey())})))
}

// pkcs8 is key in PEM, in PKCS#8.
func pkcs8(t *testing.T, key any) runner.Secret {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return runner.Secret(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// bodyLines are the lines of a PEM key's body.
func bodyLines(key string) []string {
	lines := strings.Split(key, "\n")
	return lines[1 : len(lines)-1]
}

// piped is s as a child reads it back from the pipe the daemon writes.
func piped(t *testing.T, s Secrets) Secrets {
	t.Helper()
	raw, err := s.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := parsePipe(raw)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Each secret of the table, the run's own identity on its code host, is read
// by name, the App's key by value or from the file its variable names, and
// every variable of them is taken out of saasy's environment, a refused one
// too. Printed, a secret is nothing; logged, it is taken out of the line;
// handed to a child the daemon starts, it is passed by its name, the key by
// its value, on the child's pipe.
func TestEachSecretIsReadOnceAndNeverShown(t *testing.T) {
	key := testKey()
	gone := func(when string) {
		t.Helper()
		for _, name := range EnvNames {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: %s is still in saasy's environment", when, name)
			}
		}
	}
	set := func(value, file string) {
		t.Setenv(EnvAPIKey, testLogin)
		t.Setenv(EnvSetupToken, testLogin)
		t.Setenv(EnvGitHubToken, testGitHub)
		t.Setenv(EnvGitHubAppKey, value)
		t.Setenv(EnvGitHubAppKeyFile, file)
		t.Setenv(EnvGitLabToken, testGitLab)
	}
	set(key+"\n", "")
	s, err := SecretsFromEnv()
	if err != nil || s.Accounts[EnvAPIKey].Reveal() != testLogin || s.GitHub.Reveal() != testGitHub || s.GitHubAppKey.Reveal() != key || s.GitLab.Reveal() != testGitLab {
		t.Fatalf("by value: %v", err)
	}
	gone("by value")
	if said := fmt.Sprintf("%v %+v %#v", s, s, s); strings.Contains(said, testGitLab) || strings.Contains(said, "PRIVATE KEY") || strings.Contains(said, testGitHub) || strings.Contains(said, testLogin) {
		t.Errorf("printed, the secrets show: %s", said)
	}
	line := s.Redact("child said GITLAB_TOKEN=" + testGitLab + " and " + bodyLines(key)[4] + " and\n" + key)
	for _, value := range append([]string{testGitLab, "BEGIN RSA PRIVATE KEY"}, bodyLines(key)[:len(bodyLines(key))-1]...) {
		if strings.Contains(line, value) {
			t.Errorf("the line logged still holds %q: %s", value, line)
		}
	}
	if !strings.Contains(line, "[the GitLab token ("+EnvGitLabToken+") removed]") || !strings.Contains(line, "[the GitHub App's key ("+EnvGitHubAppKey+") removed]") {
		t.Errorf("the line logged says nothing of what was taken out: %s", line)
	}
	// A child's secrets go on its pipe, by name, never in its environment.
	if got := piped(t, s); got.Login != s.Login || got.GitHub != s.GitHub || got.GitHubAppKey != s.GitHubAppKey || got.GitLab != s.GitLab {
		t.Errorf("a child's secrets are not handed on as they were read")
	}
	if raw, err := (Secrets{Login: testLogin, LoginVar: EnvAPIKey, GitHub: testGitHub}).Pipe(nil); err != nil || strings.Contains(string(raw), EnvGitLabToken) || strings.Contains(string(raw), EnvGitHubAppKey) {
		t.Errorf("a secret not set is not handed on, empty or otherwise: %v", err)
	}

	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file := write("app.pem", key+"\n")
	set("", file)
	if s, err = SecretsFromEnv(); err != nil || s.GitHubAppKey.Reveal() != key {
		t.Fatalf("from its file: %v", err)
	}
	gone("from its file")
	if raw, err := s.Pipe(nil); err != nil || piped(t, s).GitHubAppKey.Reveal() != key || strings.Contains(string(raw), file) {
		t.Errorf("a key read from its file is handed to a child by its value: %v", err)
	}

	link := filepath.Join(dir, "link.pem")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	twice := write("twice.pem", key)
	if err := os.Link(twice, filepath.Join(dir, "second-name.pem")); err != nil {
		t.Fatal(err)
	}
	// As ssh refuses a private key its group or others may read.
	open := write("open.pem", key)
	if err := os.Chmod(open, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ value, file, want string }{
		"both the value and the file":                {key, file, EnvGitHubAppKey + " and " + EnvGitHubAppKeyFile + " are both set"},
		"a link":                                     {"", link, "a link is refused"},
		"a file of two names":                        {"", twice, "a file with one name is read"},
		"a file over 16 KiB":                         {"", write("big.pem", strings.Repeat("k", maxKeyFile+1)), "over the 16384 allowed"},
		"an empty file":                              {"", write("empty.pem", " \n"), "and it is empty"},
		"a relative path":                            {"", "app.pem", "give its absolute path"},
		"a file that is not there":                   {"", filepath.Join(dir, "none.pem"), "cannot be opened as a plain file"},
		"a folder":                                   {"", dir, "not a regular file"},
		"a file its group and others may read":       {"", open, "its mode is 0644, which opens it to its group or others: a private key's file is its owner's alone, as ssh refuses one that is not; chmod 600 it"},
		"the key in the file's variable":             {"", key, EnvGitHubAppKeyFile + " does not look like a path: its value, " + fmt.Sprint(len(key)) + " characters, is not an absolute path free of control characters, and is not repeated here in case it is a secret. It holds a line break, as a PEM key does, so it looks like the key itself: set " + EnvGitHubAppKey + " to the key instead"},
		"the key on one line in the file's variable": {"", strings.ReplaceAll(key, "\n", ""), "It holds -----BEGIN, as a PEM key does, so it looks like the key itself"},
		"a token in the file's variable":             {"", testGitHub, EnvGitHubAppKeyFile + " does not look like a path: its value, " + fmt.Sprint(len(testGitHub)) + " characters"},
		"a path with a control character":            {"", filepath.Join(dir, "app\x1b.pem"), "does not look like a path"},
		"a path with a line break at its end":        {"", file + "\n", fmt.Sprintf("%s is %q, an absolute path with a line break at its end", EnvGitHubAppKeyFile, file+"\n")},
		"a path with a space, said in quotes":        {"", filepath.Join(dir, "my key.pem"), fmt.Sprintf("%s names %q, which saasy reads once", EnvGitHubAppKeyFile, filepath.Join(dir, "my key.pem"))},
	} {
		set(c.value, c.file)
		_, err := SecretsFromEnv()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
			gone(name)
			continue
		}
		for _, value := range append([]string{testGitHub}, bodyLines(key)...) {
			if strings.Contains(err.Error(), value) {
				t.Errorf("%s: the refusal holds a secret: %v", name, err)
			}
		}
		// The file itself is held to one name and no link; the folders on
		// the way to it are not (safefs.ReadPrivate).
		if strings.Contains(err.Error(), "never through a link") {
			t.Errorf("%s: the refusal says more of links than is checked: %v", name, err)
		}
		// The path is said once, quoted, and not again by the error of the
		// open under it.
		if n := strings.Count(err.Error(), c.file); c.file != "" && n > 1 {
			t.Errorf("%s: the refusal says the path %d times: %v", name, n, err)
		}
		gone(name)
	}
	set("", file+"\n")
	if _, err := SecretsFromEnv(); err == nil || strings.Contains(err.Error(), "looks like the key") {
		t.Errorf("a path with a line break at its end is said to look like the key: %v", err)
	}
	if err := os.Chmod(open, 0o600); err != nil {
		t.Fatal(err)
	}
	set("", open)
	if s, err = SecretsFromEnv(); err != nil || s.GitHubAppKey.Reveal() != key {
		t.Errorf("the same file, its owner's alone: %v", err)
	}
}

// Check wants, per host of the table, what its kind and mode need: the GitHub
// token in token mode, the App's key in app mode, the GitLab token for a
// gitlab host; and nothing a table without that host needs, nor the login,
// which its Builder's account wants before the claim. A missing one names the
// host, the mode, and the variable. Every secret set is held to its form,
// wanted or not, since every one is searched for.
func TestCheckWantsWhatEachHostsModeNeeds(t *testing.T) {
	t.Parallel()
	key := runner.Secret(appKey())
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken}
	app := map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"}}
	gitlab := map[string]config.Host{"gitlab.example.org": {Kind: config.HostGitLab, Identity: config.IdentityToken}}
	every := map[string]config.Host{"ghe.example.com": token, "github.com": app["github.com"], "gitlab.example.org": gitlab["gitlab.example.org"]}
	// A key encrypted the legacy way: its block carries the two headers.
	block, _ := pem.Decode([]byte(key))
	block.Headers = map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-128-CBC,00112233445566778899AABBCCDDEEFF"}
	encrypted := runner.Secret(strings.TrimSpace(string(pem.EncodeToMemory(block))))
	for name, c := range map[string]struct {
		hosts map[string]config.Host
		s     Secrets
	}{
		"no hosts table, a GitHub token": {config.Default().CodeHosts(), Secrets{Login: testLogin, GitHub: testGitHub}},
		"app mode, the key alone":        {app, Secrets{Login: testLogin, GitHubAppKey: key}},
		"app mode, the key in PKCS#8":    {app, Secrets{Login: testLogin, GitHubAppKey: pkcs8(t, rsaKey())}},
		"a gitlab host, its token alone": {gitlab, Secrets{Login: testLogin, GitLab: testGitLab}},
		// The login is its Builder's account's, wanted before the claim and
		// not by Check.
		"no login, a gitlab host": {gitlab, Secrets{GitLab: testGitLab}},
		"every kind and mode":     {every, Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: key, GitLab: testGitLab}},
	} {
		if err := c.s.Check(c.hosts); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		hosts map[string]config.Host
		s     Secrets
		want  string
	}{
		"no GitHub token":                           {every, Secrets{Login: testLogin, GitHubAppKey: key, GitLab: testGitLab}, EnvGitHubToken + " is not set: host ghe.example.com is a github host in token mode by this machine's config, which needs a GitHub token that may push to the builder's repository and open pull requests on it: Contents write, since the branch is pushed with it, and Pull requests write (a classic token: the repo scope). Start saasy under your secrets manager"},
		"no App key":                                {every, Secrets{Login: testLogin, GitHub: testGitHub, GitLab: testGitLab}, EnvGitHubAppKey + " is not set: host github.com is a github host in app mode by this machine's config, which needs the GitHub App's private key"},
		"no GitLab token":                           {every, Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: key}, EnvGitLabToken + " is not set: host gitlab.example.org is a gitlab host in token mode by this machine's config"},
		"a key that is not PEM":                     {app, Secrets{Login: testLogin, GitHubAppKey: testGitHub}, "does not hold a PEM private key"},
		"a key and more":                            {app, Secrets{Login: testLogin, GitHubAppKey: key + "\n" + key}, "does not hold a PEM private key and nothing else"},
		"a certificate in place of one":             {app, Secrets{Login: testLogin, GitHubAppKey: runner.Secret(strings.ReplaceAll(string(key), "RSA PRIVATE KEY", "CERTIFICATE"))}, "does not hold a PEM private key"},
		"a short token no host wants":               {app, Secrets{Login: testLogin, GitHubAppKey: key, GitLab: "glpat-short"}, EnvGitLabToken + " is 11 bytes long, or holds white space: that is not a token"},
		"a token of 12 characters in 18 bytes":      {app, Secrets{Login: testLogin, GitHubAppKey: key, GitLab: "glpat-éééééé"}, EnvGitLabToken + " is 18 bytes long, or holds white space: that is not a token"},
		"a key no host wants, not PEM":              {gitlab, Secrets{Login: testLogin, GitLab: testGitLab, GitHubAppKey: "not a key at all, but long"}, "does not hold a PEM private key"},
		"a key encrypted with a passphrase":         {app, Secrets{Login: testLogin, GitHubAppKey: encrypted}, EnvGitHubAppKey + ", or the file " + EnvGitHubAppKeyFile + " names, holds a PEM key with headers, as one encrypted with a passphrase does (Proc-Type, DEK-Info): the key must be unencrypted, as GitHub issues it"},
		"a key with its line breaks written as \\n": {app, Secrets{Login: testLogin, GitHubAppKey: runner.Secret(strings.ReplaceAll(string(key), "\n", `\n`))}, `has its line breaks written as \n: a PEM key is read with real line breaks, not \n written out`},
		"a PEM block that is no RSA key":            {app, Secrets{Login: testLogin, GitHubAppKey: runner.Secret(testKey())}, EnvGitHubAppKey + ", or the file " + EnvGitHubAppKeyFile + " names, holds a PEM block that does not parse as an RSA private key"},
		"an elliptic curve key":                     {app, Secrets{Login: testLogin, GitHubAppKey: pkcs8(t, ec)}, "does not parse as an RSA private key"},
	} {
		err := c.s.Check(c.hosts)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
			continue
		}
		for _, value := range []string{testLogin, testGitHub, testGitLab, bodyLines(string(key))[0]} {
			if strings.Contains(err.Error(), value) {
				t.Errorf("%s: the refusal holds a secret: %v", name, err)
			}
		}
	}
}

// The scan finds each secret of the table in each form it knows, and a key in
// PEM by its bytes, in the same forms, which is its body whole however it is
// wrapped, and by any one line of its body. A report says the one form that
// says most, names the place, and never holds the value.
func TestTheKeyIsFoundByTheScan(t *testing.T) {
	t.Parallel()
	key := testKey()
	secrets := Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: runner.Secret(key), GitLab: testGitLab}.held()
	block, _ := pem.Decode([]byte(key))
	lines := bodyLines(key)
	const keyName = "the GitHub App's key (" + EnvGitHubAppKey + ")"
	for _, c := range []struct{ name, content, want string }{
		{"the key as written", "-- a key --\n" + key + "\n", keyName + " (as written) in the file"},
		{"the key with other line ends", strings.ReplaceAll(key, "\n", "\r\n"), keyName + " (as written, over more than one line)"},
		{"its body alone, wrapped at 76", wrap(base64.StdEncoding.EncodeToString(block.Bytes), 76), keyName + " (its PEM body)"},
		{"one line of its body", "secret = \"" + lines[3] + "\"\n", keyName + " (a line of its PEM body)"},
		{"two lines of its body, said once", lines[2] + "\n...\n" + lines[9] + "\n", keyName + " (a line of its PEM body)"},
		{"its bytes in hex", wrap(hex.EncodeToString(block.Bytes), 60), keyName + " (its key's bytes, in hex)"},
		{"its bytes, as a file of them", string(block.Bytes), keyName + " (its key's bytes)"},
		{"the key's file in base64", base64.StdEncoding.EncodeToString([]byte(key + "\n")), keyName + " (in base64)"},
		{"the GitLab token", "GITLAB_TOKEN=" + testGitLab + "\n", "the GitLab token (" + EnvGitLabToken + ") (as written)"},
		{"the GitLab token in base64", base64.StdEncoding.EncodeToString([]byte("t=" + testGitLab)), "the GitLab token (" + EnvGitLabToken + ") (in base64)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			repo := &fakeWritten{}
			repo.add("1111111111111111111111111111111111111111", "secrets/app.txt", c.content)
			hits, err := scanBranch(t.Context(), repo, vcs.Collected{}, secrets)
			if err != nil || len(hits) != 1 {
				t.Fatalf("want one hit, got %v (%v)", hits, err)
			}
			said := describeHits(hits) + " " + scanText(c.content, secrets)[0].String()
			if !strings.Contains(said, c.want) {
				t.Errorf("the scan said %q, want %q", said, c.want)
			}
			for _, value := range append([]string{testGitLab}, lines[:len(lines)-1]...) {
				if strings.Contains(said, value) {
					t.Errorf("the report holds a secret: %q", said)
				}
			}
		})
	}
	// The last line of the body is shorter than a line searched for alone:
	// on its own, it is not the key.
	if last := lines[len(lines)-1]; len(last) >= minPEMLine {
		t.Fatalf("fixture: the body's last line is %d characters", len(last))
	} else if hits := scanText("tail "+last, secrets); len(hits) != 0 {
		t.Errorf("the body's short last line alone: %v", hits)
	}
}

// A trap the scan keeps (.saasy/blueprints/knowledge/gotchas.md): the lines of
// a PKCS#1 key's body that lie inside its modulus are in the matching public
// key's base64 too, written on one line, since the modulus starts at the same
// place in a group of three bytes in both. A branch that holds the App's
// public key so is refused, which is fail-closed: GitHub never shows an App's
// public key.
func TestTheAppsPublicKeyOnOneLineHoldsLinesOfItsKey(t *testing.T) {
	t.Parallel()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})))
	pub, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	secrets := Secrets{Login: testLogin, GitHubAppKey: runner.Secret(key)}.held()
	if hits := scanText(base64.StdEncoding.EncodeToString(pub), secrets); len(hits) != 1 || hits[0].Form != formLine {
		t.Errorf("the public key's base64 on one line: %v", hits)
	}
	if hits := scanText(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})), secrets); len(hits) != 0 {
		t.Errorf("the public key in PEM, in lines of 64, which start elsewhere in the modulus: %v", hits)
	}
}

// One run of a Builder at a time on a machine; another Builder is not held.
func TestASecondRunOfABuilderIsRefusedWhileTheFirstGoes(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	release, err := acquireLock(p, "proj", "api", "run-one")
	if err != nil {
		t.Fatalf("the first run: %v", err)
	}
	if _, err := acquireLock(p, "proj", "api", "run-two"); err == nil || !strings.Contains(err.Error(), "a run of builder api is going on this machine (run run-one, process") {
		t.Errorf("a second run of the same builder: %v", err)
	}
	other, err := acquireLock(p, "proj", "web", "run-three")
	if err != nil {
		t.Errorf("a run of another builder: %v", err)
	} else {
		other()
	}
	release()
	again, err := acquireLock(p, "proj", "api", "run-four")
	if err != nil {
		t.Fatalf("a run after the first ended: %v", err)
	}
	again()
}
