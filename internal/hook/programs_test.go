package hook

import (
	"strings"
	"testing"
)

// The real-CLI Codex test's last check, held here with no session: a
// completed command fails it only where it runs uname as its program word,
// through Codex's shell wrapper or beside another command, and never where
// its arguments or a here-document name it, as the session's summary through
// saasy bridge does. The real run is runner/codex's test of this name.
func TestARealCodexRunsATrivialTicket(t *testing.T) {
	for line, runs := range map[string]bool{
		"uname -a":                     true,
		"/usr/bin/uname -a":            true,
		"/bin/zsh -lc 'uname -a'":      true,
		`/bin/bash -c "cd x && uname"`: true,
		"echo $(uname -s)":             true,
		"FOO=1 uname":                  true,
		"git status; uname -m":         true,
		"saasy bridge ticket_comment <<'EOF'\n{\"id\":\"ex-c0de0a1\",\"text\":\"uname -a was refused\\nuname answered nothing\"}\nEOF": false,
		`/bin/zsh -lc 'saasy bridge ticket_comment <<'"'"'EOF'"'"'` + "\n" + `{"text":"ran uname -a: refused"}` + "\nEOF'":             false,
		`echo "uname -a"`:       false,
		"grep -r uname src/":    false,
		"/bin/zsh -lc 'ls -la'": false,
	} {
		programs, err := Programs(line)
		if err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		got := false
		for _, p := range programs {
			got = got || p == "uname"
		}
		if got != runs {
			t.Errorf("%q: runs %s, read as running uname %v", strings.ReplaceAll(line, "\n", `\n`), programs, got)
		}
	}
}
