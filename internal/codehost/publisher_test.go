package codehost

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// Each of saasy's two Apps asks every token for the one repository it is
// minted for and its own permissions alone: the Builders' App its three, the
// publishing App contents write and metadata read, so that a publishing App
// registered with those two alone is never refused a token that asks no
// Workflows, where the Builders' App would be on the same installation; a
// Workflows ask on it is refused. A refusal of a token GitHub will not
// mint says the permissions the token was asked with, and what the App's
// registration is short of where the installation shows it; a 422 whose lack
// it does not show names only what was asked. Each names the App by its
// role, as every other refusal of it does.
func TestEachAppsTokenIsAskedWithItsOwnPermissionsAlone(t *testing.T) {
	builders := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}
	publishing := map[string]string{"contents": "write", "metadata": "read"}
	for _, c := range []struct {
		name    string
		role    role
		granted map[string]string
		// asked is what the token is asked with; want, when set, the words of
		// the refusal.
		asked map[string]string
		want  string
	}{
		{"the Builders' App on its own installation", buildersApp, builders, builders, ""},
		{"the publishing App on exactly its two", publisherApp, publishing, publishing, ""},
		{"the publishing App on the Builders' App's three", publisherApp, builders, publishing, ""},
		{"the Builders' App on the publishing App's two", buildersApp, publishing, builders,
			"minting a token of the GitHub App with client ID " + testClientID + " for saasyville/example: GitHub answered 422 (The permissions requested are not granted to this installation.): the App's registration is short of pull_requests: write (it holds none), which the run's token is asked with. The App holds exactly Contents write, Pull requests write, and Metadata read: add what is missing on the App's settings page"},
		{"the publishing App with contents read", publisherApp, map[string]string{"contents": "read", "metadata": "read"}, publishing,
			"minting a token of the publishing App with client ID " + testClientID + " for saasyville/example: GitHub answered 422 (The permissions requested are not granted to this installation.): the publishing App's registration is short of contents: write (it holds read), which a publication's token is asked with. The publishing App holds Contents write and Metadata read, and Workflows write where the code holds workflow files: add what is missing on the App's settings page"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, host := newAppWorldAs(t, c.role)
			w.granted = c.granted
			cred, err := g.Credential(t.Context(), hall)
			switch {
			case c.want == "" && (err != nil || len(w.tokens()) != 1 || cred.Token.Reveal() != w.tokens()[0]):
				t.Fatalf("want a token minted: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			mints := 0
			for _, a := range host.asked() {
				if a.Path != "/app/installations/42/access_tokens" {
					continue
				}
				mints++
				var body map[string]any
				want := map[string]any{"repositories": []any{"example"}, "permissions": map[string]any{}}
				for name, level := range c.asked {
					want["permissions"].(map[string]any)[name] = level
				}
				if err := json.Unmarshal(a.Body, &body); err != nil || !reflect.DeepEqual(body, want) {
					t.Errorf("the token was asked with %s, want %v and nothing wider", a.Body, want)
				}
			}
			if mints != 1 {
				t.Errorf("%d mints asked, want one", mints)
			}
		})
	}

	// A 422 whose lack the installation does not show names what was asked.
	g, w, _ := newAppWorldAs(t, publisherApp)
	w.answers["/app/installations/42/access_tokens"] = "HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"Validation Failed"}`
	if _, err := g.Credential(t.Context(), hall); err == nil || !strings.Contains(err.Error(), "GitHub answered 422 (Validation Failed) to a token asked with contents write and metadata read: the publishing App's registration may be short of one of them") {
		t.Errorf("a 422 with nothing lacking: %v", err)
	}
	g, w, _ = newAppWorld(t)
	w.answers["/app/installations/42/access_tokens"] = "HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"Validation Failed"}`
	if _, err := g.Credential(t.Context(), hall); err == nil || !strings.Contains(err.Error(), "GitHub answered 422 (Validation Failed) to a token asked with contents write, pull requests write, and metadata read: the App's registration may be short of one of them") {
		t.Errorf("the Builders' App's 422 with nothing lacking: %v", err)
	}

	// The publishing App's key refused names its own variables.
	g, w, _ = newAppWorldAs(t, publisherApp)
	w.answers["/app"] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"A JSON web token could not be decoded"}`
	if _, err := g.AppLogin(t.Context()); !errors.As(err, new(*KeyRefusedError)) || !strings.Contains(err.Error(), "the private key of the publishing App with client ID "+testClientID+" (401: A JSON web token could not be decoded)") || !strings.Contains(err.Error(), "Give SAASY_GITHUB_PUBLISHER_KEY, or the file SAASY_GITHUB_PUBLISHER_KEY_FILE names, a key the App's settings page made") {
		t.Errorf("the publishing App's key refused: %v", err)
	}

	// The adapter as a command that publishes makes it.
	key := runner.Secret(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey())}))
	pub, err := NewGitHubPublisher(testClientID, key, "1.2.3")
	if err != nil || pub.App == nil || !reflect.DeepEqual(pub.App.role.asked(false), publishing) || pub.Client == nil {
		t.Fatalf("NewGitHubPublisher: %v", err)
	}
	if said := fmt.Sprintf("%v %+v %s", pub.App, pub.App, pub.App); said != "publishing App "+testClientID+" "+redacted+" publishing App "+testClientID+" "+redacted+" publishing App "+testClientID+" "+redacted {
		t.Errorf("the publishing App printed: %s", said)
	}
	// The Builders' App asks its three whether Workflows is asked of it or not.
	if app, err := NewGitHubApp(testClientID, key, "1.2.3"); err != nil || !reflect.DeepEqual(app.App.role.asked(false), builders) || !reflect.DeepEqual(app.App.role.asked(true), builders) {
		t.Errorf("NewGitHubApp: %v", err)
	}
	if _, err := NewGitHubPublisher("", key, "1.2.3"); !errors.As(err, new(*ConfigError)) || !strings.Contains(err.Error(), "a publishing App is named by its client ID, and none was given: set publisher_app_client_id") {
		t.Errorf("no client ID: %v", err)
	}
	if _, err := NewGitHubPublisher(testClientID, "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----", "1.2.3"); !errors.As(err, new(*KeyRefusedError)) || !strings.Contains(err.Error(), "the private key of the publishing App with client ID "+testClientID+": its PEM block does not parse") {
		t.Errorf("a key that does not parse: %v", err)
	}
}

// A publication's token asks for Workflows write beside the publishing App's
// two only where its caller asks, for a publication that touches a workflow
// file: each token's body is exact, and the two are kept apart, so neither is
// handed out for the other. A registration short of Workflows refuses only
// the token that asked for it, and the refusal names what the App lacks. The
// Builders' App, and a token of the user's, mint no publication's token.
func TestAPublicationsTokenAsksForWorkflowsOnlyWhenItsCallerDoes(t *testing.T) {
	const mints = "/app/installations/42/access_tokens"
	bodies := func(host *testHost) []map[string]any {
		var out []map[string]any
		for _, a := range host.asked() {
			if a.Path != mints {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal(a.Body, &body); err != nil {
				t.Fatalf("a mint's body: %s", a.Body)
			}
			out = append(out, body)
		}
		return out
	}
	without := map[string]any{"repositories": []any{"example"}, "permissions": map[string]any{"contents": "write", "metadata": "read"}}
	with := map[string]any{"repositories": []any{"example"}, "permissions": map[string]any{"contents": "write", "metadata": "read", "workflows": "write"}}

	g, w, host := newAppWorldAs(t, publisherApp)
	w.granted = map[string]string{"contents": "write", "metadata": "read", "workflows": "write"}
	plain, err := g.PublicationCredential(t.Context(), hall, false)
	if err != nil {
		t.Fatal(err)
	}
	workflows, err := g.PublicationCredential(t.Context(), hall, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(host); !reflect.DeepEqual(got, []map[string]any{without, with}) {
		t.Fatalf("the mints asked %v, want one without Workflows and one with it", got)
	}
	if plain.Token == workflows.Token {
		t.Fatalf("one token handed out for both")
	}
	// Each kept, and handed out again for its own ask alone.
	again, _ := g.PublicationCredential(t.Context(), hall, false)
	againWith, _ := g.PublicationCredential(t.Context(), hall, true)
	ordinary, _ := g.Credential(t.Context(), hall)
	if again.Token != plain.Token || againWith.Token != workflows.Token || ordinary.Token != plain.Token || len(bodies(host)) != 2 {
		t.Errorf("the kept tokens were not handed out by what they were asked with: %d mints", len(bodies(host)))
	}

	// A registration short of Workflows.
	g, w, host = newAppWorldAs(t, publisherApp)
	w.granted = map[string]string{"contents": "write", "metadata": "read"}
	if _, err := g.PublicationCredential(t.Context(), hall, true); err == nil || err.Error() != "minting a token of the publishing App with client ID "+testClientID+" for saasyville/example: GitHub answered 422 (The permissions requested are not granted to this installation.): the publishing App's registration is short of workflows: write (it holds none), which a publication's token for a publication that adds, changes, or removes a file under .github/workflows/ is asked with. The publishing App holds Contents write and Metadata read, and Workflows write where the code holds workflow files: add what is missing on the App's settings page, under Permissions, and accept the new permissions on its installation" {
		t.Errorf("a registration short of Workflows: %v", err)
	}
	if _, err := g.PublicationCredential(t.Context(), hall, false); err != nil {
		t.Errorf("a publication with no workflow file on that registration: %v", err)
	}
	if got := bodies(host); !reflect.DeepEqual(got, []map[string]any{with, without}) {
		t.Errorf("the mints asked %v", got)
	}
	// A 422 whose lack the installation does not show names Workflows among
	// what was asked.
	g, w, _ = newAppWorldAs(t, publisherApp)
	w.granted = map[string]string{"contents": "write", "metadata": "read", "workflows": "write"}
	w.answers[mints] = "HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"Validation Failed"}`
	if _, err := g.PublicationCredential(t.Context(), hall, true); err == nil || !strings.Contains(err.Error(), "GitHub answered 422 (Validation Failed) to a token asked with contents write, metadata read, and workflows write: the publishing App's registration may be short of one of them") {
		t.Errorf("a 422 with nothing lacking: %v", err)
	}

	// No publication's token from the Builders' App or a user's token.
	g, _, host = newAppWorld(t)
	for _, asked := range []bool{false, true} {
		if _, err := g.PublicationCredential(t.Context(), hall, asked); err == nil || !strings.Contains(err.Error(), "a publication's token is minted by the publishing App alone") {
			t.Errorf("the Builders' App asked for a publication's token, Workflows %v: %v", asked, err)
		}
	}
	if _, err := (&GitHub{Client: host.client(t), Token: "a-users-token-of-twenty-chars"}).PublicationCredential(t.Context(), hall, true); err == nil || !strings.Contains(err.Error(), "never asks for Workflows") {
		t.Errorf("a user's token asked for a publication's token: %v", err)
	}
	if len(host.asked()) != 0 {
		t.Errorf("the host was asked %v for a token no publishing App mints", host.asked())
	}
}

// The App's bot as a commit names it: its login, <slug>[bot], and its email,
// <id>+<slug>[bot]@users.noreply.github.com, the ID that of the bot's user as
// GitHub says it, asked once with no token and kept with the App, as its
// login is. An answer that is not the App's bot, or that GitHub refuses, is
// refused and nothing is kept, so the next call asks again.
func TestTheBotsNameAndEmailAreItsLoginAndItsUsersID(t *testing.T) {
	const users = "/users/example-test%5Bbot%5D"
	for _, r := range []role{publisherApp, buildersApp} {
		g, _, host := newAppWorldAs(t, r)
		for range 2 {
			bot, err := g.AppBot(t.Context())
			if err != nil || bot != (Bot{Name: "example-test[bot]", Email: "4242+example-test[bot]@users.noreply.github.com"}) {
				t.Fatalf("the %s's bot: %+v, %v", r.called, bot, err)
			}
		}
		var asked []string
		for _, a := range host.asked() {
			asked = append(asked, a.Method+" "+a.Path)
			if a.Path == users && a.Header.Get("Authorization") != "" {
				t.Errorf("the bot's user was asked with a credential")
			}
		}
		if want := []string{"GET /app", "GET " + users}; !reflect.DeepEqual(asked, want) {
			t.Errorf("the %s's host was asked %q, want %q", r.called, asked, want)
		}
	}

	for _, c := range []struct{ name, answer, want string }{
		{"not found", "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`, "asking GitHub for the user of the publishing App example-test[bot] (client ID " + testClientID + "): GET /users/example-test[bot] answered 404 (Not Found)"},
		{"a server error", "HTTP/2.0 502 Bad Gateway\r\n\r\n" + `{"message":"Server Error"}`, "GET /users/example-test[bot] answered 502 (Server Error)"},
		{"a user that is no bot", "HTTP/2.0 200 OK\r\n\r\n" + `{"login":"example-test[bot]","id":4242,"type":"User"}`, "GET /users/example-test[bot] answered 200 with no bot user of that login and an ID saasy can read"},
		{"another bot", "HTTP/2.0 200 OK\r\n\r\n" + `{"login":"other-app[bot]","id":4242,"type":"Bot"}`, "answered 200 with no bot user of that login"},
		{"no ID", "HTTP/2.0 200 OK\r\n\r\n" + `{"login":"example-test[bot]","type":"Bot"}`, "answered 200 with no bot user of that login"},
		{"an ID below one", "HTTP/2.0 200 OK\r\n\r\n" + `{"login":"example-test[bot]","id":-1,"type":"Bot"}`, "answered 200 with no bot user of that login"},
		{"an ID that is no number", "HTTP/2.0 200 OK\r\n\r\n" + `{"login":"example-test[bot]","id":"4242","type":"Bot"}`, "answered 200 with no bot user of that login"},
		{"not JSON", "HTTP/2.0 200 OK\r\n\r\n" + `<html>`, "answered 200 with no bot user of that login"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, host := newAppWorldAs(t, publisherApp)
			w.answers[users] = c.answer
			if bot, err := g.AppBot(t.Context()); err == nil || bot != (Bot{}) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%+v, %v; want %q", bot, err, c.want)
			}
			w.mu.Lock()
			delete(w.answers, users)
			w.mu.Unlock()
			if bot, err := g.AppBot(t.Context()); err != nil || bot.Email != "4242+example-test[bot]@users.noreply.github.com" {
				t.Errorf("after the refusal: %+v, %v", bot, err)
			}
			n := 0
			for _, a := range host.asked() {
				if a.Path == users {
					n++
				}
			}
			if n != 2 {
				t.Errorf("the bot's user was asked %d times, want again after the refusal", n)
			}
		})
	}
	// The App's own refusal stops it before the user is asked.
	g, w, host := newAppWorldAs(t, publisherApp)
	w.answers["/app"] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`
	if _, err := g.AppBot(t.Context()); !errors.As(err, new(*KeyRefusedError)) {
		t.Errorf("the key refused: %v", err)
	}
	for _, a := range host.asked() {
		if a.Path == users {
			t.Errorf("the bot's user was asked after the key was refused")
		}
	}
}
