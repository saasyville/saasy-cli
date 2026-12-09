package gate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/scan"
)

// boundedRepo is a repository whose file reads refuse a file over the bound
// the caller gives, as the daemon's git adapter does (vcs.BuilderRepo.FileAt).
type boundedRepo struct{ *fakeRepo }

func (b boundedRepo) FileAt(ctx context.Context, commit, path string, max int64) ([]byte, bool, error) {
	content, found, err := b.fakeRepo.FileAt(ctx, commit, path, max)
	if err == nil && int64(len(content)) > max {
		return nil, false, fmt.Errorf("%s in %s is %d bytes, over the %d allowed", path, shortID(commit), len(content), max)
	}
	return content, found, err
}

// sized is text, then comment lines of filler, n bytes in all: text that
// ends in a line break stays TOML.
func sized(text string, n int) string {
	line := "#" + strings.Repeat("x", 98) + "\n"
	rest := n - len(text)
	out := text + strings.Repeat(line, rest/len(line))
	if rest%len(line) > 0 {
		out += "#" + strings.Repeat("y", rest%len(line)-1)
	}
	return out
}

// The allow-list is read from the base commit alone: a branch that modifies
// it, or adds a file of a name that folds to its own, fails the leak scan as
// the Chief's, and no command runs.
func TestABranchThatTouchesTheAllowListInAnyLettersFailsTheLeakScan(t *testing.T) {
	withList := func() map[string]string {
		b := repoBase()
		b["notes.txt"] = "kept " + aDecision + "\n"
		b[scan.AllowFile] = allowing(aDecision, "notes.txt")
		return b
	}
	for name, c := range map[string]struct {
		base   map[string]string
		change func(tip map[string]string)
		find   string
	}{
		"the base's allow-list modified": {withList(), func(tip map[string]string) {
			good(tip)
			tip[scan.AllowFile] += "# one more line\n"
		}, "the branch changes the allow-list, " + scan.AllowFile + " (modified)"},
		"a name that folds to the allow-list's added": {repoBase(), func(tip map[string]string) {
			good(tip)
			tip[".saasy/Scan-Allowed.toml"] = allowing(aDecision, "notes.txt")
		}, "the branch changes the allow-list, .saasy/Scan-Allowed.toml (added)"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			f.spec.OldIDForms = true
			rep := f.run(t)
			res := result(t, rep, CheckLeakScan)
			if res.Passed || res.Mend != MendChief || !strings.Contains(res.Detail, c.find) || rep.Passed {
				t.Errorf("want the leak scan failed as the Chief's, naming %q:%s", c.find, describe(rep))
			}
			if f.calls("srt-calls") != 0 || f.calls("exec-calls") != 0 || has(rep, CheckTest) {
				t.Errorf("no command runs:%s", describe(rep))
			}
		})
	}
}

// The allow-list is read up to 1 MiB at the base, and the file an entry
// names up to 32 MiB at the branch's commit: one byte more fails the scan.
func TestTheLeakScanReadsTheAllowListAndItsEntriesFilesWithinTheirBounds(t *testing.T) {
	noSettings := func(files map[string]string) map[string]string {
		b := with(files)
		delete(b, FrontMatterFile)
		return b
	}
	t.Run("the allow-list", func(t *testing.T) {
		for size, read := range map[int]bool{1048576: true, 1048577: false} {
			list := sized(allowing(aDecision, "notes.txt"), size)
			f := newFixture(t, noSettings(map[string]string{"notes.txt": "kept " + aDecision + "\n", scan.AllowFile: list}), func(tip map[string]string) {
				// A hit the list excuses, where it is read.
				tip["notes.txt"] += "again " + aDecision + "\n"
			})
			f.spec.OldIDForms = true
			f.spec.Repo = boundedRepo{f.repo}
			rep := f.run(t)
			if res := result(t, rep, CheckLeakScan); res.Passed != read {
				t.Errorf("an allow-list of %d bytes: passed %v, want %v:%s", len(list), res.Passed, read, describe(rep))
			}
		}
	})
	t.Run("an entry's file", func(t *testing.T) {
		for size, read := range map[int]bool{33554432: true, 33554433: false} {
			big := sized("kept "+aDecision+"\n", size)
			f := newFixture(t, noSettings(map[string]string{"big.txt": big, scan.AllowFile: allowing(aDecision, "big.txt")}), func(tip map[string]string) {
				tip["greeting.txt"] = "hello world\n"
			})
			f.spec.OldIDForms = true
			f.spec.Repo = boundedRepo{f.repo}
			rep := f.run(t)
			if res := result(t, rep, CheckLeakScan); res.Passed != read {
				t.Errorf("an entry's file of %d bytes: passed %v, want %v:%s", len(big), res.Passed, read, describe(rep))
			}
		}
	})
}

// A failed scan's sentence names its first 20 hits, and says how many more
// there are; its output file names every one.
func TestTheLeakScansSentenceNamesTwentyHits(t *testing.T) {
	id := func(n int) string { return fmt.Sprintf("qa-%07x", 0x3f9a100+n) }
	for _, count := range []int{20, 21} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newFixture(t, repoBase(), func(tip map[string]string) {
				var lines strings.Builder
				for n := 1; n <= count; n++ {
					lines.WriteString("// see " + id(n) + "\n")
				}
				tip["new.go"] = lines.String()
			})
			rep := f.run(t)
			res := result(t, rep, CheckLeakScan)
			if res.Passed || res.Mend != MendWork {
				t.Fatalf("want the work's failure:%s", describe(rep))
			}
			out := output(t, res)
			for n := 1; n <= count; n++ {
				hit := fmt.Sprintf("new.go:%d: a ticket ID, %q", n, id(n))
				if named := strings.Contains(res.Detail, hit+";") || strings.Contains(res.Detail, hit+"."); named != (n <= 20) {
					t.Errorf("the sentence names %s: %v\n%s", hit, named, res.Detail)
				}
				if !strings.Contains(out, hit+"\n") {
					t.Errorf("the output file does not name %s:\n%s", hit, out)
				}
			}
			more := strings.Contains(res.Detail, "more, every one in the check's output file")
			if count == 20 && more {
				t.Errorf("20 hits are named with no more to say:\n%s", res.Detail)
			}
			if count == 21 && !strings.Contains(res.Detail, "; and 1 more, every one in the check's output file. ") {
				t.Errorf("the 21st hit is said as one more:\n%s", res.Detail)
			}
		})
	}
}
