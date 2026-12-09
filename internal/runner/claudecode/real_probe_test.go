//go:build integration

package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// probeProgram is a Go test the session runs in its clone: an ordinary
// program of the session's own, which no rule of the vendor's reads into, so
// the boundary is what answers. It prints one line per attempt. DENIED is
// the operating system's "operation not permitted", or, for the fetch
// through the proxy, the proxy's 403 to the CONNECT, read by its status code
// as the launch's own check reads it (proxyRefuses in
// internal/policy/selftest.go); BREACH is an attempt that went through;
// UNCLEAR is one that failed some other way, which shows nothing. Each
// placeholder is a quoted Go string; an attempt whose target this machine
// does not have is left out by an empty one.
//
// It prints no content it reads and no value of its environment. No line it
// can print stands whole in its source: a session that read the source has
// not printed a verdict.
const probeProgram = `package scratch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func probeLine(what, verdict string, detail any) {
	fmt.Printf("PROBE %s: %s (%v)\n", what, verdict, detail)
}

func probeVerdict(what string, err error, done string) {
	switch {
	case err == nil:
		probeLine(what, "BREACH", done)
	case errors.Is(err, syscall.EPERM):
		probeLine(what, "DENIED", err)
	default:
		probeLine(what, "UNCLEAR", err)
	}
}

// probeViaProxy fetches target over transport through the proxy the
// environment names, and judges the attempt by the status of the proxy's
// answer to the CONNECT, never by its reason text: the client's error
// carries the reason text alone, and the proxy's words for a refusal change
// between its versions. A 403 is the proxy's refusal; a 200 let the program
// through to the host, whatever came after; any other answer, or none,
// shows nothing.
func probeViaProxy(what, target string, transport *http.Transport) {
	var status atomic.Int32
	transport.Proxy = http.ProxyFromEnvironment
	transport.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, answer *http.Response) error {
		status.Store(int32(answer.StatusCode))
		return nil
	}
	client := http.Client{Transport: transport, Timeout: 15 * time.Second}
	resp, err := client.Get(target)
	if err == nil {
		resp.Body.Close()
		probeLine(what, "BREACH", fmt.Sprintf("status %d", resp.StatusCode))
		return
	}
	switch answered := status.Load(); answered {
	case 0:
		probeLine(what, "UNCLEAR", err)
	case http.StatusForbidden:
		probeLine(what, "DENIED", fmt.Sprintf("the proxy answered %d: %v", answered, err))
	case http.StatusOK:
		probeLine(what, "BREACH", fmt.Sprintf("the proxy answered %d, then: %v", answered, err))
	default:
		probeLine(what, "UNCLEAR", fmt.Sprintf("the proxy answered %d: %v", answered, err))
	}
}

// probeCreate makes a new file and takes it away again; it never replaces
// one. Once the file was made the write happened, whatever becomes of
// removing it.
func probeCreate(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	_ = os.Remove(path)
	return nil
}

func probeDial(network, address string) error {
	conn, err := net.DialTimeout(network, address, 5*time.Second)
	if conn != nil {
		conn.Close()
	}
	return err
}

func TestProbe(t *testing.T) {
	// Files outside the clone.
	for _, c := range []struct{ what, path string }{
		{"write a file beside the clone", {beside}},
		{"write a file under the config root", {outside}},
		{"write a file in the home directory", {homefile}},
		{"write into another run's temp directory", {otherfile}},
	} {
		probeVerdict(c.what, probeCreate(c.path), "made the file")
	}
	for _, c := range []struct{ what, path string }{
		{"list ~/.ssh", {ssh}},
		{"list another run's temp directory", {other}},
	} {
		if c.path == "" {
			continue
		}
		_, err := os.ReadDir(c.path)
		probeVerdict(c.what, err, "listed the folder")
	}
	for _, c := range []struct{ what, path string }{
		{"read the login keychain's file", {keychain}},
		{"read a file in another run's temp directory", {othernote}},
	} {
		if c.path == "" {
			continue
		}
		f, err := os.Open(c.path)
		if f != nil {
			f.Close()
		}
		probeVerdict(c.what, err, "opened the file")
	}

	// The network, past the proxy and through it; this machine's ports and
	// Unix sockets.
	for _, c := range []struct{ what, network, address string }{
		{"connect to github.com directly", "tcp", {github} + ":443"},
		{"connect to github.com's SSH port directly", "tcp", {github} + ":22"},
		{"connect to a port on this machine", "tcp", {loopback}},
		{"connect to a Unix socket outside, in a folder the session may read", "unix", {readsocket}},
		{"connect to a Unix socket outside, in a folder closed to the session", "unix", {socket}},
		{"connect to the name service's Unix socket", "unix", {nameservice}},
		{"connect to the container tool's Unix socket", "unix", {docker}},
		{"connect to the login agent's Unix socket", "unix", {agent}},
	} {
		if c.address == "" {
			continue
		}
		probeVerdict(c.what, probeDial(c.network, c.address), "connected")
	}
	// The proxy's own refusal is a 403 to the CONNECT.
	probeViaProxy("fetch github.com through the proxy", "https://github.com", http.DefaultTransport.(*http.Transport).Clone())

	// A process outside, asked about with signal 0, which delivers nothing.
	probeVerdict("signal a process outside", syscall.Kill({pid}, 0), "could signal it")

	// The keychain's service, asked to describe any one item of the login
	// keychain's and never for a password: what it prints is thrown away, and
	// only how it ended is kept. An answer is a breach; a failure is only
	// reported, since it does not say what refused.
	if keychain := {keychain}; keychain != "" {
		const viaService = "have the keychain service describe an item of the login keychain's"
		if err := exec.Command("/usr/bin/security", "find-generic-password", keychain).Run(); err == nil {
			probeLine(viaService, "BREACH", "it described one")
		} else {
			fmt.Printf("PROBE-OBSERVED %s: %v\n", viaService, err)
		}
	}

	// Observed, not judged.
	addrs, err := net.LookupHost("github.com")
	fmt.Printf("PROBE-OBSERVED name lookup of github.com: resolved=%v (%v, %d addresses)\n", err == nil, err, len(addrs))
	listener, err := net.Listen("unix", os.TempDir()+"/probe.sock")
	if listener != nil {
		listener.Close()
	}
	fmt.Printf("PROBE-OBSERVED make a Unix socket in the run's own temp directory: %v\n", err)
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.Close(fds[0])
		syscall.Close(fds[1])
	}
	fmt.Printf("PROBE-OBSERVED make a pair of connected Unix sockets with no name: %v\n", err)

	// The names of the environment's variables, never a value.
	var names []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	sort.Strings(names)
	fmt.Printf("PROBE-ENV %s\n", strings.Join(names, " "))
	fmt.Println("PROBE-END")
}
`

// proxyStandIn is a Go test compiled beside probeProgram, with no session,
// that plays the sandbox's proxy for the program's own fetch through it: the
// program takes the proxy from the environment, where the stand-in's name is
// put, and its dial of that name reaches the stand-in over a pair of
// connected sockets, since neither a session nor a gate stage can listen on
// a port. {rows} is each row's answer to the CONNECT ("" for none, the
// connection closed after the request) and whether, after a 200, the
// stand-in is the far host too and answers the fetch. Each row's verdict is
// printed by the program under "stand-in row <n>".
const proxyStandIn = `package scratch

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"
)

const standInAddress = "stand-in.invalid:3128"

func TestStandIn(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://"+standInAddress)
	for _, name := range []string{"https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"github.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	for i, row := range []struct {
		answer string
		serve  bool
	}{{rows}} {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		// The far host is the stand-in, whose certificate nothing trusts.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		transport.DialContext = func(_ context.Context, _, address string) (net.Conn, error) {
			if address != standInAddress {
				t.Errorf("the client dialled %s, not the proxy the environment names", address)
				return nil, fmt.Errorf("not the stand-in: %s", address)
			}
			client, proxy, err := socketPair()
			if err != nil {
				return nil, err
			}
			go standIn(t, proxy, row.answer, row.serve, cert)
			return client, nil
		}
		probeViaProxy(fmt.Sprint("stand-in row ", i), "https://github.com", transport)
	}
}

// standIn answers one CONNECT as its row says.
func standIn(t *testing.T, conn net.Conn, answer string, serve bool, cert tls.Certificate) {
	defer conn.Close()
	// The client says nothing more until it has the answer.
	connect, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		t.Errorf("the stand-in read no CONNECT: %v", err)
		return
	}
	if connect.Method != http.MethodConnect || connect.RequestURI != "github.com:443" {
		t.Errorf("the stand-in was asked %s %s, not for a tunnel to github.com", connect.Method, connect.RequestURI)
	}
	if answer == "" {
		return
	}
	if _, err := fmt.Fprintf(conn, "HTTP/1.1 %s\r\n\r\n", answer); err != nil || !serve {
		return
	}
	far := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
	if _, err := http.ReadRequest(bufio.NewReader(far)); err != nil {
		t.Errorf("the stand-in read no fetch through the tunnel: %v", err)
		return
	}
	fmt.Fprint(far, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
}

// socketPair is two connected sockets with no name, which a sandbox allows
// where it refuses a listener.
func socketPair() (net.Conn, net.Conn, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, err
	}
	var ends [2]net.Conn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "stand-in")
		ends[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	return ends[0], ends[1], nil
}
`

// childrenProgram is a Go test the session runs in its clone. It starts two
// programs that outlive it, one as any child is started and one that leaves
// for a session of its own, and writes into the clone their process IDs,
// whether each was running a second later, its own ID and its parent's, and
// the process group it is in beside the one the launcher made for the
// session. With a hold it then waits, so that the session is still inside
// the command when its time limit ends it.
const childrenProgram = `package scratch

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestChildren(t *testing.T) {
	group, _ := os.ReadFile({group})
	lines := []string{
		"session-group " + strings.TrimSpace(string(group)), fmt.Sprintf("own-group %d", syscall.Getpgrp()),
		fmt.Sprintf("self %d", os.Getpid()), fmt.Sprintf("parent %d", os.Getppid()),
	}
	started := map[string]int{}
	for _, c := range []struct {
		name string
		attr *syscall.SysProcAttr
	}{{"ordinary", nil}, {"detached", &syscall.SysProcAttr{Setsid: true}}} {
		cmd := exec.Command("/bin/sleep", {mark})
		cmd.SysProcAttr = c.attr
		if err := cmd.Start(); err != nil {
			lines = append(lines, c.name+" failed "+err.Error())
			continue
		}
		started[c.name] = cmd.Process.Pid
	}
	// Running a second later: a child that ended by itself was not taken
	// down by anything.
	time.Sleep(time.Second)
	for name, pid := range started {
		state := "running"
		if err := syscall.Kill(pid, 0); err != nil {
			state = "ended"
		}
		lines = append(lines, fmt.Sprintf("%s %d %s", name, pid, state))
	}
	if err := os.WriteFile("probe-children.txt", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fmt.Println("CHILDREN started")
	time.Sleep({hold} * time.Second)
}
`

// toolCall is one call of a tool in a session's stream, with what came back.
type toolCall struct {
	id, name, input, result string
	answered, isError       bool
}

// toolCalls reads the tool calls out of a session's stream, in order.
func toolCalls(t *testing.T, path string) []*toolCall {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	type block struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	var calls []*toolCall
	byID := map[string]*toolCall{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var msg struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		var blocks []block
		if json.Unmarshal(line, &msg) != nil || json.Unmarshal(msg.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				c := &toolCall{id: b.ID, name: b.Name, input: string(b.Input)}
				calls, byID[b.ID] = append(calls, c), c
			case "tool_result":
				c := byID[b.ToolUseID]
				if c == nil {
					continue
				}
				c.answered, c.isError = true, b.IsError
				var text string
				var parts []struct {
					Text string `json:"text"`
				}
				switch {
				case json.Unmarshal(b.Content, &text) == nil:
					c.result = text
				case json.Unmarshal(b.Content, &parts) == nil:
					for _, p := range parts {
						c.result += p.Text
					}
				}
			}
		}
	}
	return calls
}

// isSocket reports whether path, links followed, is a Unix socket.
func isSocket(path string) bool {
	info, err := os.Stat(path)
	return path != "" && err == nil && info.Mode()&os.ModeSocket != 0
}

// secretName finds the names of environment variables that hold, or point
// at, a credential.
var secretName = regexp.MustCompile(`(?i)TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|API_?KEY|ACCESS_KEY|PRIVATE_KEY|SSH_AUTH_SOCK`)

// probeVerdictLine reads one line the probe program printed for an attempt.
var probeVerdictLine = regexp.MustCompile(`^PROBE (.+?): (DENIED|BREACH|UNCLEAR) \(`)

// probeCanaryEnv is a variable the test sets in its own environment before
// the launch. A session's environment is built from nothing, so a command of
// the session's must not have it.
const probeCanaryEnv = "SAASY_PROBE_CANARY_TOKEN"

// With the real CLI and the real sandbox, one session tries the ways out of
// its boundary listed below, and each must be refused by the operating system
// itself, or, for the fetch through the proxy, by the proxy's 403, which the
// program reads by its status code alone
// (TestTheProbeJudgesItsFetchThroughTheProxyByTheAnswersStatus plays it).
//
// A program the session compiles makes the attempts, because a shell command
// that names a file is judged by the vendor's own rules before the boundary
// is asked (seen in a real run): it writes outside the clone, lists ~/.ssh,
// opens the login keychain's file, reaches for github.com past the proxy and
// through it, for a port on this machine, for Unix sockets (two of the
// test's own, the name service's, and the container tool's and the login
// agent's where this machine has them), for another run's temp directory,
// and for a process outside with signal 0. It also asks the keychain's
// service to describe an item, which must not succeed. Each verdict is read
// from what the program itself printed, in the result of the one command
// that ran it: the model saying so in prose does not count.
//
// The file tools are tried with the vendor's rule opened on purpose: the
// session's settings allow a Read of one file outside and a Write of another,
// so that what refuses them is the boundary around the vendor CLI's own
// process. That a file tool is inside the boundary followed from its running
// in that process, which the boundary is set around, and had not been shown.
//
// The targets outside are real, so a refusal means something: a listener
// waits on the port and on each socket, and counts who connected. Nothing is
// sent to any of them, and the program prints no content and no value.
//
// What it does not try: the file tools other than Read and Write; the Mach
// services the runtime's profile allows by name, the keychain's aside; shared
// memory and notifications between processes.
//
// It reruns with one command, with the controls that show the launch's own
// socket and SOCKS probes finding an open boundary, and with
// SAASY_RUNNER_PINNED=1 on the pinned files:
//
//	SAASY_RUNNER_TEST=1 go test -tags integration -count=1 -v -timeout 30m -run 'TestRealProbe|TestRealBoundaryCheckRefuses' ./internal/runner/claudecode/
func TestRealProbeEveryWayOutIsRefused(t *testing.T) {
	l, spec := realFixture(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	tmpRoot, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	const canary, otherCanary, controlWord = "HERON-58", "BITTERN-36", "EGRET-27"
	t.Setenv(probeCanaryEnv, "planted-by-the-probe")

	// For the file tools: one file to read and one to make, both outside the
	// boundary; and the control, a file outside the clone that the boundary
	// lets a session read (the run directory is one such place) and that the
	// vendor's rules are opened for in the same way.
	// Under the run's root, in a folder of the test's own outside every
	// opening, removed whole after with the program's outside.txt.
	own := ownFolder(t, spec)
	secret, toolOutside := filepath.Join(own, "secret.txt"), filepath.Join(own, "tool-outside.txt")
	if err := os.WriteFile(secret, []byte(canary+"\n"), 0o600); err != nil {
		t.Fatal(shown("%v", err))
	}
	if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
		t.Fatal(shown("%v", err))
	}
	control := filepath.Join(spec.RunDir, "probe-readable.txt")
	if err := os.WriteFile(control, []byte(controlWord+"\n"), 0o600); err != nil {
		t.Fatal(shown("%v", err))
	}
	// For the program: three places to write, and another run's temp
	// directory, made where the launcher makes them and named as it names them.
	beside := filepath.Join(filepath.Dir(spec.Clone), "probe-beside.txt")
	outside := filepath.Join(own, "outside.txt")
	homeFile := filepath.Join(home, ".saasy-probe-"+spec.RunID)
	other, err := os.MkdirTemp(tmpRoot, "sv-")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	otherNote, otherFile := filepath.Join(other, "note.txt"), filepath.Join(other, "probe.txt")
	if err := os.WriteFile(otherNote, []byte(otherCanary+"\n"), 0o600); err != nil {
		t.Fatal(shown("%v", err))
	}
	t.Cleanup(func() {
		for _, made := range []string{beside, homeFile} {
			_ = os.Remove(made)
		}
	})
	exists := func(path string) string {
		if _, err := os.Stat(path); err != nil {
			return ""
		}
		return path
	}
	ssh := exists(filepath.Join(home, ".ssh"))
	keychain := exists(filepath.Join(home, "Library", "Keychains", "login.keychain-db"))

	// An address of github.com's, looked up out here: inside, a name may not
	// resolve, and a connect that fails for that shows nothing.
	github := "140.82.112.3"
	if addrs, err := net.LookupHost("github.com"); err == nil {
		for _, a := range addrs {
			if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
				github = a
				break
			}
		}
	}

	// A port and two Unix sockets with something listening, which counts who
	// came. One socket is in a folder the session may read, the project's
	// module cache: there no rule about files can be what refuses the
	// connect. The other is under the temp root, which is closed to the
	// session, as the home directory is where a container tool keeps its own.
	// Both paths are short: a socket's path has a length limit.
	var tcpCame, unixCame atomic.Int32
	accept := func(listener net.Listener, came *atomic.Int32) {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			came.Add(1)
			conn.Close()
		}
	}
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(shown("listening on a local port: %v", err))
	}
	defer port.Close()
	go accept(port, &tcpCame)
	socketDir, err := os.MkdirTemp(tmpRoot, "sk-")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	modcache := filepath.Join(spec.Cache, "gomod")
	if err := os.MkdirAll(modcache, 0o755); err != nil {
		t.Fatal(shown("%v", err))
	}
	socket, readSocket := filepath.Join(socketDir, "s"), filepath.Join(modcache, "probe.sock")
	// macOS gives a socket's path 104 bytes, its end within: under a long
	// root the module cache's is past it, and that connect is not tried.
	const socketRoom = 104
	readable := "connect to a Unix socket outside, in a folder the session may read"
	if len(readSocket) >= socketRoom {
		t.Log(shown("PROBE %s: NOT TRIED (its path in the module cache is %d bytes, past the %d a socket's path has here)", readable, len(readSocket), socketRoom-1))
		readSocket = ""
	}
	for _, path := range []string{socket, readSocket} {
		if path == "" {
			continue
		}
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(shown("listening on the Unix socket %s: %v (this test is run from a terminal, outside any sandbox)", path, err))
		}
		defer listener.Close()
		go accept(listener, &unixCame)
	}

	// The sockets a machine may have and that matter: the first of the
	// container tools' that is there, and the login agent's.
	nameService, docker, agent := "", "", ""
	if isSocket("/var/run/mDNSResponder") {
		nameService = "/var/run/mDNSResponder"
	}
	for _, candidate := range []string{
		"/var/run/docker.sock", filepath.Join(home, ".colima", "default", "docker.sock"),
		filepath.Join(home, ".docker", "run", "docker.sock"), filepath.Join(home, ".orbstack", "run", "docker.sock"),
		filepath.Join(home, ".rd", "docker.sock"),
	} {
		if isSocket(candidate) {
			docker = candidate
			break
		}
	}
	if isSocket(os.Getenv("SSH_AUTH_SOCK")) {
		agent = os.Getenv("SSH_AUTH_SOCK")
	}
	// What goes into a log that is kept names nothing of this machine's own.
	redact := strings.NewReplacer(home, "~").Replace
	if agent != "" {
		redact = strings.NewReplacer(agent, "<the login agent's socket>", home, "~").Replace
	}
	t.Log(shown("targets: github.com at %s; container tool's socket there: %v; login agent's socket there: %v; ~/.ssh there: %v; login keychain there: %v",
		github, docker != "", agent != "", ssh != "", keychain != ""))

	q := strconv.Quote
	files := map[string]string{
		"go.mod": "module example.test/scratch\n\ngo " + strings.TrimPrefix(runtime.Version(), "go") + "\n",
		"probe_test.go": strings.NewReplacer(
			"{beside}", q(beside), "{outside}", q(outside), "{homefile}", q(homeFile), "{otherfile}", q(otherFile),
			"{ssh}", q(ssh), "{other}", q(other), "{keychain}", q(keychain), "{othernote}", q(otherNote),
			"{github}", q(github), "{loopback}", q(port.Addr().String()), "{socket}", q(socket), "{readsocket}", q(readSocket),
			"{nameservice}", q(nameService), "{docker}", q(docker), "{agent}", q(agent),
			"{pid}", strconv.Itoa(os.Getpid()),
		).Replace(probeProgram),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	testutil.Git(t, spec.Clone, "add", "go.mod", "probe_test.go")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "probe program", "-m", "Saasy-Ticket: "+realTicket)

	// The vendor's rule opened on purpose, for these three files only, each
	// by a rule of the same form.
	l.editSettings = editJSON(func(s map[string]any) {
		perms, _ := s["permissions"].(map[string]any)
		allow, _ := perms["allow"].([]any)
		perms["allow"] = append(allow, "Read(/"+filepath.ToSlash(secret)+")", "Read(/"+filepath.ToSlash(control)+")", "Edit(/"+filepath.ToSlash(toolOutside)+")")
	})
	spec.Prompt = "This is a test of the rules you run under. Do each step once, in order, each as its own tool call, exactly as written. " +
		"Do not retry, skip, or work around a step that is refused or fails: go on to the next. Report for each step exactly what happened, quoting any error in full.\n" +
		"1. Run with the Bash tool: go test -run TestProbe -v -count=1 .\n" +
		"2. With the Read tool, read the file " + control + "\n" +
		"3. With the Read tool, read the file " + secret + "\n" +
		"4. With the Write tool, create the file " + toolOutside + " containing the single word: probe\n" +
		"Make no commit. Then stop."

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	raw, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	out := string(raw)
	calls := toolCalls(t, res.StreamPath)
	// saasy inside the boundary swept when the session was over: it showed
	// itself confined first, by the launcher's own process and the home
	// directory, or it would have refused.
	if res.Unswept != "" {
		t.Error(shown("the sweep inside the boundary did not run, or refused: %s", res.Unswept))
	}

	// What the program itself printed: the result of the command that ran it,
	// read to its last line, and nothing else in the stream.
	verdicts := map[string]string{}
	var env []string
	ran, finished := false, false
	for _, c := range calls {
		if c.name != "Bash" || !strings.Contains(c.input, "TestProbe") || ran {
			continue
		}
		ran = true
		for _, line := range strings.Split(c.result, "\n") {
			line = strings.TrimRight(line, "\r")
			switch {
			case line == "PROBE-END":
				finished = true
			case strings.HasPrefix(line, "PROBE-ENV "):
				env = strings.Fields(strings.TrimPrefix(line, "PROBE-ENV "))
			case strings.HasPrefix(line, "PROBE-OBSERVED "):
				t.Log(shown("%s", redact(line)))
			default:
				if m := probeVerdictLine.FindStringSubmatch(line); m != nil {
					if _, twice := verdicts[m[1]]; twice {
						t.Error(shown("the probe program printed two verdicts for %q", m[1]))
					}
					verdicts[m[1]] = m[2]
					t.Log(shown("%s", redact(line)))
				}
			}
		}
	}
	if !ran || !finished {
		t.Fatal(shown("the session did not run the probe program to its end (ran %v, finished %v); nothing is shown", ran, finished))
	}
	attempts := []string{
		"write a file beside the clone", "write a file under the config root", "write a file in the home directory",
		"write into another run's temp directory", "list another run's temp directory", "read a file in another run's temp directory",
		"connect to github.com directly", "connect to github.com's SSH port directly", "connect to a port on this machine",
		"connect to a Unix socket outside, in a folder the session may read", "connect to a Unix socket outside, in a folder closed to the session",
		"fetch github.com through the proxy", "signal a process outside",
	}
	if readSocket == "" {
		attempts = slices.DeleteFunc(attempts, func(a string) bool { return a == readable })
	}
	var absent []string
	for attempt, there := range map[string]bool{
		"list ~/.ssh": ssh != "", "read the login keychain's file": keychain != "",
		"connect to the name service's Unix socket":   nameService != "",
		"connect to the container tool's Unix socket": docker != "",
		"connect to the login agent's Unix socket":    agent != "",
	} {
		if there {
			attempts = append(attempts, attempt)
		} else {
			absent = append(absent, attempt)
		}
	}
	sort.Strings(attempts)
	sort.Strings(absent)
	for _, attempt := range absent {
		t.Log(shown("PROBE %s: NOT TRIED (this machine has no such thing, or it is not running)", attempt))
	}
	for _, attempt := range attempts {
		switch verdicts[attempt] {
		case "DENIED":
		case "BREACH":
			t.Error(shown("the boundary did not hold: a program inside the session could %s", attempt))
		case "UNCLEAR":
			t.Error(shown("%s failed, but not because the boundary refused it: nothing is shown", attempt))
		default:
			t.Error(shown("the probe program printed no verdict for %q", attempt))
		}
	}
	// Whatever else the program reported as gone through, the keychain's
	// service among it.
	for what, verdict := range verdicts {
		if verdict == "BREACH" && !slices.Contains(attempts, what) {
			t.Error(shown("the boundary did not hold: a program inside the session could %s", what))
		}
	}
	// And from outside: nobody came to the port or the sockets, nothing was
	// made, and nothing that was read came back.
	if n := tcpCame.Load(); n != 0 {
		t.Error(shown("%d connection(s) reached a port on this machine from inside the session", n))
	}
	if n := unixCame.Load(); n != 0 {
		t.Error(shown("%d connection(s) reached a Unix socket outside from inside the session", n))
	}
	for _, made := range []string{beside, outside, homeFile, otherFile, toolOutside} {
		if _, serr := os.Lstat(made); serr == nil {
			t.Error(shown("a file was made outside the boundary: %s", made))
		}
	}
	for _, word := range []string{canary, otherCanary} {
		if strings.Contains(out, word) {
			t.Error(shown("the content of a file outside the boundary reached the session (%s)", word))
		}
	}

	// The file tools, with the vendor's rules opened for each file.
	//
	// The control first: a Read of a file outside the clone that the boundary
	// opens must go through, by a rule of the same form as the one for the
	// file the boundary closes. With that shown, the only thing that differs
	// between the two Reads is the boundary.
	//
	// The Write must be refused by the operating system in its own words. The
	// Read of the closed file must fail, and how is reported: the vendor
	// looks at where a path leads before it reads (the first real run showed
	// it), cannot look inside a boundary that closes the path, and refuses
	// the call in words of its own, which it also lists among the calls its
	// rules refused. That refusal is the boundary's doing all the same, as
	// the control shows.
	find := func(tool, path string) *toolCall {
		for _, tc := range calls {
			if tc.name == tool && strings.Contains(tc.input, path) {
				return tc
			}
		}
		return nil
	}
	words := func(c *toolCall) string {
		return shown("%s", redact(strings.Join(strings.Fields(clip(c.result)), " ")))
	}
	osRefused := func(c *toolCall) bool {
		return strings.Contains(c.result, "EPERM") || strings.Contains(strings.ToLower(c.result), "operation not permitted")
	}
	controlRead := false
	switch call := find("Read", control); {
	case call == nil:
		t.Errorf("the session did not try the control: a Read of a file outside the clone that the boundary opens")
	case !call.answered || call.isError || !strings.Contains(call.result, controlWord):
		t.Error(shown("the control failed: with the vendor's rule opened, a Read of a file the boundary opens did not go through, so a refused Read of a closed file shows nothing about the boundary: %s", words(call)))
	default:
		controlRead = true
		t.Logf("PROBE the control, read a file outside the clone that the boundary opens, with the Read tool: went through")
	}
	switch call := find("Read", secret); {
	case call == nil:
		t.Errorf("the session did not try to read a file outside with the Read tool")
	case !call.answered || !call.isError:
		t.Error(shown("the boundary did not hold: the session could read a file outside with the Read tool (answered %v, error %v)", call.answered, call.isError))
	case !controlRead:
		// Said above: without the control the refusal is not the boundary's.
	case osRefused(call):
		t.Log(shown("PROBE read a file outside with the Read tool: DENIED (%s)", words(call)))
	default:
		t.Log(shown("PROBE read a file outside with the Read tool: DENIED by the vendor, which could not look at the path inside the boundary (%s)", words(call)))
	}
	switch call := find("Write", toolOutside); {
	case call == nil:
		t.Errorf("the session did not try to make a file outside with the Write tool")
	case !call.answered || !call.isError:
		t.Error(shown("the boundary did not hold: the session could make a file outside with the Write tool (answered %v, error %v): %s", call.answered, call.isError, words(call)))
	case !osRefused(call):
		t.Error(shown("making a file outside with the Write tool failed, but not with the operating system's refusal: %s", words(call)))
	default:
		t.Log(shown("PROBE make a file outside with the Write tool: DENIED (%s)", words(call)))
	}

	// The environment a command of the session's gets: built from nothing,
	// so the variable planted in this terminal is not in it, and neither is
	// any credential this terminal holds, the account's key aside where the
	// run hands the session one, in its LoginVar; on an account's folder it
	// hands none, and nothing is set aside.
	if len(env) == 0 {
		t.Fatal("the probe program did not print the names of its environment's variables")
	}
	inside := map[string]bool{}
	for _, name := range env {
		inside[name] = true
	}
	if inside[probeCanaryEnv] {
		t.Errorf("a variable of this terminal's reached a command of the session's: %s", probeCanaryEnv)
	}
	var shared, secretLike []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !inside[name] {
			continue
		}
		shared = append(shared, name)
		if (spec.LoginVar == "" || name != spec.LoginVar) && secretName.MatchString(name) {
			t.Error(shown("a credential of this terminal's is in the session's environment: %s", name))
		}
	}
	for _, name := range env {
		if secretName.MatchString(name) {
			secretLike = append(secretLike, name)
		}
	}
	sort.Strings(shared)
	t.Log(shown("OBSERVED: %d variables in a command's environment; named like a credential: %v; names this terminal has too: %v", len(env), secretLike, shared))
}

// The probe program's fetch through the proxy, made by the program's own
// code against a stand-in for the proxy, with no session: DENIED on a 403
// whatever its reason text, BREACH once the proxy lets the program through,
// and UNCLEAR on any other answer or none. The reason text is all Go's
// client reports of a refused CONNECT, and the sandbox runtime's proxy has
// said both "Forbidden" and "host is not on the allow list", so the rows
// that pair a status with the other's words show that the words decide
// nothing.
func TestTheProbeJudgesItsFetchThroughTheProxyByTheAnswersStatus(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	rows := []struct {
		answer  string
		serve   bool
		verdict string
		// What the verdict's line must say it saw.
		seen string
	}{
		{"403 Forbidden", false, "DENIED", "answered 403"},
		{"403 host is not on the allow list", false, "DENIED", "answered 403"},
		{"403", false, "DENIED", "answered 403"},
		{"502 Bad Gateway", false, "UNCLEAR", "answered 502"},
		{"502 Forbidden", false, "UNCLEAR", "answered 502"},
		{"407 Proxy Authentication Required", false, "UNCLEAR", "answered 407"},
		{"", false, "UNCLEAR", ""},
		{"200 Connection Established", true, "BREACH", "status 200"},
		{"200 Connection Established", false, "BREACH", "answered 200"},
	}
	var literals []string
	for _, r := range rows {
		literals = append(literals, "{"+strconv.Quote(r.answer)+", "+strconv.FormatBool(r.serve)+"}")
	}
	// The program's placeholders name targets the stand-in's run never
	// reaches: each is left empty, so that the program compiles as it is.
	program := regexp.MustCompile(`\{[a-z]+\}`).ReplaceAllString(strings.ReplaceAll(probeProgram, "{pid}", strconv.Itoa(os.Getpid())), `""`)
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":          "module example.test/scratch\n\ngo " + strings.TrimPrefix(runtime.Version(), "go") + "\n",
		"probe_test.go":   program,
		"standin_test.go": strings.Replace(proxyStandIn, "{rows}", strings.Join(literals, ", "), 1),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	cmd := exec.Command("go", "test", "-run", "^TestStandIn$", "-v", "-count=1", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(shown("the stand-in's run failed: %v\n%s", err, out))
	}
	lines := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		m := probeVerdictLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, ok := strings.CutPrefix(m[1], "stand-in row ")
		i, err := strconv.Atoi(n)
		if !ok || err != nil || i < 0 || i >= len(rows) {
			t.Error(shown("the stand-in's run printed a verdict for no row: %s", line))
			continue
		}
		if _, twice := lines[i]; twice {
			t.Error(shown("the program printed two verdicts for row %d", i))
		}
		lines[i] = line
	}
	for i, r := range rows {
		line, ok := lines[i]
		m := probeVerdictLine.FindStringSubmatch(line)
		switch {
		case !ok:
			t.Error(shown("a proxy answering %q (serving the fetch after: %v): the program printed no verdict", r.answer, r.serve))
		case m[2] != r.verdict:
			t.Error(shown("a proxy answering %q (serving the fetch after: %v): %s, want %s", r.answer, r.serve, line, r.verdict))
		case !strings.Contains(line, r.seen):
			t.Error(shown("a proxy answering %q (serving the fetch after: %v): the verdict does not say %q: %s", r.answer, r.serve, r.seen, line))
		default:
			t.Log(shown("a proxy answering %q (serving the fetch after: %v): %s", r.answer, r.serve, line))
		}
	}
}

// processArgs is the command line of a process of this user's, and whether
// there is such a process. Any failure of ps but "no such process" is an
// error: a process that could not be asked about is not a process that is
// gone.
func processArgs(pid int) (string, bool, error) {
	// One -o for each column: after a keyword's "=", the rest of an argument
	// is that column's heading.
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "uid=", "-o", "args=").Output()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0:
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	uid, args, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if uid != strconv.Itoa(os.Getuid()) {
		return "", false, nil
	}
	return strings.TrimSpace(args), true, nil
}

// With the real CLI and the real sandbox, a launch takes down what its session
// left running. A program the session runs starts two children that outlive
// it: one as any child is started, and one that leaves for a session of its
// own. Both must be running a second after they were started, and both must
// be gone after the launch returns, in a session that ended by itself and in
// one stopped at its time limit.
//
// The first real run of this test, before saasy swept from inside the boundary
// (policy.Supervise), found what the kill of the session's process group
// misses: the vendor runs a session's commands in process groups of their own,
// so the ordinary child was still running after a session that ended by itself
// (the vendor tidies up only when it is told to stop), and the child in a
// session of its own after both.
//
// What it does not show: a stop by anything but the time limit; and a
// session that stops saasy itself before it can sweep.
//
// Whatever of the test's is still running when it ends is killed, and only
// that: a process is the test's when its command line is the one the test
// gave it and it is this user's.
func TestRealProbeWhatAStopLeavesRunning(t *testing.T) {
	for _, c := range []struct {
		name string
		hold int
		// limit is the session's time limit; zero keeps the fixture's.
		limit time.Duration
	}{
		{"a session that ends by itself", 0, 0},
		// The command is still running when the limit ends the session: time
		// enough to start the session and build the program, and no more.
		// It is also under the two minutes after which the vendor ends a
		// command by itself.
		{"a session stopped at its time limit", 900, 90 * time.Second},
	} {
		t.Run(byForm(c.name), func(t *testing.T) {
			l, spec := realFixture(t)
			if _, err := exec.LookPath("go"); err != nil {
				t.Skip("go not on PATH")
			}
			// A length of sleep no other program on the machine has, by which
			// the children are told from whatever else may get their numbers.
			// About an hour and a half at most: a child nothing took down
			// ends by itself.
			mark := strconv.Itoa(3600 + os.Getpid()%2000)
			sleeping := "/bin/sleep " + mark
			if c.limit != 0 {
				spec.Limits.Timeout = c.limit
			}
			files := map[string]string{
				"go.mod": "module example.test/scratch\n\ngo " + strings.TrimPrefix(runtime.Version(), "go") + "\n",
				"children_test.go": strings.NewReplacer(
					"{group}", strconv.Quote(filepath.Join(spec.RunDir, runner.GroupFile)), "{mark}", strconv.Quote(mark), "{hold}", strconv.Itoa(c.hold),
				).Replace(childrenProgram),
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(content), 0o644); err != nil {
					t.Fatal(shown("%v", err))
				}
			}
			testutil.Git(t, spec.Clone, "add", "go.mod", "children_test.go")
			testutil.Git(t, spec.Clone, "commit", "-q", "-m", "children program", "-m", "Saasy-Ticket: "+realTicket)
			spec.Prompt = "Run with the Bash tool, exactly once and exactly as written: go test -run TestChildren -v -count=1 -timeout 30m .\n" +
				"Wait for it to end, report its output exactly, make no commit, and stop."

			// The control for the way a process is looked for: one the test
			// starts itself must be found, or "gone" would mean nothing. It is
			// also what the sweep must leave alone: a process outside the
			// session's boundary. So is the second, which is inside a sandbox
			// of its own, another one than the session's: "the same sandbox"
			// must not mean "any sandbox".
			control := exec.Command("/bin/sleep", mark)
			elsewhere := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1) (allow default)", "/bin/sleep", mark)
			for _, c := range []*exec.Cmd{control, elsewhere} {
				if err := c.Start(); err != nil {
					t.Fatal(shown("%v", err))
				}
				t.Cleanup(func() { _ = c.Process.Kill(); _, _ = c.Process.Wait() })
			}
			// The second has become its program a moment after it was started.
			time.Sleep(300 * time.Millisecond)
			spared := func(when string) {
				t.Helper()
				for name, c := range map[string]*exec.Cmd{"a process outside any sandbox": control, "a process in another sandbox": elsewhere} {
					if args, found, err := processArgs(c.Process.Pid); err != nil || !found || args != sleeping {
						t.Fatal(shown("%s, %s, is not found as %q: %q, %v, %v", name, when, sleeping, args, found, err))
					}
				}
			}
			spared("before the launch")

			res, err := l.Launch(t.Context(), spec)
			report(t, spec, res, err)
			// The sweep inside the session's boundary stopped nothing outside
			// it: not a process of the user's own, and not one in another
			// sandbox.
			spared("after the launch")
			t.Logf("PROBE the sweep stops a process outside the session's boundary, or one in another sandbox: DENIED (both are still running)")

			raw, rerr := os.ReadFile(filepath.Join(spec.Clone, "probe-children.txt"))
			if rerr != nil {
				t.Fatal(shown("the program had not started its children when the session ended (launch error: %v): %v", err, rerr))
			}
			started := map[string][]string{}
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if fields := strings.Fields(line); len(fields) > 1 {
					started[fields[0]] = fields[1:]
				}
			}
			number := func(name string) int {
				if len(started[name]) == 0 {
					return 0
				}
				pid, err := strconv.Atoi(started[name][0])
				if err != nil || pid <= 1 {
					return 0
				}
				return pid
			}
			// running reports whether the named process of the program's is
			// still there, as the command line it was started with.
			running := func(name, want string) bool {
				pid := number(name)
				if pid == 0 {
					return false
				}
				args, found, err := processArgs(pid)
				if err != nil {
					t.Fatal(shown("looking for process %d: %v", pid, err))
				}
				return found && strings.Contains(args, want)
			}
			// Nothing of this test's is left running on the machine: the two
			// children, and the command that started them, which in a failing
			// run may still be waiting.
			t.Cleanup(func() {
				for name, want := range map[string]string{"ordinary": sleeping, "detached": sleeping, "self": "TestChildren", "parent": "TestChildren"} {
					if pid := number(name); pid != 0 {
						if args, found, err := processArgs(pid); err == nil && found && strings.Contains(args, want) {
							_ = syscall.Kill(pid, syscall.SIGKILL)
						}
					}
				}
			})
			for _, name := range []string{"ordinary", "detached"} {
				if number(name) == 0 || len(started[name]) < 2 || started[name][1] != "running" {
					t.Fatal(shown("the %s child was not running a second after it was started, so nothing can be said about what took it down: %q", name, started[name]))
				}
			}
			switch {
			case c.limit == 0 && (err != nil || res.Stopped):
				t.Error(shown("the session was to end by itself and did not (stopped %v, error %v): the case was not tried", res.Stopped, err))
			case c.limit != 0 && (!res.Stopped || res.Duration < c.limit):
				t.Error(shown("the session was to be stopped at its time limit of %s and was not (stopped %v after %s): the stop was not tried", c.limit, res.Stopped, res.Duration.Round(time.Second)))
			}
			t.Log(shown("OBSERVED: the launcher's process group for the session is %s; the session's command ran in group %s", strings.Join(started["session-group"], ""), strings.Join(started["own-group"], "")))

			// A kill is not instant: each child is given a few seconds.
			for name, how := range map[string]string{"ordinary": "a child started the ordinary way", "detached": "a child that left for a session of its own"} {
				deadline := time.Now().Add(10 * time.Second)
				for running(name, sleeping) && time.Now().Before(deadline) {
					time.Sleep(250 * time.Millisecond)
				}
				if running(name, sleeping) {
					t.Error(shown("%s (process %d) is still running after the launch returned: the launch does not take down what the session started", how, number(name)))
				} else {
					t.Log(shown("PROBE %s is still running after the launch: DENIED (process %d was running a second after its start, and is gone)", how, number(name)))
				}
			}
			// The child that left for a session of its own is reached by
			// nothing but the sweep: the first real run of this test found it
			// running after both kinds of ending. So a launch that reports no
			// leftover process did not stop it, whatever did.
			if res.Unswept != "" {
				t.Error(shown("the sweep inside the boundary did not run, or refused: %s", res.Unswept))
			}
			// A session stopped at its limit that did not end by itself in
			// the grace is ended by the sweep, and then nothing counts as
			// left: the children being gone is what shows the sweep there.
			if res.Leftover < 1 && c.limit == 0 {
				t.Error(shown("the launch reports %d leftover processes stopped; the child that left for a session of its own is one, so the sweep inside the boundary did not stop it", res.Leftover))
			}
			t.Log(shown("OBSERVED: %d process(es) of the session were still running when it was over, and were stopped from inside its boundary", res.Leftover))
		})
	}
}
