package codex

import (
	"net/http"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

// placeholderHeld judges a line of the broker's record as the real-CLI test
// holds it: a line with no request, the broker's refusal of a connection's
// peer, its CONNECT, or its TLS handshake before any request was read, has no
// Authorization to judge and passes; a request's line passes where it says
// Codex sent the run's placeholder alone, and fails where it says Codex sent
// anything else or says nothing.
func placeholderHeld(l broker.Line) bool {
	switch l.Kind {
	case broker.KindPeer, broker.KindConnect, broker.KindTLS:
		return true
	}
	return l.AuthPlaceholder != nil && *l.AuthPlaceholder
}

// The real-CLI test fails a run on a request whose line does not say the
// placeholder was sent, and never on a line with no request, which a real
// run's proofs leave, reaching the broker before the runtime is named.
func TestTheRealRunHoldsEachRequestsLineToThePlaceholder(t *testing.T) {
	yes, no := true, false
	for _, r := range []struct {
		name string
		line broker.Line
		want bool
	}{
		{"a peer's refusal", broker.Line{Kind: broker.KindPeer, Why: "a connection accepted before the runtime was named"}, true},
		{"a CONNECT's refusal", broker.Line{Status: http.StatusForbidden, Kind: broker.KindConnect, Why: "another host"}, true},
		{"a TLS handshake's refusal", broker.Line{Kind: broker.KindTLS, Why: "the TLS handshake failed"}, true},
		{"a request with the placeholder", broker.Line{Method: http.MethodPost, Path: "/v1/responses", Status: http.StatusOK, AuthPlaceholder: &yes}, true},
		{"a refused request with the placeholder", broker.Line{Method: http.MethodGet, Path: "/v1/files", Status: http.StatusForbidden, Kind: broker.KindPath, AuthPlaceholder: &yes}, true},
		{"a request without the placeholder", broker.Line{Method: http.MethodPost, Path: "/v1/responses", Status: http.StatusOK, AuthPlaceholder: &no}, false},
		{"a refused request without the placeholder", broker.Line{Method: http.MethodGet, Path: "/v1/files", Status: http.StatusForbidden, Kind: broker.KindPath, AuthPlaceholder: &no}, false},
		{"a request whose line carries no word on it", broker.Line{Method: http.MethodGet, Path: "/v1/models", Status: http.StatusOK}, false},
	} {
		if got := placeholderHeld(r.line); got != r.want {
			t.Errorf("%s: held %v, want %v", r.name, got, r.want)
		}
	}
}
