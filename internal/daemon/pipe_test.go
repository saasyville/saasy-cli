package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// recordingChild makes the daemon's program a stand-in for `saasy run` that
// records its arguments, its whole environment, and what came on its
// descriptor 3, under record, then refuses as a run refused before its
// claim does.
func recordingChild(t *testing.T, s *server) (record string) {
	t.Helper()
	record = t.TempDir()
	script := `#!/bin/sh
rec='` + record + `'
printf '%s\n' "$@" > "$rec/args"
cat 2>/dev/null <&3 > "$rec/pipe"
env > "$rec/env"
echo "error: the stand-in claims nothing" >&2
exit 1
`
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if s.program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	return record
}

// The daemon hands a run it starts, a gate-again too, its tokens and the
// credentials folder's opened key on an inherited pipe, named by a flag that
// holds no secret, and the child's environment holds none of run.EnvNames,
// whatever the daemon's own held; a pipe the daemon cannot write starts no
// child, and the log says so. What the child does with the pipe is run's test
// of this name.
func TestARunsSecretsComeOnAPipe(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := recordingChild(t, s)
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	key, err := credentials.DecodeKey(id.String())
	if err != nil {
		t.Fatal(err)
	}
	const appKey = "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----"
	s.o.Secrets = run.Secrets{Login: "login-token-of-twenty-chars", LoginVar: run.EnvAPIKey, GitHub: "github-token-of-twenty-chars", GitHubAppKey: appKey, GitLab: "gitlab-token-of-twenty-chars"}
	s.o.Credentials = credentials.Folder{Dir: filepath.Join(p.Root, "credentials"), Key: key}
	// The daemon's own environment still holds each variable.
	for _, name := range run.EnvNames {
		t.Setenv(name, "the-daemons-own-"+name)
	}
	t.Setenv(config.EnvSession, "architect")

	for _, gateAgain := range []bool{false, true} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "secrets"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(record, "env"))
		s.launch(tk, s.o.Secrets, time.Hour, gateAgain)
		await(t, logged, "the child's end", func() bool { return s.children.Count() == 0 })
		args, _ := os.ReadFile(filepath.Join(record, "args"))
		if !strings.HasSuffix(string(args), "--json\n--"+run.SecretsFlag+"\n3\n") {
			t.Errorf("gate-again %v: the child is not told its pipe: %s", gateAgain, args)
		}
		env, _ := os.ReadFile(filepath.Join(record, "env"))
		for _, line := range strings.Split(string(env), "\n") {
			name, _, _ := strings.Cut(line, "=")
			if slices.Contains(run.EnvNames, name) || name == config.EnvSession {
				t.Errorf("gate-again %v: the child's environment holds %s", gateAgain, name)
			}
		}
		for _, secret := range []string{"login-token-of-twenty-chars", "github-token-of-twenty-chars", "gitlab-token-of-twenty-chars", "bm90IGEga2V5", key.Encoded()} {
			if strings.Contains(string(env), secret) {
				t.Errorf("gate-again %v: a secret is in the child's environment", gateAgain)
			}
		}
		// What came on the pipe is what the child reads: each token and the
		// key, whole.
		piped, _ := os.ReadFile(filepath.Join(record, "pipe"))
		got, gotKey := readPiped(t, piped)
		if got.Login != s.o.Secrets.Login || got.GitHub != s.o.Secrets.GitHub || got.GitHubAppKey != s.o.Secrets.GitHubAppKey || got.GitLab != s.o.Secrets.GitLab || gotKey == nil || gotKey.Encoded() != key.Encoded() {
			t.Errorf("gate-again %v: the pipe does not hold the daemon's secrets and key", gateAgain)
		}
	}

	// At the pipe's bound: MaxSecretsPipe bytes written whole on a real pipe
	// before anything reads it, as the daemon writes it before the child
	// starts, and read back whole as the child reads it.
	near := run.Secrets{Login: "login-token-of-twenty-chars", LoginVar: run.EnvAPIKey}
	var text []byte
	for n := 60 << 10; len(text) != run.MaxSecretsPipe; n++ {
		near.GitHubAppKey = runner.Secret(strings.Repeat("k", n))
		if text, err = near.Pipe(key); err != nil {
			t.Fatal(err)
		}
	}
	r, err := secretsPipe(text)
	if err != nil {
		t.Fatalf("a pipe of %d bytes: %v", len(text), err)
	}
	fd, err := syscall.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	got, gotKey, _, err := run.SecretsFromPipe(fd)
	if err != nil || got.GitHubAppKey != near.GitHubAppKey || got.Login != near.Login || gotKey == nil || gotKey.Encoded() != key.Encoded() {
		t.Errorf("a pipe of %d bytes is not read back whole: %v", len(text), err)
	}

	// A pipe the daemon cannot write: no child, and the log says why.
	s.o.Secrets.GitLab = runner.Secret(strings.Repeat("g", run.MaxSecretsPipe))
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "too much"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(record, "args")); err != nil {
		t.Fatal(err)
	}
	s.launch(tk, s.o.Secrets, time.Hour, false)
	if _, err := os.Stat(filepath.Join(record, "args")); err == nil || s.children.Count() != 0 {
		t.Error("a child was started with secrets past its pipe's bound")
	}
	if said := logged.String(); !strings.Contains(said, "the run could not be started") || !strings.Contains(said, "over the 65536 it takes") || strings.Contains(said, "ggggg") {
		t.Errorf("the refusal to start is not said, or says a secret:\n%s", said)
	}
	if !s.backedOff(tk.ID) {
		t.Error("the ticket whose child was not started does not wait for its next start")
	}
	// And one the pipe cannot hold, written to the pipe itself.
	if _, err := secretsPipe(make([]byte, run.MaxSecretsPipe+1)); err == nil || !strings.Contains(err.Error(), "over the") {
		t.Errorf("past the pipe's bound: %v", err)
	}
	was := pipeWrite
	pipeWrite = 0
	t.Cleanup(func() { pipeWrite = was })
	if _, err := secretsPipe([]byte("x")); err == nil || !strings.Contains(err.Error(), "writing the run's secrets on its pipe") {
		t.Errorf("a write that cannot be made: %v", err)
	}
}

// readPiped reads text as a run reads its pipe (run.SecretsFromPipe).
func readPiped(t *testing.T, text []byte) (run.Secrets, *credentials.Key) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	w.Close()
	fd, err := syscall.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	s, key, _, err := run.SecretsFromPipe(fd)
	if err != nil {
		t.Fatalf("the child's pipe: %v", err)
	}
	return s, key
}
