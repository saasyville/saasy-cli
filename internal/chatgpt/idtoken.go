package chatgpt

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
)

// Identity is the ChatGPT account an ID token names: its subject and email.
type Identity struct {
	Subject string `json:"subject"`
	Email   string `json:"email,omitempty"`
}

// skew is how far the machine's clock may be behind OpenAI's for an ID
// token's expiry.
const skew = time.Minute

// Verify checks the ID token before anything of the sign-in is kept: its
// RS256 signature against the keys at the discovery document's jwks_uri, its
// issuer Issuer, its audience the issued client, its expiry after now, and
// its nonce the attempt's; and returns the identity it names. No refusal
// quotes the token.
func (c Client) Verify(ctx context.Context, d Discovery, idToken, clientID, nonce string, now time.Time) (Identity, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return Identity{}, errors.New("the ID token is not a JWT of three parts")
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &head); err != nil {
		return Identity{}, fmt.Errorf("the ID token's header cannot be read: %v", err)
	}
	if head.Alg != "RS256" {
		return Identity{}, fmt.Errorf("the ID token is signed with %q, and saasy checks RS256 alone", Scrub(head.Alg))
	}
	key, err := c.key(ctx, d, head.Kid)
	if err != nil {
		return Identity{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return Identity{}, errors.New("the ID token's signature is not one of OpenAI's keys")
	}
	var claims struct {
		Iss   string          `json:"iss"`
		Aud   json.RawMessage `json:"aud"`
		Exp   float64         `json:"exp"`
		Nonce string          `json:"nonce"`
		Sub   string          `json:"sub"`
		Email string          `json:"email"`
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return Identity{}, fmt.Errorf("the ID token's claims cannot be read: %v", err)
	}
	switch {
	case claims.Iss != Issuer:
		return Identity{}, fmt.Errorf("the ID token's issuer is %q, not %s", Scrub(claims.Iss), Issuer)
	case !audience(claims.Aud, clientID):
		return Identity{}, fmt.Errorf("the ID token's audience is not the client issued to %s, %s", AppName, clientID)
	case time.Unix(int64(claims.Exp), 0).Add(skew).Before(now):
		return Identity{}, fmt.Errorf("the ID token expired at %s", time.Unix(int64(claims.Exp), 0).UTC().Format(time.RFC3339))
	case claims.Nonce != nonce:
		return Identity{}, errors.New("the ID token's nonce is not this sign-in's")
	case claims.Sub == "":
		return Identity{}, errors.New("the ID token names no subject")
	}
	return Identity{Subject: claims.Sub, Email: claims.Email}, nil
}

// decodePart reads a JWT's part, base64url with no padding, as JSON into v.
func decodePart(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// audience reports whether aud, a string or a list of them, is or holds
// client.
func audience(aud json.RawMessage, client string) bool {
	var one string
	if json.Unmarshal(aud, &one) == nil {
		return one == client
	}
	var many []string
	return json.Unmarshal(aud, &many) == nil && slices.Contains(many, client)
}

// key is the RSA key of id among the keys at the discovery document's
// jwks_uri; with no id, the one RSA key there is.
func (c Client) key(ctx context.Context, d Discovery, id string) (*rsa.PublicKey, error) {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := c.get(ctx, d.JWKS, &set); err != nil {
		return nil, fmt.Errorf("OpenAI's keys at %s could not be read: %v", d.JWKS, err)
	}
	var found []*rsa.PublicKey
	for _, k := range set.Keys {
		if k.Kty != "RSA" || id != "" && k.Kid != id {
			continue
		}
		n, nerr := base64.RawURLEncoding.DecodeString(k.N)
		e, eerr := base64.RawURLEncoding.DecodeString(k.E)
		if nerr != nil || eerr != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		found = append(found, &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())})
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("OpenAI's keys at %s hold no one RSA key the ID token names", d.JWKS)
	}
	return found[0], nil
}
