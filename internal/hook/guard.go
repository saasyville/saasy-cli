// Package hook implements the hooks a Builder session runs with: `saasy hook
// guard` on PreToolUse refuses the shapes we know are wrong with a reason the
// Builder can act on, under Claude Code and, with --codex, under Codex; and
// `saasy hook size-budget` on PostToolUse warns when a blueprint outgrows its
// tier. They are subcommands rather than scripts so nothing inside the
// sandbox needs an interpreter and every rule has a fixture test.
package hook

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Input is the JSON a harness writes to a hook's stdin: Claude Code's, and
// Codex's, which has the same fields. Only the fields the hooks use are
// declared.
type Input struct {
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name"`
	ToolInput     map[string]any `json:"tool_input"`
	CWD           string         `json:"cwd"`
}

// Decision is what guard returns: deny with a reason, or allow.
type Decision struct {
	Deny   bool
	Reason string
}

// TrailerKey is the commit trailer every Builder commit must end with. The
// guard asks for it so the Builder hears the rule at commit time; the
// daemon's Collect is what enforces it, so both share one key.
const TrailerKey = vcs.TicketTrailer + ":"

// The tool names of Codex's two shapes the guard reads: a shell command, and
// a file edit whose patch is in tool_input.command.
const (
	ToolBash       = "Bash"
	ToolApplyPatch = "apply_patch"
)

// What the guard refuses comes from policy's one list of what a Builder
// never runs (policy.NeverRun), the list a Codex run's command rules are
// written from: every entry no preset lifts, read into the shapes the guard
// looks them up by. The ones a preset may lift are the preset's to refuse.
var (
	// programs are refused whatever follows them: gh, sudo, the wrappers.
	programs = map[string]string{}
	// gitSubs are git's subcommands refused whatever their arguments;
	// gitFlags those refused beside one flag, by subcommand and flag.
	gitSubs  = map[string]string{}
	gitFlags = map[[2]string]string{}
	// gitPlace are git's options before the subcommand that say where it
	// works, with what config, or with what pager, each true where it takes
	// the next word as its value. A Builder's git works in the clone with the
	// config the launch pinned, and the rules allow `git status`, not `git -C
	// dir status`.
	gitPlace = map[string]bool{}
)

func init() {
	for _, f := range policy.NeverRun {
		switch {
		case f.Liftable:
		case f.GitPlace():
			gitPlace[f.Command[1]] = f.Value
		case len(f.Command) == 1:
			programs[f.Command[0]] = f.Reason
		case len(f.Command) == 2 && f.Command[0] == "git" && f.Flag != "":
			gitFlags[[2]string{f.Command[1], f.Flag}] = f.Reason
		case len(f.Command) == 2 && f.Command[0] == "git":
			gitSubs[f.Command[1]] = f.Reason
		default:
			panic("hook: the guard reads no entry of policy.NeverRun shaped " + strings.Join(f.Words(), " "))
		}
	}
}

var (
	// leading are the shell's own words that may stand before a command:
	// `{ git push; }` and `if git push` push all the same.
	leading = map[string]bool{
		"{": true, "!": true, "if": true, "then": true, "else": true, "elif": true,
		"do": true, "while": true, "until": true, "time": true,
	}
	envPrefix = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// judge is one guard's reading: the ticket for the commit trailer check,
// empty to turn that rule off, and the harness, whose reasons name what
// refuses a command there: under Claude Code its permission rules, which the
// guard's refusals say ahead of; under Codex the guard itself and saasy's
// command rules.
type judge struct {
	ticket string
	codex  bool
}

// chained is the refusal of a chain that holds a variable.
func (j judge) chained() string {
	who := "the permission rules"
	if j.codex {
		who = "saasy's guard"
	}
	return "a chained command with a $VAR is refused by " + who + "; use literal paths in chains, or one command per call"
}

// placed is the refusal of git's option place before its subcommand sub.
func (j judge) placed(place, sub string) string {
	who := "the permission rules, which allow `git " + sub + "` as written"
	if j.codex {
		who = "saasy's guard and command rules"
	}
	return "git " + place + " before the subcommand is refused by " + who + "; you are already in the clone, git's config is pinned at launch, and nothing pages, so run `git " + sub + " ...` plainly"
}

// Guard decides a PreToolUse call of Claude Code's. ticket is the ticket ID
// the session works, used for the commit trailer check; empty disables that
// rule. A tool it does not judge passes, the permission rules holding it.
func Guard(in Input, ticket string) Decision {
	j := judge{ticket: ticket}
	switch in.ToolName {
	case ToolBash:
		cmd, _ := in.ToolInput["command"].(string)
		return j.bash(cmd)
	case "Write", "Edit", "MultiEdit":
		p, _ := in.ToolInput["file_path"].(string)
		return guardPath(p)
	}
	return Decision{}
}

// GuardCodex decides a PreToolUse call of Codex's: a shell command, tool Bash
// with tool_input.command, judged as a Claude command is; a file edit, tool
// apply_patch with the patch in tool_input.command, each path the patch names
// judged as a Claude edit's path is, and a patch it cannot read refused. Any
// other tool is refused: the run's hooks send the guard these two alone, and
// under Codex what the guard does not refuse runs. Every refusal has a
// reason. They are the refusals the guard under Codex makes before its run's
// list (CodexRun.Guard).
func GuardCodex(in Input, ticket string) Decision {
	j := judge{ticket: ticket, codex: true}
	cmd, ok := in.ToolInput["command"].(string)
	switch {
	case in.ToolName == ToolBash && ok:
		return j.bash(cmd)
	case in.ToolName == ToolApplyPatch && ok:
		return guardPatch(cmd)
	case in.ToolName == ToolBash || in.ToolName == ToolApplyPatch:
		return Decision{Deny: true, Reason: "saasy's guard could not read this " + in.ToolName + " call: its tool_input holds no command, so it is refused; this is a fault in the run, not in the command"}
	}
	return Decision{Deny: true, Reason: "saasy's guard judges a shell command (" + ToolBash + ") and a file edit (" + ToolApplyPatch + ") alone, and refuses the tool " + printableName(in.ToolName) + ": under Codex what the guard does not judge would run unjudged"}
}

// CodexRun is what the guard under Codex knows of its run, from its command
// line, since Codex clears a hook's environment: the ticket, and the run's
// preset's allow rules, or why the preset's file could not be read
// (policy.ReadGuardPreset).
type CodexRun struct {
	Ticket    string
	Preset    policy.Preset
	PresetErr error
}

// Guard is the guard under Codex: GuardCodex's refusals first, each with its
// own reason; then every command a shell call runs, a substitution's too,
// held to the run's list, as a Claude Builder's permission list holds its
// commands (listed). Codex's rules cannot be an allowlist, and a list of
// refusals cannot keep up with a shell's spellings, so here the guard is one.
func (r CodexRun) Guard(in Input) Decision {
	if d := GuardCodex(in, r.Ticket); d.Deny || in.ToolName != ToolBash {
		return d
	}
	cmd, _ := in.ToolInput["command"].(string)
	cmds, err := readShell(cmd)
	if err != nil {
		return Decision{Deny: true, Reason: "the guard could not read this command: " + err.Error()}
	}
	for _, c := range cmds {
		if d := r.listed(c); d.Deny {
			return d
		}
	}
	return Decision{}
}

// closing are the shell's words that close what leading opens, alone a
// command that runs nothing.
var closing = map[string]bool{"fi": true, "done": true, "esac": true, "}": true}

// listed is the run's list's judgement of one command, by its words as
// written past the shell's own leading words, matched as a Claude Builder's
// permission list matches them: a variable set before a program is refused,
// since it changes what the program runs (GIT_CONFIG_*, DYLD_*) and a rule
// matches from the program; with no preset read, every program; a form of a
// command that runs another (policy.RunsAnother), whatever allows it; an
// entry the preset may lift that its rules do not allow, by the entry's own
// reason; and every program that is neither allowed by the preset's rules
// (policy.AllowedBy) nor on the run's own list (policy.OnCodexList).
func (r CodexRun) listed(c *command) Decision {
	if c.casePattern || c.arith {
		return Decision{}
	}
	places := wordPlaces(c)
	for len(places) > 0 && leading[c.words[places[0]]] {
		places = places[1:]
	}
	var words []string
	for _, i := range places {
		words = append(words, c.words[i])
	}
	program := 0
	for program < len(words) && envPrefix.MatchString(words[program]) {
		program++
	}
	deny := func(why string) Decision {
		return Decision{Deny: true, Reason: why + "; under Codex only the run's commands run: its preset's, the ones a Builder reads files with, and `saasy bridge`"}
	}
	switch {
	case program == len(words) || len(words) == 1 && closing[words[0]]:
		return Decision{}
	case program > 0:
		return deny("saasy's guard refuses a variable set before a command (" + printableName(strings.SplitN(words[0], "=", 2)[0]) + "=...), which changes what the program runs")
	case r.PresetErr != nil:
		return deny("saasy's guard could not read the run's preset (" + r.PresetErr.Error() + "), so it knows none of the run's commands; this is a fault in the run, not in the command")
	}
	if why := policy.RunsAnother(words); why != "" {
		return deny("saasy's guard refuses it: " + why)
	}
	allowed := policy.AllowedBy(r.Preset.Allow, words) != ""
	for _, f := range policy.NeverRun {
		if f.Liftable && !allowed && len(words) >= len(f.Words()) && slices.Equal(words[:len(f.Words())], f.Words()) {
			return Decision{Deny: true, Reason: f.Reason}
		}
	}
	if allowed || policy.OnCodexList(words) {
		return Decision{}
	}
	return deny("saasy's guard refuses " + printableName(words[0]) + ", which is none of them")
}

// printableName is a name of the model's as a reason says it: bounded, and
// in a code span nothing in it can end (cli.CodeSpan).
func printableName(name string) string {
	if len(name) > 64 {
		name = strings.ToValidUTF8(name[:64], "") + "..."
	}
	return cli.CodeSpan(name)
}

// guardPath refuses a write under a repository's git folder or any agent
// folder (policy.AgentFolders), anywhere in the path, for both harnesses,
// each name matched whatever its letter case: a disk that does not mind the
// case, macOS's by default, takes .Codex for .codex.
func guardPath(p string) Decision {
	rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(p, "\\", "/")), "/")
	for _, part := range strings.Split(rel, "/") {
		if strings.EqualFold(part, ".git") {
			return Decision{Deny: true, Reason: "never write under .git; commit through git commands"}
		}
		for _, dir := range policy.AgentFolders {
			if strings.EqualFold(part, dir) {
				return Decision{Deny: true, Reason: "never edit " + dir + "; no agent folder (" + strings.Join(policy.AgentFolders, ", ") + ") is a Builder's to change, whatever the letter case of its name: permissions and hooks are set at launch, file request_access if you need a change"}
			}
		}
	}
	return Decision{}
}

// guardPatch judges every path a patch of Codex's names: its added,
// updated, deleted, and moved-to files, each as guardPath judges an edit's.
func guardPatch(patch string) Decision {
	files, err := patchFiles(patch)
	if err != nil {
		return Decision{Deny: true, Reason: "saasy's guard could not read this patch: " + err.Error() + ". Write it as one patch, from *** Begin Patch to *** End Patch, each file named once on its header line"}
	}
	for _, f := range files {
		if d := guardPath(f.path); d.Deny {
			return Decision{Deny: true, Reason: f.kind + " " + printableName(f.path) + ": " + d.Reason}
		}
	}
	return Decision{}
}

// patchFile is one file a patch names, by the header line that names it.
type patchFile struct {
	kind string // the header: "*** Add File:" and the rest
	path string
}

// The header lines of a patch of Codex's that name a file, and those that
// name none.
const (
	patchAdd    = "*** Add File:"
	patchUpdate = "*** Update File:"
	patchDelete = "*** Delete File:"
	patchMove   = "*** Move to:"
	patchBegin  = "*** Begin Patch"
	patchEnd    = "*** End Patch"
	patchEOF    = "*** End of File"
)

// patchFiles reads the files a patch names. It reads more than Codex's own
// parser does, never less: a line that, trimmed, begins `*** ` is read as a
// header wherever it stands, and one that names no header the guard knows
// makes the patch unreadable, as do a patch that does not begin with
// *** Begin Patch and end with *** End Patch, a header with no path, and a
// patch that names no file.
func patchFiles(patch string) ([]patchFile, error) {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(strings.TrimSpace(patch), "\r\n", "\n"), "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	if len(lines) < 2 || lines[0] != patchBegin || lines[len(lines)-1] != patchEnd {
		return nil, errors.New("it does not begin with " + patchBegin + " and end with " + patchEnd)
	}
	var files []patchFile
	for _, line := range lines[1 : len(lines)-1] {
		if !strings.HasPrefix(line, "*** ") {
			continue
		}
		kind := ""
		for _, k := range []string{patchAdd, patchUpdate, patchDelete, patchMove} {
			if strings.HasPrefix(line, k) {
				kind = k
			}
		}
		switch {
		case kind != "":
			p := strings.TrimSpace(strings.TrimPrefix(line, kind))
			if p == "" {
				return nil, errors.New("a " + kind + " line names no file")
			}
			files = append(files, patchFile{kind: kind, path: p})
		case line == patchEOF:
		default:
			return nil, errors.New("a line begins *** and is no header a patch has: " + printableName(line))
		}
	}
	if len(files) == 0 {
		return nil, errors.New("it names no file")
	}
	return files, nil
}

func (j judge) bash(cmd string) Decision {
	// Under Codex what the guard does not refuse runs, so a call with no
	// command is no call to let through.
	if j.codex && strings.TrimSpace(cmd) == "" {
		return Decision{Deny: true, Reason: "saasy's guard refuses a shell call with no command; this is a fault in the call, so make it again with the command"}
	}
	// The command is read the way a shell splits it (readShell): a line
	// break inside a quoted commit message is text, one outside quotes
	// separates commands, and a command inside $(...) is judged too.
	cmds, err := readShell(cmd)
	if err != nil {
		return Decision{Deny: true, Reason: "the guard could not read this command: " + err.Error() + ". Write it more plainly: every quote closed, one command per call"}
	}
	// What a part does comes first: `git push; echo $?` is refused as a
	// push, the reason the Builder needs, not as a chain with a variable.
	chain := 0
	for _, c := range cmds {
		if d := j.command(c); d.Deny {
			return d
		}
		if !c.nested {
			chain++
		}
	}
	if chain > 1 && strings.Contains(cmd, "$") {
		return Decision{Deny: true, Reason: j.chained()}
	}
	return Decision{}
}

// commandWords are a command's words without its redirections, so that
// `>/dev/null git push` and `git >out push` are read as `git push`. A
// redirection that names no file itself (`>`, `2>>`) takes the next word as
// its file.
func commandWords(c *command) []string {
	var out []string
	for _, i := range wordPlaces(c) {
		out = append(out, c.words[i])
	}
	return out
}

// wordPlaces are where commandWords' words stand in c.words.
func wordPlaces(c *command) []int {
	var out []int
	for i := 0; i < len(c.words); i++ {
		if i >= len(c.redirect) || !c.redirect[i] {
			out = append(out, i)
			continue
		}
		// One that ends in its sign has its file still to come; `2>&1` and
		// `>out` are whole.
		if w := c.words[i]; (strings.HasSuffix(w, ">") || strings.HasSuffix(w, "<")) && i+1 < len(c.words) && !c.redirect[i+1] {
			i++
		}
	}
	return out
}

// program is the program a command runs, by its name, and the words after
// it: past the shell's own words and the variables set before it, its path
// taken off, and the = before it taken off too, by which zsh names a
// program's full path (=git). "" for a command that runs none, a case
// pattern's words and an arithmetic expansion's among them. plain is false
// for a program the shell makes from its word as the command runs
// (command.expands).
func program(c *command) (prog string, toks []string, plain bool) {
	places := wordPlaces(c)
	for len(places) > 0 && (leading[c.words[places[0]]] || envPrefix.MatchString(c.words[places[0]])) {
		places = places[1:]
	}
	if len(places) == 0 || c.casePattern || c.arith {
		return "", nil, true
	}
	for _, i := range places {
		toks = append(toks, c.words[i])
	}
	return path.Base(strings.TrimPrefix(toks[0], "=")), toks, !c.expands[places[0]]
}

func (j judge) command(c *command) Decision {
	prog, toks, plain := program(c)
	if prog == "" {
		return Decision{}
	}
	if reason, refused := programs[prog]; refused {
		return Decision{Deny: true, Reason: reason}
	}
	// With the shells out of Codex's rules, a script Codex cannot parse meets
	// no rule, so what the guard cannot name it refuses, under both harnesses:
	// it cannot run a substitution to learn what it gives, and a reading of
	// one word would be a partial rule.
	if !plain {
		return Decision{Deny: true, Reason: "saasy's guard refuses a command whose program is " + printableName(toks[0]) + ": the shell makes the program from a variable, a substitution, or a pattern only as the command runs, so what runs cannot be judged; name the program as a plain word, `git status` and never `$g status`"}
	}
	switch prog {
	case "git":
		return j.git(toks[1:], c.here)
	case ToolApplyPatch, "applypatch":
		// Codex's patch tool run from the shell: the shell tool's workdir,
		// which the hook is not given, sets the folder its paths are read
		// under, so the guard cannot judge them.
		if j.codex {
			return Decision{Deny: true, Reason: "saasy's guard refuses " + prog + " from the shell, whose folder for the patch's paths it is not told; make the edit with the " + ToolApplyPatch + " tool itself, as a call of its own"}
		}
	}
	return Decision{}
}

// git finds the subcommand past git's own options (-C dir, -c k=v,
// --git-dir=..., -p) so `git -C . push` is caught as a push. here is the
// text of the here-documents the command is given, where a commit message
// passed with -F - is.
func (j judge) git(args, here []string) Decision {
	i, place := 0, ""
	for i < len(args) {
		a := args[i]
		name, _, joined := strings.Cut(a, "=")
		value, placed := gitPlace[a]
		switch {
		case placed:
			place = a
			i++
			if value {
				i++
			}
			continue
		case joined && gitPlace[name]:
			place = name
			i++
			continue
		case strings.HasPrefix(a, "-"):
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return Decision{}
	}
	sub := args[i]
	rest := args[i+1:]
	if reason, bad := gitSubs[sub]; bad {
		return Decision{Deny: true, Reason: reason}
	}
	for _, r := range rest {
		if reason, bad := gitFlags[[2]string{sub, r}]; bad {
			return Decision{Deny: true, Reason: reason}
		}
	}
	if sub == "commit" && j.ticket != "" && !commitHasTrailer(rest, here, j.ticket) {
		return Decision{Deny: true, Reason: "commit messages end with the trailer `" + TrailerKey + " " + j.ticket + "`; pass it with -m or a trailing -m line"}
	}
	if place != "" {
		return Decision{Deny: true, Reason: j.placed(place, sub)}
	}
	return Decision{}
}

// commitHasTrailer looks for the trailer in the commit's arguments, where a
// -m message is whatever lines it spans, and in a here-document the message
// is read from. A commit without a message would open an editor, which a
// headless session cannot use, so that counts as missing too.
func commitHasTrailer(args, here []string, ticket string) bool {
	for _, a := range args {
		if a == "--amend" {
			return true
		}
	}
	text := strings.Join(args, " ") + "\n" + strings.Join(here, "\n")
	return strings.Contains(text, TrailerKey+" "+ticket)
}
