package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/templates"
)

// onTheFloor is a settings file that carries the whole floor and nothing
// else, for a row to add to.
func onTheFloor(floor templates.Floor) map[string]any {
	return map[string]any{
		"permissions": map[string]any{
			"deny":                                append([]string{}, floor.Deny...),
			"blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable",
		},
		"sandbox": map[string]any{
			"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
			"filesystem": map[string]any{"denyWrite": floor.DenyWrite, "denyRead": floor.DenyRead},
		},
	}
}

// with is the file s with value at the dotted key.
func with(s map[string]any, key string, value any) map[string]any {
	parts := strings.Split(key, ".")
	m := s
	for _, part := range parts[:len(parts)-1] {
		m = m[part].(map[string]any)
	}
	m[parts[len(parts)-1]] = value
	return s
}

// The command floor holds the spellings the session uses, every git write
// denied also after git -C and git -c, in the floor and in the rendered
// built-in; and the check refuses an allow or ask rule that would let a floor
// command run: one a floor rule denies (a * in the middle of a rule spanning
// words, a read that names push after git -C is one), one wider than a floor
// command, and one whose program is a path (any such rule,
// TestARuleSpelledPastTheFloorsRulesIsRefused), each named. git's reads and
// Bash(find:*) pass: find's rules are patterns, not words.
func TestTheCommandFloorHoldsTheSpellingsTheSessionUses(t *testing.T) {
	home, floor, data := architectFixture(t)
	var rendered struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(renderBuiltIn(t, data), &rendered); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"add", "commit", "push", "fetch", "pull", "checkout", "switch", "restore", "merge", "rebase", "reset"} {
		for _, rule := range []string{"Bash(git " + verb + " *)", "Bash(git -C * " + verb + " *)", "Bash(git -c * " + verb + " *)"} {
			if !slices.Contains(floor.Deny, rule) || !slices.Contains(rendered.Permissions.Deny, rule) {
				t.Errorf("%s is not denied by the floor and in the rendered settings", rule)
			}
		}
	}

	for _, rule := range []string{
		"Bash(git status:*)", "Bash(git log:*)", "Bash(find:*)", "Bash(git branch -vv)", "Bash(git -C . status)",
		"Bash(git -C * log:*)", "Bash(rmdir:*)", "Bash(gofmt:*)", "Bash(go:*)",
	} {
		for _, key := range []string{"allow", "ask"} {
			if err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home); err != nil {
				t.Errorf("%s under %s is refused: %v", rule, key, err)
			}
		}
	}
	cases := []struct{ rule, want string }{
		{"Bash(git:*)", "wider than the floor's rule Bash(git add *)"},
		{"Bash(git *)", "wider than the floor's rule Bash(git add *)"},
		{"Bash(git -C:*)", "wider than the floor's rule Bash(git -C * add *)"},
		{"Bash(git -c:*)", "wider than the floor's rule Bash(git -c * add *)"},
		{"Bash", "wider than the floor's rule"},
		{"Bash(*)", "wider than the floor's rule"},
		{"Bash(g*)", "wider than the floor's rule Bash(git add *)"},
		{"Bash(* push:*)", "wider than the floor's rule Bash(git push *)"},
		{"Bash(/bin/rm:*)", "which names its program by a path"},
		{"Bash(/usr/bin/env:*)", "which names its program by a path"},
		{"Bash(/usr/bin/git push:*)", "which names its program by a path"},
		{"Bash(/usr/bin/git:*)", "which names its program by a path"},
		{"Bash(/usr/bin/git status:*)", "which names its program by a path"},
		// The bare verb is denied by the twin.
		{"Bash(git -C . push)", "which the floor's rule Bash(git -C * push) denies"},
		{"Bash(git -c core.editor=true commit -m x)", "which the floor's rule Bash(git -c * commit *) denies"},
		{"Bash(git -C /x log --grep push)", "which the floor's rule Bash(git -C * push) denies"},
		{"Bash(find . -exec ls)", "which the floor's rule Bash(find * -exec*) denies"},
	}
	for _, key := range []string{"allow", "ask"} {
		for _, c := range cases {
			err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{c.rule})), floor, home)
			if named := fmt.Sprintf("%q under permissions.%s", c.rule, key); err == nil || !strings.Contains(err.Error(), named) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s under %s: want %q and %q, got %v", c.rule, key, named, c.want, err)
			}
		}
	}
}

// The floor holds what a saasy promise rests on, in each spelling it names,
// and no more: git's clean, stash, branch -d and -D, tag, and worktree, the
// code hosts' tools, the shells and the shell's ways to run a string, and the
// programs that run another command are on it; rm, find's deleting forms, the
// interpreters, and the wrappers the vendor strips are not; an Edit rule
// stands beside each Read rule. A charter's allow or ask of a command on the
// floor, alone or with a command after it, is refused naming the rule, a git
// verb wider than the floor's spellings too, and find and git's listing of
// branches stay allowable. The built-in renders it all. The floor holds rbash,
// busybox, and nocorrect, the programs on the two platforms that run another
// command, and the keychain's readers, and every rule by words is
// Bash(<words> *): no rule saasy renders is Bash(<words>:*).
func TestTheFloorHoldsWhatAPromiseRestsOn(t *testing.T) {
	home, floor, data := architectFixture(t)
	var commands []string
	for _, verb := range []string{"clean", "stash", "branch -d", "branch -D", "tag", "worktree", "credential", "credential-osxkeychain"} {
		commands = append(commands, "git "+verb, "git -C * "+verb, "git -c * "+verb)
	}
	commands = append(commands, "glab", "hub", "lab", "dash", "ksh", "csh", "tcsh", "fish", "pwsh", "powershell",
		"exec", "eval", "source", "trap", "gawk", "mawk", "nawk", "goawk", "bioawk", "parallel", "watch", "entr", "watchexec",
		"setsid", "unbuffer", "daemonize", "chronic", "ifne", "pee", "chroot", "unshare", "nsenter", "firejail", "rlwrap", "script", "expect",
		"gh", "sh", "bash", "zsh", "xargs", "env", "awk",
		"rbash", "busybox", "nocorrect", "caffeinate", "xcrun", "arch", "taskpolicy", "sandbox-exec", "ionice", "flock", "chrt", "taskset",
		"security")
	out := renderBuiltIn(t, data)
	for _, words := range commands {
		rule := "Bash(" + words + " *)"
		if !slices.Contains(floor.Deny, rule) || !bytes.Contains(out, asJSON(t, rule)) {
			t.Errorf("%s is not on the floor and in the built-in", rule)
		}
	}
	// No rule saasy renders is written by its words with :*: the floor's, the
	// defaults', and so the built-in's deny and ask lists.
	var rendered struct {
		Permissions struct{ Deny, Ask []string } `json:"permissions"`
	}
	if err := json.Unmarshal(out, &rendered); err != nil {
		t.Fatal(err)
	}
	for _, rule := range slices.Concat(floor.Deny, data.Defaults.Deny, data.Defaults.Ask, rendered.Permissions.Deny, rendered.Permissions.Ask) {
		if strings.HasSuffix(rule, ":*)") {
			t.Errorf("%s is written in the :* form", rule)
		}
	}
	for _, rule := range []string{"Bash(find * -exec*)", "Bash(find -exec*)"} {
		if !slices.Contains(floor.Deny, rule) {
			t.Errorf("%s is not on the floor", rule)
		}
	}
	// What leaves the floor: no list of it names one.
	for _, name := range []string{"rm", "python", "python3", "node", "perl", "ruby", "timeout", "nohup", "-delete"} {
		for _, list := range [][]string{floor.Deny, floor.DenyRead, floor.DenyWrite} {
			for _, entry := range list {
				if spec, _, _ := strings.Cut(strings.TrimPrefix(entry, "Bash("), " "); spec == name || strings.Contains(entry, " "+name) {
					t.Errorf("the floor still holds %s", entry)
				}
			}
		}
	}
	for i, rule := range floor.Deny {
		if path, isRead := strings.CutPrefix(rule, "Read("); isRead && (i+1 == len(floor.Deny) || floor.Deny[i+1] != "Edit("+path) {
			t.Errorf("%s has no Edit rule beside it", rule)
		}
	}

	for _, key := range []string{"allow", "ask"} {
		for _, words := range commands {
			floorRule := "Bash(" + words + " *)"
			for _, rule := range []string{floorRule, "Bash(" + words + ":*)", "Bash(" + strings.ReplaceAll(words, "*", "x") + " ls)"} {
				err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home)
				if want := fmt.Sprintf("%q under permissions.%s, which the floor's rule %s denies", rule, key, floorRule); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s under %s: want %q, got %v", rule, key, want, err)
				}
			}
		}
		err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{"Bash(git branch:*)"})), floor, home)
		if want := "which is wider than the floor's rule Bash(git branch -d *)"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Bash(git branch:*) under %s: want %q, got %v", key, want, err)
		}
		for _, rule := range []string{"Bash(find:*)", "Bash(find *.go)", "Bash(git branch --list:*)", "Bash(rm:*)", "Bash(python3:*)", "Bash(time go test:*)"} {
			if err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home); err != nil {
				t.Errorf("%s under %s is refused: %v", rule, key, err)
			}
		}
	}
}

// A closing * matches the bare command only where it is the rule's only
// wildcard, so beside each git write and keychain reader after git -C * and
// git -c * the floor renders a twin with none; the check reads a one-wildcard
// and a two-wildcard rule as the vendor does, and refuses an allow or ask rule
// that lets the bare verb run, naming the floor rule that denies it; the
// session's rules still pass.
func TestTheBareVerbAfterAnOptionIsDenied(t *testing.T) {
	home, floor, data := architectFixture(t)
	out := renderBuiltIn(t, data)
	for _, verb := range slices.Concat(architectGitWrites, architectGitKeychain) {
		for _, option := range []string{"-C", "-c"} {
			for _, rule := range []string{"Bash(git " + option + " * " + verb + " *)", "Bash(git " + option + " * " + verb + ")"} {
				if !slices.Contains(floor.Deny, rule) || !bytes.Contains(out, asJSON(t, rule)) {
					t.Errorf("%s is not on the floor and in the built-in", rule)
				}
			}
		}
	}
	for _, c := range []struct {
		spec, command string
		matches       bool
	}{
		{"git -C * push *", "git -C . push", false},
		{"git -C * push *", "git -C . push origin", true},
		{"git -C * push:*", "git -C . push", false},
		{"git -C * push", "git -C . push", true},
		{"git -C * push", "git -C . push origin", false},
		{"git push *", "git push", true},
		{"git push *", "git push origin", true},
		{"git push:*", "git push", true},
		{"git push *", "git pushx", false},
	} {
		if got := bashPattern(c.spec, false).MatchString(c.command); got != c.matches {
			t.Errorf("Bash(%s) matches %q: %v, want %v", c.spec, c.command, got, c.matches)
		}
	}
	for _, key := range []string{"allow", "ask"} {
		for rule, by := range map[string]string{
			"Bash(git -C . push)":                   "Bash(git -C * push)",
			"Bash(git -C *push)":                    "Bash(git -C * push)",
			"Bash(git -c *merge)":                   "Bash(git -c * merge)",
			"Bash(git -C *credential)":              "Bash(git -C * credential)",
			"Bash(git -C . push origin)":            "Bash(git -C * push *)",
			"Bash(git -C /x push *:*)":              "Bash(git -C * push *)",
			"Bash(git -C *push *)":                  "Bash(git -C * push *)",
			"Bash(git -c x=1 branch -d)":            "Bash(git -c * branch -d)",
			"Bash(git -C . worktree list)":          "Bash(git -C * worktree *)",
			"Bash(git -C . stash)":                  "Bash(git -C * stash)",
			"Bash(git -C * credential-osxkeychain)": "Bash(git -C * credential-osxkeychain)",
		} {
			err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home)
			if want := fmt.Sprintf("%q under permissions.%s, which ", rule, key); err == nil || !strings.Contains(err.Error(), want) || !regexp.MustCompile(`the floor's rule `+regexp.QuoteMeta(by)+`[ :]`).MatchString(err.Error()) {
				t.Errorf("%s under %s: want it refused naming %s, got %v", rule, key, by, err)
			}
		}
		for _, rule := range []string{
			"Bash(git -C * status:*)", "Bash(git -C * diff:*)", "Bash(git -C * log:*)", "Bash(git -C * show:*)",
			"Bash(git -C * branch --list:*)", "Bash(git -C * rev-parse:*)", "Bash(git -C . status)", "Bash(git status:*)", "Bash(git log:*)",
			"Bash(go -C * test:*)", "Bash(find *.go)",
		} {
			for _, form := range []string{rule, strings.Replace(rule, ":*)", " *)", 1)} {
				if err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{form})), floor, home); err != nil {
					t.Errorf("%s under %s is refused: %v", form, key, err)
				}
			}
		}
	}
}

// The check reads a rule's text and does not prove what it can match. An allow
// or ask rule whose program is a path, whose words begin with a variable
// assignment, or which holds a quote is refused outright, named, whatever
// command it is for; a rule with a * among its words is covered where a floor
// rule by words matches the words before the *; the rules a session needs
// pass; and the refusal of a wide rule says what it does under its own key.
func TestARuleSpelledPastTheFloorsRulesIsRefused(t *testing.T) {
	home, floor, _ := architectFixture(t)
	refused := map[string]string{
		"Bash(/bin/rm -f /tmp/saasy-*)":       "which names its program by a path",
		"Bash(/bin/rm /some/grant/*)":         "which names its program by a path",
		"Bash(/bin/rm *.log)":                 "which names its program by a path",
		"Bash(/usr/bin/git push * --force)":   "which names its program by a path",
		"Bash(/usr/bin/git -C * log:*)":       "which names its program by a path",
		"Bash(/usr/bin/git -C /some/grant:*)": "which names its program by a path",
		"Bash(/usr/bin/find:*)":               "which names its program by a path",
		"Bash(./build.sh:*)":                  "which names its program by a path",
		"Bash(/bin/sh -c 'echo *')":           "which names its program by a path",
		"Bash(FOO=1 /bin/rm:*)":               "which sets a variable before its command",
		"Bash(FOO=1 git status:*)":            "which sets a variable before its command",
		"Bash(git log --format='%h':*)":       "which holds a quote",
		`Bash(git log --grep "fix":*)`:        "which holds a quote",
		"Bash(bash *.sh)":                     "which the floor's rule Bash(bash *) denies",
		"Bash(bash -c /tmp/*)":                "which the floor's rule Bash(bash *) denies",
		"Bash(bash*)":                         "which the floor's rule Bash(bash *) denies",
		"Bash(git push * --force)":            "which the floor's rule Bash(git push *) denies",
		"Bash(git reset --hard origin/*:*)":   "which the floor's rule Bash(git reset *) denies",
		"Bash(git -C /some/grant push *:*)":   "which the floor's rule Bash(git -C * push *) denies",
	}
	for _, key := range []string{"allow", "ask"} {
		for rule, want := range refused {
			err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home)
			if named := fmt.Sprintf("%q under permissions.%s", rule, key); err == nil || !strings.Contains(err.Error(), named) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s under %s: want %q and %q, got %v", rule, key, named, want, err)
			}
		}
		for _, rule := range []string{
			"Bash(git status:*)", "Bash(git log:*)", "Bash(git -C * status:*)", "Bash(git -C * diff:*)", "Bash(go:*)",
			"Bash(go -C * test:*)", "Bash(make:*)", "Bash(sed:*)", "Bash(find:*)", "Bash(saasy:*)", "Bash(find *.go)",
		} {
			if err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home); err != nil {
				t.Errorf("%s under %s is refused: %v", rule, key, err)
			}
		}
	}
	for key, want := range map[string]string{"allow": "so this one lets that command run unasked", "ask": "so this one puts that command to a prompt, where a yes runs it,"} {
		err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{"Bash(git:*)"})), floor, home)
		if err == nil || !strings.Contains(err.Error(), want) || (key == "ask" && strings.Contains(err.Error(), "unasked")) {
			t.Errorf("Bash(git:*) under %s: want %q, got %v", key, want, err)
		}
	}
}

// An allow or ask Bash rule's program word, a closing :* cut and its words
// broken at any white space, is a plain command name, or the rule is refused
// naming it; a backslash anywhere is refused with the quotes; a floor rule
// covers a rule whose words are broken by a tab. Each such spelling, with a
// floor command, is refused under both keys, and the rules the session needs
// still pass. The check minds no letter case, a disk that minds none running
// BASH as bash, and refuses as spelled past a rule whose words are parted by
// anything but single spaces; the rules the session needs pass in both of the
// vendor's forms.
func TestARulesProgramWordIsAPlainCommandName(t *testing.T) {
	home, floor, _ := architectFixture(t)
	const parted = "which parts its words by something other than one space"
	refused := map[string]string{
		`Bash(\bash:*)`:             "which holds a quote or a backslash",
		`Bash(git log --grep a\|b)`: "which holds a quote or a backslash",
		"Bash(FOO+=1 bash:*)":       "which sets a variable before its command",
		"Bash(>x /bin/bash:*)":      `which names its program by ">x", which is not a plain command name`,
		"Bash(exec /bin/bash:*)":    "which the floor's rule Bash(exec *) denies",
		"Bash(eval git push:*)":     "which the floor's rule Bash(eval *) denies",
		"Bash(bash\t-c /tmp/*)":     "which the floor's rule Bash(bash *) denies",
		"Bash(git\tpush origin)":    "which the floor's rule Bash(git push *) denies",
		"Bash(* -rf:*)":             `which names its program by "*", which is not a plain command name`,
		"Bash(*bash -c:*)":          `which names its program by "*bash", which is not a plain command name`,
		"Bash(=bash:*)":             `which names its program by "=bash", which is not a plain command name`,
		"Bash(-bash:*)":             `which names its program by "-bash", which is not a plain command name`,
		"Bash(~/bin/tool:*)":        "which names its program by a path",
		"Bash(git push\xc2\xa0x)":   "which the floor's rule Bash(git push *) denies",
		// Letter case.
		"Bash(BASH:*)":         "which the floor's rule Bash(bash *) denies",
		"Bash(Sh:*)":           "which the floor's rule Bash(sh *) denies",
		"Bash(GH:*)":           "which the floor's rule Bash(gh *) denies",
		"Bash(XARGS *)":        "which the floor's rule Bash(xargs *) denies",
		"Bash(Git Push *)":     "which the floor's rule Bash(git push *) denies",
		"Bash(GIT:*)":          "which is wider than the floor's rule Bash(git add *)",
		"Bash(git -C * PUSH)":  "which the floor's rule Bash(git -C * push) denies",
		"Bash(SECURITY find*)": "which the floor's rule Bash(security *) denies",
		// White space.
		"Bash(git\t*:*)":        parted,
		"Bash(git  *:*)":        parted,
		"Bash(git\tbranch:*)":   parted,
		"Bash(git -C\t*:*)":     parted,
		"Bash( git status:*)":   parted,
		"Bash(git status :*)":   parted,
		"Bash(git status  *)":   parted,
		"Bash(git\xc2\xa0*:*)":  parted,
		"Bash(make\ntest:*)":    parted,
		"Bash(git status\t *)":  parted,
		"Bash(go  -C * test:*)": parted,
	}
	for _, key := range []string{"allow", "ask"} {
		for rule, want := range refused {
			err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{rule})), floor, home)
			if named := fmt.Sprintf("%q under permissions.%s", rule, key); err == nil || !strings.Contains(err.Error(), named) || !strings.Contains(err.Error(), want) {
				t.Errorf("%q under %s: want %q and %q, got %v", rule, key, named, want, err)
			}
		}
		for _, rule := range []string{
			"Bash(git status:*)", "Bash(git log:*)", "Bash(git -C * status:*)", "Bash(git -C * diff:*)", "Bash(go:*)",
			"Bash(go -C * test:*)", "Bash(make:*)", "Bash(sed:*)", "Bash(find:*)", "Bash(find *.go)", "Bash(saasy:*)",
			"Bash(gofmt:*)", "Bash(ls:*)", "Bash(c++:*)", "Bash(python3.12:*)", "Bash(7z:*)", "Bash(Rscript:*)", "Bash(git branch --list:*)",
		} {
			// In both of the vendor's forms.
			for _, form := range []string{rule, strings.Replace(rule, ":*)", " *)", 1)} {
				if err := check(asJSON(t, with(onTheFloor(floor), "permissions."+key, []string{form})), floor, home); err != nil {
					t.Errorf("%s under %s is refused: %v", form, key, err)
				}
			}
		}
	}
}

// Every refusal of the check quotes what it names of the file, so that a
// control or direction character a draft holds is written out: the refusal is
// one line, and holds no character that moves the terminal.
func TestARefusalOfTheSettingsPrintsNoRawText(t *testing.T) {
	home, floor, _ := architectFixture(t)
	cases := []struct {
		name    string
		file    func() []byte
		escaped string
	}{
		{"an escape sequence in an allowed rule", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.allow", []string{"Bash(bash \x1b[2J\x1b[H)"}))
		}, `\x1b[2J\x1b[H`},
		{"a newline and a forged line after it", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.ask", []string{"Bash(bash x\n  clean, as far as could be read from here)"}))
		}, `\n  clean`},
		{"a right-to-left mark in an allowed rule", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.allow", []string{"Bash(git push \u202eniam nigiro)"}))
		}, `\u202eniam nigiro`},
		{"an escape sequence in a mode", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.defaultMode", "\x1b[31mauto"))
		}, `\x1b[31mauto`},
		{"a newline in a mode", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.defaultMode", "auto\nclean"))
		}, `auto\nclean`},
		{"a right-to-left mark in a mode", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.defaultMode", "au\u202eto"))
		}, `au\u202eto`},
		{"an escape sequence in a Write rule", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.deny", append(append([]string{}, floor.Deny...), "Write(//x\x1b[2K)")))
		}, `\x1b[2K`},
		{"a newline in a folder", func() []byte {
			return asJSON(t, with(onTheFloor(floor), "permissions.additionalDirectories", []string{"x\nclean"}))
		}, `x\nclean`},
		{"an escape sequence on the way to a name given twice", func() []byte {
			return bytes.Replace(asJSON(t, onTheFloor(floor)), []byte(`"permissions":{`), []byte(`"permissions":{"\u001b[2K":{"a":1,"a":2},`), 1)
		}, `"permissions.\x1b[2K"`},
	}
	for _, c := range cases {
		err := check(c.file(), floor, home)
		if err == nil {
			t.Errorf("%s: not refused", c.name)
			continue
		}
		if strings.ContainsAny(err.Error(), "\x1b\n\r\u202e") || !strings.Contains(err.Error(), c.escaped) {
			t.Errorf("%s: want one line with %s written out, got %q", c.name, c.escaped, err.Error())
		}
	}
}

// The built-in names no folder, since a session's folders come from its launch
// alone; a folder a charter's own template names is still held to the read
// floor, in each of the three lists: none may hold the home folder or open a
// closed path.
func TestTheSettingsNameNoFolderAndAChartersOwnFolderIsHeld(t *testing.T) {
	home, floor, data := architectFixture(t)
	out := renderBuiltIn(t, data)
	for _, named := range []string{`"additionalDirectories"`, `"allowWrite"`, `"allowRead"`, string(asJSON(t, data.Studio)), string(asJSON(t, data.Records)), string(asJSON(t, data.Grants[0]))} {
		if bytes.Contains(out, []byte(named)) {
			t.Errorf("the built-in names %s:\n%s", named, out)
		}
	}
	for _, key := range []string{"permissions.additionalDirectories", "sandbox.filesystem.allowWrite", "sandbox.filesystem.allowRead"} {
		if err := check(asJSON(t, with(onTheFloor(floor), key, []string{"~/code", data.Studio})), floor, home); err != nil {
			t.Errorf("%s with plain folders: %v", key, err)
		}
		for _, c := range []struct{ entry, want string }{
			{"~", "which holds the home folder"},
			{"/", "which holds the home folder"},
			{"~/.aws", "which opens ~/.aws"},
			{filepath.Join(home, ".config", "gh"), "which opens ~/.config"},
			{"~/.codex/sessions", "which opens ~/.codex"},
			{"~/.claude", "which opens ~/.claude/.credentials.json"},
			{"~/*", "which holds the home folder"},
			{"~/.s*/keys", "which holds the home folder"},
		} {
			err := check(asJSON(t, with(onTheFloor(floor), key, []string{c.entry})), floor, home)
			if named := fmt.Sprintf("%s holds %q", key, c.entry); err == nil || !strings.Contains(err.Error(), named) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: want %q and %q, got %v", key, named, c.want, err)
			}
		}
	}
}

// The built-in sets no starting mode, the session starting in the user's own
// or the vendor's default; the check takes manual, the vendor's alias of
// default, and the other documented modes, and still refuses
// bypassPermissions; a mode it does not know is refused, since the vendor may
// skip the entry or the whole file for it.
func TestTheStartingModeIsTheVendors(t *testing.T) {
	home, floor, data := architectFixture(t)
	if out := renderBuiltIn(t, data); bytes.Contains(out, []byte(`"defaultMode"`)) {
		t.Errorf("the built-in sets a starting mode:\n%s", out)
	}
	for _, mode := range []string{"manual", "default", "acceptEdits", "plan", "auto", "dontAsk"} {
		if err := check(asJSON(t, with(onTheFloor(floor), "permissions.defaultMode", mode)), floor, home); err != nil {
			t.Errorf("starting in %s is refused: %v", mode, err)
		}
	}
	for mode, want := range map[any]string{
		"bypassPermissions": "start the session in bypassPermissions, which the floor closes",
		"yolo":              `permissions.defaultMode is "yolo", not one of the modes default, manual,`,
		"Manual":            `permissions.defaultMode is "Manual"`,
		true:                `permissions.defaultMode is the JSON value "true"`,
		// Go decodes null into a string as "", which the file does not hold.
		nil: `permissions.defaultMode is the JSON value "null"`,
	} {
		err := check(asJSON(t, with(onTheFloor(floor), "permissions.defaultMode", mode)), floor, home)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("starting in %v: want %q, got %v", mode, want, err)
			continue
		}
		if mode != "bypassPermissions" && !strings.Contains(err.Error(), "may make it skip the entry or the whole file") {
			t.Errorf("starting in %v: the refusal does not say what the vendor may skip: %v", mode, err)
		}
	}
}

// The read floor closes Codex's folder, less's and vim's histories, and the
// env files under the home folder, in both layers; a folder is judged by where
// it leads, by identity up the tree, on a disk that does not mind the case of
// a name as well, and against a read-floor entry outside the home folder; the
// floor's patterns are the vendor's; and a path the check may not look at is
// returned for its caller to say, while any other error resolving one refuses
// the file.
func TestTheReadFloorJudgesAFolderByWhereItLeads(t *testing.T) {
	_, floor, data := architectFixture(t)
	out := renderBuiltIn(t, data)
	for _, path := range []string{"~/.codex", "~/.lesshst", "~/.viminfo", "~/**/.env", "~/**/.env.*"} {
		if !slices.Contains(floor.DenyRead, path) || !bytes.Contains(out, asJSON(t, path)) {
			t.Errorf("%s is not in the read floor's sandbox layer", path)
		}
	}
	for _, rule := range []string{"Read(~/.codex/**)", "Read(~/.lesshst)", "Read(~/.viminfo)", "Read(~/**/.env)", "Read(~/**/.env.*)"} {
		if !slices.Contains(floor.Deny, rule) || !bytes.Contains(out, asJSON(t, rule)) {
			t.Errorf("%s is not in the read floor's rules", rule)
		}
	}

	home := filepath.Join(t.TempDir(), "home")
	for _, dir := range []string{filepath.Join(home, ".ssh"), filepath.Join(home, "code", "dotconfig"), filepath.Join(home, "code", "app")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	opens := func(f templates.Floor, home string, entries ...string) ([]string, error) {
		file := with(onTheFloor(f), "permissions.additionalDirectories", entries)
		return CheckArchitectSettings(asJSON(t, file), f, home)
	}
	refused := func(name string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", name, want, err)
		}
	}
	// The floor's patterns are left to the vendor: a folder that holds a
	// project's .env passes.
	if err := os.WriteFile(filepath.Join(home, "code", "app", ".env"), []byte("X=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err := opens(floor, home, "~/code"); err != nil || len(said) != 0 {
		t.Errorf("a folder of the home folder's: %v, %v", said, err)
	}
	// A wildcard is the entry's own: a home folder whose name holds a [ is
	// no pattern.
	bracketed := filepath.Join(t.TempDir(), "the [mayor]")
	if err := os.Mkdir(bracketed, 0o755); err != nil {
		t.Fatal(err)
	}
	if said, err := opens(floor, bracketed, "~/code"); err != nil || len(said) != 0 {
		t.Errorf("a folder of a home folder named with a bracket: %v, %v", said, err)
	}
	// On a disk that does not mind the case of a name, the home folder and a
	// closed folder in other letters are the folders themselves.
	if other := filepath.Join(filepath.Dir(home), "HOME"); sameFolder(other, home) {
		_, err := opens(floor, home, other)
		refused("the home folder in other letters", err, "which holds the home folder")
		_, err = opens(floor, home, filepath.Join(home, ".SSH"))
		refused("a closed folder in other letters", err, "which opens ~/.ssh")
		_, err = opens(floor, home, filepath.Join(other, ".SSH", "keys"))
		refused("a folder in a closed one, in other letters", err, "which opens ~/.ssh")
	} else {
		t.Log("this disk minds the case of a name; the rows in other letters are not run")
	}
	// A closed folder that is a link into a folder the file opens.
	if err := os.Symlink(filepath.Join(home, "code", "dotconfig"), filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	_, err := opens(floor, home, "~/code")
	refused("a closed folder that is a link into an opened one", err, "which opens ~/.config")
	if err := os.Remove(filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	// A read-floor entry outside the home folder, as the floor closes the
	// credentials folder at its real location, wherever the config names it.
	secrets := filepath.Join(t.TempDir(), "secrets")
	if err := os.Mkdir(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	wider := floor
	wider.DenyRead = append(append([]string{}, floor.DenyRead...), secrets)
	_, err = opens(wider, home, filepath.Join(secrets, "team"))
	refused("a folder in an absolute closed one", err, "which opens "+secrets)
	_, err = opens(wider, home, filepath.Dir(secrets))
	refused("a folder that holds an absolute closed one", err, "which opens "+secrets)
	// A link that leads nowhere it can end refuses the file.
	loop := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	_, err = opens(floor, home, loop)
	refused("a folder whose links do not end", err, "whose location could not be resolved")
	// A home folder this process may not look in, as the Architect's own
	// session may not look at the paths the floor closes: each is compared as
	// written, and returned to be said.
	shut := t.TempDir()
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o700) })
	said, err := opens(floor, shut, t.TempDir())
	if err != nil || !slices.Contains(said, filepath.Join(shut, ".ssh")) || slices.Contains(said, filepath.Join(shut, "**", ".env")) {
		t.Errorf("closed paths that cannot be looked at: %v, %v", said, err)
	}
	_, err = opens(floor, shut, filepath.Join(shut, ".ssh"))
	refused("a closed folder that cannot be looked at, opened by its name", err, "which opens ~/.ssh")
}

// sameFolder reports whether two paths are one folder on disk.
func sameFolder(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// earlierShape is an earlier saasy's built-in settings template, with the
// starting mode and the folder lists, and with the allow rules a charter in
// use adds: the shape the charters in use have.
const earlierShape = `{
  "permissions": {
    "defaultMode": "auto",
    "blockReadsOutsideWorkingDirectories": true,
    "disableBypassPermissionsMode": "disable",
    "allow": [
      "Bash(saasy:*)", "Bash(ls:*)", "Bash(find:*)", "Bash(cat:*)", "Bash(head:*)", "Bash(tail:*)",
      "Bash(wc:*)", "Bash(sort:*)", "Bash(uniq:*)", "Bash(cut:*)", "Bash(tr:*)", "Bash(diff:*)",
      "Bash(jq:*)", "Bash(stat:*)", "Bash(which:*)", "Bash(tree:*)", "Bash(date:*)", "Bash(pwd:*)",
      "Bash(echo:*)", "Bash(printf:*)", "Bash(mkdir:*)", "Bash(touch:*)", "Bash(cp:*)", "Bash(mv:*)",
      "Bash(tee:*)", "Bash(mktemp:*)", "Bash(rg:*)", "Bash(grep:*)",
      "Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)",
      "Bash(git branch --list:*)", "Bash(git remote -v)",
      "Bash(go:*)", "Bash(make:*)", "Bash(sed:*)", "Bash(git branch -vv)", "Bash(find:*)"
    ],
    "deny": [
      {{- range .Floor.Deny}}
      {{json .}},
      {{- end}}
      "Bash(curl:*)", "Bash(wget:*)", "Bash(ssh:*)", "Bash(sudo:*)", "Bash(security:*)", "Bash(dd:*)"
    ],
    "additionalDirectories": {{json (paths .Studio .Grants)}}
  },
  "env": {
    "SAASY_SESSION": "architect"
  },
  "sandbox": {
    "enabled": true,
    "failIfUnavailable": true,
    "allowUnsandboxedCommands": false,
    "autoAllowBashIfSandboxed": false,
    "filesystem": {
      "allowWrite": {{json (paths .Studio .Records .Grants)}},
      "denyWrite": {{json .Floor.DenyWrite}},
      "denyRead": {{json .Floor.DenyRead}}
    }
  }
}
`

// A charter's own template of the shape an earlier built-in had, with the
// commands a charter in use allows added and the folder lists kept, still
// passes the check.
func TestACharterOfTheEarlierShapeStillPasses(t *testing.T) {
	home, floor, data := architectFixture(t)
	out, err := templates.RenderText("architect/claudecode/settings.json.tmpl", []byte(earlierShape), data)
	if err != nil {
		t.Fatal(err)
	}
	said, err := CheckArchitectSettings(out, floor, home)
	if err != nil || len(said) != 0 {
		t.Errorf("a charter of the earlier shape: %v, %v\n%s", said, err, out)
	}
}
