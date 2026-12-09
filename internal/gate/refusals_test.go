package gate

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A run folder that is the config root, or lies beside it, is refused before
// anything is made.
func TestARunFolderOutsideTheConfigRootIsRefused(t *testing.T) {
	for name, runDir := range map[string]func(root string) string{
		"the config root itself":          func(root string) string { return root },
		"a folder beside the config root": func(root string) string { return root + "-other/runs/x" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, repoBase(), good)
			root := f.spec.Root
			f.spec.RunDir = runDir(root)
			rep, err := f.gate.Run(t.Context(), f.spec)
			if err == nil || !strings.Contains(err.Error(), "must lie under the config root") || rep.Passed {
				t.Fatalf("want the run folder refused, got %v", err)
			}
			for _, made := range []string{filepath.Join(root, "gate"), root + "-other"} {
				if _, err := os.Lstat(made); err == nil {
					t.Errorf("%s was made for a refused run folder", made)
				}
			}
		})
	}
}

// Every spec the gate cannot run is refused with an error and a report that
// has not passed, and nothing is written under the config root's runs/.
func TestGateRefusesEachSpecBeforeWritingAnything(t *testing.T) {
	cases := map[string]func(*fixture){
		"an empty run ID":               func(f *fixture) { f.spec.RunID = "" },
		"a run ID of spaces":            func(f *fixture) { f.spec.RunID = "   " },
		"a run ID with a backslash":     func(f *fixture) { f.spec.RunID = `run\x` },
		"a run ID with a space":         func(f *fixture) { f.spec.RunID = "run x" },
		"a run ID with a tab":           func(f *fixture) { f.spec.RunID = "run\tx" },
		"a run ID with a line break":    func(f *fixture) { f.spec.RunID = "run\nx" },
		"a relative config root":        func(f *fixture) { f.spec.Root = "saasy" },
		"a relative cache":              func(f *fixture) { f.spec.Cache = "cache" },
		"a relative denied folder":      func(f *fixture) { f.spec.DenyRead = []string{"/private/secrets", "secrets"} },
		"a relative credentials folder": func(f *fixture) { f.spec.Credentials = "credentials" },
		"no base":                       func(f *fixture) { f.spec.Collected.Branch.Base = "" },
		"a diff limit of -1":            func(f *fixture) { f.spec.Limits.MaxDiffLines = -1 },
		"a time limit of -1s":           func(f *fixture) { f.spec.Limits.CheckTimeout = -time.Second },
		"an email with no name":         func(f *fixture) { f.spec.AuthorEmail = "api@example.invalid" },
		"a contract check with a dash":  func(f *fixture) { f.spec.Contract = Contract{Paths: []string{"proto"}, Check: "-x check.sh"} },
		"a contract check that hides one": func(f *fixture) {
			f.spec.Contract = Contract{Paths: []string{"proto"}, Check: "sh check.sh" + string(rune(0x200b))}
		},
		"another platform": func(f *fixture) { f.gate.OS = "linux" },
	}
	for _, bad := range []string{"<", ">", "\n", "\x00"} {
		cases["a name holding "+strconv.Quote(bad)] = func(f *fixture) {
			f.spec.AuthorName, f.spec.AuthorEmail = "api"+bad+"builder", "api@example.invalid"
		}
		cases["an email holding "+strconv.Quote(bad)] = func(f *fixture) {
			f.spec.AuthorName, f.spec.AuthorEmail = "api builder", "api"+bad+"@example.invalid"
		}
	}
	for _, prefix := range []string{"QA", "q", "1a", "abcdefghi"} {
		cases["the ticket prefix "+prefix] = func(f *fixture) { f.spec.TicketPrefix = prefix }
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, repoBase(), good)
			root := f.spec.Root
			mutate(f)
			rep, err := f.gate.Run(t.Context(), f.spec)
			if err == nil || rep.Passed {
				t.Errorf("want the spec refused, got passed=%v, %v", rep.Passed, err)
			}
			if _, err := os.Lstat(filepath.Join(root, "runs")); err == nil {
				t.Error("something was written under the config root's runs/ for a spec that is refused")
			}
		})
	}
}
