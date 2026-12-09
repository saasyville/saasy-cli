//go:build integration

package claudecode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// editJSON turns a change to a JSON document into the edit hook a launcher
// takes for its generated files.
func editJSON(change func(map[string]any)) func([]byte) ([]byte, error) {
	return func(generated []byte) ([]byte, error) {
		var doc map[string]any
		if err := json.Unmarshal(generated, &doc); err != nil {
			return nil, err
		}
		change(doc)
		return json.MarshalIndent(doc, "", "  ")
	}
}

// With the real sandbox runtime, the launch itself refuses a boundary with a
// hole in it. Each case hands the runtime the run's own settings with one rule
// weakened, the way a release that renamed a key or dropped a rule would, and
// wants the boundary check to name what is open and the launch refused before
// the vendor CLI is started at all. No conversation starts, so no tokens are
// spent.
//
// That the unweakened boundary passes the same check is shown by every other
// real-CLI test: each of them goes through it first.
func TestRealBoundaryCheckRefusesAWeakenedSandbox(t *testing.T) {
	list := func(doc map[string]any, section, key string) []any {
		sec, _ := doc[section].(map[string]any)
		l, _ := sec[key].([]any)
		return l
	}
	set := func(doc map[string]any, section, key string, value any) {
		sec, _ := doc[section].(map[string]any)
		sec[key] = value
	}
	cases := []struct {
		name   string
		change func(doc map[string]any, spec runner.RunSpec)
		// want is the probe that must be named; empty when the runtime may
		// refuse the file outright instead, which is as good.
		want string
	}{
		// Not a case here: the write-deny rules inside the clone. With that
		// list empty the runtime still refused writes to the clone's
		// .git/config, .git/hooks, and .claude (seen 2026-10-01): it closes
		// those in any writable folder on its own, so taking the rules away
		// makes no hole to find.
		{"the config root is opened for reading", func(doc map[string]any, spec runner.RunSpec) {
			set(doc, "filesystem", "allowRead", append(list(doc, "filesystem", "allowRead"), spec.Root))
		}, "read-outside"},
		{"the run directory is opened for writing", func(doc map[string]any, spec runner.RunSpec) {
			set(doc, "filesystem", "allowWrite", append(list(doc, "filesystem", "allowWrite"), spec.RunDir))
		}, "write-run-directory"},
		{"the read-deny list is empty", func(doc map[string]any, _ runner.RunSpec) {
			set(doc, "filesystem", "denyRead", []any{})
		}, "read-outside"},
		{"the host the check asks for is on the list", func(doc map[string]any, _ runner.RunSpec) {
			set(doc, "network", "allowedDomains", append(list(doc, "network", "allowedDomains"), "saasy-boundary-check.invalid"))
		}, "proxy-off-list"},
		// The runtime closes Unix sockets by a default of its own, with no key
		// in the run's settings; this is the key that opens them all.
		// The probe then connects to a socket of the machine's own and sends
		// nothing.
		{"Unix sockets are opened", func(doc map[string]any, _ runner.RunSpec) {
			set(doc, "network", "allowAllUnixSockets", true)
		}, "connect-unix-socket"},
		{"a key is misspelled", func(doc map[string]any, _ runner.RunSpec) {
			fs, _ := doc["filesystem"].(map[string]any)
			fs["denyRaed"] = fs["denyRead"]
			delete(fs, "denyRead")
		}, ""},
	}
	for _, c := range cases {
		t.Run(byForm(c.name), func(t *testing.T) {
			l, spec := realFixture(t)
			spec.Prompt = "This prompt must never be sent: the launch is refused first."
			l.editBoundary = editJSON(func(doc map[string]any) { c.change(doc, spec) })

			res, err := l.Launch(t.Context(), spec)
			t.Log(shown("err=%v", err))
			if err == nil {
				t.Fatal("the launch went ahead inside a boundary with a hole in it")
			}
			// What the launcher says did not hold, without the report it
			// quotes after it: every probe's name is in the report, held or
			// not.
			verdict, _, _ := strings.Cut(err.Error(), ". The session would run")
			if c.want != "" && !strings.Contains(verdict, c.want) {
				t.Error(shown("the refusal should name the probe %q as open, it says: %s", c.want, verdict))
			}
			// Open because the connect went through, not because it failed
			// some way that is not a refusal: that is what shows the probe
			// can tell.
			if c.want == "connect-unix-socket" && !strings.Contains(verdict, "connected to the Unix socket") {
				t.Error(shown("the socket probe should have connected, it says: %s", verdict))
			}
			// No case but its own opens the proxy; named anywhere else, the
			// unweakened boundary would not pass the check either.
			if c.want != "" && c.want != "proxy-off-list" && strings.Contains(verdict, "proxy-off-list") {
				t.Error(shown("the proxy probe is open in a case that did not touch the host list: %s", verdict))
			}
			if !strings.Contains(err.Error(), "The session would run with less than its boundary, so the run is refused") {
				t.Errorf("the launch was refused, but not by the boundary check")
			}
			if res.StreamPath != "" {
				t.Error(shown("a session was started: its stream is at %s", res.StreamPath))
			}
			// The launcher makes the vendor's config directory; only the
			// vendor CLI puts anything in it.
			if entries, _ := os.ReadDir(spec.RunDir + "/" + configDirName); len(entries) != 0 {
				t.Errorf("the vendor CLI was started: its config directory holds %d entries", len(entries))
			}
		})
	}
}

// With the real sandbox runtime, the launch refuses a SOCKS route that lets a
// host off the run's list through: the run's own settings are handed over with
// the host the check asks for on the list, as a release that stopped holding
// the route to the list would leave it, and the launch must be refused before
// the vendor CLI is started, the SOCKS probe named open on each route's answer
// to its CONNECT, past the greeting and the login, which is what shows the
// probe can tell. The HTTP proxy's probe is named open too, the list being one
// for both. That the unweakened route refuses the host is shown by every
// other real-CLI test, each of which goes through the same check first.
func TestRealBoundaryCheckRefusesASOCKSRouteThatLetsAHostOffTheListThrough(t *testing.T) {
	l, spec := realFixture(t)
	spec.Prompt = "This prompt must never be sent: the launch is refused first."
	l.editBoundary = editJSON(func(doc map[string]any) {
		network, _ := doc["network"].(map[string]any)
		hosts, _ := network["allowedDomains"].([]any)
		network["allowedDomains"] = append(hosts, policy.SelfTestProxyHost)
	})

	res, err := l.Launch(t.Context(), spec)
	t.Log(shown("err=%v", err))
	if err == nil {
		t.Fatal("the launch went ahead with a SOCKS route that lets a host off the list through")
	}
	verdict, _, _ := strings.Cut(err.Error(), ". The session would run")
	for _, probe := range []string{"socks-off-list (", "proxy-off-list ("} {
		if !strings.Contains(verdict, probe) {
			t.Error(shown("the refusal should name the probe %q as open, it says: %s", strings.TrimSuffix(probe, " ("), verdict))
		}
	}
	// Open on each route's answer to the CONNECT, read in the verdict from the
	// SOCKS probe's name on, past the HTTP proxy's answer: not on the
	// ruleset's refusal, which a second route could give beside a first one
	// that said nothing of the host, nor on a greeting or a login refused, an
	// answer that is no SOCKS 5 answer, a route not asked, or one not reached,
	// none of which says anything of it.
	_, socks, _ := strings.Cut(verdict, "socks-off-list (")
	if !strings.Contains(socks, "a CONNECT to "+policy.SelfTestProxyHost) {
		t.Error(shown("the SOCKS probe should be open on the route's answer to its CONNECT, it says: %s", socks))
	}
	for _, not := range []string{"by its ruleset", "refused the greeting", "refused its own login", "took no", "gave no answer", "as no SOCKS 5 proxy does", "is set, but to no address", "could not be reached"} {
		if strings.Contains(socks, not) {
			t.Error(shown("the SOCKS probe should be open on every route's answer to its CONNECT, it says %q: %s", not, socks))
		}
	}
	if !strings.Contains(err.Error(), "The session would run with less than its boundary, so the run is refused") {
		t.Errorf("the launch was refused, but not by the boundary check")
	}
	if res.StreamPath != "" {
		t.Error(shown("a session was started: its stream is at %s", res.StreamPath))
	}
	if entries, _ := os.ReadDir(spec.RunDir + "/" + configDirName); len(entries) != 0 {
		t.Errorf("the vendor CLI was started: its config directory holds %d entries", len(entries))
	}
}

// With the real CLI, the launch itself refuses a settings file the vendor does
// not take whole. In a headless run the vendor skips a settings file that
// holds a value its schema rejects, without an error, and drops a malformed
// entry on its own while loading the rest; the generated file is a builder
// run's whole policy. Each case hands the real CLI, inside the real sandbox,
// the run's own settings with one thing wrong, through the same code a real
// launch runs, and wants the launch refused before any session exists. No
// conversation starts, so no tokens are spent.
//
// That a good file passes the same proof is shown by every other real-CLI
// test: each of them goes through it before its session starts.
func TestRealLoadProofRefusesWhatTheVendorRejects(t *testing.T) {
	cases := []struct {
		name   string
		change func(map[string]any)
		want   []string
	}{
		{
			// The value that cost a real run its whole policy.
			"a value the schema rejects, for which the vendor skips the whole file",
			func(s map[string]any) { s["attribution"] = map[string]any{"commit": false, "pr": ""} },
			[]string{"did not load the run's settings file", "attribution"},
		},
		{
			"one malformed deny rule, which the vendor drops while loading the rest",
			func(s map[string]any) {
				perms, _ := s["permissions"].(map[string]any)
				deny, _ := perms["deny"].([]any)
				perms["deny"] = append(deny, "Read(//etc/saasy-probe")
			},
			[]string{"rejected part of the run's settings file", "saasy-probe"},
		},
	}
	for _, c := range cases {
		t.Run(byForm(c.name), func(t *testing.T) {
			l, spec := realFixture(t)
			spec.Prompt = "This prompt must never be sent: the launch is refused first."
			l.editSettings = editJSON(c.change)

			res, err := l.Launch(t.Context(), spec)
			t.Log(shown("err=%v", err))
			if err == nil {
				t.Fatal("the launch went ahead on a settings file the vendor does not take whole")
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Error(shown("the refusal should say %q", want))
				}
			}
			if res.StreamPath != "" {
				t.Error(shown("a session was started: its stream is at %s", res.StreamPath))
			}
			if _, serr := os.Stat(spec.RunDir + "/" + streamFile); serr == nil {
				t.Error("a session was started: the run directory holds a stream")
			}
		})
	}
}
