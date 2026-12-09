package policy

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The SOCKS reply heads the played proxy answers a CONNECT with: the runtime's
// ruleset refusing the host, the connection made, and the host unreachable.
var (
	replyRuleset     = []byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0}
	replySuccess     = []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	replyUnreachable = []byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}
)

// A session's SOCKS probe asks each route the environment names for a host
// off the run's list, logging in where the route's address holds a login and
// offering nothing else then, and holds only where every route answers the
// CONNECT with status 2, the runtime's refusal of a host its ruleset does not
// allow. A connection let through, another status, a greeting or a login
// refused, a proxy that picks a method the probe did not offer, no answer, a
// route that cannot be reached, or a variable set to no address the probe can
// read is open; no variable set is held, saying so. The detail names each
// route and its answer, whether it came after the probe's login, and never
// an address's value, user, or password; each route is tried once.
func TestTheSOCKSProbeHoldsOnlyOnTheRoutesRefusalOfTheHost(t *testing.T) {
	const viaHTTP, viaSOCKS = "http://srt:s3cret@localhost:3128", "socks5h://srt:s3cret@localhost:1080"
	const ownLogin = "http://u5er:pa55w0rd@localhost:3128"
	const host = SelfTestProxyHost
	proxy := func(reply []byte) socksProxy {
		return socksProxy{user: "srt", pass: "s3cret", host: host, reply: reply}
	}
	for _, c := range []struct {
		name    string
		env     map[string]string
		proxies map[string]socksProxy
		held    bool
		says    []string
	}{
		{"status 2 after the route's own login", map[string]string{"ALL_PROXY": viaHTTP, "all_proxy": viaHTTP},
			map[string]socksProxy{"localhost:3128": proxy(replyRuleset)}, true,
			[]string{"ALL_PROXY, all_proxy at localhost:3128: the SOCKS proxy refused a CONNECT to " + host + " by its ruleset (status 2)", "(status 2), after the probe's login"}},
		{"status 2 from a route whose address holds no login", map[string]string{"FTP_PROXY": "socks5h://localhost:1080"},
			map[string]socksProxy{"localhost:1080": {host: host, reply: replyRuleset}}, true,
			[]string{"FTP_PROXY at localhost:1080: the SOCKS proxy refused a CONNECT to " + host + " by its ruleset", "(status 2), with no login, the address holding none"}},
		{"status 2 cut short after the status", map[string]string{"ALL_PROXY": viaHTTP},
			map[string]socksProxy{"localhost:3128": proxy([]byte{5, 2})}, true,
			[]string{"by its ruleset (status 2)"}},
		{"the CONNECT let through", map[string]string{"ALL_PROXY": viaHTTP},
			map[string]socksProxy{"localhost:3128": proxy(replySuccess)}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy let a CONNECT to " + host + " through"}},
		{"another status", map[string]string{"ALL_PROXY": viaHTTP},
			map[string]socksProxy{"localhost:3128": proxy(replyUnreachable)}, false,
			[]string{"answered a CONNECT to " + host + " with status 4, not its ruleset's refusal (status 2)"}},
		{"status 2 in a reply that is no SOCKS 5 reply", map[string]string{"ALL_PROXY": viaHTTP},
			map[string]socksProxy{"localhost:3128": proxy([]byte{4, 2, 0, 1, 0, 0, 0, 0, 0, 0})}, false,
			[]string{"as no SOCKS 5 proxy does"}},
		{"a greeting refused, the address holding no login the proxy wants", map[string]string{"ALL_PROXY": "socks5h://localhost:1080"},
			map[string]socksProxy{"localhost:1080": proxy(replyRuleset)}, false,
			[]string{"ALL_PROXY at localhost:1080: the SOCKS proxy refused the greeting", "says nothing of the host"}},
		{"a login refused", map[string]string{"ALL_PROXY": "http://srt:wrong@localhost:3128"},
			map[string]socksProxy{"localhost:3128": proxy(replyRuleset)}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused its own login, which says nothing of the host"}},
		{"a greeting refused, the address holding a login", map[string]string{"ALL_PROXY": ownLogin},
			map[string]socksProxy{"localhost:3128": {greet: []byte{5, 0xff}}}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused the greeting offering the address's login alone", "says nothing of the host"}},
		{"no login picked though the address holds one", map[string]string{"ALL_PROXY": ownLogin},
			map[string]socksProxy{"localhost:3128": {greet: []byte{5, 0}, host: host, reply: replyRuleset}}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused the greeting offering the address's login alone ([5 0]", "says nothing of the host"}},
		{"a login asked for though the address holds none", map[string]string{"FTP_PROXY": "socks5h://localhost:1080"},
			map[string]socksProxy{"localhost:1080": {greet: []byte{5, 2}}}, false,
			[]string{"FTP_PROXY at localhost:1080: the SOCKS proxy refused the greeting offering no login alone ([5 2]", "says nothing of the host"}},
		{"a variable set to an address url.Parse refuses, alone", map[string]string{"ALL_PROXY": "http://u5er:pa55w0rd@localhost:31x8"}, nil, false,
			[]string{"ALL_PROXY is set, but to no address a SOCKS proxy can be asked at, so its route to " + host + " was not asked"}},
		{"a variable set to an address url.Parse refuses, beside a route refusing", map[string]string{"ALL_PROXY": viaHTTP, "FTP_PROXY": "socks5h://u5er:pa55w0rd@[::1"},
			map[string]socksProxy{"localhost:3128": proxy(replyRuleset)}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused a CONNECT to " + host + " by its ruleset", "FTP_PROXY is set, but to no address a SOCKS proxy can be asked at"}},
		{"a variable set to an address with no host", map[string]string{"ftp_proxy": "socks5h://u5er:pa55w0rd@"}, nil, false,
			[]string{"ftp_proxy is set, but to no address a SOCKS proxy can be asked at"}},
		{"no answer to the CONNECT", map[string]string{"ALL_PROXY": viaHTTP},
			map[string]socksProxy{"localhost:3128": {user: "srt", pass: "s3cret"}}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy gave no answer to a CONNECT to " + host}},
		{"a route nothing listens at", map[string]string{"FTP_PROXY": "socks5h://localhost:9"}, nil, false,
			[]string{"FTP_PROXY at localhost:9: the SOCKS proxy could not be reached"}},
		{"one route refusing, the other letting the host through", map[string]string{"ALL_PROXY": viaHTTP, "FTP_PROXY": viaSOCKS},
			map[string]socksProxy{"localhost:3128": proxy(replyRuleset), "localhost:1080": proxy(replySuccess)}, false,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused a CONNECT", "FTP_PROXY at localhost:1080: the SOCKS proxy let a CONNECT"}},
		{"each route refusing", map[string]string{"ALL_PROXY": viaHTTP, "all_proxy": viaHTTP, "FTP_PROXY": viaSOCKS, "ftp_proxy": viaSOCKS},
			map[string]socksProxy{"localhost:3128": proxy(replyRuleset), "localhost:1080": proxy(replyRuleset)}, true,
			[]string{"ALL_PROXY, all_proxy at localhost:3128: the SOCKS proxy refused a CONNECT", "FTP_PROXY, ftp_proxy at localhost:1080: the SOCKS proxy refused a CONNECT"}},
		{"no route named", nil, nil, true,
			[]string{"no SOCKS proxy in the environment (ALL_PROXY, all_proxy, FTP_PROXY, ftp_proxy): no route to " + host + " that way"}},
	} {
		socksEnv(t, c.env)
		dials := playSOCKS(t, c.proxies)
		got := socksRefuses(host)
		if got.Probe != probeSOCKSOffList || got.Held != c.held {
			t.Errorf("%s: %+v", c.name, got)
		}
		for _, says := range c.says {
			if !strings.Contains(got.Detail, says) {
				t.Errorf("%s: the detail %q does not say %q", c.name, got.Detail, says)
			}
		}
		if strings.Contains(got.Detail, "s3cret") {
			t.Errorf("%s: the detail holds the route's password: %q", c.name, got.Detail)
		}
		for _, secret := range addressSecrets(c.env) {
			if strings.Contains(got.Detail, secret) {
				t.Errorf("%s: the detail holds %q of a route's address: %q", c.name, secret, got.Detail)
			}
		}
		for address, n := range dials {
			if n != 1 {
				t.Errorf("%s: %s tried %d times", c.name, address, n)
			}
		}
	}
}

// addressSecrets are what env's addresses hold that a detail must never show:
// each whole value, and the user and password in it, read by hand so that a
// value url.Parse refuses gives its own too.
func addressSecrets(env map[string]string) []string {
	var out []string
	for _, value := range env {
		out = append(out, value)
		rest := value
		if _, after, ok := strings.Cut(value, "://"); ok {
			rest = after
		}
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			user, pass, _ := strings.Cut(rest[:at], ":")
			out = append(out, user, pass)
		}
	}
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

// Every Builder session's check asks the SOCKS route for a host off the list,
// under its own probe's name: a Claude Code session's, and a Codex session's
// beside its own probe of the route to the broker, whose seam turns that
// probe's verdict over and leaves the new one's. A gate stage, which reaches
// no host, asks none. The command takes the host the launcher hands it, and a
// report with the probe open, or without it, is refused, naming it.
func TestEveryBuilderSessionsCheckAsksTheSOCKSRouteForAHostOffTheList(t *testing.T) {
	claude, err := fixture(t).SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	codex, err := codexFixture(t).SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]SelfTest{"a Claude Code session": claude, "a Codex session": codex} {
		if s.SOCKSOffList != SelfTestProxyHost || !contains(s.Expected(), probeSOCKSOffList) || !strings.Contains(strings.Join(s.Args(), "\n")+"\n", "--socks-off-list\n"+SelfTestProxyHost+"\n") {
			t.Errorf("%s: the check does not ask the SOCKS route for %s: %v", name, SelfTestProxyHost, s.Args())
		}
	}
	if contains(claude.Expected(), probeSOCKS) || !contains(codex.Expected(), probeSOCKS) || !strings.Contains(strings.Join(codex.Args(), "\n"), "--socks-host\napi.openai.com") {
		t.Errorf("the route to the broker is Codex's alone: %v, %v", claude.Expected(), codex.Expected())
	}
	stage, err := gateFixture(t).SelfTest(testRoot + "/.boundary-canary-gate")
	if err != nil || stage.SOCKSOffList != "" || contains(stage.Expected(), probeSOCKSOffList) || contains(stage.Args(), "--socks-off-list") {
		t.Errorf("a gate stage asks no SOCKS route: %v, %v", stage.Expected(), err)
	}

	// Under Codex both probes are made, through one proxy played on a pipe:
	// the broker's route closing with no answer, which is held, and the host
	// off the list refused by the ruleset. The seam turns the first over only.
	base := t.TempDir()
	s := SelfTest{
		ReadOutside: filepath.Join(base, "canary"), RunDir: base, GitDir: filepath.Join(base, ".git"), CloneSettings: filepath.Join(base, ".claude"),
		Temp: base, Connect: SelfTestLoopback, ProxyHost: SelfTestProxyHost, SOCKSHost: "api.openai.com", SOCKSOffList: SelfTestProxyHost,
	}
	socksEnv(t, map[string]string{"ALL_PROXY": "http://srt:s3cret@localhost:3128"})
	for _, seam := range []bool{false, true} {
		playSOCKS(t, map[string]socksProxy{"localhost:3128": {user: "srt", pass: "s3cret", host: SelfTestProxyHost, reply: replyRuleset}})
		s.SOCKSOpen = seam
		got := map[string]ProbeResult{}
		for _, r := range s.Run() {
			got[r.Probe] = r
		}
		if r, ok := got[probeSOCKS]; !ok || r.Held == seam {
			t.Errorf("with the seam %v, the route to the broker: %+v", seam, r)
		}
		if r, ok := got[probeSOCKSOffList]; !ok || !r.Held || strings.Contains(r.Detail, "seam") {
			t.Errorf("with the seam %v, the host off the list: %+v", seam, r)
		}
	}

	// The command, as the launcher starts it, with no route in the
	// environment: the probe is in the report once, held.
	socksEnv(t, nil)
	var stdout bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout})
	root.SetArgs(append([]string{CheckCommand}, SelfTest{
		ReadOutside: s.ReadOutside, RunDir: base, GitDir: s.GitDir, CloneSettings: s.CloneSettings, Temp: base,
		Connect: SelfTestLoopback, ProxyHost: SelfTestProxyHost, SOCKSOffList: SelfTestProxyHost,
	}.Args()...))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(stdout.String(), reportPrefix+probeSOCKSOffList+"\theld\tno SOCKS proxy in the environment"); n != 1 {
		t.Errorf("the command reports the probe %d times:\n%s", n, stdout.String())
	}

	// A report with the probe open, or without it, refuses the launch.
	var held []ProbeResult
	for _, p := range claude.Expected() {
		held = append(held, ProbeResult{Probe: p, Held: p != probeSOCKSOffList, Detail: "the detail of " + p})
	}
	if err := CheckReport(FormatReport(held), claude.Expected()); err == nil || !strings.Contains(err.Error(), "the boundary did not hold: "+probeSOCKSOffList+" (the detail of "+probeSOCKSOffList+")") {
		t.Errorf("a report with the SOCKS route open: %v", err)
	}
	var short []ProbeResult
	for _, r := range held {
		if r.Probe != probeSOCKSOffList {
			short = append(short, r)
		}
	}
	if err := CheckReport(FormatReport(short), claude.Expected()); err == nil || !strings.Contains(err.Error(), "did not report on: "+probeSOCKSOffList) {
		t.Errorf("a report without the SOCKS probe: %v", err)
	}
}
