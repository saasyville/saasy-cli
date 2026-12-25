package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// A run the daemon starts is handed its secrets on an inherited pipe, never
// in its environment:
// the environment a process starts with stays readable to its user for the
// process's whole life, and a pipe is read once and gone. SecretsFlag names
// the pipe's descriptor on the run's command line, a number and no secret.
const SecretsFlag = "secrets-fd"

// PickedForFlag names, on the command line of a run the daemon starts, the
// Builder it picked the ticket for (Driver.PickedFor), a shadow's run aside,
// whose Builder --shadow names. The daemon alone gives it.
const PickedForFlag = "picked-for"

// The pipe's form: one line, pipeMagic, a space, and the body's length in
// bytes in decimal; then the body, exactly that long, a JSON object of
// pipeBody; then the pipe's end. The whole is at most MaxSecretsPipe bytes.
// The credentials folder's key is in age's own text form (Key.Encoded).
const (
	pipeMagic = "saasy-run-secrets/1"
	// MaxSecretsPipe bounds what is written on the pipe and read from it: an
	// App's key file is at most 16 KiB, a token well under one.
	MaxSecretsPipe = 64 << 10
)

// pipeBody is the pipe's JSON: each secret the daemon holds by its
// variable's name, a Claude run's login on an api_key account under the
// variable its session gets it in, a Codex run's key in a field of its own,
// named for no variable, since no session is handed it in one, and the
// folder's key where serve opened it. The publishing App's key, the reviewer
// App's, and the setup token's variable have no place in it, so a pipe that
// names any of them is refused as one not in its form: no run holds either
// key, and no session is handed a setup token.
type pipeBody struct {
	APIKey       string `json:"ANTHROPIC_API_KEY,omitempty"`
	BrokerKey    string `json:"codex_broker_key,omitempty"`
	GitHub       string `json:"GH_TOKEN,omitempty"`
	GitHubAppKey string `json:"SAASY_GITHUB_APP_KEY,omitempty"`
	GitLab       string `json:"GITLAB_TOKEN,omitempty"`
	Key          string `json:"credentials_key,omitempty"`
}

// FromPipe is where a secret a run the daemon started holds came from.
const FromPipe = "the daemon, on the run's pipe"

// brokerKeyName names a Codex run's key where saasy says where its secrets
// came from: no variable, since no session is handed it in one.
const brokerKeyName = "the Codex run's key"

// ForAccount is what the daemon hands a run of a Builder on the account of
// kind on server whose secret is named secret: the hosts' secrets, and an
// api_key account's secret alone, an anthropic one's as the run's Login, in
// EnvAPIKey, and an openai one's as its BrokerKey; no other account's. A
// subscription account's run, secret "", is handed no login: Claude Code
// keeps its own in the account's folder, and an openai one's broker reads
// the account's sign-in from the credentials folder's chatgpt/ with the
// folder's key, which the pipe carries where serve opened it (Pipe).
func (s Secrets) ForAccount(server, secret, kind string) Secrets {
	out := Secrets{GitHub: s.GitHub, GitHubAppKey: s.GitHubAppKey, GitLab: s.GitLab}
	switch {
	case secret == "" || kind != config.AccountAPIKey:
	case server == config.ServerOpenAI:
		out.BrokerKey = s.Accounts[secret]
	case server == config.ServerAnthropic:
		out.Login, out.LoginVar = s.Accounts[secret], LoginVar(kind)
	}
	return out
}

// Pipe is what the daemon writes on the pipe of a run it starts: each
// secret s holds, its Login under EnvAPIKey, its BrokerKey in its own field,
// and key, the credentials folder's, where serve opened it. A Login, or its
// variable, named for any variable but EnvAPIKey, none among them, which no
// session is handed, is refused, and so are a Login and a BrokerKey both, one
// run being of one harness, and the whole past MaxSecretsPipe; then no run is
// started.
func (s Secrets) Pipe(key *credentials.Key) ([]byte, error) {
	if (s.Login != "" || s.LoginVar != "") && s.LoginVar != EnvAPIKey {
		return nil, fmt.Errorf("the run's login is named for %q, and a Claude session is handed its account's key in %s alone, so no run is started", printable(s.LoginVar), EnvAPIKey)
	}
	if s.Login != "" && s.BrokerKey != "" {
		return nil, fmt.Errorf("the run is handed both a Claude session's key and a Codex run's, and a run is of one harness, so no run is started")
	}
	body := pipeBody{APIKey: s.Login.Reveal(), BrokerKey: s.BrokerKey.Reveal(), GitHub: s.GitHub.Reveal(), GitHubAppKey: s.GitHubAppKey.Reveal(), GitLab: s.GitLab.Reveal()}
	if key != nil {
		body.Key = key.Encoded()
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	out := append([]byte(pipeMagic+" "+strconv.Itoa(len(raw))+"\n"), raw...)
	clear(raw)
	if len(out) > MaxSecretsPipe {
		n := len(out)
		clear(out)
		return nil, fmt.Errorf("the run's secrets are %d bytes on its pipe, over the %d it takes, so no run is started", n, MaxSecretsPipe)
	}
	return out, nil
}

// noCoreDumps is credentials.NoCoreDumps, which a test watches.
var noCoreDumps = credentials.NoCoreDumps

// pipeWait bounds the read of the pipe: the daemon writes it whole and
// closes its end before the run starts, so its end is there at once.
var pipeWait = 10 * time.Second

// SecretsFromPipe reads the secrets of a run the daemon started from the
// pipe it inherited as descriptor fd: core dumps off first, as for a
// passphrase, since the folder's key may be on it; then the pipe read once,
// whole and bounded, and closed before anything is started. sources say
// where each came from, FromPipe or FromNowhere, which the credentials
// folder is then looked in for (FromFolder) with key and no passphrase. A
// pipe named and not there, not a pipe, cut short, past its bound, or not
// in its form refuses the run, before its claim, with the reason.
func SecretsFromPipe(fd int) (Secrets, *credentials.Key, []Source, error) {
	refused := func(why string) error {
		return fmt.Errorf("the run's secrets on its pipe, descriptor %d, are refused: %s. The run claims nothing. A run the daemon starts is handed its secrets so; a run started by hand takes them from its environment and the credentials folder, and is started with no --%s", fd, why, SecretsFlag)
	}
	if err := noCoreDumps(); err != nil {
		return Secrets{}, nil, nil, refused(err.Error())
	}
	if fd < 0 {
		return Secrets{}, nil, nil, refused("no descriptor has a negative number")
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return Secrets{}, nil, nil, refused("the run has no such descriptor open (" + err.Error() + ")")
	}
	// A descriptor that is not a pipe is left as it is: it is not the
	// daemon's, and may be one the process holds for itself.
	if st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return Secrets{}, nil, nil, refused("the descriptor is not a pipe")
	}
	// Pollable, so that the read is bounded in time as well as in size.
	if err := syscall.SetNonblock(fd, true); err != nil {
		return Secrets{}, nil, nil, refused(err.Error())
	}
	f := os.NewFile(uintptr(fd), "the run's secrets pipe")
	_ = f.SetReadDeadline(time.Now().Add(pipeWait))
	raw, err := io.ReadAll(io.LimitReader(f, MaxSecretsPipe+1))
	if cerr := f.Close(); err == nil && cerr != nil {
		err = cerr
	}
	defer clear(raw)
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return Secrets{}, nil, nil, refused(fmt.Sprintf("its end did not come within %s: cut short", pipeWait))
	case err != nil:
		return Secrets{}, nil, nil, refused(err.Error())
	case len(raw) > MaxSecretsPipe:
		return Secrets{}, nil, nil, refused(fmt.Sprintf("it holds more than the %d bytes it may: past its bound", MaxSecretsPipe))
	}
	s, key, err := parsePipe(raw)
	if err != nil {
		return Secrets{}, nil, nil, refused(err.Error())
	}
	// The login's row where the pipe holds one alone: a subscription
	// account's run is handed none.
	var sources []Source
	sets := []tokenSet{{EnvGitHubToken, s.GitHub}, {EnvGitHubAppKey, s.GitHubAppKey}, {EnvGitLabToken, s.GitLab}}
	switch {
	case s.Login != "":
		sets = append([]tokenSet{{s.LoginVar, s.Login}}, sets...)
	case s.BrokerKey != "":
		sets = append([]tokenSet{{brokerKeyName, s.BrokerKey}}, sets...)
	}
	for _, v := range sets {
		from := FromNowhere
		if v.value != "" {
			from = FromPipe
		}
		sources = append(sources, Source{Name: v.name, From: from})
	}
	return s, key, sources, nil
}

// parsePipe reads the pipe's text in its form, nothing of a secret said.
func parsePipe(raw []byte) (Secrets, *credentials.Key, error) {
	line, body, found := bytes.Cut(raw, []byte("\n"))
	if !found {
		return Secrets{}, nil, errors.New("it ends before its first line does: cut short")
	}
	head := strings.Fields(string(line))
	if len(head) != 2 || head[0] != pipeMagic {
		return Secrets{}, nil, fmt.Errorf("its first line is not %s and the body's length: not in the pipe's form", pipeMagic)
	}
	n, err := strconv.Atoi(head[1])
	switch {
	case err != nil || n < 0 || head[1] != strconv.Itoa(n):
		return Secrets{}, nil, errors.New("its first line's length is not a number of bytes: not in the pipe's form")
	case n > MaxSecretsPipe:
		return Secrets{}, nil, fmt.Errorf("its first line says %d bytes, over the %d it may hold: past its bound", n, MaxSecretsPipe)
	case len(body) < n:
		return Secrets{}, nil, fmt.Errorf("it holds %d bytes of the %d its first line says: cut short", len(body), n)
	case len(body) > n:
		return Secrets{}, nil, fmt.Errorf("more follows the %d bytes its first line says: not in the pipe's form", n)
	}
	// One JSON object, never null, and nothing after it but white space.
	var b pipeBody
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	err = dec.Decode(&b)
	if _, end := dec.Token(); err != nil || end != io.EOF || !bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("{")) {
		return Secrets{}, nil, errors.New("its body is not the pipe's one JSON object of secrets by name: not in the pipe's form")
	}
	if b.APIKey != "" && b.BrokerKey != "" {
		return Secrets{}, nil, errors.New("it holds both a Claude session's key and a Codex run's: not in the pipe's form")
	}
	s := Secrets{BrokerKey: runner.Secret(b.BrokerKey), GitHub: runner.Secret(b.GitHub), GitHubAppKey: runner.Secret(b.GitHubAppKey), GitLab: runner.Secret(b.GitLab)}
	if b.APIKey != "" {
		s.Login, s.LoginVar = runner.Secret(b.APIKey), EnvAPIKey
	}
	if b.Key == "" {
		return s, nil, nil
	}
	key, err := credentials.DecodeKey(b.Key)
	if err != nil {
		return Secrets{}, nil, fmt.Errorf("its credentials folder's key: %w: not in the pipe's form", err)
	}
	return s, key, nil
}
