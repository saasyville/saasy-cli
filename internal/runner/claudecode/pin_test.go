package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The sandbox runtime runs outside the boundary it sets up, with the user's
// rights. It is started in a folder of the run's that is empty and that the
// session cannot write, never in the clone; what it starts changes into the
// clone itself.
func TestTheSandboxRuntimeIsStartedInAnEmptyFolderOfTheRun(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	start := filepath.Join(spec.RunDir, "start")
	if got := strings.TrimSpace(recorded(t, record, "runtime-cwd")); got != start {
		t.Errorf("the sandbox runtime was started in %s, want %s", got, start)
	}
	if got := strings.TrimSpace(recorded(t, record, "runtime-cwd-holds")); got != "" {
		t.Errorf("the folder the runtime is started in holds %q", got)
	}
	if got := strings.TrimSpace(recorded(t, record, "cwd")); got != spec.Clone {
		t.Errorf("the session ran in %s, want the clone %s", got, spec.Clone)
	}
	if args := recorded(t, record, "boundary-args"); !strings.Contains(args, "--closed-write\n"+start+"\n") {
		t.Errorf("the boundary check does not try to write the start folder:\n%s", args)
	}
	if entries, err := os.ReadDir(start); err != nil || len(entries) != 0 {
		t.Errorf("after the run the start folder holds %v (%v)", entries, err)
	}
	// A run directory is launched in once: the folder must be new.
	if _, err := l.Launch(t.Context(), spec); err == nil {
		t.Error("a second launch in the same run directory went through")
	}
}

// With a pin, the runtime is started as `node file`, the interpreter named by
// its own path and nothing looked up.
func TestTheRuntimeRunsUnderThePinnedInterpreter(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	node := filepath.Join(t.TempDir(), "node")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> '" + filepath.Join(record, "node-ran") + "'\nexec \"$@\"\n"
	if err := os.WriteFile(node, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	l.Node = node
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	// The boundary check, the two calls that prove the settings, the checker's
	// control, and the session: every start of the runtime goes through it.
	ran := strings.Split(strings.TrimSpace(recorded(t, record, "node-ran")), "\n")
	if len(ran) != 5 {
		t.Errorf("the interpreter was started %d times, want 5: %v", len(ran), ran)
	}
	for _, file := range ran {
		if file != l.Sandbox {
			t.Errorf("the interpreter was handed %s, want the runtime's file %s", file, l.Sandbox)
		}
	}
}

// A session on another version than the pin names is stopped at once.
func TestASessionOnAnotherVersionThanThePinIsStopped(t *testing.T) {
	init := func(version string) string {
		return initWith(`"permissionMode":"dontAsk","mcp_servers":[],"claude_code_version":"`+version+`"`, "Bash", "Read")
	}
	done := resultLine(`"subtype":"success","is_error":false`)

	t.Run("the pinned version runs", func(t *testing.T) {
		l, spec, _ := fixture(t, init("2.1.289")+done, 0)
		l.Version = "2.1.289"
		res, err := l.Launch(t.Context(), spec)
		if err != nil || res.CLIVersion != "2.1.289" {
			t.Fatalf("Launch: %v (version %q)", err, res.CLIVersion)
		}
	})
	t.Run("no pin, any version", func(t *testing.T) {
		l, spec, _ := fixture(t, init("9.9.9")+done, 0)
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatalf("Launch: %v", err)
		}
	})
	for name, version := range map[string]string{"a newer version": "2.1.290", "a version that only starts the same": "2.1.2890", "no version": ""} {
		t.Run(name, func(t *testing.T) {
			l, spec, _ := fixture(t, init(version)+done, 0)
			l.Version = "2.1.289"
			res, err := l.Launch(t.Context(), spec)
			if err == nil || !strings.Contains(err.Error(), "the pin names 2.1.289") {
				t.Fatalf("want the session refused for its version, got %v", err)
			}
			if !res.Failed {
				t.Error("a session on another version is failed")
			}
		})
	}
	t.Run("a running session is stopped, not waited for", func(t *testing.T) {
		l, spec, _ := fixture(t, "", 0)
		l.Version = "2.1.289"
		l.Binary, _ = vendorScript(t, "cat >/dev/null\nprintf '%s' '"+init("2.1.290")+"'\nexec sleep 60\n")
		started := time.Now()
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "2.1.290") {
			t.Fatalf("want the version named, got %v", err)
		}
		if took := time.Since(started); took > 10*time.Second {
			t.Errorf("stopping the session took %s", took)
		}
	})
}

// The protected tests a run is handed reach the vendor's rules, the boundary,
// and the boundary check, and a boundary that leaves one open refuses the
// launch.
func TestProtectedFilesReachBothLayersOfALaunch(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	spec.Protected = []string{"regression/a_test.go", "app/[slug]/b_test.go"}
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	plain, odd := filepath.Join(spec.Clone, "regression", "a_test.go"), filepath.Join(spec.Clone, "app", "[slug]", "b_test.go")
	settings := readFile(t, filepath.Join(spec.RunDir, "settings.json"))
	if !strings.Contains(settings, `"Edit(/`+plain+`)"`) {
		t.Errorf("the vendor's rules do not close %s:\n%s", plain, settings)
	}
	if strings.Contains(settings, "slug") {
		t.Errorf("a vendor rule was written for a name its syntax cannot carry:\n%s", settings)
	}
	boundary := recorded(t, record, "sandbox.json")
	for _, want := range []string{`"` + plain + `"`, `"` + filepath.Join(spec.Clone, "app", "?slug?", "b_test.go") + `"`} {
		if !strings.Contains(boundary, want) {
			t.Errorf("the boundary does not close %s:\n%s", want, boundary)
		}
	}
	args := recorded(t, record, "boundary-args")
	for _, file := range []string{plain, odd} {
		if !strings.Contains(args, "--protected\n"+file+"\n") {
			t.Errorf("the boundary check does not try %s:\n%s", file, args)
		}
	}

	t.Run("a protected file left open refuses the launch", func(t *testing.T) {
		l, spec, record := fixture(t, stream(t), 0)
		spec.Protected = []string{"regression/a_test.go"}
		set := "write-protected:" + filepath.Join(spec.Clone, "regression", "a_test.go") + "\topen\n"
		if err := os.WriteFile(filepath.Join(record, "boundary-set"), []byte(set), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "did not hold") {
			t.Fatalf("want the launch refused, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
			t.Error("the vendor CLI was started though the boundary did not hold")
		}
	})
	t.Run("a path out of the clone refuses the launch", func(t *testing.T) {
		l, spec, record := fixture(t, stream(t), 0)
		spec.Protected = []string{"../elsewhere/a_test.go"}
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "plain path inside the clone") {
			t.Fatalf("want the launch refused, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
			t.Error("the vendor CLI was started")
		}
	})
}
