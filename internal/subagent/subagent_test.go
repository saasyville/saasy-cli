package subagent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// definition is a definition's file: the front matter's lines, then the body.
func definition(front, body string) string {
	return "---\n" + front + "\n---\n" + body
}

// The parser takes each field in each of its forms, and refuses, naming the
// key or the value, every key off the allowlist, a key given twice, each key
// it refuses by name with its reason, a value off its form, a name saasy, the
// harness, or a role keeps, and a body that is not plain text or is too long.
func TestTheParserTakesEachFieldAndRefusesTheRest(t *testing.T) {
	base := "name: reader\ndescription: Reads the files a brief names and reports what they hold"
	yes, no := true, false
	for _, c := range []struct {
		row, front string
		check      func(d Definition) bool
	}{
		{"the two required alone", base, func(d Definition) bool {
			return d.Name == "reader" && d.Description == "Reads the files a brief names and reports what they hold" && d.Tools == nil && d.Background == nil
		}},
		{"tools", base + "\ntools: [Read, Grep, Glob]", func(d Definition) bool { return slices.Equal(d.Tools, []string{"Read", "Grep", "Glob"}) }},
		{"one tool", base + "\ntools: [Read]", func(d Definition) bool { return slices.Equal(d.Tools, []string{"Read"}) }},
		{"tools with no space", base + "\ntools: [Read,Grep]", func(d Definition) bool { return slices.Equal(d.Tools, []string{"Read", "Grep"}) }},
		{"a tool of a server", base + "\ntools: [mcp__saasy__ticket_get, WebFetch]", func(d Definition) bool {
			return slices.Equal(d.Tools, []string{"mcp__saasy__ticket_get", "WebFetch"})
		}},
		{"disallowed tools", base + "\ndisallowedTools: [Write, Edit]", func(d Definition) bool { return slices.Equal(d.DisallowedTools, []string{"Write", "Edit"}) }},
		{"the session's model", base + "\nmodel: inherit", func(d Definition) bool { return d.Model == "inherit" }},
		{"an exact model", base + "\nmodel: claude-opus-5-5", func(d Definition) bool { return d.Model == "claude-opus-5-5" }},
		{"an effort with an exact model", base + "\nmodel: claude-opus-5-5\neffort: xhigh", func(d Definition) bool { return d.Effort == "xhigh" }},
		{"an effort with the session's model", base + "\nmodel: inherit\neffort: max", func(d Definition) bool { return d.Effort == "max" }},
		{"an effort alone", base + "\neffort: low", func(d Definition) bool { return d.Effort == "low" }},
		{"turns", base + "\nmaxTurns: 12", func(d Definition) bool { return d.MaxTurns == 12 }},
		{"one turn", base + "\nmaxTurns: 1", func(d Definition) bool { return d.MaxTurns == 1 }},
		{"in the background", base + "\nbackground: true", func(d Definition) bool { return d.Background != nil && *d.Background == yes }},
		{"not in the background", base + "\nbackground: false", func(d Definition) bool { return d.Background != nil && *d.Background == no }},
		{"a color", base + "\ncolor: cyan", func(d Definition) bool { return d.Color == "cyan" }},
		{"every field", base + "\ntools: [Read]\ndisallowedTools: [Bash]\nmodel: claude-sonnet-5-5\neffort: high\nmaxTurns: 3\nbackground: false\ncolor: purple", func(d Definition) bool {
			return d.Model == "claude-sonnet-5-5" && d.Effort == "high" && d.MaxTurns == 3 && d.Color == "purple"
		}},
	} {
		d, err := Parse([]byte(definition(c.front, "Read what the brief names.\n")))
		if err != nil || !c.check(d) || d.Body != "Read what the brief names.\n" {
			t.Errorf("%s: %+v, %v", c.row, d, err)
		}
	}
	for _, color := range colors {
		if _, err := Parse([]byte(definition(base+"\ncolor: "+color, ""))); err != nil {
			t.Errorf("the color %s: %v", color, err)
		}
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		if _, err := Parse([]byte(definition(base+"\neffort: "+effort, ""))); err != nil {
			t.Errorf("the effort %s: %v", effort, err)
		}
	}
	if d, err := Parse([]byte(strings.ReplaceAll(definition(base, "Text.\nMore.\n"), "\n", "\r\n"))); err != nil || d.Body != "Text.\nMore.\n" {
		t.Errorf("line ends of a carriage return and a line feed: %q, %v", d.Body, err)
	}

	refused := []struct{ row, front, body, want string }{
		{"an unknown key", base + "\nversion: 2", "", `front matter key "version" is not one a definition may set`},
		{"a key in another case", base + "\nMaxTurns: 2", "", `front matter key "MaxTurns" is not one a definition may set`},
		{"a key twice", base + "\nname: other", "", `front matter key "name" is given twice`},
		{"a field twice", base + "\ncolor: red\ncolor: blue", "", `"color" is given twice`},
		{"a line that is no key", base + "\njust words", "", "is not a plain `key: value`"},
		{"a key with a space before it", base + "\n  color: red", "", "is not a plain `key: value`"},
		{"no description", "name: reader", "", "it has no description"},
		{"no name", "description: Reads", "", "it has no name"},
		{"a quoted description", "name: reader\ndescription: \"Reads\"", "", "YAML syntax"},
		{"a description as a list", "name: reader\ndescription: [Reads]", "", "YAML syntax"},
		{"a description as a block", "name: reader\ndescription: |", "", "YAML syntax"},
		{"an alias model", base + "\nmodel: opus", "", "claude-opus-5-5"},
		{"an alias model in capitals", base + "\nmodel: Sonnet", "", "claude-sonnet-5-5"},
		{"the haiku alias", base + "\nmodel: haiku", "", "claude-haiku-5-5"},
		{"the fable alias", base + "\nmodel: fable", "", "claude-fable-5-1"},
		{"the best alias", base + "\nmodel: best", "", "claude-fable-5-1 or claude-opus-5-5"},
		{"an older API name", base + "\nmodel: claude-opus-4-5", "", `model "claude-opus-4-5" is an alias`},
		{"another maker's model", base + "\nmodel: gpt-6-astra", "", `model "gpt-6-astra" is not a Claude model's exact ID`},
		{"an effort off the list", base + "\neffort: ultra", "", `effort "ultra" is not one claudecode accepts`},
		{"an effort the model lacks", base + "\nmodel: claude-opus-4-6\neffort: xhigh", "", `effort "xhigh" is not one claude-opus-4-6 takes`},
		{"a color off the list", base + "\ncolor: magenta", "", `color "magenta" is not one the harness takes`},
		{"no turns", base + "\nmaxTurns: 0", "", `maxTurns "0" is not a whole number above 0`},
		{"turns below 0", base + "\nmaxTurns: -1", "", `maxTurns "-1" is not a whole number above 0`},
		{"turns with a sign", base + "\nmaxTurns: +3", "", `maxTurns "+3" is not`},
		{"turns with a leading 0", base + "\nmaxTurns: 07", "", `maxTurns "07" is not`},
		{"turns in words", base + "\nmaxTurns: ten", "", `maxTurns "ten" is not`},
		{"turns past the bound", base + "\nmaxTurns: 1000000000", "", `maxTurns "1000000000" is not`},
		{"background in words", base + "\nbackground: yes", "", `background "yes" is neither true nor false`},
		{"an empty tool list", base + "\ntools: []", "", "tools is an empty list"},
		{"an empty tool list with a space", base + "\ntools: [ ]", "", "tools is an empty list"},
		{"an empty disallowed list", base + "\ndisallowedTools: []", "", "disallowedTools is an empty list"},
		{"tools not in a list", base + "\ntools: Read, Grep", "", `tools "Read, Grep" is not a one-line list`},
		{"a tool with a specifier", base + "\ntools: [Read, Bash(git *)]", "", `tools holds "Bash(git *)", which is not a plain tool name`},
		{"a disallowed tool with a specifier", base + "\ndisallowedTools: [Bash(rm:*)]", "", `disallowedTools holds "Bash(rm:*)"`},
		{"a tool quoted", base + "\ntools: [\"Read\"]", "", `tools holds "\"Read\""`},
		{"a tool left empty", base + "\ntools: [Read,]", "", `tools holds ""`},
		{"a name in capitals", "name: Reader\ndescription: Reads", "", `name "Reader" must be lowercase letters`},
		{"a name opening with a digit", "name: 1reader\ndescription: Reads", "", "must be lowercase letters"},
		{"a name with an underscore", "name: read_er\ndescription: Reads", "", "must be lowercase letters"},
		{"a name past 64", "name: r" + strings.Repeat("e", 64) + "\ndescription: Reads", "", "must be lowercase letters"},
		{"saasy's prefix", "name: saasy-reader\ndescription: Reads", "", `name "saasy-reader" opens with saasy-`},
		{"a body past its bound", base, strings.Repeat("x", BodyMax+1), "its body is 16385 bytes"},
		{"an escape", base, "Text \x1b[31m.\n", "the control character U+001B"},
		{"a lone carriage return", base, "Text\rmore.\n", "the control character U+000D"},
		{"a line separator", base, "Text" + string(rune(0x2028)) + "more.\n", "the control character U+2028"},
		{"an inline shell block", base, "Run !`ls` first.\n", "shell block"},
		{"a fenced shell block", base, "```!\nls\n```\n", "shell block"},
	}
	for _, key := range []string{"omitClaudeMd", "hooks", "mcpServers", "memory", "permissionMode", "isolation", "skills", "initialPrompt", "autoCompactWindow", "experimental"} {
		refused = append(refused, struct{ row, front, body, want string }{"the key " + key, base + "\n" + key + ": true", "", `front matter key "` + key + `" is not allowed: ` + refusedKeys[key]})
	}
	for _, name := range []string{"general-purpose", "explore", "plan", "web-fetch", "claude-code-guide", "statusline-setup", "fork", "General-Purpose", "Explore", "PLAN", "Web-Fetch", "Claude-Code-Guide", "Statusline-Setup", "Fork"} {
		refused = append(refused, struct{ row, front, body, want string }{"the built-in agent " + name, "name: " + name + "\ndescription: Reads", "", `name "` + name + `" is the harness's built-in agent ` + strings.ToLower(name)})
	}
	for _, name := range []string{"architect", "builder", "inspector", "researcher", "wrecker", "surveyor", "chief", "mayor", "executive", "Architect", "CHIEF"} {
		refused = append(refused, struct{ row, front, body, want string }{"the role or seat " + name, "name: " + name + "\ndescription: Reads", "", `name "` + name + `" is a role's or the seat's`})
	}
	for _, c := range refused {
		_, err := Parse([]byte(definition(c.front, c.body)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal saying %q, got %v", c.row, c.want, err)
		}
	}
	if _, err := Parse([]byte("Read what the brief names.\n")); err == nil || !strings.Contains(err.Error(), "does not start with a front matter block") {
		t.Errorf("no front matter: %v", err)
	}
	if _, err := Parse([]byte("---\nname: reader\ndescription: Reads\n")); err == nil || !strings.Contains(err.Error(), "not closed") {
		t.Errorf("a front matter never closed: %v", err)
	}
	if _, err := Parse([]byte("---\nname: reader\ndescription: Reads \xff\n---\n")); err == nil || !strings.Contains(err.Error(), "not UTF-8") {
		t.Errorf("bytes that are not UTF-8: %v", err)
	}
}

// The file a session gets is written from the parsed fields, in a fixed
// order, each value a quoted string or a flow list of them, with saasy's
// omitClaudeMd, then the body as read, then the safety part after a blank
// line; a key the definition leaves out is not written.
func TestRenderWritesTheFieldsSaasysKeyTheBodyAndTheSafetyPart(t *testing.T) {
	d, err := Parse([]byte(definition("color: green\nbackground: true\nmaxTurns: 7\neffort: high\nmodel: claude-opus-5-5\ndisallowedTools: [Write]\ntools: [Read, Grep]\ndescription: Reads what a brief names, true or no\nname: reader", "Read the brief.\nReport each file.")))
	if err != nil {
		t.Fatal(err)
	}
	safety := []byte("## This session's boundary\n\nThe rules.\n")
	got, err := Render(d, safety)
	if err != nil {
		t.Fatal(err)
	}
	want := `---
name: "reader"
description: "Reads what a brief names, true or no"
tools: ["Read", "Grep"]
disallowedTools: ["Write"]
model: "claude-opus-5-5"
effort: "high"
maxTurns: 7
background: true
color: "green"
omitClaudeMd: true
---
Read the brief.
Report each file.

## This session's boundary

The rules.
`
	if string(got) != want {
		t.Errorf("rendered:\n%s\nwant:\n%s", got, want)
	}
	bare, err := Render(Definition{Name: "fetch", Description: "Fetches a page", Body: "Fetch it.\n"}, safety)
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nname: \"fetch\"\ndescription: \"Fetches a page\"\nomitClaudeMd: true\n---\nFetch it.\n\n## This session's boundary\n\nThe rules.\n"; string(bare) != want {
		t.Errorf("rendered with the required fields alone:\n%q\nwant\n%q", bare, want)
	}
}

// studioWith makes a studio holding the given files in its subagents folder,
// by name.
func studioWith(t *testing.T, files map[string]string) string {
	t.Helper()
	studio := t.TempDir()
	dir := filepath.Join(studio, config.StudioSubagentsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return studio
}

// A studio's subagents are read from its flat folder, by name: a folder that
// is not there holds none, and a file of another ending is no definition. A
// link at the folder or at a file, a folder in it, a definition whose name
// is not its file's, and two of one name are refused, each naming the file.
func TestLoadReadsTheStudiosFolderAndRefusesWhatItMustNot(t *testing.T) {
	if defs, err := Load(filepath.Join(t.TempDir(), "none")); err != nil || len(defs) != 0 {
		t.Errorf("no studio: %v, %v", defs, err)
	}
	if defs, err := Load(t.TempDir()); err != nil || len(defs) != 0 {
		t.Errorf("no subagents folder: %v, %v", defs, err)
	}
	reader := definition("name: reader\ndescription: Reads", "Read.\n")
	fetch := definition("name: fetch\ndescription: Fetches", "Fetch.\n")
	studio := studioWith(t, map[string]string{"reader.md": reader, "fetch.md": fetch, ".DS_Store": "\x00\x01", "README.txt": "notes\n"})
	defs, err := Load(studio)
	if err != nil || len(defs) != 2 || defs[0].Name != "fetch" || defs[1].Name != "reader" {
		t.Fatalf("two definitions and two stray files: %+v, %v", defs, err)
	}

	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "linked.md"), []byte(definition("name: linked\ndescription: Links", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row  string
		make func(t *testing.T, studio string) string
		want string
	}{
		{"a link at a file", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir, "linked.md")
			if err := os.Symlink(filepath.Join(elsewhere, "linked.md"), at); err != nil {
				t.Fatal(err)
			}
			return at + " is a link"
		}, ""},
		{"a link at the folder", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir)
			if err := os.Symlink(elsewhere, at); err != nil {
				t.Fatal(err)
			}
			return at
		}, "plain folder"},
		{"a folder in it", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir, "more")
			if err := os.Mkdir(at, 0o755); err != nil {
				t.Fatal(err)
			}
			return at + " is a folder"
		}, ""},
		{"a name not its file's", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir, "reading.md")
			if err := os.WriteFile(at, []byte(definition("name: reading-room\ndescription: Reads", "")), 0o644); err != nil {
				t.Fatal(err)
			}
			return at + ` is named "reading-room"`
		}, ""},
		{"two of one name", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir, "a-reader.md")
			if err := os.WriteFile(at, []byte(reader), 0o644); err != nil {
				t.Fatal(err)
			}
			return `two definitions are named "reader": ` + at + " and " + filepath.Join(studio, config.StudioSubagentsDir, "reader.md")
		}, ""},
		{"a definition refused", func(t *testing.T, studio string) string {
			at := filepath.Join(studio, config.StudioSubagentsDir, "hooked.md")
			if err := os.WriteFile(at, []byte(definition("name: hooked\ndescription: Hooks\nhooks: x", "")), 0o644); err != nil {
				t.Fatal(err)
			}
			return "definition " + at + `: front matter key "hooks" is not allowed`
		}, ""},
	} {
		studio := t.TempDir()
		if c.row != "a link at the folder" {
			studio = studioWith(t, map[string]string{"reader.md": reader})
		}
		says := c.make(t, studio)
		if _, err := Load(studio); err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal saying %q and %q, got %v", c.row, says, c.want, err)
		}
	}
}
