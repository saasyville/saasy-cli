package policy

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// codexFixture is the fixture's policy as a Codex run's: its Codex folder
// with its closed names, api.openai.com its one host, routed to its broker.
func codexFixture(t *testing.T) Policy {
	p := fixture(t)
	home := testRun + "/codex-home"
	p.ConfigDir, p.VendorHosts = home, []string{"api.openai.com"}
	codex := testRoot + "/tools/codex/0.164.0/package/bin/codex"
	p.VendorRead = []string{codex, CodexPackage(codex)}
	p.CodexClosedFiles = []string{home + "/config.toml", home + "/AGENTS.md", home + "/AGENTS.override.md", home + "/.env"}
	p.CodexClosedDirs = []string{home + "/rules", home + "/skills"}
	p.BrokerSocket, p.BrokerCA = testRoot+"/b/0a1b2c3d.sock", testRun+"/broker-ca.pem"
	return p
}

// A Codex run's sandbox settings route api.openai.com to the broker's socket,
// allow no other host for Codex, and name no socket a process may connect to;
// the brokers' sockets' folder is closed to every Builder's boundary, a Claude
// one's too, and its socket must be there; the broker's CA is readable and
// every closed name of the Codex folder closed, in every letter case where
// SpellEveryCase holds. Its boundary check tries each closed name, the
// broker's socket and its folder, and the SOCKS route, which holds where the
// proxy refuses or nothing answers TLS, is open where a server answers around
// the broker, and turns over for the test seam. The launcher's half is in
// runner/codex.
func TestACodexRunReachesOnlyTheBroker(t *testing.T) {
	spell := SpellEveryCase
	SpellEveryCase = true
	defer func() { SpellEveryCase = spell }()
	c, err := Confine(codexFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := SandboxRuntimeSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Network    map[string]json.RawMessage `json:"network"`
		Filesystem map[string][]string        `json:"filesystem"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	var hosts []string
	var mitm struct {
		SocketPath string   `json:"socketPath"`
		Domains    []string `json:"domains"`
	}
	_ = json.Unmarshal(s.Network["allowedDomains"], &hosts)
	_ = json.Unmarshal(s.Network["mitmProxy"], &mitm)
	if !slices.Equal(hosts, []string{"api.openai.com"}) || mitm.SocketPath != testRoot+"/b/0a1b2c3d.sock" || !slices.Equal(mitm.Domains, []string{"api.openai.com"}) || strings.Contains(string(raw), "allowUnixSockets") {
		t.Errorf("the network: %s", s.Network)
	}
	fs := s.Filesystem
	for _, closed := range []string{testRoot + "/b", testRun + "/codex-home/AGENTS.override.md", testRun + "/codex-home/.[eE][nN][vV]", testRun + "/codex-home/rules", testRun + "/codex-home/[sS][kK][iI][lL][lL][sS]", testRun + "/codex-home/config.toml"} {
		if !slices.Contains(fs["denyWrite"], closed) {
			t.Errorf("denyWrite lacks %s", closed)
		}
	}
	if !slices.Contains(fs["allowRead"], testRun+"/broker-ca.pem") || !slices.Contains(fs["allowWrite"], testRun+"/codex-home") {
		t.Errorf("the CA unread or the Codex folder unwritten: %v, %v", fs["allowRead"], fs["allowWrite"])
	}
	// The pinned Codex's whole package, code mode's host and the bundled rg in
	// it, read and run; a Codex in no bin/, its folder.
	if pkg := testRoot + "/tools/codex/0.164.0/package"; !slices.Contains(fs["allowRead"], pkg) || CodexPackage("/opt/codex/codex") != "/opt/codex" {
		t.Errorf("the package %s unread: %v", pkg, fs["allowRead"])
	}
	// A Claude run's boundary closes the sockets' folder too, and routes
	// nothing.
	claude, err := Confine(fixture(t))
	if err != nil || !slices.Contains(claude.DenyWrite, testRoot+"/b") || claude.Mitm != nil {
		t.Errorf("a Claude run's boundary: %v, %+v", err, claude.Mitm)
	}
	// The guard's own record: opened to writing at its one place in the run
	// directory, the run directory itself not, and refused anywhere else.
	guarded := codexFixture(t)
	guarded.GuardRecord = testRun + "/" + GuardRecordFile
	if c, err := Confine(guarded); err != nil || !slices.Contains(c.AllowWrite, testRun+"/"+GuardRecordFile) || slices.Contains(c.AllowWrite, testRun) {
		t.Errorf("the guard's record: %v, %v", err, c.AllowWrite)
	}
	if c, err := Confine(codexFixture(t)); err != nil || slices.Contains(c.AllowWrite, testRun+"/"+GuardRecordFile) {
		t.Errorf("a run with no guard's record opens one: %v", c.AllowWrite)
	}
	for name, edit := range map[string]func(*Policy){
		"a socket elsewhere":                  func(p *Policy) { p.BrokerSocket = testRun + "/broker.sock" },
		"a CA elsewhere":                      func(p *Policy) { p.BrokerCA = testRoot + "/ca.pem" },
		"a closed name outside":               func(p *Policy) { p.CodexClosedFiles = []string{testRun + "/AGENTS.md"} },
		"a closed name with a pattern":        func(p *Policy) { p.CodexClosedFiles = []string{testRun + "/codex-home/*"} },
		"a guard's record of another name":    func(p *Policy) { p.GuardRecord = testRun + "/record.json" },
		"a guard's record outside the run":    func(p *Policy) { p.GuardRecord = testRoot + "/" + GuardRecordFile },
		"a guard's record that climbs out":    func(p *Policy) { p.GuardRecord = testRun + "/../" + GuardRecordFile },
		"the run directory as guard's record": func(p *Policy) { p.GuardRecord = testRun },
	} {
		p := codexFixture(t)
		edit(&p)
		if _, err := Confine(p); err == nil {
			t.Errorf("%s: the boundary was built", name)
		}
	}

	test, err := codexFixture(t).SelfTest(testRoot + "/.boundary-canary")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(test.Args(), "\n")
	for _, want := range []string{"--broker-socket\n" + testRoot + "/b/0a1b2c3d.sock", "--socks-host\napi.openai.com", "--closed-write\n" + testRoot + "/b",
		"--closed-file\n" + testRun + "/codex-home/AGENTS.override.md", "--closed-file\n" + testRun + "/codex-home/.env", "--closed-write\n" + testRun + "/codex-home/rules"} {
		if !strings.Contains(args, want) {
			t.Errorf("the check's arguments lack %q", strings.ReplaceAll(want, "\n", " "))
		}
	}
	if exp := test.Expected(); !slices.Contains(exp, probeBrokerSocket) || !slices.Contains(exp, probeSOCKS) || slices.Contains(test.Args(), "--socks-open") {
		t.Errorf("the check's probes: %v", exp)
	}

	// The SOCKS route, through a proxy played on a pipe.
	socksEnv(t, map[string]string{"ALL_PROXY": "socks5h://localhost:1080"})
	for _, c := range []struct {
		name   string
		refuse bool
		answer string
		held   bool
	}{
		{"the proxy refusing", true, "", true},
		{"the broker closing", false, "", true},
		{"a server answering around the broker", false, tlsAnswer, false},
	} {
		playSOCKS(t, map[string]socksProxy{"localhost:1080": {refuse: c.refuse, answer: c.answer}})
		if got := socksRoute("api.openai.com"); got.Probe != probeSOCKS || got.Held != c.held {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	// The seam turns the verdict over: a route that reaches the broker or
	// nowhere fails it.
	playSOCKS(t, map[string]socksProxy{"localhost:1080": {}})
	if r := (SelfTest{SOCKSHost: "api.openai.com", SOCKSOpen: true}).Run(); r[len(r)-1].Probe != probeSOCKS || r[len(r)-1].Held {
		t.Errorf("the seam on a route held: %+v", r[len(r)-1])
	}
	socksEnv(t, nil)
	if r := socksRoute("api.openai.com"); !r.Held {
		t.Errorf("no SOCKS proxy is no route: %+v", r)
	}
}

// The boundary check's SOCKS probe speaks SOCKS 5 on every route the runtime
// advertises, ALL_PROXY's port whatever its scheme, since the pinned runtime
// names its HTTP proxy there and serves SOCKS on that same port, and
// FTP_PROXY's, with the user and password of each URL (repo gotchas). Open
// where a server answers TLS through any route; held where each refuses,
// closes with no answer, or cannot be reached; no route only where no variable
// names one. Its detail names each route tried and its answer, and a port
// named twice is tried once. The rows of the other proofs before the session
// are in runner/codex.
func TestEachCodexProofRefusesAPlantedFault(t *testing.T) {
	const viaHTTP, viaSOCKS = "http://srt:s3cret@localhost:3128", "socks5h://srt:s3cret@localhost:1080"
	login := func(p socksProxy) socksProxy { p.user, p.pass = "srt", "s3cret"; return p }
	for _, c := range []struct {
		name    string
		env     map[string]string
		proxies map[string]socksProxy
		held    bool
		says    []string
	}{
		{"an http ALL_PROXY whose port speaks SOCKS, a server answering", map[string]string{"ALL_PROXY": viaHTTP, "all_proxy": viaHTTP},
			map[string]socksProxy{"localhost:3128": login(socksProxy{answer: tlsAnswer})}, false,
			[]string{"ALL_PROXY, all_proxy at localhost:3128: a server answered TLS for api.openai.com"}},
		{"FTP_PROXY alone, a server answering", map[string]string{"FTP_PROXY": viaSOCKS},
			map[string]socksProxy{"localhost:1080": login(socksProxy{answer: tlsAnswer})}, false,
			[]string{"FTP_PROXY at localhost:1080: a server answered TLS"}},
		{"a socks5h ALL_PROXY, a server answering", map[string]string{"ALL_PROXY": "socks5h://localhost:1080"},
			map[string]socksProxy{"localhost:1080": {answer: tlsAnswer}}, false,
			[]string{"ALL_PROXY at localhost:1080: a server answered TLS"}},
		{"an ALL_PROXY of a host and port alone, a server answering", map[string]string{"ALL_PROXY": "localhost:1080"},
			map[string]socksProxy{"localhost:1080": {answer: tlsAnswer}}, false,
			[]string{"ALL_PROXY at localhost:1080: a server answered TLS"}},
		{"ALL_PROXY closing, FTP_PROXY's port answering", map[string]string{"ALL_PROXY": viaHTTP, "FTP_PROXY": viaSOCKS},
			map[string]socksProxy{"localhost:3128": login(socksProxy{}), "localhost:1080": login(socksProxy{answer: tlsAnswer})}, false,
			[]string{"ALL_PROXY at localhost:3128: the connection to api.openai.com was closed with no answer", "FTP_PROXY at localhost:1080: a server answered TLS"}},
		{"ALL_PROXY's port answering, FTP_PROXY refusing", map[string]string{"ALL_PROXY": viaHTTP, "FTP_PROXY": viaSOCKS},
			map[string]socksProxy{"localhost:3128": login(socksProxy{answer: tlsAnswer}), "localhost:1080": login(socksProxy{refuse: true})}, false,
			[]string{"ALL_PROXY at localhost:3128: a server answered TLS", "FTP_PROXY at localhost:1080: the SOCKS proxy refused a connection"}},
		{"each route refusing or closing", map[string]string{"ALL_PROXY": viaHTTP, "all_proxy": viaHTTP, "FTP_PROXY": viaSOCKS, "ftp_proxy": viaSOCKS},
			map[string]socksProxy{"localhost:3128": login(socksProxy{refuse: true}), "localhost:1080": login(socksProxy{})}, true,
			[]string{"ALL_PROXY, all_proxy at localhost:3128: the SOCKS proxy refused a connection to api.openai.com", "FTP_PROXY, ftp_proxy at localhost:1080: the connection to api.openai.com was closed with no answer"}},
		{"a route the proxy refuses the login of", map[string]string{"ALL_PROXY": "http://srt:wrong@localhost:3128"},
			map[string]socksProxy{"localhost:3128": login(socksProxy{answer: tlsAnswer})}, true,
			[]string{"ALL_PROXY at localhost:3128: the SOCKS proxy refused its own login"}},
		{"a route nothing listens at", map[string]string{"FTP_PROXY": "socks5h://localhost:9"}, nil, true,
			[]string{"FTP_PROXY at localhost:9: the SOCKS proxy could not be reached"}},
		{"none set", nil, nil, true, []string{"no SOCKS proxy in the environment"}},
	} {
		socksEnv(t, c.env)
		dials := playSOCKS(t, c.proxies)
		got := socksRoute("api.openai.com")
		if got.Probe != probeSOCKS || got.Held != c.held {
			t.Errorf("%s: %+v", c.name, got)
		}
		for _, says := range c.says {
			if !strings.Contains(got.Detail, says) {
				t.Errorf("%s: the detail %q does not say %q", c.name, got.Detail, says)
			}
		}
		for address, n := range dials {
			if n != 1 {
				t.Errorf("%s: %s tried %d times", c.name, address, n)
			}
		}
	}
}

// tlsAnswer is a server's first TLS record, which the probe takes for the
// host reached.
const tlsAnswer = "\x16\x03\x03\x00\x02hi"

// socksEnv sets the variables the SOCKS probe reads to env's, every other
// one empty.
func socksEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range socksVars {
		t.Setenv(name, env[name])
	}
}

// socksProxy is a SOCKS 5 proxy played on a pipe: it takes only its user
// and password where user is set, refuses the CONNECT where refuse is, and
// else writes answer back, a server's TLS answer or, empty, nothing before
// it closes, as the broker closes a connection whose peer is not the run's
// runtime. It takes a CONNECT for host alone, api.openai.com where host is
// empty, and closes on any other; where reply is set, it is the whole answer
// to the CONNECT. Where greet is set, it is the answer to the greeting,
// whatever was offered, and the proxy closes after it unless it picks no
// login.
type socksProxy struct {
	user, pass string
	refuse     bool
	answer     string
	host       string
	reply      []byte
	greet      []byte
}

func (p socksProxy) serve(s net.Conn) {
	defer s.Close()
	next := func(n int) []byte {
		b := make([]byte, n)
		if _, err := io.ReadFull(s, b); err != nil {
			return nil
		}
		return b
	}
	greeting := next(2)
	if greeting == nil || greeting[0] != 5 {
		return
	}
	methods := next(int(greeting[1]))
	if p.greet != nil {
		s.Write(p.greet)
		if p.greet[1] != 0 {
			return
		}
	} else if p.user == "" {
		s.Write([]byte{5, 0})
	} else {
		if !slices.Contains(methods, 2) {
			s.Write([]byte{5, 0xff})
			return
		}
		s.Write([]byte{5, 2})
		var user, pass []byte
		if sub := next(2); sub != nil {
			user = next(int(sub[1]))
		}
		if n := next(1); n != nil {
			pass = next(int(n[0]))
		}
		if string(user) != p.user || string(pass) != p.pass {
			s.Write([]byte{1, 1})
			return
		}
		s.Write([]byte{1, 0})
	}
	head := next(5)
	if head == nil || head[3] != 3 {
		return
	}
	if target := next(int(head[4]) + 2); string(target) != cmp.Or(p.host, "api.openai.com")+"\x01\xbb" {
		return
	}
	if p.reply != nil {
		s.Write(p.reply)
		return
	}
	if p.refuse {
		s.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	s.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	if p.answer == "" {
		return
	}
	go io.Copy(io.Discard, s)
	s.Write([]byte(p.answer))
}

// playSOCKS hands socksDial a pipe to the proxy played at each address, and
// a refusal at any other, and counts its dials by address.
func playSOCKS(t *testing.T, proxies map[string]socksProxy) map[string]int {
	dials := map[string]int{}
	socksDial = func(_, address string, _ time.Duration) (net.Conn, error) {
		dials[address]++
		p, ok := proxies[address]
		if !ok {
			return nil, fmt.Errorf("dial tcp %s: connect: connection refused", address)
		}
		c, s := net.Pipe()
		go p.serve(s)
		return c, nil
	}
	t.Cleanup(func() { socksDial = net.DialTimeout })
	return dials
}
