// Package templates owns the embedded template tree: the Builder's and the
// Architect's instructions, saasy's own rules, ticket and spec shapes, the
// files a Builder's repo carries under .saasy/ (tree/repo), presets, hooks,
// and skills. Each template, a file
// Render executes, carries a .tmpl suffix in the tree so nothing there is ever
// read as live instructions; the budgets, the presets, the risk levels, and
// the skills are plain files, which Render returns as they are. A project may
// override a fixed list of them in its charter (Overridable, Set); a template
// comes from the binary, and an override from the charter at its commit.
package templates

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/markdown"
)

// Suffix marks a file as a template to render; it is stripped on render.
const Suffix = ".tmpl"

// RepoDir is the one folder saasy keeps in a code repo, at its root; the
// rest of the repo is its owners'. It holds a README, gate.toml, the gate's
// settings, and blueprints/, the Builder's knowledge of the repo.
const RepoDir = ".saasy"

// RepoDecisionsDir is a code repo's own decision log, by its path from the
// repo's top: the scaffold's blueprints/decisions/ under RepoDir. The leak
// scan takes nothing out of the studio's list for it, so a decision here
// named like one of the studio's is a hit on each line that names it, and at
// a publication's push on its path too, the gate and `saasy scan` reading
// lines alone; it takes a name of its own.
const RepoDecisionsDir = RepoDir + "/blueprints/decisions"

// repoTree is where the files of RepoDir sit in the template tree.
const repoTree = "repo/"

//go:embed all:tree
var tree embed.FS

// Data is what a template may reference. Fields are filled by the command
// rendering it; unused ones stay empty.
type Data struct {
	Project      string
	TicketPrefix string
	Builder      Builder
	// Repo is the repository's short name, from the remote.
	Repo string
	// Root, Studio, Workspace are absolute paths on this machine.
	Root      string
	Studio    string
	Workspace string
	// Chief is the actor of the process that renders (config.Actor): the
	// Chief's handle at a terminal, and inside the Architect's session the
	// session's, `architect` on saasy's built-in settings. Date is today, ISO.
	Chief string
	Date  string
	// Ticket is set when rendering a ticket body.
	Ticket Ticket
	// Home, Charter, Records, DaemonRecords, Grants, Floor, and Defaults are
	// set when rendering the Architect's workspace files: the home directory,
	// the charter's clone, the records the session writes (a clone of its
	// own), the machine's records folder, which the daemon writes and the
	// floor closes, this machine's grants (config.toml's architect_grants),
	// the floor, and saasy's built-in defaults the charter carries. The
	// built-in settings name none of the folders: a session's folders come
	// from its launch, which `saasy architect` makes; a charter's own
	// template may still name one, held to the read floor.
	Home          string
	Charter       string
	Records       string
	DaemonRecords string
	Grants        []string
	Floor         Floor
	Defaults      Defaults
	// Layout is set when rendering the Architect's built-in instructions
	// (Instructions), which take it and the project's name alone, and the
	// default rules (DefaultRules), which take it alone.
	Layout Layout
}

// Layout is the studio's folders and files the Architect's built-in
// instructions and the default rules name, each by its path from the studio's
// top, joined with slashes, from the layout's one home in the code (package
// config, which this package does not import): neither template spells one of
// them, so a name changed there is changed in both texts.
type Layout struct {
	// Blueprints is the current truth's folder; Index its map; Decisions its
	// folder of decisions; Gotchas and Glossary its files.
	Blueprints, Index, Decisions, Gotchas, Glossary string
	// InBlueprints are the names the instructions' table of folders gives
	// inside the row of Blueprints.
	InBlueprints InBlueprints
	// Tracks is the flow's folder; Plan its hand-kept order; Board what the
	// sync writes from the plan; Ended the ended tracks' list.
	Tracks, Plan, Board, Ended string
	// Track and Handoff name files in each track's folder. Handoff also
	// names the project's handoff at the studio's top.
	Track, Handoff string
	// Rules is the folder of the project's own rules; RulesFile their words;
	// RuleRoles which roles each is for.
	Rules, RulesFile, RuleRoles string
	// Criteria is the folder of the values that work is judged by.
	Criteria string
	// Research, Results, Skills, Subagents, and Workflows are folders at the
	// studio's top.
	Research, Results, Skills, Subagents, Workflows string
	// FolderIndex is the name of a folder's index.
	FolderIndex string
	// RepoBlueprints is a code repo's own blueprints folder, by its path from
	// the repo's top: no folder of the studio's, and named beside them so that
	// a reader keeps the two apart.
	RepoBlueprints string
}

// InBlueprints is folders and a file of the blueprints folder, each by its
// path from that folder.
type InBlueprints struct {
	Domain, Specs, Decisions, Gotchas string
}

// Defaults is the lists of saasy's built-in defaults a charter carries: every
// group of policy's but those charter.toml's [architect] drop_defaults names,
// with its own deny_commands beside them. They reach a template through these
// lists alone, never as text copied into the charter, so a later saasy's
// defaults reach every charter that carries them. The check requires none of
// them, since a charter may drop any; `saasy charter status` notes a group the
// rendered settings leave out.
type Defaults struct {
	// Deny are the permission rules for permissions.deny: Bash(...) rules,
	// and Read(...) and Edit(...) rules of the paths in DenyRead.
	Deny []string
	// DenyRead are the paths closed to reading, in the sandbox's home form,
	// for sandbox.filesystem.denyRead.
	DenyRead []string
	// Ask are the permission rules for permissions.ask, which prompt in
	// every mode but dontAsk, which refuses an ask.
	Ask []string
}

// Floor is the lists of the Architect's floor, saasy's part of the session's
// settings that no charter lifts: what the session may never write (the
// charter's folder, the studio's git folder, the machine's config, its own
// folder whole and its old file config.toml, the files saasy writes into the
// workspace, the machine's records folder, the project's locks, the
// project's pulls folder and the folders the machine's config names for it
// to read alone), what it may
// never read (the credential and history paths of the home folder), and the
// commands its rules deny by their spelling. A settings template ranges over
// the lists; the check then requires every entry, as written here, in the
// rendered file, beside the floor's keys (policy.CheckArchitectSettings). The
// lists are computed by policy, which knows the vendor's spellings; this type
// lives here so a template can be given it.
type Floor struct {
	// DenyWrite are the paths, each by its real location, and the patterns of
	// the agent folders in each folder the session writes, for the sandbox's
	// own list (sandbox.filesystem.denyWrite), which holds every process a
	// shell command starts.
	DenyWrite []string
	// DenyRead are the credential and history paths, in the sandbox's home
	// form (~/.ssh), and the patterns of the env files under the home folder
	// (~/**/.env), for sandbox.filesystem.denyRead.
	DenyRead []string
	// Deny are the permission rules for permissions.deny: Edit(//path) for a
	// file or a pattern and Edit(//path/**) for a folder of DenyWrite, which
	// hold the vendor's file tools, which run outside the sandbox; Read(~/path) or
	// Read(~/path/**) for each of DenyRead; and the commands, Bash(...), each
	// holding its own spelling.
	Deny []string
	// Reads are the folders the session reads alone: the project's pulls
	// folder where it is there, then those the machine's config names
	// (config.toml's architect_reads), each by its real location, which
	// DenyWrite and Deny close whole: the check refuses a folder the
	// rendered file opens to writing that is, lies in, or holds one.
	Reads []string
}

// Builder is the registered builder a template is rendered for.
type Builder struct {
	Name    string
	Kind    string
	Remote  string
	Harness string
	Policy  string
	// MaxDiffLines is the diff limit of the run the Builder's instructions are
	// rendered for: the ticket's when it sets one, else the Builder's. Zero when
	// it is not known; the instructions then say only that there is one.
	MaxDiffLines int
}

// Ticket carries the fields ticket templates show.
type Ticket struct {
	ID    string
	Title string
}

// Set is the templates a command reads with: what a project's charter
// overrides, as one commit of it holds them, over the embedded tree. The
// zero Set overrides nothing.
type Set struct {
	overrides map[string][]byte
}

// With returns the Set of the given overrides, by tree name. Its caller has
// held each name to Overridable and each text to what its reader needs
// (package charter); Read hands the bytes over as they are.
func With(overrides map[string][]byte) Set {
	held := make(map[string][]byte, len(overrides))
	for name, raw := range overrides {
		held[name] = raw
	}
	return Set{overrides: held}
}

// Overrides lists the names the Set overrides, sorted.
func (s Set) Overrides() []string {
	names := make([]string, 0, len(s.overrides))
	for name := range s.overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// PresetDir is where presets sit in the tree, and PresetSuffix what a
// preset's file name ends in.
const (
	PresetDir    = "presets/"
	PresetSuffix = ".toml"
)

// The templates a project may override besides its presets. BuilderFile is the
// Builder's instructions, which hold no rule of saasy's: a project's own
// version replaces them whole, and the rules reach a run beside them
// (rules.go), so an override cannot take one away.
const (
	BuilderFile    = "instructions/builder.md.tmpl"
	TicketFile     = "ticket.md.tmpl"
	SpecFile       = "spec.md.tmpl"
	RiskLevelsFile = "risk-levels.md"
	HooksFile      = "hooks.json.tmpl"
	BudgetsFile    = "budgets.toml"
)

// The old names of two of them, no template any more, which a charter's
// override is refused under, naming the new: OldBuilderFile the Builder's
// instructions', and OldLevelsFile the risk levels', the review levels.
const (
	OldBuilderFile = "protocol.md.tmpl"
	OldLevelsFile  = "review-levels.md"
)

var overridable = map[string]bool{
	BuilderFile: true, TicketFile: true, SpecFile: true,
	RiskLevelsFile: true, HooksFile: true, BudgetsFile: true,
}

// presetNameRe is the plain name a preset has: what a Builder's policy key
// may hold, and so what a file under presets/ is called.
var presetNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// PresetName returns the name of the preset a tree name is the file of, and
// whether it is one.
func PresetName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, PresetDir)
	if !ok {
		return "", false
	}
	preset, ok := strings.CutSuffix(rest, PresetSuffix)
	if !ok || !presetNameRe.MatchString(preset) {
		return "", false
	}
	return preset, true
}

// The Architect's instructions in the tree, none of them a project may
// override: InstructionsFile, saasy's built-in text, which holds no rule of
// saasy's (rules.go); InstructionsVersionFile, its version, a whole number
// raised whenever the text changes; and under KeptInstructionsDir, each
// version's text from 1 on as <version>.md, kept to print a change from it.
const (
	InstructionsFile        = "instructions/architect.md.tmpl"
	InstructionsVersionFile = "workspace/instructions.toml"
	KeptInstructionsDir     = "workspace/instructions/"
)

// Instructions renders the built-in Architect instructions from the
// project's name and the studio's layout alone, read from the binary: no
// Set's override is taken, and no other field of Data reaches them, so one
// project's are the same on every machine.
func Instructions(project string, layout Layout) ([]byte, error) {
	raw, _, err := Read(Set{}, InstructionsFile)
	if err != nil {
		return nil, err
	}
	return RenderText(InstructionsFile, raw, Data{Project: project, Layout: layout})
}

// InstructionsVersion is the built-in instructions' version, as the binary's
// InstructionsVersionFile holds it.
func InstructionsVersion() (int, error) {
	raw, _, err := Read(Set{}, InstructionsVersionFile)
	if err != nil {
		return 0, err
	}
	return ParseInstructionsVersion(raw)
}

// ParseInstructionsVersion reads the text of an InstructionsVersionFile: its
// one key, version, a whole number of 1 or more. Any other key, or a version
// missing or below 1, is an error.
func ParseInstructionsVersion(raw []byte) (int, error) {
	var file struct {
		Version int `toml:"version"`
	}
	md, err := toml.Decode(string(raw), &file)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", InstructionsVersionFile, err)
	}
	if len(md.Undecoded()) > 0 || !md.IsDefined("version") || file.Version < 1 {
		return 0, fmt.Errorf("%s holds version, a whole number of 1 or more, and no other key", InstructionsVersionFile)
	}
	return file.Version, nil
}

// KeptInstructions is the built-in instructions' text at version v, as the
// binary keeps it to print a change from it.
func KeptInstructions(v int) ([]byte, error) {
	raw, _, err := Read(Set{}, KeptInstructionsDir+strconv.Itoa(v)+".md")
	if err != nil {
		return nil, fmt.Errorf("this saasy keeps no text of its built-in instructions at version %d", v)
	}
	return raw, nil
}

// Overridable reports whether a project's charter may hold its own version
// of the template with this tree name: the Builder's instructions, the ticket
// and spec templates, the risk levels, the hooks file, the budgets, and any
// preset, one the binary carries or not. The files a Builder's repo is
// scaffolded with, the bootstrap ticket, the workspace files, the
// Architect's instructions, saasy's own rules and which role is given which,
// and the skills are not.
func Overridable(name string) bool {
	if overridable[name] {
		return true
	}
	_, preset := PresetName(name)
	return preset
}

// Names lists every file in the embedded tree, relative to its root, with
// the .tmpl suffix kept. Skills are under skills/.
func Names() ([]string, error) {
	var names []string
	err := fs.WalkDir(tree, "tree", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		names = append(names, strings.TrimPrefix(p, "tree/"))
		return nil
	})
	sort.Strings(names)
	return names, err
}

// Source is where a template's text came from: "charter" for the project's own
// version, read from its charter's commit, "embedded" for the text this binary
// carries. An older run record may say "override", for a copy in the installed
// folder that has since been retired.
type Source string

const (
	SourceEmbedded Source = "embedded"
	SourceCharter  Source = "charter"
)

// Read returns the raw bytes of a template by its tree name (for example
// "ticket.md.tmpl" or "presets/go.toml"): the Set's override when it has one,
// the embedded text otherwise.
func Read(s Set, name string) ([]byte, Source, error) {
	if raw, ok := s.overrides[name]; ok {
		return raw, SourceCharter, nil
	}
	if !fs.ValidPath(name) {
		return nil, "", fmt.Errorf("no template %q", name)
	}
	raw, err := tree.ReadFile(path.Join("tree", name))
	if err != nil {
		return nil, "", fmt.Errorf("no template %q", name)
	}
	return raw, SourceEmbedded, nil
}

// funcs are the functions a template may call. json writes a value as JSON,
// so a settings template puts a path into a JSON string whatever the path
// holds (a quote, a backslash, a character outside ASCII); Go's %q is not
// JSON for every string.
var funcs = template.FuncMap{
	"json": func(v any) (string, error) {
		if list, ok := v.([]string); ok && list == nil {
			// An empty list, not null, which a settings schema would refuse.
			v = []string{}
		}
		out, err := json.Marshal(v)
		return string(out), err
	},
	// paths joins strings and lists of strings into one list, for a template
	// that writes several of the data's paths into one JSON list.
	"paths": func(parts ...any) ([]string, error) {
		out := []string{}
		for _, part := range parts {
			switch p := part.(type) {
			case string:
				out = append(out, p)
			case []string:
				out = append(out, p...)
			default:
				return nil, fmt.Errorf("paths: %T is not a path or a list of paths", part)
			}
		}
		return out, nil
	},
}

// Render reads a .tmpl by name and executes it with data. The name is given
// with its suffix; the result is the file without it.
func Render(s Set, name string, data Data) ([]byte, error) {
	raw, _, err := Read(s, name)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(name, Suffix) {
		return raw, nil
	}
	return RenderText(name, raw, data)
}

// RenderText executes raw as a template named name with data. It is Render
// for a text that is not in the Set: the charter's settings template for
// the Architect's session, read from the charter's commit by the charter.
func RenderText(name string, raw []byte, data Data) ([]byte, error) {
	out, _, err := render(name, raw, data)
	return out, err
}

// The harnesses a Builder's sessions run in, as a template's blocks name
// them (config's VendorClaudeCode and VendorCodex, which this package
// cannot import).
const (
	HarnessClaudeCode = "claudecode"
	HarnessCodex      = "codex"
)

// Harnesses are the harnesses a block may name.
var Harnesses = []string{HarnessClaudeCode, HarnessCodex}

// harnessFunc is the template function a block per harness is written with:
// {{if harness "codex" "bridge"}}...{{end}} is the part of the block named
// bridge that a run under codex sees, and a run sees its own harness's part of
// each block alone. Its two arguments are quoted words, so that every block a
// template holds, and every harness each block has a part for, is read from
// the text before it runs (harnessBlocks), whichever branch a run takes.
const harnessFunc = "harness"

// now is the clock a render's date is read from: a seam for the tests, the
// system's own otherwise.
var now = time.Now

// render executes raw as RenderText does, and returns too the blocks the
// template holds, each with the harnesses it has a part for. data's
// Builder.Harness is the run's harness, claudecode where it is empty, the
// harness a Builder had before the key. A block that has no part for the
// run's harness is refused, naming the block and the harness: a run is
// never handed another harness's rules.
func render(name string, raw []byte, data Data) ([]byte, map[string][]string, error) {
	if data.Date == "" {
		data.Date = now().UTC().Format("2006-01-02")
	}
	run := data.Builder.Harness
	if run == "" {
		run = HarnessClaudeCode
	}
	fm := template.FuncMap{harnessFunc: func(h, block string) bool { return h == run }}
	for k, f := range funcs {
		fm[k] = f
	}
	t, err := template.New(name).Option("missingkey=error").Funcs(fm).Parse(string(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("template %s: %w", name, err)
	}
	blocks, err := harnessBlocks(t)
	if err != nil {
		return nil, nil, fmt.Errorf("template %s: %w", name, err)
	}
	for _, block := range sortedKeys(blocks) {
		if !slices.Contains(blocks[block], run) {
			return nil, nil, fmt.Errorf("template %s: its block %q has a part for %s and none for %s, the harness this is rendered for; a run is handed its own harness's part of every block, never another's. Add a part with {{if %s %q %q}}", name, block, strings.Join(blocks[block], " and "), run, harnessFunc, run, block)
		}
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, nil, fmt.Errorf("template %s: %w", name, err)
	}
	return buf.Bytes(), blocks, nil
}

// harnessBlocks reads every call of harnessFunc in t and the templates it
// defines, by block, each with the harnesses it has a part for, in the
// order first named. A call whose arguments are not two quoted words, or
// that names a harness saasy does not run, is refused.
func harnessBlocks(t *template.Template) (map[string][]string, error) {
	blocks := map[string][]string{}
	var walk func(n parse.Node) error
	walkAll := func(nodes ...parse.Node) error {
		for _, n := range nodes {
			if n == nil || reflect.ValueOf(n).IsNil() {
				continue
			}
			if err := walk(n); err != nil {
				return err
			}
		}
		return nil
	}
	walk = func(n parse.Node) error {
		switch n := n.(type) {
		case *parse.ListNode:
			return walkAll(n.Nodes...)
		case *parse.ActionNode:
			return walkAll(n.Pipe)
		case *parse.IfNode:
			return walkAll(n.Pipe, n.List, n.ElseList)
		case *parse.RangeNode:
			return walkAll(n.Pipe, n.List, n.ElseList)
		case *parse.WithNode:
			return walkAll(n.Pipe, n.List, n.ElseList)
		case *parse.TemplateNode:
			return walkAll(n.Pipe)
		case *parse.PipeNode:
			for _, c := range n.Cmds {
				if err := walkAll(c); err != nil {
					return err
				}
			}
		case *parse.ChainNode:
			return walkAll(n.Node)
		case *parse.CommandNode:
			if id, ok := n.Args[0].(*parse.IdentifierNode); ok && id.Ident == harnessFunc {
				h, hok := arg(n, 1)
				block, bok := arg(n, 2)
				if len(n.Args) != 3 || !hok || !bok || block == "" {
					return fmt.Errorf("%s takes two quoted words, the harness and the block: {{if %s %q \"bridge\"}}", harnessFunc, harnessFunc, HarnessClaudeCode)
				}
				if !slices.Contains(Harnesses, h) {
					return fmt.Errorf("its block %q names the harness %q, which saasy does not run (%s)", block, h, strings.Join(Harnesses, ", "))
				}
				if !slices.Contains(blocks[block], h) {
					blocks[block] = append(blocks[block], h)
				}
				return nil
			}
			return walkAll(n.Args...)
		}
		return nil
	}
	for _, sub := range t.Templates() {
		if sub.Tree == nil {
			continue
		}
		if err := walkAll(sub.Tree.Root); err != nil {
			return nil, err
		}
	}
	return blocks, nil
}

// arg is the i-th argument of a call when it is a quoted word.
func arg(n *parse.CommandNode, i int) (string, bool) {
	if i >= len(n.Args) {
		return "", false
	}
	s, ok := n.Args[i].(*parse.StringNode)
	if !ok {
		return "", false
	}
	return s.Text, true
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// BuilderInstructions renders the Builder's instructions for one builder: how
// its sessions work, with no rule of saasy's among them. They are rendered for
// every run, from the project's own template when its charter has one, and
// passed at launch (runner.RunSpec.Instructions); they are never written into
// the builder's repo, where the Builder could edit its own instructions. They
// are rendered for the Builder's harness (data.Builder.Harness), each block's
// part for that harness alone. A template that names no harness at all, a
// project's own written before the blocks among them, is claudecode's alone:
// rendered as it always was for a Claude Builder, and refused for any other
// harness, which never inherits what holds for Claude Code.
func BuilderInstructions(s Set, data Data) (string, error) {
	raw, _, err := Read(s, BuilderFile)
	if err != nil {
		return "", err
	}
	out, blocks, err := render(BuilderFile, raw, data)
	if err != nil {
		return "", err
	}
	if h := data.Builder.Harness; len(blocks) == 0 && h != "" && h != HarnessClaudeCode {
		return "", fmt.Errorf("template %s names no harness, so it is %s's alone: a text written before the blocks per harness says what holds for Claude Code, and a %s Builder is refused rather than handed it. Write a block per harness where the harnesses differ, as the built-in text does (`saasy templates show %s`)", BuilderFile, HarnessClaudeCode, h, BuilderFile)
	}
	return string(out), nil
}

// The built-in skills in the tree: under SkillsDir, one folder per role,
// each skill a folder holding SKILL.md. TicketSkill is the one a Builder's
// run gives the project's ticket template to.
const (
	SkillsDir   = "skills/"
	TicketSkill = "saasy-ticket"
	// ticketHeading opens the ticket template inside the ticket skill's text.
	ticketHeading = "\n\n## The ticket template\n\n"
)

// WriteSkills writes the built-in skills from the binary into dir, laid out as
// they are in the tree: dir/<role>/<name>/SKILL.md. A session is handed them
// from there, written from the binary, never from a folder a person keeps and
// could edit: a Builder's run writes them into its run directory, and a
// workspace gets them through skill.Install. With ticket, the project's ticket
// template, the ticket skill's text carries it after its own, under a heading
// of its own, so a Builder that files a ticket has the shape to file it in,
// with no file to open. dir is made, and is saasy's own.
func WriteSkills(dir string, ticket []byte) error {
	names, err := Names()
	if err != nil {
		return err
	}
	for _, name := range names {
		rest, ok := strings.CutPrefix(name, SkillsDir)
		if !ok {
			continue
		}
		raw, err := tree.ReadFile(path.Join("tree", name))
		if err != nil {
			return err
		}
		if len(ticket) > 0 && strings.HasSuffix(rest, "/"+TicketSkill+"/SKILL.md") {
			raw = append(append(bytes.TrimRight(raw, "\n"), ticketHeading...), bytes.TrimRight(ticket, "\n")...)
			raw = append(raw, '\n')
		}
		dst := filepath.Join(dir, filepath.FromSlash(rest))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			return fmt.Errorf("writing the built-in skill %s: %w", dst, err)
		}
	}
	return nil
}

// Entry is one row of `saasy templates list`.
type Entry struct {
	Name   string `json:"name"`
	Source Source `json:"source"`
}

// List reports every template the Set reads, by name, and where each comes
// from: the embedded ones, and the presets only the charter has.
func List(s Set) ([]Entry, error) {
	names, err := Names()
	if err != nil {
		return nil, err
	}
	embedded := make(map[string]bool, len(names))
	for _, name := range names {
		embedded[name] = true
	}
	for name := range s.overrides {
		if !embedded[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]Entry, 0, len(names))
	for _, name := range names {
		src := SourceEmbedded
		if _, ok := s.overrides[name]; ok {
			src = SourceCharter
		}
		out = append(out, Entry{Name: name, Source: src})
	}
	return out, nil
}

// Shown is what `saasy templates show` prints: one template's text and
// where it was read from, "embedded" or "charter".
type Shown struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

// Show returns the text of one template by its tree name, as the Set reads
// it: with the zero Set, the text this binary carries; with a project's,
// what that project uses. Nothing on disk is read or changed.
func Show(s Set, name string) (*Shown, error) {
	raw, src, err := Read(s, name)
	if err != nil {
		return nil, fmt.Errorf("%q is not a template; `saasy templates list` names them", name)
	}
	return &Shown{Name: name, Source: string(src), Text: string(raw)}, nil
}

// Budgets is the tier table the size-budget hook, preflight, and the studio's
// sync read: a file's lines, and for the sync its characters, bounded by how
// often it is loaded.
type Budgets struct {
	Tiers []Tier `toml:"tier"`
}

// budgetsText is a budgets.toml as written, where a tier's characters left
// out are told apart from characters given as zero.
type budgetsText struct {
	Tiers []struct {
		Name       string   `toml:"name"`
		Lines      int      `toml:"lines"`
		Characters *int     `toml:"characters"`
		Paths      []string `toml:"paths"`
	} `toml:"tier"`
}

// ParseBudgets reads the text of a budgets.toml. A key it does not know, a
// tier with no name, no paths, or no lines is an error: a table that was
// mistyped must not mean "no budget". So are characters given at zero or
// below; a tier that leaves them out has no limit in characters. So is a tier
// whose name is not printable text, since the size-budget hook and preflight
// print it: the error writes the name out.
func ParseBudgets(raw []byte) (Budgets, error) {
	var text budgetsText
	md, err := toml.Decode(string(raw), &text)
	if err != nil {
		return Budgets{}, fmt.Errorf("%s: %w", BudgetsFile, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return Budgets{}, fmt.Errorf("%s has keys saasy does not know: %s", BudgetsFile, strings.Join(keys, ", "))
	}
	if len(text.Tiers) == 0 {
		return Budgets{}, fmt.Errorf("%s has no [[tier]]", BudgetsFile)
	}
	var b Budgets
	for i, t := range text.Tiers {
		if t.Name == "" || t.Lines <= 0 || len(t.Paths) == 0 {
			return Budgets{}, fmt.Errorf("%s: tier %d needs a name, lines above zero, and at least one path", BudgetsFile, i+1)
		}
		if t.Characters != nil && *t.Characters <= 0 {
			return Budgets{}, fmt.Errorf("%s: tier %d gives characters = %d: give characters above zero, or leave the key out for no limit in characters", BudgetsFile, i+1, *t.Characters)
		}
		if strings.IndexFunc(t.Name, cli.Unseen) >= 0 {
			return Budgets{}, fmt.Errorf("%s: tier %d is named \"%s\", which is not printable text: the size-budget hook and preflight print it; name it in letters, digits, and punctuation", BudgetsFile, i+1, cli.WrittenOut(t.Name))
		}
		// A pattern that is no pattern would match nothing, silently.
		for _, pat := range t.Paths {
			if _, err := path.Match(strings.ReplaceAll(pat, "**", "*"), ""); err != nil {
				return Budgets{}, fmt.Errorf("%s: tier %s: %q is not a pattern: %v", BudgetsFile, t.Name, pat, err)
			}
		}
		tier := Tier{Name: t.Name, Lines: t.Lines, Paths: t.Paths}
		if t.Characters != nil {
			tier.Characters = *t.Characters
		}
		b.Tiers = append(b.Tiers, tier)
	}
	return b, nil
}

// levelTwo lists a template's level-two headings at its top level, ATX and
// setext, each once by its plain text, letter case aside, in the template's
// order, read through the markdown package with its front matter set aside:
// a heading in code, in HTML, or in a block quote is none, and so is a line
// of its front matter.
func levelTwo(raw []byte) []markdown.Section {
	var sections []markdown.Section
	for _, s := range markdown.ParseAfterFrontMatter(raw).Sections() {
		if s.Level == 2 && s.Text != "" && !slices.ContainsFunc(sections, func(t markdown.Section) bool { return strings.EqualFold(t.Text, s.Text) }) {
			sections = append(sections, s)
		}
	}
	return sections
}

// texts are sections' plain texts.
func texts(sections []markdown.Section) []string {
	var out []string
	for _, s := range sections {
		out = append(out, s.Text)
	}
	return out
}

// SpecSections lists the level-two headings of a spec template, each once by
// its plain text, as TicketSections reads the ticket template's: the sections
// preflight holds every living spec to, each once and in the template's order.
func SpecSections(raw []byte) []string {
	return texts(levelTwo(raw))
}

// StatementSections lists a spec template's statement headings, in its
// order: each of its level-two headings, as SpecSections reads them, under
// which it shows an example statement, an item of the heading's own lists,
// under its deeper headings too, whose own text is a paragraph opening with a
// statement's ID in bold alone (ParseStatementID), as - **EX-1** <the
// statement>; an item whose own text is a heading is none. Every top-level
// item a living spec holds under such a heading is a statement.
func StatementSections(raw []byte) []string {
	var out []markdown.Section
	for _, s := range levelTwo(raw) {
		if slices.ContainsFunc(s.ListItems(), func(it markdown.ListItem) bool {
			_, _, ok := ParseStatementID(it.Bold)
			return ok && it.Alone && !it.Heading
		}) {
			out = append(out, s)
		}
	}
	return texts(out)
}

// ParseStatementID reads a living spec's statement ID, CODE-n: its code,
// capital letters, a hyphen, and its number, a positive whole number written
// with no leading zero. ok is false for any other text, a candidate's ID
// (CODE-candidate-n) among them.
func ParseStatementID(s string) (code string, number int, ok bool) {
	code, digits, found := strings.Cut(s, "-")
	if !found || code == "" || strings.IndexFunc(code, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 ||
		digits == "" || len(digits) > 9 || digits[0] == '0' || strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return "", 0, false
	}
	number, _ = strconv.Atoi(digits)
	return code, number, true
}

// The ticket's sections preflight reads by name: the Inputs table, the
// acceptance criteria, each a list item, and the spec change, the one section
// a body holds only where a studio living spec changes.
const (
	InputsSection     = "Inputs"
	AcceptanceSection = "Acceptance"
	SpecChangeSection = "Spec change"
)

// TicketSections lists the level-two headings of a ticket template, each once
// by its plain text, read through the markdown package: the sections
// preflight holds every ticket's body to, in the template's order. A template
// with none, or without Inputs or Acceptance, which preflight reads, is
// refused.
func TicketSections(raw []byte) ([]string, error) {
	sections := texts(levelTwo(raw))
	held := func(name string) bool {
		return slices.ContainsFunc(sections, func(s string) bool { return strings.EqualFold(s, name) })
	}
	const reads = "preflight reads a ticket's Inputs table under its body's ## Inputs and its acceptance criteria under its ## Acceptance, so the template holds both; restore ticket.md.tmpl's sections (`saasy templates show ticket.md.tmpl`)"
	if len(sections) == 0 {
		return nil, errors.New("the ticket template has no level-two heading, so preflight has no section to hold a ticket's body to: " + reads)
	}
	var missing []string
	for _, name := range []string{InputsSection, AcceptanceSection} {
		if !held(name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("the ticket template has no level-two heading named %s: %s", strings.Join(missing, " or "), reads)
	}
	return sections, nil
}

// BodySections holds a ticket's body, doc, to a ticket template's sections, as
// TicketSections reads them, the one way preflight holds every body and a
// filing holds a body saasy writes before it files one: missing are the
// template's sections the body has no level-two heading of, in the
// template's order, the spec change aside, which a body holds only where a
// studio living spec changes; unknown are the body's level-two headings the
// template has no section of, in the body's order. A section is the first
// level-two heading of its name, by its plain text in any letter case,
// wherever it stands, and a heading below level two is free.
func BodySections(sections []string, doc markdown.Document) (missing []string, unknown []markdown.Section) {
	named := func(text, name string) bool { return strings.EqualFold(strings.TrimSpace(text), name) }
	have := map[string]bool{}
	for _, sec := range doc.Sections() {
		if sec.Level != 2 {
			continue
		}
		if i := slices.IndexFunc(sections, func(name string) bool { return named(sec.Text, name) }); i >= 0 {
			have[sections[i]] = true
			continue
		}
		unknown = append(unknown, sec)
	}
	for _, name := range sections {
		if !have[name] && !named(name, SpecChangeSection) {
			missing = append(missing, name)
		}
	}
	return missing, unknown
}

// Tier is one row: paths are glob patterns relative to a studio's root, or
// to RepoDir in a code repo. Characters, each a Unicode code point, is 0
// where the tier sets no limit in them; only the studio's sync counts them.
type Tier struct {
	Name       string   `toml:"name"`
	Lines      int      `toml:"lines"`
	Characters int      `toml:"characters"`
	Paths      []string `toml:"paths"`
}

// TierFor returns the first tier whose pattern matches rel, or nil.
func (b Budgets) TierFor(rel string) *Tier {
	rel = filepath.ToSlash(rel)
	for i := range b.Tiers {
		for _, pat := range b.Tiers[i].Paths {
			if globMatch(pat, rel) {
				return &b.Tiers[i]
			}
		}
	}
	return nil
}

// globMatch matches a pattern against a slash path, where ** spans
// directories and * stays inside one segment.
func globMatch(pattern, rel string) bool {
	if strings.HasPrefix(pattern, "**/") {
		rest := strings.TrimPrefix(pattern, "**/")
		if globMatch(rest, rel) {
			return true
		}
		for i := 0; i < len(rel); i++ {
			if rel[i] == '/' && globMatch(rest, rel[i+1:]) {
				return true
			}
		}
		return false
	}
	if i := strings.Index(pattern, "/**"); i >= 0 {
		prefix := pattern[:i]
		return rel == prefix || strings.HasPrefix(rel, prefix+"/")
	}
	ok, err := path.Match(pattern, rel)
	return err == nil && ok
}
