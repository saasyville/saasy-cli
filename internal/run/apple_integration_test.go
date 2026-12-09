//go:build integration

package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// gateHanded is the run's gate, which keeps the spec it was handed.
type gateHanded struct {
	gate Gater
	spec gate.Spec
}

func (g *gateHanded) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	g.spec = spec
	return g.gate.Run(ctx, spec)
}

// userTemp is a folder of the test's own standing for the user's temp
// folder, by its real path.
func userTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// A run of a Builder whose charter turns on Apple's build tools makes
// TemporaryItems in the user's temp folder where nothing stands there, a
// folder the user alone reads, and takes a folder of the user's own there as
// it is; a file, a link, or a folder of another owner there refuses the run
// before its claim, nothing claimed, no session started, and what was there
// left as it was. A Builder whose charter leaves them off makes nothing. A
// gate-again and a shadow make it through the same call as a run
// (Driver.appleBuildTools). What is made and refused, case by case, is
// policy's TestARunMakesTemporaryItemsOrTakesTheUsersOwnAndRefusesTheRest.
func TestARunWithAppleBuildToolsMakesTemporaryItemsBeforeItsClaim(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		on      bool
		plant   func(t *testing.T, saves string) error
		refused string
	}{
		{"made where nothing stands", true, nil, ""},
		{"a folder of the user's own", true, func(_ *testing.T, saves string) error { return os.Mkdir(saves, 0o750) }, ""},
		{"a file", true, func(_ *testing.T, saves string) error { return os.WriteFile(saves, nil, 0o600) }, "is no folder"},
		{"a link", true, func(_ *testing.T, saves string) error { return os.Symlink(saves+"-elsewhere", saves) }, "is a link"},
		{"a folder of another owner", true, func(t *testing.T, saves string) error {
			if os.Getuid() != 0 {
				t.Skip("only root can give a test's folder another owner; policy's row plays one")
			}
			if err := os.Mkdir(saves, 0o700); err != nil {
				return err
			}
			return os.Chown(saves, 1, 1)
		}, "is a folder of another user's"},
		{"off", false, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			temp := userTemp(t)
			saves := filepath.Join(temp, "TemporaryItems")
			if c.plant != nil {
				if err := c.plant(t, saves); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.Lstat(saves)
			s := newScratch(t, nil)
			if c.on {
				s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + "apple_build_tools = true\n"}, "Apple's build tools on")
			}
			s.driver.appleTools = func() (policy.AppleTools, error) { return policy.AppleTools{Temp: temp}, nil }
			tk := s.ticket(goodBody)
			res, err := s.driver.Run(s.ctx, tk.ID)
			after, lerr := os.Lstat(saves)
			switch {
			case c.refused != "":
				if err == nil || !strings.Contains(err.Error(), "was not claimed: policy: Apple's build tools are on, and "+saves+" "+c.refused) {
					t.Errorf("want a refusal before the claim saying it %s, got %v", c.refused, err)
				}
				if res.Status != "" || len(s.runs()) != 0 || s.session.launched != 0 || s.read(tk.ID).Status != ticket.StatusReady {
					t.Errorf("a refused run claimed or started something: %+v", res)
				}
				if lerr != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
					t.Errorf("what stood at TemporaryItems was not left as it was: %v, %v", after, lerr)
				}
				if _, err := os.Lstat(saves + "-elsewhere"); err == nil {
					t.Error("a folder was made through the link")
				}
			case err != nil || res.Status != ticket.StatusInReview:
				t.Fatalf("Run: %+v, %v", res, err)
			case !c.on:
				if lerr == nil {
					t.Errorf("a run with Apple's build tools off made %s", saves)
				}
			case lerr != nil || !after.IsDir():
				t.Errorf("TemporaryItems is not a folder after the run: %v, %v", after, lerr)
			case before == nil && after.Mode().Perm() != 0o700:
				t.Errorf("TemporaryItems was made with mode %v, want 0700", after.Mode().Perm())
			case before != nil && (!os.SameFile(before, after) || after.Mode() != before.Mode()):
				t.Errorf("the user's own TemporaryItems was not taken as it was: %v, then %v", before.Mode(), after.Mode())
			}
		})
	}
}

// A run of a Builder whose charter turns on Apple's build tools resolves the
// user's temp folder before its claim and warns, naming the paths opened, the
// two promises weakened, the folders shared with the user's own Apple
// builds, and the Xcode known to work; hands them to its launch and its gate;
// keeps the paths on its record; and its comment at in_review and its pull
// request's body say it, the body naming no place on the machine. Where the
// folder cannot be resolved the run is refused before its claim. A Builder whose
// charter leaves it off asks for nothing and says nothing of it. What the
// launch and a stage open is claudecode's
// TestALaunchWithAppleBuildToolsOpensTheirFoldersAndFoundationsHome and
// gate's TestAGateStageWithAppleBuildToolsOpensTheirFoldersAndSaysSo.
func TestARunWithAppleBuildToolsSaysAndKeepsWhatItOpens(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		on, fails bool
	}{{"on", true, false}, {"unresolved", true, true}, {"off", false, false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			apple := policy.AppleTools{Temp: userTemp(t)}
			s := newScratch(t, nil)
			if c.on {
				s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + "apple_build_tools = true\n"}, "Apple's build tools on")
			}
			asked := 0
			s.driver.appleTools = func() (policy.AppleTools, error) {
				asked++
				if c.fails {
					return policy.AppleTools{}, errors.New("policy: Apple's build tools are on, and the user's temp folder, DARWIN_USER_TEMP_DIR, cannot be asked for")
				}
				return apple, nil
			}
			handed := &gateHanded{gate: s.driver.Gate}
			s.driver.Gate = handed
			tk := s.ticket(goodBody)
			res, err := s.driver.Run(s.ctx, tk.ID)
			if c.fails {
				if err == nil || !strings.Contains(err.Error(), "was not claimed: policy: Apple's build tools are on, and the user's temp folder, DARWIN_USER_TEMP_DIR, cannot be asked for") {
					t.Errorf("want a refusal before the claim, got %v", err)
				}
				if res.Status != "" || len(s.runs()) != 0 || s.session.launched != 0 || s.read(tk.ID).Status != ticket.StatusReady {
					t.Errorf("a refused run claimed or started something: %+v", res)
				}
				return
			}
			if err != nil || res.Status != ticket.StatusInReview {
				t.Fatalf("Run: %+v, %v", res, err)
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil {
				t.Fatal(err)
			}
			got := s.read(tk.ID)
			comment := got.Comments[len(got.Comments)-1].Text
			body := s.host.opened[0].Body
			said := policy.AppleToolsSaid(func(name string) string { return name })
			inBody := policy.AppleToolsSaid(func(name string) string { return "`" + name + "`" })
			if !c.on {
				if asked != 0 || rec.AppleBuildTools != nil || s.session.spec.Apple.On() || handed.spec.Apple.On() || strings.Contains(strings.Join(res.Warnings, "\n")+comment+body, "apple_build_tools") {
					t.Errorf("a run with Apple's build tools off: asked %d, record %v, warnings %q, comment %q", asked, rec.AppleBuildTools, res.Warnings, comment)
				}
				return
			}
			if asked != 1 || !slices.Contains(res.Warnings, apple.Warning()) {
				t.Errorf("asked %d times; the warnings %q lack %q", asked, res.Warnings, apple.Warning())
			}
			if s.session.spec.Apple != apple || handed.spec.Apple != apple {
				t.Errorf("the launch is handed %+v and the gate %+v, want %+v", s.session.spec.Apple, handed.spec.Apple, apple)
			}
			if !slices.Equal(rec.AppleBuildTools, apple.Openings()) {
				t.Errorf("the record keeps %v, want %v", rec.AppleBuildTools, apple.Openings())
			}
			if !strings.Contains(comment, "\n"+said+".") {
				t.Errorf("the comment at in_review does not say %q: %q", said, comment)
			}
			if !strings.Contains(body, "- "+inBody+"\n") || strings.Contains(body, apple.Temp) {
				t.Errorf("the pull request's body lacks the line, or names the temp folder:\n%s", body)
			}
			for _, words := range []string{"a gate stage's temp folders are its own", "shared with the user's own Apple builds, which run outside any boundary", "known to work with Xcode 27.2"} {
				if !strings.Contains(apple.Warning(), words) || !strings.Contains(comment, words) || !strings.Contains(body, words) {
					t.Errorf("the run's warning, its comment, or its pull request's body does not say %q", words)
				}
			}
		})
	}
}
