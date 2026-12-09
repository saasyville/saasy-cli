package testutil

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"
)

// FakeOpenAI plays auth.openai.com for Sign in with ChatGPT's tests, on a
// PipeHost that every address its Client asks reaches: the discovery
// document, the keys, the token endpoint, and the revocation endpoint, each
// request kept (Asked). The browser's side, the authorization, is the
// test's own. Its fields are what it answers; a test changes them through
// Edit, since the host answers on goroutines of its own.
type FakeOpenAI struct {
	*PipeHost
	// Key is the RSA key the keys name, kid "k1".
	Key *rsa.PrivateKey
	mu  sync.Mutex
	// Nonce, Subject, Email, and Client are the ID token's nonce, sub,
	// email, and audience; Scope the exchange's scope; Claims edits the ID
	// token's claims last, and SignWith, where set, signs it in Key's place.
	Nonce, Subject, Email, Client, Scope string
	Claims                               func(map[string]any)
	SignWith                             *rsa.PrivateKey
	// Revocation is the revocation endpoint the discovery document names,
	// and RevokeStatus the revocation's answers in turn, 200 once spent.
	Revocation   string
	RevokeStatus []int
	// TokenStatus and TokenBody, where set, are the exchange's refusal;
	// TokenFails are statuses the token endpoint answers first, in turn, with
	// no body; AccessOnly has a renewal answer its access token and its life
	// alone. Responses, where set, answers api.openai.com's /v1/responses,
	// under the fake's lock.
	TokenStatus int
	TokenBody   string
	TokenFails  []int
	AccessOnly  bool
	Responses   http.HandlerFunc
	exchanges   int
}

// The fake's tokens carry Mark, so that a test finds any of them by it.
const Mark = "MARKED-0123456789"

// NewFakeOpenAI is a fake whose sign-in is as sub-1, person@example.com, of
// the client oaiapp_ and 26 characters, with the plan's scope.
func NewFakeOpenAI(t *testing.T) *FakeOpenAI {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &FakeOpenAI{Key: key, Subject: "sub-1", Email: "person@example.com", Client: "oaiapp_0123456789abcdefghijklmn",
		Scope:      "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct",
		Revocation: "https://auth.openai.com/oauth/revoke"}
	f.PipeHost = NewPipeHost(t, f.answer)
	return f
}

// Edit changes the fake's answers under its lock.
func (f *FakeOpenAI) Edit(change func(*FakeOpenAI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

// HTTP is a client every address of which reaches the fake.
func (f *FakeOpenAI) HTTP() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: f.Dial, TLSClientConfig: &tls.Config{RootCAs: f.Roots(), ServerName: "127.0.0.1"}}}
}

// Forms are the forms of the requests sent to path, in order.
func (f *FakeOpenAI) Forms(path string) []url.Values {
	var forms []url.Values
	for _, a := range f.Asked() {
		if a.Path == path {
			form, _ := url.ParseQuery(string(a.Body))
			forms = append(forms, form)
		}
	}
	return forms
}

// Tokens are the access and refresh tokens the nth exchange answered, from 1.
func Tokens(n int) (access, refresh string) {
	return fmt.Sprintf("access-token-%d-%s", n, Mark), fmt.Sprintf("refresh-token-%d-%s", n, Mark)
}

func (f *FakeOpenAI) answer(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": "https://auth.openai.com", "jwks_uri": "https://auth.openai.com/.well-known/jwks.json", "revocation_endpoint": f.Revocation})
	case "/.well-known/jwks.json":
		n := base64.RawURLEncoding.EncodeToString(f.Key.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.Key.E)).Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256", "n": n, "e": e}}})
	case "/v1/responses":
		if f.Responses == nil {
			http.NotFound(w, r)
			return
		}
		f.Responses(w, r)
	case "/api/accounts/oauth/token":
		if len(f.TokenFails) > 0 {
			w.WriteHeader(f.TokenFails[0])
			f.TokenFails = f.TokenFails[1:]
			return
		}
		if f.TokenStatus != 0 {
			w.WriteHeader(f.TokenStatus)
			_, _ = w.Write([]byte(f.TokenBody))
			return
		}
		f.exchanges++
		access, refresh := Tokens(f.exchanges)
		if f.AccessOnly && r.PostFormValue("grant_type") == "refresh_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "access_token": access, "expires_in": 3600})
			return
		}
		claims := map[string]any{"iss": "https://auth.openai.com", "aud": f.Client, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": f.Nonce, "sub": f.Subject, "email": f.Email}
		if f.Claims != nil {
			f.Claims(claims)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "access_token": access, "refresh_token": refresh, "id_token": f.sign(claims), "expires_in": 3600, "scope": f.Scope, "earliest_refresh_at": time.Now().Add(54 * time.Minute).Unix()})
	case "/oauth/revoke", "/elsewhere/revoke":
		status := http.StatusOK
		if len(f.RevokeStatus) > 0 {
			status, f.RevokeStatus = f.RevokeStatus[0], f.RevokeStatus[1:]
		}
		w.WriteHeader(status)
	default:
		http.NotFound(w, r)
	}
}

// sign is claims as an RS256 JWT of kid k1, signed with SignWith or Key.
func (f *FakeOpenAI) sign(claims map[string]any) string {
	key := f.Key
	if f.SignWith != nil {
		key = f.SignWith
	}
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	body, _ := json.Marshal(claims)
	signed := base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(body)
	sum := sha256.Sum256([]byte(signed))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig)
}
