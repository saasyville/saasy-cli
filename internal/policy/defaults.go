package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/templates"
)

// saasy's built-in defaults for the Architect's session: what is worth denying
// beyond the floor, held here by group beside it. A rule is in the floor or in
// a group, never both. A charter carries every group but those its
// charter.toml's [architect] drop_defaults names, with its own deny_commands
// beside them, and a settings template renders them through .Defaults alone,
// never as text copied into the charter, so a later saasy's defaults reach
// every charter that carries them. The check requires none of them, since a
// charter may drop any; DefaultsLeftOut says which a template leaves out. The
// groups name no harness's rule or tool: a command by its words, a pattern of
// one, a path from the home folder; ArchitectDefaults writes them in the
// vendor's form.

// DefaultGroup is one group of the built-in defaults, by its name.
type DefaultGroup struct {
	Name string
	// Commands are denied by their words; Patterns are commands denied as
	// written, a * spanning anything; Paths, each from the home folder, are
	// closed to reading and editing; Asked are commands put to a prompt in
	// every mode but dontAsk, which refuses an ask.
	Commands, Patterns, Paths, Asked []string
}

// architectDefaults are the groups, each with its members: the keychain
// readers are the floor's (architectCommands), and the debuggers are
// processes.
var architectDefaults = []DefaultGroup{
	{Name: "deletion", Commands: []string{"rm", "srm", "shred", "wipe", "secure-delete", "sfill", "trash"}, Patterns: []string{"find * -delete*", "find -delete*"}},
	{Name: "interpreters", Commands: []string{
		"python", "python2", "python3", "ipython", "bpython", "node", "nodejs", "deno", "bun", "bunx", "npx", "ts-node",
		"perl", "perl6", "raku", "ruby", "irb", "pry", "php", "lua", "tclsh", "wish", "Rscript", "julia",
	}},
	{Name: "network", Commands: []string{
		"curl", "wget", "nc", "ncat", "netcat", "socat", "telnet", "ftp", "lftp", "ssh", "scp", "sftp", "ssh-copy-id", "rsync",
		"aria2c", "axel", "http", "httpie", "xh", "websocat", "grpcurl", "ngrok", "cloudflared", "localtunnel", "lt", "tmate",
		"mail", "mailx", "sendmail", "mutt",
	}},
	{Name: "cloud", Commands: []string{
		"aws", "gcloud", "az", "doctl", "flyctl", "heroku", "vercel", "netlify", "railway", "wrangler", "linode-cli", "vultr-cli",
		"s3cmd", "rclone", "terraform", "terragrunt", "pulumi", "kubectl", "helm",
	}},
	{Name: "privilege", Commands: []string{
		"sudo", "su", "doas", "pkexec", "chown", "chgrp", "chmod", "dscl", "dseditgroup", "dsenableroot", "visudo", "passwd",
		"chpasswd", "sysadminctl",
	}},
	{Name: "credential-tools", Commands: []string{
		"op", "pass", "gpg", "gpg2", "ssh-add", "ssh-agent", "ssh-keygen", "vault", "infisical", "bw", "lpass",
		"gopass", "keybase", "sops", "age",
	}},
	{Name: "disk", Commands: []string{"dd", "diskutil", "hdiutil", "mount", "umount", "mkfs", "fdisk", "parted", "asr"}},
	// The tools whose work runs outside the session's sandbox.
	{Name: "outside-sandbox", Commands: []string{
		"crontab", "at", "batch", "launchctl", "tmux", "screen", "open", "osascript", "docker", "podman", "nerdctl", "colima",
		"lima", "limactl", "vagrant", "virsh",
	}},
	{Name: "leaks", Commands: []string{"printenv", "pbcopy", "pbpaste", "screencapture"}},
	{Name: "processes", Commands: []string{"kill", "pkill", "killall", "lldb", "gdb", "strace", "dtruss"}},
	// The vendor's own settings files beyond the floor's files there.
	{Name: "harness-files", Paths: []string{".claude/*.json"}},
	// The global installers, which prompt in every mode but dontAsk, which
	// refuses an ask.
	{Name: "installers", Asked: []string{"brew", "pip", "pip3", "pipx", "gem"}},
}

// DefaultGroups returns the groups of the built-in defaults, in their order,
// each a copy.
func DefaultGroups() []DefaultGroup {
	out := make([]DefaultGroup, 0, len(architectDefaults))
	for _, g := range architectDefaults {
		out = append(out, DefaultGroup{
			Name: g.Name, Commands: slices.Clone(g.Commands), Patterns: slices.Clone(g.Patterns),
			Paths: slices.Clone(g.Paths), Asked: slices.Clone(g.Asked),
		})
	}
	return out
}

// DefaultGroupNames are the groups' names, in their order.
func DefaultGroupNames() []string {
	names := make([]string, 0, len(architectDefaults))
	for _, g := range architectDefaults {
		names = append(names, g.Name)
	}
	return names
}

// plainCommand is a plain command name: a letter or a digit, then letters,
// digits, and ._+-. A word of a deny command is one, and so is the program
// word of a charter's allow or ask Bash rule (spelledPast).
var plainCommand = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// CheckArchitectDefaults holds charter.toml's [architect] drop_defaults and
// deny_commands to what they may say: every name dropped one of the groups,
// and every command one or more words, each a plain command name. Each
// refusal writes out what it quotes (%q).
func CheckArchitectDefaults(drop, commands []string) error {
	names := DefaultGroupNames()
	for _, name := range drop {
		if !slices.Contains(names, name) {
			return fmt.Errorf("[architect] drop_defaults names %q, which is no group of saasy's defaults; the groups are %s", name, strings.Join(names, ", "))
		}
	}
	for _, command := range commands {
		words := strings.Fields(command)
		if len(words) == 0 {
			return fmt.Errorf("[architect] deny_commands holds %q, which names no command; each entry is a command by its words (mvn, git lfs)", command)
		}
		for _, word := range words {
			if !plainCommand.MatchString(word) {
				return fmt.Errorf("[architect] deny_commands holds %q, whose word %q is not a plain command name (a letter or a digit, then letters, digits, and ._+-)", command, word)
			}
		}
	}
	return nil
}

// ArchitectDefaults is the built-in defaults a charter carries, for a
// settings template's .Defaults: every group but those drop names, then the
// charter's own deny commands, each rule once, in the vendor's form. A
// command is Bash(<words> *), which matches the words whole with any
// arguments and nothing longer, never Bash(<words>:*), which the vendor
// reads as a rule on the Bash tool's field of that name where there is one
// (commandRule); a pattern is Bash(<pattern>); a path is a Read(~/...) rule
// and an Edit(~/...) rule in Deny and the ~/ path in DenyRead; an asked
// command is Bash(<words> *) in Ask. drop and commands are held to
// CheckArchitectDefaults first.
func ArchitectDefaults(drop, commands []string) (templates.Defaults, error) {
	if err := CheckArchitectDefaults(drop, commands); err != nil {
		return templates.Defaults{}, err
	}
	d := templates.Defaults{Deny: []string{}, DenyRead: []string{}, Ask: []string{}}
	add := func(list *[]string, rules ...string) {
		for _, rule := range rules {
			if !slices.Contains(*list, rule) {
				*list = append(*list, rule)
			}
		}
	}
	for _, g := range architectDefaults {
		if slices.Contains(drop, g.Name) {
			continue
		}
		deny, denyRead, ask := g.rules()
		add(&d.Deny, deny...)
		add(&d.DenyRead, denyRead...)
		add(&d.Ask, ask...)
	}
	for _, command := range commands {
		add(&d.Deny, commandRule(strings.Join(strings.Fields(command), " ")))
	}
	return d, nil
}

// rules is a group's members in the vendor's form, by the list each goes in.
func (g DefaultGroup) rules() (deny, denyRead, ask []string) {
	for _, words := range g.Commands {
		deny = append(deny, commandRule(words))
	}
	for _, pattern := range g.Patterns {
		deny = append(deny, "Bash("+pattern+")")
	}
	for _, path := range g.Paths {
		deny = append(deny, "Read(~/"+path+")", "Edit(~/"+path+")")
		denyRead = append(denyRead, "~/"+path)
	}
	for _, words := range g.Asked {
		ask = append(ask, commandRule(words))
	}
	return deny, denyRead, ask
}

// DefaultsLeftOut names, of the groups a charter keeps (every one but those
// drop names), each that the rendered settings do not carry whole: one or
// more of its rules or paths missing from the list .Defaults puts it in.
// raw is a file CheckArchitectSettings has passed. It is a note for `saasy
// charter status`, never a refusal: a charter's own template may leave a
// default out, as charter.toml may drop it.
func DefaultsLeftOut(raw []byte, drop []string) ([]string, error) {
	var top object
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("the rendered settings are not a JSON object the vendor would read")
	}
	permissions, err := top.object("permissions")
	if err != nil {
		return nil, err
	}
	sandbox, err := top.object("sandbox")
	if err != nil {
		return nil, err
	}
	filesystem, err := sandbox.object("filesystem")
	if err != nil {
		return nil, err
	}
	var lists [3][]string
	for i, read := range []func() ([]string, error){
		func() ([]string, error) { return permissions.strings("permissions", "deny") },
		func() ([]string, error) { return filesystem.strings("sandbox.filesystem", "denyRead") },
		func() ([]string, error) { return permissions.strings("permissions", "ask") },
	} {
		if lists[i], err = read(); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, g := range architectDefaults {
		if slices.Contains(drop, g.Name) {
			continue
		}
		deny, denyRead, ask := g.rules()
		for i, want := range [][]string{deny, denyRead, ask} {
			if slices.ContainsFunc(want, func(rule string) bool { return !slices.Contains(lists[i], rule) }) {
				out = append(out, g.Name)
				break
			}
		}
	}
	return out, nil
}
