package policy

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Forbidden is one command a Builder never runs, with the reason it is
// refused, which the Builder reads. NeverRun is the one list of them: saasy's
// guard refuses from it under either harness (hook.Guard), and a Codex run's
// rules/saasy.rules is written from it (CodexRules), so the two cannot drift.
type Forbidden struct {
	// Command is the words the command begins with: a program's name, or git
	// and its subcommand or one of its options.
	Command []string
	// Flag, where set, refuses Command only beside it (git branch -D): the
	// guard finds it anywhere after Command, a rule right after it.
	Flag string
	// Reason is the refusal's text, whole.
	Reason string
	// Liftable is an entry a preset may lift by allowing it: a package
	// install of the repository's own toolchain, a fetcher where the preset
	// names hosts. The guard, which knows no preset, refuses the rest alone;
	// a liftable one is refused by the preset itself, Claude Code's
	// permission rules holding to its allow list and Codex's rules leaving
	// out what it allows.
	Liftable bool
	// Value is one of git's options before the subcommand that takes the
	// next word as its value (git -C <dir>): the guard steps over both to
	// find the subcommand.
	Value bool
	// GuardOnly, where set, keeps the entry out of a Codex run's rules file
	// and says why on its `# left out` line; the guard alone refuses it. The
	// shells Codex runs every command in are such: Codex checks a command it
	// cannot read as a plain script as the whole [<shell>, -c, <script>], so a
	// rule on the shell would forbid every command with a redirection, a
	// here-document, or a variable.
	GuardOnly string
}

// Words are the words the entry's rule matches the start of.
func (f Forbidden) Words() []string {
	if f.Flag == "" {
		return f.Command
	}
	return append(slices.Clone(f.Command), f.Flag)
}

// GitPlace reports whether the entry is one of git's options that say where
// it works or with what config, refused before any subcommand.
func (f Forbidden) GitPlace() bool {
	return len(f.Command) == 2 && f.Command[0] == "git" && strings.HasPrefix(f.Command[1], "-")
}

// GhReason is why gh is refused in a session. The daemon runs no gh either: it
// opens a pull request through saasy's own client.
const GhReason = "pull requests are the daemon's: it opens them after the gate through saasy's own client, and a session has no GitHub access"

// NeverRun is the list. Its words and reasons are printable ASCII, which a
// rules file takes as it is (rulesString).
var NeverRun = neverRun()

// CodexShells are the shells Codex 0.177.4 runs a command in: the guard
// refuses each as a wrapper, and the rules file names none
// (Forbidden.GuardOnly).
var CodexShells = []string{"sh", "bash", "zsh"}

func neverRun() []Forbidden {
	var out []Forbidden
	// git's commands that reach the remote, change its configuration, or
	// rewrite what the daemon owns.
	for _, g := range [][2]string{
		{"push", "never push; commit and stop, the daemon pushes and opens the PR"},
		{"pull", "never pull; your branch already starts from the latest main, and the daemon updates it after review"},
		{"fetch", "there is nothing to fetch; the session has no network and the clone already holds main as origin/main, the daemon fetches"},
		{"clone", "the run's clone is the daemon's to make, and a Builder works in that one alone"},
		{"ls-remote", "the session has no network; what origin held at the run's start is in the clone as origin/<branch>"},
		{"merge", "never merge; the daemon merges after review"},
		{"rebase", "never rebase; the daemon updates the branch after review"},
		{"reset", "never reset; if you need to undo, make a new commit"},
		{"tag", "tags are the Chief's"},
		{"remote", "the remote is fixed by the daemon"},
		{"clean", "never delete untracked files wholesale; remove what you created by name"},
	} {
		out = append(out, Forbidden{Command: []string{"git", g[0]}, Reason: "git " + g[0] + ": " + g[1]})
	}
	out = append(out, Forbidden{Command: []string{"git", "config"}, Reason: "git config is pinned at launch; file request_access if a setting is missing"})
	for _, flag := range []string{"-D", "-d", "--delete", "-m", "-M", "--move"} {
		out = append(out, Forbidden{Command: []string{"git", "branch"}, Flag: flag, Reason: "git branch " + flag + ": never delete or rename branches; the daemon owns them"})
	}
	for _, sub := range []string{"checkout", "switch"} {
		for _, flag := range []string{"-b", "-B", "-c", "-C", "--orphan"} {
			out = append(out, Forbidden{Command: []string{"git", sub}, Flag: flag, Reason: "git " + sub + " " + flag + ": stay on the branch you were given; the daemon creates branches"})
		}
	}
	// git's options before the subcommand: where it works, with what config,
	// and its pager. A Builder's git runs plainly.
	for _, opt := range []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--attr-source"} {
		out = append(out, Forbidden{Command: []string{"git", opt}, Value: true, Reason: "git " + opt + " before the subcommand is refused: you are already in the clone and git's config is pinned at launch, so run the subcommand plainly"})
	}
	for _, opt := range []string{"--no-pager", "-P", "--paginate", "-p"} {
		out = append(out, Forbidden{Command: []string{"git", opt}, Reason: "git " + opt + " before the subcommand is refused: a session's git pages nothing, so run the subcommand plainly"})
	}
	out = append(out, Forbidden{Command: []string{"gh"}, Reason: GhReason})
	for _, who := range []string{"sudo", "su"} {
		out = append(out, Forbidden{Command: []string{who}, Reason: who + ": a Builder's commands run as the user its run was started as, never as another"})
	}
	// The wrappers run whatever follows them, which the rules cannot see.
	for _, w := range []string{
		"xargs", "env", "timeout", "nohup", "nice", "watch",
		"sh", "bash", "zsh", "fish", "ksh", "dash", "csh", "tcsh", "eval", "exec", "command",
		"python", "python3", "node", "perl", "ruby",
	} {
		f := Forbidden{Command: []string{w}, Reason: "wrapper commands (" + w + ") are refused because the rules cannot see what they run; run the inner command directly"}
		if slices.Contains(CodexShells, w) {
			f.GuardOnly = "Codex runs every command in it, and checks one it cannot read as a plain script as the whole [" + w + ", -c, <script>], so saasy's guard alone refuses it"
		}
		out = append(out, f)
	}
	// PowerShell, which the model may name as the shell of any command and
	// Codex finds at /usr/local/bin/pwsh whatever its PATH says; a shell found
	// off /bin and /usr/bin is checked as the bare program, the commands in its
	// script meeting no rule. No preset lifts it.
	for _, ps := range []string{"pwsh", "powershell"} {
		out = append(out, Forbidden{Command: []string{ps}, Reason: ps + ": a Builder's commands run in the system's shell, never PowerShell, whose scripts no rule of the run's reads"})
	}
	for _, fetcher := range []string{"curl", "wget"} {
		out = append(out, Forbidden{Command: []string{fetcher}, Liftable: true, Reason: fetcher + ": a Builder's commands reach no network but the hosts its preset names; what the work needs is fetched before the session, or asked for in a ticket comment"})
	}
	// Package installs outside the repository's own toolchain: the preset of
	// a toolchain allows its own (go's allows go:*), and so lifts them.
	for _, install := range [][]string{
		{"go", "install"}, {"go", "get"},
		{"npm", "install"}, {"npm", "i"}, {"npm", "ci"}, {"npm", "add"}, {"npx"},
		{"yarn", "add"}, {"yarn", "install"}, {"pnpm", "add"}, {"pnpm", "install"}, {"pnpm", "dlx"},
		{"bun", "add"}, {"bun", "install"}, {"bunx"},
		{"pip", "install"}, {"pip3", "install"}, {"pipx", "install"},
		{"uv", "add"}, {"uv", "pip", "install"}, {"uv", "tool", "install"}, {"uvx"},
		{"poetry", "add"}, {"poetry", "install"},
		{"cargo", "install"}, {"cargo", "add"},
		{"gem", "install"}, {"bundle", "install"}, {"bundle", "add"},
		{"brew", "install"}, {"port", "install"},
		{"apt", "install"}, {"apt-get", "install"}, {"dnf", "install"}, {"yum", "install"}, {"apk", "add"},
	} {
		out = append(out, Forbidden{Command: install, Liftable: true, Reason: strings.Join(install, " ") + ": a package install outside the repository's own toolchain; dependencies are fetched before the session from the repository's manifest, so edit the manifest and ask for the fetch in a ticket comment"})
	}
	return out
}

// Lifts names the allow rule of preset that lifts f, or "" for none: only
// a liftable entry is lifted, by a rule whose command words and the entry's
// begin alike, one the other's start (Bash(go:*) lifts go install; Bash(npm
// install --offline) lifts npm install, whose rule would forbid it).
func (p Preset) Lifts(f Forbidden) string {
	if !f.Liftable {
		return ""
	}
	words := f.Words()
	for _, rule := range p.Allow {
		allowed := allowWords(rule)
		if len(allowed) == 0 {
			continue
		}
		n := min(len(allowed), len(words))
		if slices.Equal(allowed[:n], words[:n]) {
			return rule
		}
	}
	return ""
}

// allowWords are the literal words an allow rule's command begins with, up
// to its first pattern: Bash(go:*) is go; Bash(git commit *) is git commit.
// A rule not of the shape checkAllowRule takes has none.
func allowWords(rule string) []string {
	if checkAllowRule(rule) != nil {
		return nil
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(rule, "Bash("), ")")
	inner = strings.TrimSuffix(inner, ":*")
	var words []string
	for _, w := range strings.Fields(inner) {
		if strings.ContainsAny(w, "*?[") {
			break
		}
		words = append(words, w)
	}
	return words
}

// AllowedBy names the rule of allow that allows the command whose words
// are words, matched as a Claude Builder's permission list matches a Bash
// rule (bashPattern) against the words joined by one space; "" for none. A
// rule not of the shape checkAllowRule takes allows nothing.
func AllowedBy(allow []string, words []string) string {
	text := strings.Join(words, " ")
	for _, rule := range allow {
		if spec, ok := bashSpec(rule); ok && checkAllowRule(rule) == nil && bashPattern(spec, false).MatchString(text) {
			return rule
		}
	}
	return ""
}

// CodexReads are the programs a Codex Builder reads files and looks around
// with, which a Claude Builder does with its own tools: on the run's list
// under Codex beside the preset's allow rules, whatever the preset says. Each
// runs nothing else in its forms the guard takes (RunsAnother). cd and the
// shell's test and echo are among them, and `saasy bridge`, the bridge as a
// command.
var CodexReads = []string{
	"cat", "head", "tail", "wc", "ls", "pwd", "cd", "grep", "rg", "find", "sed", "sort", "uniq", "cut", "tr",
	"diff", "cmp", "stat", "file", "basename", "dirname", "realpath", "readlink", "nl", "od",
	"echo", "printf", "true", "false", "test", "[",
}

// OnCodexList reports whether a command, by its words as written, is on a
// Codex run's list apart from the preset's rules: a program of CodexReads,
// or `saasy bridge`.
func OnCodexList(words []string) bool {
	if len(words) == 0 {
		return false
	}
	return slices.Contains(CodexReads, words[0]) || len(words) > 1 && words[0] == "saasy" && words[1] == "bridge"
}

// sedScript is a sed script that runs nothing: commands, each with up to
// two addresses (a line, $, or a /pattern/) and a !, that print, delete,
// read the next line, or move it about, or s and y with / as the delimiter,
// s's flags g, p, i, I, and a number alone (no e, which runs the pattern
// space, nor w), split by ; or a line break.
var sedScript = func() *regexp.Regexp {
	re := `(?:\\.|[^/\\\n])*`
	addr := `(?:[0-9]+|\$|/` + re + `/)`
	cmd := `(?:` + addr + `(?:,` + addr + `)?)?\s*!?\s*(?:[pPdDlqQnNgGhHx=]|s/` + re + `/` + re + `/[gpiI0-9]*|y/` + re + `/` + re + `/)`
	return regexp.MustCompile(`^\s*` + cmd + `(?:\s*[;\n]\s*` + cmd + `)*\s*;?\s*$`)
}()

// RunsAnother says how a command of CodexReads, by its words, runs another
// program, or "" for a form that runs none: find's -exec, -execdir, -ok, and
// -okdir; rg's --pre, its search in compressed files, and its --hostname-bin;
// sort's --compress-program; and sed but in its plain forms (sedScript), its
// scripts named by -e or as its first word that is no option, and with a bare
// -i the word after the first too, which macOS's sed takes for the script.
func RunsAnother(words []string) string {
	if len(words) == 0 {
		return ""
	}
	args := words[1:]
	switch words[0] {
	case "find":
		for _, a := range args {
			if slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, a) {
				return "find " + a + " runs another program"
			}
		}
	case "rg":
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "--pre" || strings.HasPrefix(a, "--pre=") || a == "--search-zip" || strings.HasPrefix(a, "--hostname-bin") || !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.Contains(a, "z") {
				return "rg " + a + " runs another program"
			}
		}
	case "sort":
		for _, a := range args {
			if strings.HasPrefix(a, "--compress-program") {
				return "sort --compress-program runs another program"
			}
		}
	case "sed":
		return sedRunsAnother(args)
	}
	return ""
}

// sedRunsAnother is RunsAnother for sed's arguments.
func sedRunsAnother(args []string) string {
	const why = "sed is taken in its plain forms alone, printing, deleting, and s or y with / and no e or w, since its e runs another program; read lines with `sed -n '10,20p' <file>`"
	var scripts, rest []string
	bareI := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-e" || a == "--expression":
			if i+1 >= len(args) {
				return why
			}
			scripts = append(scripts, args[i+1])
			i++
		case strings.HasPrefix(a, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(a, "--expression="))
		case a == "-f" || strings.HasPrefix(a, "--file") || strings.HasPrefix(a, "-") && strings.ContainsAny(strings.TrimLeft(a, "-"), "ef") && !strings.HasPrefix(a, "--"):
			return why
		case a == "-i":
			bareI = true
		case strings.HasPrefix(a, "-") && a != "-":
		default:
			rest = append(rest, a)
		}
	}
	if len(scripts) == 0 {
		switch {
		case len(rest) == 0:
			return why
		case bareI && rest[0] == "" && len(rest) > 1:
			scripts = rest[1:2]
		case bareI && len(rest) > 1:
			scripts = rest[:2]
		default:
			scripts = rest[:1]
		}
	}
	for _, s := range scripts {
		if !sedScript.MatchString(s) {
			return why
		}
	}
	return ""
}

// narrower reports whether rule allows less than every command f's rule
// would forbid: it names more words than f (Bash(npx tsc) for npx), or
// nothing may follow its words (Bash(npm install) for npm install). Left
// out whole all the same, such an entry is open to Codex's rules wider than
// the preset allows it, which the rules file says.
func narrower(rule string, f Forbidden) bool {
	words := allowWords(rule)
	if len(words) > len(f.Words()) {
		return true
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(rule, "Bash("), ")")
	rest := strings.TrimPrefix(inner, strings.Join(words, " "))
	return rest != ":*" && rest != " *"
}

// RulesFile is the name of the rules file a Codex run's folder holds, under
// its rules/ folder.
const RulesFile = "saasy.rules"

// CodexRules is the text of a Codex run's rules/saasy.rules: a prefix_rule for
// every entry of NeverRun, forbidden, with its reason as the justification
// Codex hands the model; an entry the run's preset lifts is left out, and a
// comment says so and by which rule, and whether that rule is narrower than
// the entry; an entry the guard alone refuses (Forbidden.GuardOnly) is left
// out, and a comment says why. Codex cannot express an allowlist, so the list
// is what it forbids. One rules file that does not parse drops every rule, so
// the text is held to a golden file and to the plain strings rulesString
// writes.
func CodexRules(preset Preset) (string, error) {
	var b strings.Builder
	b.WriteString("# saasy's command rules for a Builder's Codex run, written by saasy\n")
	b.WriteString("# from its one list of what a Builder never runs and the run's preset (" + commentSafe(preset.Name) + ").\n")
	b.WriteString("# Never edited by hand. A rule matches the words a command begins with, so\n")
	b.WriteString("# saasy's guard, which reads the model's own text, alone refuses what no prefix\n")
	b.WriteString("# matches: git's option joined to its value before the subcommand\n")
	b.WriteString("# (--git-dir=..., --work-tree=...), and a program named as zsh's =<program>.\n\n")
	for _, f := range NeverRun {
		if f.GuardOnly != "" {
			fmt.Fprintf(&b, "# left out: %s; %s\n", strings.Join(f.Words(), " "), f.GuardOnly)
			continue
		}
		pattern := make([]string, 0, len(f.Words()))
		for _, w := range f.Words() {
			q, err := rulesString(w)
			if err != nil {
				return "", err
			}
			pattern = append(pattern, q)
		}
		if rule := preset.Lifts(f); rule != "" {
			fmt.Fprintf(&b, "# left out: %s, which the preset allows (%s)", strings.Join(f.Words(), " "), commentSafe(rule))
			if narrower(rule, f) {
				b.WriteString("; that rule is narrower than this entry, which is left out whole")
			}
			b.WriteString("\n")
			continue
		}
		reason, err := rulesString(f.Reason)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "prefix_rule(pattern = [%s], decision = \"forbidden\", justification = %s)\n", strings.Join(pattern, ", "), reason)
	}
	return b.String(), nil
}

// commentSafe is s with every character a comment line cannot hold as it is
// written out as a question mark.
func commentSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return '?'
		}
		return r
	}, s)
}

// rulesString writes s as a string of the rules language, Starlark's
// double-quoted form. Only printable ASCII is taken, a double quote and a
// backslash escaped; anything else is refused, so that no word or reason
// the list holds can make a file Codex does not parse.
func rulesString(s string) (string, error) {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return "", fmt.Errorf("policy: the command rules' text %q holds a character a rules file is not written with: printable ASCII only", s)
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`, nil
}
