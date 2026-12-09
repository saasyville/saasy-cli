package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// ProveLoad is the proof a Builder's launch makes that the vendor loads its
// settings file whole (proveSettings, proveChecker, doctorFindings), made for
// a session the vendor starts in a project folder and not inside saasy's
// boundary: the Architect's, whose settings are the workspace's file as the
// charter's commit renders it on this machine. It shares the launch's steps
// and not its starter: the harness, the file a pin names, is started here as
// itself, never inside the sandbox runtime, in a folder of saasy's own made
// for the call and removed after it.
//
// A copy of the settings gains a session-start hook that leaves a marker
// (saasy's `hook loaded`); the harness is started on the copy with --settings
// <copy> --init-only, in an empty folder, and the marker must appear, since a
// file the harness rejects is skipped whole, hooks and floor alike. Its
// checker, --settings <copy> doctor, must then name nothing in a line that
// names the copy, since a malformed entry is dropped while the rest loads;
// and asked about a second copy with one deny rule broken on purpose, it must
// name that one, or its silence shows nothing. No model call is made, and no
// login is used or needed: the harness's config folder is one of saasy's own
// made for the proof (CLAUDE_CONFIG_DIR), so no user settings file loads
// beside the copy and nothing of the user's harness config is read or
// written, and its environment is saasy's PATH, HOME, and TMPDIR alone, with
// every update path off (DISABLE_UPDATES); HOME is the user's, for the
// harness to run at all. The --init-only start loads no user, project, or
// local settings file beside the copy (--setting-sources "", the CLI
// reference's flag, empty as the Builder's launch passes it), so a repository
// the temporary folder lies in adds nothing to it; the checker's calls take
// only --settings, and of their report only the lines that name the copy are
// read. Managed settings load wherever they are, as they do for the session.
//
// What it does not prove is that a deny holds when a tool is called, which
// needs a model turn: a trial by hand shows that, once per version.
//
// saasy is the binary the hook runs, this process's own when "".
func ProveLoad(ctx context.Context, harness, saasy string, settings []byte) error {
	if saasy == "" {
		self, err := os.Executable()
		if err == nil {
			self, err = filepath.EvalSymlinks(self)
		}
		if err != nil {
			return fmt.Errorf("finding saasy's own binary for the proof's hook: %w", err)
		}
		saasy = self
	}
	made, err := os.MkdirTemp("", "saasy-proof-")
	if err != nil {
		return fmt.Errorf("making the proof's folder: %w", err)
	}
	defer os.RemoveAll(made)
	// By its real location: the checker names a file as it was given it, and
	// its lines are read by that name.
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		return fmt.Errorf("making the proof's folder: %w", err)
	}
	empty, configDir := filepath.Join(dir, "empty"), filepath.Join(dir, "config")
	for _, folder := range []string{empty, configDir} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			return fmt.Errorf("making the proof's folder: %w", err)
		}
	}
	copied, marker := filepath.Join(dir, settingsFile), filepath.Join(dir, loadedFile)
	marked, err := withLoadedHook(settings, policy.LoadedCommand(saasy, marker))
	if err != nil {
		return err
	}
	if err := writeNew(copied, marked); err != nil {
		return fmt.Errorf("writing the copy of the settings: %w", err)
	}
	vars := runner.BaseEnv()
	vars["CLAUDE_CONFIG_DIR"], vars["DISABLE_UPDATES"] = configDir, "1"
	env := runner.EnvList(vars)
	start := starter{from: empty, command: func(_ string, args []string) (string, []string) { return harness, args }}
	// The copy's own name stands for the settings in what is said: the folder
	// is gone when it is read. What the harness printed is written out.
	named := func(findings []string) string {
		return cli.WrittenOut(strings.ReplaceAll(strings.Join(findings, "; "), copied, "the settings"))
	}

	status, out, err := vendorCall(ctx, start, empty, env, "--settings", copied, "--init-only", "--setting-sources", "")
	if err != nil {
		return fmt.Errorf("starting the harness on a copy of the settings with --init-only: %s", cli.WrittenOut(err.Error()))
	}
	if !isFile(marker) {
		said := ""
		if findings, _ := doctorFindings(ctx, start, empty, env, copied); len(findings) > 0 {
			said = " Its checker says: " + named(findings) + "."
		}
		return fmt.Errorf("the harness did not run the copy's session-start hook, whose marker never appeared, when started on a copy of the settings with --init-only: it would skip the file whole for a value it rejects, and the session would then start with no floor, and it runs no hook where the settings set disableAllHooks or where the machine's managed settings set disableAllHooks or allowManagedHooksOnly.%s Mend the charter's settings template (`saasy charter apply`), pin another version (`saasy pin set`), or ask the owner of the managed settings (it exited %d and printed %s)", said, status, cli.WrittenOut(fmt.Sprintf("%q", clip(out))))
	}
	findings, err := doctorFindings(ctx, start, empty, env, copied)
	if err != nil {
		return fmt.Errorf("asking the harness's checker what it made of the settings: %s", cli.WrittenOut(err.Error()))
	}
	if len(findings) > 0 {
		return fmt.Errorf("the harness drops part of the settings, so the session would start with less than its floor: %s", named(findings))
	}
	if findings, err = checkerControl(ctx, start, empty, copied, env); err != nil {
		return errors.New(cli.WrittenOut(err.Error()))
	}
	if len(findings) == 0 {
		return fmt.Errorf("the harness's checker named nothing in a copy of the settings with a deny rule broken on purpose (%s), so its silence about the settings proves nothing; its report may have changed with the version", controlRule)
	}
	return nil
}

// withLoadedHook is a settings file with one more session-start hook, the
// command given, beside any it holds. Numbers are kept as written, so the
// copy holds the values the file does.
func withLoadedHook(settings []byte, command string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(settings))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, errors.New("the settings are not a JSON object, and the harness would skip them whole")
	}
	hooks, ok := doc["hooks"].(map[string]any)
	if _, set := doc["hooks"]; set && !ok {
		return nil, errors.New("the settings' hooks are not an object, and the harness would skip them whole")
	}
	if !ok {
		hooks = map[string]any{}
		doc["hooks"] = hooks
	}
	starts, ok := hooks["SessionStart"].([]any)
	if _, set := hooks["SessionStart"]; set && !ok {
		return nil, errors.New("the settings' hooks.SessionStart is not a list, and the harness would skip them whole")
	}
	hooks["SessionStart"] = append(starts, map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 10}},
	})
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
