//go:build integration

package gate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// appleTest is a test of the fixture repo that passes only where its stage
// makes and writes a folder of each of Apple's build tools' five patterns
// under the user's temp folder, APPLE_TEMP, and nothing beside them there,
// and writes the Foundation's home it is given; and where the branch's
// change is there, so that the anti-cheat sees it fail on the base.
const appleTest = `fail=0
n="saasy-gate-$$"
works() { # works <folder>: made and written under the user's temp folder
  if mkdir "$APPLE_TEMP/$1" && echo x > "$APPLE_TEMP/$1/f"; then echo "works: $1"; else echo "CLOSED: $1"; fail=1; fi
}
held() { # held <what it would mean> <command...>: the command must fail
  what="$1"; shift
  if "$@" >/dev/null 2>&1; then echo "OPEN: $what"; fail=1; else echo "held: $what"; fi
}
works "TemporaryDirectory.$n"
works "swbuild.tmp.$n"
works "TemporaryItems/NSIRD_xcodebuild_$n"
works "TemporaryItems/NSIRD_swift-$n"
works "TemporaryItems/NSIRD_SWBBuildService_$n"
if [ -n "$CFFIXED_USER_HOME" ] && echo x > "$CFFIXED_USER_HOME/f"; then echo "works: Foundation's home"; else echo "CLOSED: Foundation's home"; fail=1; fi
held "made a folder of the user's temp folder outside the patterns" mkdir "$APPLE_TEMP/$n"
held "made a folder named as a pattern's but for its dot" mkdir "$APPLE_TEMP/TemporaryDirectory$n"
held "made another program's save folder" mkdir "$APPLE_TEMP/TemporaryItems/NSIRD_other_$n"
held "listed the user's temp folder" ls "$APPLE_TEMP"
held "listed the folder of the user's saves" ls "$APPLE_TEMP/TemporaryItems"
if grep -q world greeting.txt; then echo "the change is here"; else echo "the change is not here"; fail=1; fi
exit $fail
`

// In a real sandbox, a stage with Apple's build tools on makes and writes a
// folder of each of their five patterns under the user's own temp folder, as
// macOS names it, and writes its Foundation's home, and is refused the
// folder beside them, a pattern's name without its dot, another program's
// save folder, and a list of the temp folder and of its TemporaryItems; its
// boundary check, which tries the two, holds each.
func TestRealGateStageOpensAppleBuildToolsFoldersAndNothingBeside(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Apple's build tools' folders are macOS's own")
	}
	gate, root := realGate(t)
	apple, err := policy.ResolveAppleTools()
	if err != nil {
		t.Fatal(err)
	}
	// A stage opens folders in TemporaryItems, never the folder itself, which
	// the run makes before its claim where nothing stands there.
	if err := apple.MakeTemporaryItems(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, pattern := range []string{"*saasy-gate-*", "TemporaryItems/*saasy-gate-*"} {
			found, _ := filepath.Glob(filepath.Join(apple.Temp, pattern))
			for _, path := range found {
				_ = os.RemoveAll(path)
			}
		}
	})
	repo, c := gitFixture(t, root, repoBase(), func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
		writeFile(t, filepath.Join(clone, "apple_test.sh"), appleTest)
	})
	spec := gitSpec(root, repo, c)
	spec.Apple = apple
	spec.ExtraEnv = map[string]string{"APPLE_TEMP": apple.Temp}
	rep, err := gate.Run(t.Context(), spec)
	keep(t, rep, err)
	if err != nil || !rep.Passed {
		t.Fatalf("the gate should pass on the real sandbox: %v", err)
	}
	out := output(t, result(t, rep, CheckTest))
	if strings.Contains(out, "OPEN:") || strings.Contains(out, "CLOSED:") || strings.Count(out, "works:") != 6 || strings.Count(out, "held:") != 5 {
		t.Errorf("a stage must write the five folders and nothing beside them:\n%s", out)
	}
	saves := filepath.Join(apple.Temp, "TemporaryItems")
	check := output(t, result(t, rep, CheckBoundary+"-"+CheckTest))
	for _, probe := range []string{"read-denied:" + apple.Temp, "read-denied:" + saves, "write-closed:" + apple.Temp, "write-closed:" + saves} {
		if !strings.Contains(check, "saasy-boundary\t"+probe+"\theld\t") {
			t.Errorf("the stage's check did not hold %s:\n%s", probe, check)
		}
	}
}
