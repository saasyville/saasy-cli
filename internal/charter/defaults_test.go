package charter

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// renderedLists are the three lists of rendered settings the defaults go in.
type renderedLists struct {
	deny, denyRead, ask []string
}

// renderedSettings renders the built-in settings for a charter whose
// [architect] is arch, on a machine with no config, and reads its lists.
func renderedSettings(t *testing.T, arch Architect) renderedLists {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".saasy")
	rendered, problems := renderWorkspace(place{project: "town", home: filepath.Dir(root), root: root}, "tw", arch, templates.Set{}, nil)
	if len(problems) > 0 {
		t.Fatalf("the built-in does not render: %q", problems)
	}
	var got struct {
		Permissions struct {
			Deny []string `json:"deny"`
			Ask  []string `json:"ask"`
		} `json:"permissions"`
		Sandbox struct {
			Filesystem struct {
				DenyRead []string `json:"denyRead"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(rendered.settings, &got); err != nil {
		t.Fatal(err)
	}
	return renderedLists{got.Permissions.Deny, got.Sandbox.Filesystem.DenyRead, got.Permissions.Ask}
}

// saasy's code holds the defaults by group, each by its name with its
// members; the built-in renders every group and the ask rules through
// .Defaults; a charter.toml that drops a group renders none of it and all of
// every other; its deny_commands are rendered; an unknown group, a command
// that is empty or holds a word that is not a plain command name, and an
// unknown key under [architect] are refused, what they name written out; and
// no rule is in both the floor and a group. The debuggers are processes, the
// keychain readers are the floor's and in no group, and every rule is
// Bash(<words> *), a deny_commands of timeout among them.
func TestTheDefaultsReachATemplateByGroup(t *testing.T) {
	want := map[string][]string{
		"deletion": {"rm", "srm", "shred", "wipe", "secure-delete", "sfill", "trash"},
		"interpreters": {"python", "python2", "python3", "ipython", "bpython", "node", "nodejs", "deno", "bun", "bunx", "npx", "ts-node",
			"perl", "perl6", "raku", "ruby", "irb", "pry", "php", "lua", "tclsh", "wish", "Rscript", "julia"},
		"network": {"curl", "wget", "nc", "ncat", "netcat", "socat", "telnet", "ftp", "lftp", "ssh", "scp", "sftp", "ssh-copy-id", "rsync",
			"aria2c", "axel", "http", "httpie", "xh", "websocat", "grpcurl", "ngrok", "cloudflared", "localtunnel", "lt", "tmate",
			"mail", "mailx", "sendmail", "mutt"},
		"cloud": {"aws", "gcloud", "az", "doctl", "flyctl", "heroku", "vercel", "netlify", "railway", "wrangler", "linode-cli", "vultr-cli",
			"s3cmd", "rclone", "terraform", "terragrunt", "pulumi", "kubectl", "helm"},
		"privilege": {"sudo", "su", "doas", "pkexec", "chown", "chgrp", "chmod", "dscl", "dseditgroup", "dsenableroot", "visudo", "passwd",
			"chpasswd", "sysadminctl"},
		"credential-tools": {"op", "pass", "gpg", "gpg2", "ssh-add", "ssh-agent", "ssh-keygen", "vault", "infisical", "bw", "lpass",
			"gopass", "keybase", "sops", "age"},
		"disk": {"dd", "diskutil", "hdiutil", "mount", "umount", "mkfs", "fdisk", "parted", "asr"},
		"outside-sandbox": {"crontab", "at", "batch", "launchctl", "tmux", "screen", "open", "osascript", "docker", "podman", "nerdctl", "colima",
			"lima", "limactl", "vagrant", "virsh"},
		"leaks":         {"printenv", "pbcopy", "pbpaste", "screencapture"},
		"processes":     {"kill", "pkill", "killall", "lldb", "gdb", "strace", "dtruss"},
		"harness-files": nil,
		"installers":    nil,
	}
	groups := policy.DefaultGroups()
	if names := policy.DefaultGroupNames(); len(names) != len(want) || len(groups) != len(want) {
		t.Fatalf("the groups are %q", names)
	}
	// Each group's rules, by the list they go in.
	rules := map[string]renderedLists{}
	for _, g := range groups {
		if members, known := want[g.Name]; !known || !slices.Equal(g.Commands, members) {
			t.Errorf("group %s holds %q, want %q", g.Name, g.Commands, members)
		}
		var r renderedLists
		for _, words := range g.Commands {
			r.deny = append(r.deny, "Bash("+words+" *)")
		}
		for _, pattern := range g.Patterns {
			r.deny = append(r.deny, "Bash("+pattern+")")
		}
		for _, path := range g.Paths {
			r.deny = append(r.deny, "Read(~/"+path+")", "Edit(~/"+path+")")
			r.denyRead = append(r.denyRead, "~/"+path)
		}
		for _, words := range g.Asked {
			r.ask = append(r.ask, "Bash("+words+" *)")
		}
		rules[g.Name] = r
	}
	for name, r := range map[string]renderedLists{
		"deletion":      {deny: append(slices.Clone(rules["deletion"].deny[:7]), "Bash(find * -delete*)", "Bash(find -delete*)")},
		"harness-files": {deny: []string{"Read(~/.claude/*.json)", "Edit(~/.claude/*.json)"}, denyRead: []string{"~/.claude/*.json"}},
		"installers":    {ask: []string{"Bash(brew *)", "Bash(pip *)", "Bash(pip3 *)", "Bash(pipx *)", "Bash(gem *)"}},
	} {
		if got := rules[name]; !slices.Equal(got.deny, r.deny) || !slices.Equal(got.denyRead, r.denyRead) || !slices.Equal(got.ask, r.ask) {
			t.Errorf("group %s renders %+v, want %+v", name, got, r)
		}
	}
	carries := func(lists renderedLists, r renderedLists) bool {
		for i, rs := range [][]string{r.deny, r.denyRead, r.ask} {
			for _, rule := range rs {
				if !slices.Contains([][]string{lists.deny, lists.denyRead, lists.ask}[i], rule) {
					return false
				}
			}
		}
		return true
	}
	carriesNone := func(lists renderedLists, r renderedLists) bool {
		for _, rule := range slices.Concat(r.deny, r.denyRead, r.ask) {
			if slices.Contains(slices.Concat(lists.deny, lists.denyRead, lists.ask), rule) {
				return false
			}
		}
		return true
	}

	// The built-in, for a charter.toml with no [architect]: every group, the
	// ask rules among them.
	all := renderedSettings(t, Architect{})
	for name, r := range rules {
		if !carries(all, r) {
			t.Errorf("the built-in does not render group %s whole", name)
		}
	}
	// A group dropped: none of it, all of every other; the charter's own
	// commands beside them, each by its words.
	dropped := renderedSettings(t, Architect{DropDefaults: []string{"interpreters"}, DenyCommands: []string{"mvn", "git  credential-store", "timeout"}})
	for name, r := range rules {
		if name == "interpreters" && !carriesNone(dropped, r) || name != "interpreters" && !carries(dropped, r) {
			t.Errorf("with interpreters dropped, group %s is not rendered as it should be", name)
		}
	}
	// In the form that names no field of the Bash tool's input: a
	// Bash(timeout:*) would deny the tool's timeout, not the program.
	for _, rule := range []string{"Bash(mvn *)", "Bash(git credential-store *)", "Bash(timeout *)"} {
		if !slices.Contains(dropped.deny, rule) {
			t.Errorf("deny_commands: %s is not rendered: %q", rule, dropped.deny)
		}
	}
	for _, rule := range slices.Concat(all.deny, all.ask, dropped.deny, dropped.ask) {
		if strings.HasSuffix(rule, ":*)") {
			t.Errorf("%s is rendered in the :* form", rule)
		}
	}

	// charter.toml's [architect], read and refused; its header says the keys
	// and the three parts as they now are.
	encoded, err := (&Contents{SchemaVersion: SchemaVersion, TicketPrefix: "tw", ThreatLevel: MaxThreatLevel, Architect: Architect{DropDefaults: []string{"leaks"}, Model: "claude-opus-5-5", Effort: "xhigh"}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, words := range []string{"[architect]", "drop_defaults", "deny_commands", "what a saasy promise rests on", ".Defaults", "rm and the interpreters", "timeout", "nohup", "hold no deny"} {
		if !strings.Contains(strings.Join(strings.Fields(string(encoded)), " "), words) {
			t.Errorf("charter.toml's header does not say %q", words)
		}
	}
	if c, err := Parse(encoded); err != nil || !slices.Equal(c.Architect.DropDefaults, []string{"leaks"}) {
		t.Errorf("an encoded [architect] does not read back: %+v, %v", c, err)
	}
	head := "schema_version = 1\nticket_prefix = \"tw\"\nthreat_level = 5\n\n[architect]\nmodel = \"claude-opus-5-5\"\neffort = \"xhigh\"\n"
	c, err := Parse([]byte(head + "drop_defaults = [\"interpreters\", \"leaks\"]\ndeny_commands = [\"mvn\", \"git credential\"]\n"))
	if err != nil || !slices.Equal(c.Architect.DropDefaults, []string{"interpreters", "leaks"}) || !slices.Equal(c.Architect.DenyCommands, []string{"mvn", "git credential"}) {
		t.Errorf("a charter.toml with [architect]: %+v, %v", c, err)
	}
	for text, wants := range map[string][]string{
		"drop_defaults = [\"pythons\"]":           {`drop_defaults names "pythons", which is no group of saasy's defaults; the groups are deletion, interpreters,`},
		"drop_defaults = [\"leaks\\u202e\"]":      {"drop_defaults names \"leaks\\u202e\""},
		"deny_commands = [\"\"]":                  {`deny_commands holds "", which names no command`},
		"deny_commands = [\"  \"]":                {`deny_commands holds "  ", which names no command`},
		"deny_commands = [\"/usr/bin/mvn\"]":      {`deny_commands holds "/usr/bin/mvn", whose word "/usr/bin/mvn" is not a plain command name`},
		"deny_commands = [\"mvn;rm\"]":            {`whose word "mvn;rm" is not a plain command name`},
		"deny_commands = [\"FOO=1 mvn\"]":         {`whose word "FOO=1" is not a plain command name`},
		"deny_commands = [\"-mvn\"]":              {`whose word "-mvn" is not a plain command name`},
		"deny_commands = [\"mvn\\u001b[2J\"]":     {`whose word "mvn\x1b[2J" is not a plain command name`},
		"harness = \"codex\"":                     {`[architect] harness "codex": saasy has not built the Architect's floor for codex yet`}, // a key saasy knows, refused for its value
		"drop_default = [\"leaks\"]":              {"has keys saasy does not know: architect.drop_default"},
		"[architect.groups]\nnetwork = false\n":   {"has keys saasy does not know: architect.groups, architect.groups.network"},
		"mode = \"auto\"\nmodels = [\"opus\"]\n":  {"has keys saasy does not know: architect.models"},
		"drop_defaults = \"interpreters\"":        {"cannot be read"},
		"deny_commands = [\"git credential\", 1]": {"cannot be read"},
	} {
		_, err := Parse([]byte(head + text + "\n"))
		for _, w := range wants {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%q: want %q, got %v", text, w, err)
			}
		}
		if err != nil && strings.IndexFunc(err.Error(), func(r rune) bool { return r == 0x1b || r == 0x202e }) >= 0 {
			t.Errorf("%q: the refusal prints what it names raw: %q", text, err)
		}
	}

	// No rule is in both the floor and a group.
	floor, err := policy.ArchitectFloor(config.Paths{Root: filepath.Join(t.TempDir(), ".saasy")}, "town", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range rules {
		for _, rule := range slices.Concat(r.deny, r.denyRead, r.ask) {
			if slices.Contains(floor.Deny, rule) || slices.Contains(floor.DenyRead, rule) {
				t.Errorf("%s is in the floor and in group %s", rule, name)
			}
		}
	}
	// The keychain's readers are the floor's, in no group.
	for _, rule := range []string{"Bash(security *)", "Bash(git credential *)", "Bash(git credential-osxkeychain *)"} {
		if !slices.Contains(floor.Deny, rule) {
			t.Errorf("%s is not on the floor", rule)
		}
	}
	for _, g := range groups {
		for _, words := range g.Commands {
			if words == "security" || strings.HasPrefix(words, "git credential") {
				t.Errorf("group %s holds %s, a keychain reader the floor holds", g.Name, words)
			}
		}
	}
}
