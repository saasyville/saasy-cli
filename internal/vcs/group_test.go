package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fake is what a fake git does for one command: print out and exit with
// status, or, with sh set, run that shell script.
type fake struct {
	out    string
	status int
	sh     string
}

// faked is one git command as the package built it, before fakeGit swapped
// it: its arguments, whether it starts in a process group of its own, and
// its environment.
type faked struct {
	args  []string
	group bool
	env   []string
}

// fakeGit swaps, through observe, every git the package starts for a shell
// that does what answer says for the command's arguments, so that no git
// runs, and returns the commands as the package built them. The version check
// runs git before any call: a machine with no usable git skips.
func fakeGit(t *testing.T, answer func(args []string) fake) *[]faked {
	t.Helper()
	if err := requireGit(); err != nil {
		t.Skipf("the version check runs git before any call: %v", err)
	}
	seen := &[]faked{}
	observe = func(cmd *exec.Cmd) {
		*seen = append(*seen, faked{args: slices.Clone(cmd.Args), group: cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid, env: slices.Clone(cmd.Env)})
		f := answer(cmd.Args)
		script := `printf '%s' "$1"; exit "$2"`
		if f.sh != "" {
			script = f.sh
		}
		cmd.Path, cmd.Err, cmd.Env = "/bin/sh", nil, nil
		cmd.Args = []string{"sh", "-c", script, "sh", f.out, strconv.Itoa(f.status)}
	}
	t.Cleanup(func() { observe = nil })
	return seen
}

// fakeRepo is a Builder's repository at paths no git is run in.
func fakeRepo(t *testing.T) BuilderRepo {
	dir := t.TempDir()
	return BuilderRepo{Builder: "api", Remote: "/srv/git/api.git", Checkout: filepath.Join(dir, "checkout"), Clone: filepath.Join(dir, "builders", "api", "00000000-0000-4000-8000-000000000001")}
}

// collectable is fakeRepo with its clone's git folder made, empty, which
// Collect looks at before any git (gitFolderHeld).
func collectable(t *testing.T) BuilderRepo {
	r := fakeRepo(t)
	gitFolder(t, r.Clone)
	return r
}

// gitFolder makes an empty git folder in the clone at dir.
func gitFolder(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
}

const (
	fakeTip    = "0123456789abcdef0123456789abcdef01234567"
	fakeBase   = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	fakeBranch = "agent/api/ex-3f9a1c2"
)

// Through observe, with no git, the salvage's form of the repository starts
// its push through an Origin, its collect's comparison of the work tree, and
// its gate's reading of the changes, each in a process group of its own.
func TestTheSalvagesPushByOriginAndItsDiffsAreInAGroupOfTheirOwn(t *testing.T) {
	seen := fakeGit(t, func(args []string) fake {
		if slices.Contains(args, "rev-parse") {
			return fake{out: fakeTip + "\n"}
		}
		return fake{}
	})
	r := fakeRepo(t)
	r.OwnGroup = true
	r.Origin = func(context.Context) (Reach, error) {
		return Reach{URL: "https://github.com/org/api.git", Header: "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dG9r"}, nil
	}
	c := Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip}
	if err := r.Push(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cloneChanges(t.Context(), fakeTip); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Changes(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	ran := map[string]bool{}
	for _, call := range *seen {
		if !call.group {
			t.Errorf("in the salvage, %q is in its caller's group", call.args)
		}
		for _, sub := range []string{"push", "read-tree", "status", "diff-tree"} {
			ran[sub] = ran[sub] || slices.Contains(call.args, sub)
		}
	}
	if len(ran) != 4 || slices.Contains([]bool{ran["push"], ran["read-tree"], ran["status"], ran["diff-tree"]}, false) {
		t.Errorf("the salvage's git seen: %v", ran)
	}
}

// Through fakeGit, a round's branch, whose From names the commit it
// continued, is pushed with a lease on that commit beside its refspec, and
// git's word that the lease did not hold, its own check's or the server's, is
// a LeaseRefusedError naming the branch and the commit; any other refusal is
// said as before, and a branch with no From is pushed with no lease.
func TestARoundsPushCarriesItsLeaseWithNoGit(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	lease := "--force-with-lease=refs/heads/" + fakeBranch + ":" + fakeFrom
	for _, c := range []struct {
		name, from, stderr string
		leased             bool
	}{
		{"pushed", fakeFrom, "", false},
		{"its branch deleted or moved at origin", fakeFrom, " ! [rejected]        " + fakeTip + " -> " + fakeBranch + " (stale info)\nerror: failed to push some refs to 'origin'", true},
		{"its branch moved as origin updated it", fakeFrom, " ! [remote rejected] " + fakeTip + " -> " + fakeBranch + " (incorrect old value provided)\nerror: failed to push some refs to 'origin'", true},
		{"refused by a hook", fakeFrom, " ! [remote rejected] " + fakeTip + " -> " + fakeBranch + " (pre-receive hook declined)\nerror: failed to push some refs to 'origin'", false},
		{"a new run's", "", "", false},
	} {
		seen := fakeGit(t, func(args []string) fake {
			switch {
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "push") && c.stderr != "":
				return fake{sh: `printf '%s\n' "$1" >&2; exit 1`, out: c.stderr}
			case slices.Contains(args, "ls-remote"):
				// Origin asked after a refusal in other words: the branch where
				// the lease expects it.
				return fake{out: fakeFrom + "\trefs/heads/" + fakeBranch + "\n"}
			}
			return fake{}
		})
		err := fakeRepo(t).Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: c.from}, Tip: fakeTip})
		var leased *LeaseRefusedError
		var pushed []string
		for _, call := range *seen {
			if slices.Contains(call.args, "push") {
				pushed = call.args
			}
		}
		switch {
		case slices.Contains(pushed, lease) != (c.from != "") || !slices.Contains(pushed, fakeTip+":refs/heads/"+fakeBranch):
			t.Errorf("%s: pushed %q", c.name, pushed)
		case errors.As(err, &leased) != c.leased || (c.stderr == "") != (err == nil):
			t.Errorf("%s: %v", c.name, err)
		case c.leased && (leased.Branch != fakeBranch || leased.From != fakeFrom || !strings.Contains(err.Error(), "origin no longer holds "+fakeBranch+" at fedcba9876, the commit the round continued")):
			t.Errorf("%s: %+v, %v", c.name, leased, err)
		case !c.leased && err != nil && !strings.Contains(err.Error(), "pre-receive hook declined"):
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Through fakeGit, a leased push refused in words leaseLost does not know has
// origin asked once where the branch is, and is a LeaseRefusedError where
// origin holds it elsewhere or not at all; and a tip that does not descend
// from From is refused before any push and any ask, so the lease never
// forces.
func TestALeasedPushIsToldByOriginAndNeverForces(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	for _, c := range []struct {
		name, origin string
		descends     bool
		said         string
	}{
		{"origin holding it elsewhere", "1111111111111111111111111111111111111111\trefs/heads/" + fakeBranch + "\n", true, "origin no longer holds " + fakeBranch + " at fedcba9876"},
		{"origin holding it not at all", "", true, "origin no longer holds " + fakeBranch + " at fedcba9876"},
		{"its tip not descended from From", "", false, "it does not descend from fedcba9876, the commit the round continued"},
	} {
		var pushed, asked bool
		fakeGit(t, func(args []string) fake {
			switch {
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "merge-base") && !c.descends:
				return fake{status: 1}
			case slices.Contains(args, "push"):
				pushed = true
				return fake{sh: `printf '%s\n' "$1" >&2; exit 1`, out: "error: the server says no in words of its own"}
			case slices.Contains(args, "ls-remote"):
				asked = true
				return fake{out: c.origin}
			}
			return fake{}
		})
		err := fakeRepo(t).Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeFrom}, Tip: fakeTip})
		var leased *LeaseRefusedError
		if !strings.Contains(fmt.Sprint(err), c.said) || errors.As(err, &leased) != c.descends || pushed != c.descends || asked != c.descends {
			t.Errorf("%s: %v; pushed %v, origin asked %v", c.name, err, pushed, asked)
		}
	}
}

// Through fakeGit, a leased push refused in words leaseLost does not know,
// origin then answering the branch at the tip, or failing to answer, says the
// push's own error and never a LeaseRefusedError, since nothing shows the
// lease lost; and a descent the checkout cannot judge, merge-base
// --is-ancestor exiting with a code other than 1, refuses the push before any
// push and any ask.
func TestALeasedPushsOwnErrorStandsWhereOriginShowsNoLeaseLost(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	const own = "error: the server says no in words of its own"
	for _, c := range []struct {
		name, origin           string
		originStatus, ancestor int
		said                   string
		pushed                 bool
	}{
		{"origin at the tip", fakeTip + "\trefs/heads/" + fakeBranch + "\n", 0, 0, "pushing " + fakeBranch + " to /srv/git/api.git: " + own, true},
		{"origin's answer failing", "", 128, 0, "pushing " + fakeBranch + " to /srv/git/api.git: " + own, true},
		{"a descent the checkout cannot judge", "", 0, 128, "checking " + fakeBranch + " at 0123456789 against the commit the round continued, fedcba9876", false},
	} {
		var pushed, asked bool
		fakeGit(t, func(args []string) fake {
			switch {
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "merge-base"):
				return fake{status: c.ancestor}
			case slices.Contains(args, "push"):
				pushed = true
				return fake{sh: `printf '%s\n' "$1" >&2; exit 1`, out: own}
			case slices.Contains(args, "ls-remote"):
				asked = true
				return fake{out: c.origin, status: c.originStatus}
			}
			return fake{}
		})
		err := fakeRepo(t).Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeFrom}, Tip: fakeTip})
		var leased *LeaseRefusedError
		if err == nil || !strings.Contains(err.Error(), c.said) || errors.As(err, &leased) || pushed != c.pushed || asked != c.pushed {
			t.Errorf("%s: %v; pushed %v, origin asked %v", c.name, err, pushed, asked)
		}
	}
}

// Through fakeGit, a shadow's continued push refused in words leaseLost does
// not know has origin asked for the shadow's own branch by its name, which a
// ticket's branches' list never holds: moved or gone, a LeaseRefusedError;
// still at the commit it continued, the push's own error, git's words kept.
func TestAShadowsLeasedPushIsToldByOriginAskedForItsOwnBranch(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	const own = "error: the server says no in words of its own"
	branch := ShadowPrefix + "api/ex-3f9a1c2"
	for _, c := range []struct {
		name, origin string
		leased       bool
	}{
		{"moved", "1111111111111111111111111111111111111111\trefs/heads/" + branch + "\n", true},
		{"gone", "", true},
		{"where it continued", fakeFrom + "\trefs/heads/" + branch + "\n", false},
	} {
		var asked []string
		fakeGit(t, func(args []string) fake {
			switch {
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "push"):
				return fake{sh: `printf '%s\n' "$1" >&2; exit 1`, out: own}
			case slices.Contains(args, "ls-remote"):
				asked = args
				return fake{out: c.origin}
			}
			return fake{}
		})
		r := fakeRepo(t)
		r.Prefix = ShadowPrefix
		err := r.Push(t.Context(), Collected{Branch: Branch{Name: branch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeFrom}, Tip: fakeTip})
		var leased *LeaseRefusedError
		if errors.As(err, &leased) != c.leased || !c.leased && (err == nil || !strings.Contains(err.Error(), own)) || !slices.Contains(asked, "refs/heads/"+branch) {
			t.Errorf("%s: %v; origin asked %q", c.name, err, asked)
		}
	}
}

// Through fakeGit, a new run's push, a round's, and a shadow's each give git
// the three settings that keep a push to one commit on one branch, no flag
// that sends tags or forces, and exactly one refspec, the tip to the branch.
func TestEveryPushIsOneCommitToOneBranchWithNoGit(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	shadowBranch := ShadowPrefix + "api/ex-3f9a1c2"
	for _, c := range []struct {
		name, branch, prefix, from string
	}{
		{"a new run's", fakeBranch, "", ""},
		{"a round's", fakeBranch, "", fakeFrom},
		{"a shadow's", shadowBranch, ShadowPrefix, ""},
	} {
		seen := fakeGit(t, func(args []string) fake {
			if slices.Contains(args, "rev-parse") {
				return fake{out: fakeTip + "\n"}
			}
			return fake{}
		})
		r := fakeRepo(t)
		r.Prefix = c.prefix
		if err := r.Push(t.Context(), Collected{Branch: Branch{Name: c.branch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: c.from}, Tip: fakeTip}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var pushed []string
		for _, call := range *seen {
			if slices.Contains(call.args, "push") {
				pushed = call.args
			}
		}
		at := slices.Index(pushed, "push")
		if at < 0 {
			t.Fatalf("%s: no push was started", c.name)
		}
		for _, setting := range []string{"push.recurseSubmodules=no", "push.gpgSign=false", "push.followTags=false"} {
			i := slices.Index(pushed[:at], setting)
			if i < 1 || pushed[i-1] != "-c" {
				t.Errorf("%s: git was not given -c %s: %q", c.name, setting, pushed)
			}
		}
		var positional []string
		for _, arg := range pushed[at+1:] {
			if slices.Contains([]string{"--tags", "--follow-tags", "--force", "-f"}, arg) {
				t.Errorf("%s: the push carries %s: %q", c.name, arg, pushed)
			}
			if !strings.HasPrefix(arg, "-") {
				positional = append(positional, arg)
			}
		}
		if want := []string{"origin", fakeTip + ":refs/heads/" + c.branch}; !slices.Equal(positional, want) {
			t.Errorf("%s: the push names %q, want %q and one refspec alone", c.name, positional, want)
		}
	}
}

// Through fakeGit, a branch with no verified ref is refused, saying to collect
// it first, and no push is started.
func TestABranchCollectHasNotVerifiedIsNotPushedWithNoGit(t *testing.T) {
	seen := fakeGit(t, func(args []string) fake {
		if slices.Contains(args, "rev-parse") {
			return fake{status: 1}
		}
		return fake{}
	})
	err := fakeRepo(t).Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip})
	if err == nil || !strings.Contains(err.Error(), "refusing to push "+fakeBranch+": Collect has not verified it since the branch was created; collect the branch first") {
		t.Errorf("a branch with no verified ref: %v", err)
	}
	for _, call := range *seen {
		if slices.Contains(call.args, "push") || slices.Contains(call.args, "ls-remote") {
			t.Errorf("%q was started for a branch with no verified ref", call.args)
		}
	}
}

// Each of Collect's four refusals of a branch's commits returns the tip it
// refused, and verifies nothing, with no git run. git is not asked whether
// the tip is origin's, so a stand-in that answers every merge-base yes still
// has it named.
func TestEachRefusalOfCollectNamesItsTipWithNoGit(t *testing.T) {
	onBranch := "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + fakeTip + "\tHEAD\n" + fakeTip + "\trefs/heads/" + fakeBranch + "\n"
	for _, c := range []struct {
		refusal error
		change  func(args []string) (fake, bool)
	}{
		{ErrWrongBranch, func(args []string) (fake, bool) {
			return fake{out: "ref: refs/heads/side\tHEAD\n" + fakeTip + "\tHEAD\n"}, slices.Contains(args, "ls-remote")
		}},
		{ErrNotDescended, func(args []string) (fake, bool) { return fake{status: 1}, slices.Contains(args, "merge-base") }},
		{ErrNoChanges, func(args []string) (fake, bool) {
			return fake{out: "the same tree\n"}, strings.HasSuffix(args[len(args)-1], "^{tree}")
		}},
		{ErrTrailer, func(args []string) (fake, bool) {
			return fake{out: fakeTip + "\n"}, slices.Contains(args, "--reverse")
		}},
	} {
		var verified bool
		fakeGit(t, func(args []string) fake {
			last := args[len(args)-1]
			if f, ok := c.change(args); ok {
				return f
			}
			switch {
			case slices.Contains(args, "update-ref") && !slices.Contains(args, "-d"):
				verified = true
			case slices.Contains(args, "ls-remote"):
				return fake{out: onBranch}
			case strings.HasSuffix(last, "^{tree}"):
				return fake{out: last[:8] + "\n"}
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "--reverse"):
				return fake{out: fakeTip + "\nex-3f9a1c2\n"}
			case slices.Contains(args, "-1"):
				return fake{out: "a subject\n"}
			}
			return fake{}
		})
		got, err := collectable(t).Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase})
		if !errors.Is(err, c.refusal) || got.Refused != fakeTip || got.Tip != "" || verified {
			t.Errorf("%v: Collect = %+v, %v; verified %v", c.refusal, got, err, verified)
		}
	}
}

// Through fakeGit, a refusal of Collect's names the commit it refused whatever
// origin holds, since the judgement reads the name, the record's
// refused_commit, to know that Collect refused at all. A tip, or a clone's
// HEAD on another branch, that git answers is an ancestor of the base, for a
// new run, or of From, for a round, is named as new work is; so is a round's
// tip past From, and a HEAD the checkout does not hold. A clone on another
// branch at the base names none.
func TestARefusalNamesTheCommitItRefusedWhateverOriginHoldsWithNoGit(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	onBranch := "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + fakeTip + "\tHEAD\n" + fakeTip + "\trefs/heads/" + fakeBranch + "\n"
	onSide := "ref: refs/heads/side\tHEAD\n" + fakeTip + "\tHEAD\n"
	for _, c := range []struct {
		name, from, clone string
		// ancestors are the pairs "<a> <b>" git answers a is an ancestor of b
		// for, and no other.
		ancestors []string
		// unheld is a tip the daemon checkout does not hold.
		unheld  bool
		trailer string
		refusal error
		named   string
	}{
		{"a new run's branch reset to an earlier commit of the base branch", "", onBranch, []string{fakeTip + " " + fakeBase}, false, "ex-3f9a1c2", ErrNotDescended, fakeTip},
		{"a round's branch reset to an earlier commit of the branch it continued", fakeFrom, onBranch, []string{fakeBase + " " + fakeTip, fakeTip + " " + fakeFrom}, false, "ex-3f9a1c2", ErrNotDescended, fakeTip},
		{"a round's commit past From with no trailer", fakeFrom, onBranch, []string{fakeBase + " " + fakeTip, fakeFrom + " " + fakeTip}, false, "", ErrTrailer, fakeTip},
		{"a clone on another branch at a commit of the base branch", "", onSide, []string{fakeTip + " " + fakeBase}, false, "ex-3f9a1c2", ErrWrongBranch, fakeTip},
		{"a clone on another branch at a commit the checkout does not hold", "", onSide, nil, true, "ex-3f9a1c2", ErrWrongBranch, fakeTip},
		{"a clone on another branch at the base", "", "ref: refs/heads/side\tHEAD\n" + fakeBase + "\tHEAD\n", nil, false, "ex-3f9a1c2", ErrWrongBranch, ""},
	} {
		fakeGit(t, func(args []string) fake {
			last := args[len(args)-1]
			switch {
			case slices.Contains(args, "ls-remote"):
				return fake{out: c.clone}
			case slices.Contains(args, "merge-base") && slices.Contains(c.ancestors, args[len(args)-2]+" "+last):
				return fake{}
			case slices.Contains(args, "merge-base"):
				return fake{status: 1}
			case strings.HasSuffix(last, "^{tree}"):
				return fake{out: last[:8] + "\n"}
			case last == fakeTip+"^{commit}" && c.unheld:
				return fake{status: 1}
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "--reverse"):
				return fake{out: fakeTip + "\n" + c.trailer + "\n"}
			case slices.Contains(args, "-1"):
				return fake{out: "a subject\n"}
			}
			return fake{}
		})
		got, err := collectable(t).Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: c.from})
		if !errors.Is(err, c.refusal) || got.Refused != c.named || got.Tip != "" {
			t.Errorf("%s: Collect = %+v, %v; want %v, %q named", c.name, got, err, c.refusal, c.named)
		}
	}
}

// lingering is a shell command for a child that goes on while the file alive
// is there and ends by itself within a moment once it is gone, which the end
// of the test's temp directory sees to: a child a row finds still going is
// left to end so, never killed by a number that may by then be another
// process's.
func lingering(alive string) string {
	return `(while [ -e '` + alive + `' ]; do sleep 0.05; done)`
}

// aliveFile is a file in a temp directory of the test's own, for lingering.
func aliveFile(t *testing.T) string {
	t.Helper()
	alive := filepath.Join(t.TempDir(), "alive")
	if err := os.WriteFile(alive, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return alive
}

// The sweep's question of an earlier clone (TipsOf) starts its git in a
// process group of its own, so the end of its context, the caller's bound,
// stops what the git started in the clone too, here a child that would go
// on; and its refusal of a name says "or", since either part refuses it. A
// child still going after a second fails the row and is not killed by its
// number.
func TestTheSweepsQuestionIsInAGroupOfItsOwn(t *testing.T) {
	r := fakeRepo(t)
	for _, c := range [][2]string{{"not-a-run", fakeBranch}, {"00000000-0000-4000-8000-000000000002", "main"}} {
		if _, err := r.TipsOf(t.Context(), c[0], c[1]); err == nil || !strings.Contains(err.Error(), "the first is not a run's ID, or the second not a branch of builder api") {
			t.Errorf("%q: %v", c, err)
		}
	}
	pidFile := filepath.Join(t.TempDir(), "child")
	alive := aliveFile(t)
	gitFolder(t, filepath.Join(filepath.Dir(r.Clone), "00000000-0000-4000-8000-000000000002"))
	seen := fakeGit(t, func([]string) fake { return fake{sh: lingering(alive) + ` & echo $! > '` + pidFile + `'; wait`} })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := r.TipsOf(ctx, "00000000-0000-4000-8000-000000000002", fakeBranch)
		done <- err
	}()
	var child int
	for until := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		child, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	if child == 0 {
		t.Fatal("the stand-in git did not start its child")
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("a question cut short is not an error")
	}
	gone := false
	for until := time.Now().Add(time.Second); !gone && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		gone = syscall.Kill(child, 0) != nil
	}
	if len(*seen) != 1 || !(*seen)[0].group || !slices.Contains((*seen)[0].args, "ls-remote") || !gone {
		t.Errorf("the question's git %+v; its child gone %v after its context ended", *seen, gone)
	}
}
