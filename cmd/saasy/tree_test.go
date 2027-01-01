package main

import (
	"bytes"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The binary's global flags, the root's flags every command inherits, are
// --json and --root alone; --project is a command's own or its group's.
func TestTheGlobalFlagsAreJSONAndRootAlone(t *testing.T) {
	root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	var global []string
	for _, m := range regexp.MustCompile(`(?m)^\s+(?:-\S, )?--(\S+)`).FindAllStringSubmatch(root.PersistentFlags().FlagUsages(), -1) {
		global = append(global, m[1])
	}
	if want := []string{"json", "root"}; !slices.Equal(slices.Sorted(slices.Values(global)), want) {
		t.Errorf("the global flags: %q, want %q", global, want)
	}
}

// The command tree holds exactly the commands written in this test: saasy's
// own, the groups that only hold them, cobra's help and completion,
// completion's own commands, and cobra's hidden __complete, which
// __completeNoDesc names too; each written as hidden is hidden or under a
// hidden group, and no other is. A command added, taken away, or hidden or
// shown otherwise fails it until it is written here.
func TestTheCommandTreeIsExactlyTheCommandsWrittenHere(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	// cobra makes help, completion, and __complete at the start of a command
	// line, __complete only when it is the one called.
	root.SetArgs([]string{"__complete", ""})
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	var walk func(c *cobra.Command, hidden bool)
	walk = func(c *cobra.Command, hidden bool) {
		for _, sub := range c.Commands() {
			path := strings.TrimPrefix(sub.CommandPath(), "saasy ")
			got[path] = hidden || sub.Hidden
			walk(sub, hidden || sub.Hidden)
		}
	}
	walk(root, false)
	want := map[string]bool{}
	for _, path := range []string{
		// saasy's own commands that are shown.
		"version", "init", "project add", "project list",
		"charter status", "charter sync", "charter init", "charter apply", "roster", "roster add", "roster update", "tags",
		"studio sync", "studio status",
		"architect",
		"ticket create", "ticket get", "ticket list", "ticket ready", "ticket claim", "ticket schedule", "ticket update",
		"ticket approve", "ticket request-changes", "ticket ready-to-merge", "ticket close", "ticket continue-shadow", "ticket search", "ticket note", "ticket ack", "ticket resolve", "spec check",
		"lanes", "lanes set",
		"ticket export", "ticket import", "doctor-state", "records migrate", "records export", "records import-rows",
		"templates list", "templates show", "scaffold", "bootstrap",
		"pin", "pin set",
		"login claude", "login chatgpt",
		"credentials list", "credentials encrypt", "credentials decrypt",
		"serve", "serve status", "pause", "unpause", "paused", "after-hours", "after-hours status", "after-hours start", "after-hours pause", "after-hours unpause",
		"run", "review", "publish", "scan", "bridge", "tally",
		// The groups that only hold commands.
		"project", "ticket", "spec", "records", "studio", "charter", "templates", "login", "credentials",
		// cobra's own.
		"help", "completion", "completion bash", "completion fish", "completion powershell", "completion zsh",
	} {
		want[path] = false
	}
	for _, path := range []string{"hook", "hook size-budget", "hook guard", "hook loaded", "gate-exec", "confine-check", "start-in", "mcp-bridge", "after-hours fail-to-pass", "__complete"} {
		want[path] = true
	}
	for _, group := range []string{"project", "ticket", "spec", "records", "studio", "charter", "templates", "hook", "login", "credentials"} {
		if c, _, err := root.Find(strings.Fields(group)); err != nil || c.Name() != group || c.Runnable() {
			t.Errorf("the group %s: %v, runnable %v; want a group that only holds its commands", group, err, c.Runnable())
		}
	}
	if !maps.Equal(got, want) {
		for _, path := range slices.Sorted(maps.Keys(got)) {
			if hidden, ok := want[path]; !ok || hidden != got[path] {
				t.Errorf("%q hidden %v: not as written", path, got[path])
			}
		}
		for _, path := range slices.Sorted(maps.Keys(want)) {
			if _, ok := got[path]; !ok {
				t.Errorf("%q is written and not in the tree", path)
			}
		}
	}
	if complete, _, err := root.Find([]string{"__completeNoDesc"}); err != nil || complete.Name() != "__complete" {
		t.Errorf("__completeNoDesc names %v, %v; want __complete", complete, err)
	}
}
