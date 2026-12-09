//go:build integration

package vcs

import (
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

func TestCollectAcceptsACleanBranch(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, ".gitignore"), "build/\n")
	testutil.Git(t, f.repo.Clone, "add", ".gitignore")
	first := f.builderCommit(t, "one.txt", "first change", trailer(fixtureTicket))
	// A trailer the builder adds on its own is left alone.
	second := f.builderCommit(t, "two.txt", "second change\n\nWith a body.", "Co-Authored-By: Model <m@example.invalid>\n"+trailer(fixtureTicket))

	// Ignored by the tree's .gitignore, and linked in by the runner and
	// listed in the clone's info/exclude: neither is uncommitted work.
	write(t, filepath.Join(f.repo.Clone, "build", "out.bin"), "artifact\n")
	write(t, filepath.Join(f.repo.Clone, ".claude", "skills", "saasy-ticket", "SKILL.md"), "linked by the runner\n")
	write(t, filepath.Join(f.repo.Clone, ".git", "info", "exclude"), ".claude/skills/\n")

	got, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if got.Tip != second || got.Branch != br {
		t.Errorf("Collected = %+v, want tip %s on %+v", got, second, br)
	}
	if len(got.Commits) != 2 || got.Commits[0] != first || got.Commits[1] != second {
		t.Errorf("Commits = %v, want [%s %s] oldest first", got.Commits, first, second)
	}
	if tip := rev(t, f.repo.Checkout, verifiedRef+br.Name); tip != second {
		t.Errorf("%s%s = %s, want the collected tip %s", verifiedRef, br.Name, tip, second)
	}
}

// A dirty clone is collected, its commits verified and pushable, and the
// paths its work tree holds beyond them listed: modified, deleted, and
// untracked.
func TestADirtyCloneIsCollectedAndSaid(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	tip := f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	write(t, filepath.Join(f.repo.Clone, "work.txt"), "edited after the commit\n")
	write(t, filepath.Join(f.repo.Clone, "forgotten.go"), "package forgotten\n")
	if err := os.Remove(filepath.Join(f.repo.Clone, "README.md")); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Collect(t.Context(), br)
	if err != nil || got.Tip != tip || len(got.Commits) != 1 {
		t.Fatalf("Collect: %+v, %v", got, err)
	}
	if want := []string{"README.md", "work.txt", "forgotten.go"}; !slices.Equal(got.Uncommitted, want) {
		t.Errorf("the uncommitted paths: %q, want %q", got.Uncommitted, want)
	}
	if err := f.repo.Push(t.Context(), got); err != nil {
		t.Errorf("a dirty clone's verified branch is pushed: %v", err)
	}
}

// Collect refuses a branch with no commits, one not descended from base, and a
// commit without the trailer, each with a distinct message; a work tree with
// uncommitted changes and no commit of its own is still a branch with no
// commits, and says what it left.
func TestCollectRefusals(t *testing.T) {
	cases := []struct {
		name string
		// spoil plays the builder after Branch.
		spoil func(t *testing.T, f fixture, br Branch)
		want  error
		says  string
	}{
		{"work done but never committed", func(t *testing.T, f fixture, br Branch) {
			write(t, filepath.Join(f.repo.Clone, "work.txt"), "never committed\n")
		}, ErrNoCommits, "it left uncommitted ?? work.txt"},
		{"history replaced by an unrelated root", func(t *testing.T, f fixture, br Branch) {
			root := testutil.GitOut(t, f.repo.Clone, "commit-tree", "HEAD^{tree}", "-m", "rewritten", "-m", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "update-ref", "refs/heads/"+br.Name, root)
		}, ErrNotDescended, "not built on"},
		{"commit without the trailer", func(t *testing.T, f fixture, br Branch) {
			f.builderCommit(t, "one.txt", "good commit", trailer(fixtureTicket))
			f.builderCommit(t, "two.txt", "forgot the trailer")
		}, ErrTrailer, "has no trailer"},
		{"trailer text that is not a trailer", func(t *testing.T, f fixture, br Branch) {
			f.builderCommit(t, "one.txt", "mentions "+trailer(fixtureTicket)+" in the subject", "A body paragraph that ends the message.")
		}, ErrTrailer, "has no trailer"},
		{"another ticket's trailer", func(t *testing.T, f fixture, br Branch) {
			f.builderCommit(t, "one.txt", "wrong ticket", trailer(otherTicket))
		}, ErrTrailer, "carries the trailer Saasy-Ticket with the value `" + otherTicket + "`"},
		{"clone left on another branch", func(t *testing.T, f fixture, br Branch) {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "-b", "side")
			f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
		}, ErrWrongBranch, "it is on `side`,"},
		{"clone left on a detached HEAD", func(t *testing.T, f fixture, br Branch) {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "--detach")
		}, ErrWrongBranch, "detached HEAD"},
		{"clone left on an unborn branch", func(t *testing.T, f fixture, br Branch) {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "--orphan", "blank")
		}, ErrWrongBranch, "a branch with no commits"},
		{"no commits at all", func(t *testing.T, f fixture, br Branch) {}, ErrNoCommits, "still at its base"},
		{"commits that cancel out", func(t *testing.T, f fixture, br Branch) {
			f.builderCommit(t, "scratch.txt", "add a file", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "rm", "-q", "scratch.txt")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "remove it again", "-m", trailer(fixtureTicket))
		}, ErrNoChanges, "pull request would be empty"},
	}
	sentinels := []error{ErrNotDescended, ErrTrailer, ErrWrongBranch, ErrNoCommits, ErrNoChanges}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br := f.branch(t)
			c.spoil(t, f, br)

			got, err := f.repo.Collect(t.Context(), br)
			if err == nil {
				t.Fatalf("Collect accepted the branch: %+v", got)
			}
			for _, s := range sentinels {
				if errors.Is(err, s) != (s == c.want) {
					t.Errorf("errors.Is(err, %q) = %v; err: %v", s, errors.Is(err, s), err)
				}
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("want the message to say %q, got: %v", c.says, err)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused branch must not be marked verified in the checkout")
			}
			// Whatever the clone holds, Push sends nothing Collect refused.
			tip := br.Base
			if out, err := exec.Command("git", "-C", f.repo.Clone, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Output(); err == nil {
				tip = strings.TrimSpace(string(out))
			}
			if perr := f.repo.Push(t.Context(), Collected{Branch: br, Tip: tip}); perr == nil {
				t.Error("Push must refuse a tip that Collect did not accept")
			}
		})
	}
}

// A round's Collect verifies its branch from the base as a new run's, the
// earlier run's commit with the round's, and the round's own commits beyond
// the commit it continued; what it verified is every commit from the base, as
// Recollect lists them. Its push is a fast-forward of the branch at origin,
// and no force. The earlier commit carries the trailer, as every commit a run
// pushed does.
func TestARoundsCommitsAreVerifiedFromTheCommitItContinued(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	round := f.continued(t, br, earlier)
	first := f.builderCommit(t, "round-one.txt", "answer the review", trailer(fixtureTicket))
	second := f.builderCommit(t, "round-two.txt", "and the rest", trailer(fixtureTicket))

	got, err := f.repo.Collect(t.Context(), round)
	if err != nil || got.Tip != second || !slices.Equal(got.Commits, []string{earlier, first, second}) || got.Branch != round {
		t.Fatalf("Collect = %+v, %v; want %s, %s, and %s verified", got, err, earlier, first, second)
	}
	if again, err := f.repo.Recollect(t.Context(), round, second); err != nil || !slices.Equal(again.Commits, got.Commits) {
		t.Errorf("Recollect = %+v, %v; want the commits Collect verified", again, err)
	}
	if err := f.repo.Push(t.Context(), got); err != nil {
		t.Fatalf("the round's push: %v", err)
	}
	if at := rev(t, f.remote, "refs/heads/"+br.Name); at != second {
		t.Errorf("origin holds %s at %s, want %s", br.Name, at, second)
	}
	// The same branch collected as a new run's verifies the same commits:
	// From narrows what passes, and never widens it.
	if again, err := f.repo.Collect(t.Context(), Branch{Name: br.Name, Ticket: fixtureTicket, Base: br.Base}); err != nil || !slices.Equal(again.Commits, got.Commits) {
		t.Errorf("the branch as a new run's: %+v, %v", again, err)
	}
}

// A round is held to all a new run's branch is held to, from its base. A
// round whose commits revert the earlier run's work, the tip's tree the
// base's, is refused as a branch that as a whole changes nothing, though it
// changes the commit it continued; a round's commit with no trailer, or with
// another ticket's, is refused; and so is a round continuing a commit whose
// earlier commits carry no trailer. Each refusal names the tip, and nothing
// is verified or pushed.
func TestARoundIsHeldToWhatANewRunIs(t *testing.T) {
	for _, c := range []struct {
		name    string
		earlier []string
		spoil   func(t *testing.T, f fixture)
		want    error
		says    string
	}{
		{"commits that revert the earlier run's work", []string{"the earlier run's work", trailer(fixtureTicket)}, func(t *testing.T, f fixture) {
			testutil.Git(t, f.repo.Clone, "rm", "-q", "earlier.txt")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "take the earlier work back", "-m", trailer(fixtureTicket))
		}, ErrNoChanges, "add up to exactly the base's tree, so with this round the branch as a whole now changes nothing against its base. If the ticket needs no change, say so in a ticket comment and make no commits"},
		{"a round's commit with no trailer", []string{"the earlier run's work", trailer(fixtureTicket)}, func(t *testing.T, f fixture) {
			f.builderCommit(t, "round.txt", "answer the review")
		}, ErrTrailer, "has no trailer"},
		{"a round's commit with another ticket's trailer", []string{"the earlier run's work", trailer(fixtureTicket)}, func(t *testing.T, f fixture) {
			f.builderCommit(t, "round.txt", "answer the review", trailer(otherTicket))
		}, ErrTrailer, "carries the trailer Saasy-Ticket with the value `" + otherTicket + "`"},
		{"an earlier commit with no trailer", []string{"the earlier run's work, with no trailer"}, func(t *testing.T, f fixture) {
			f.builderCommit(t, "round.txt", "answer the review", trailer(fixtureTicket))
		}, ErrTrailer, "has no trailer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br, earlier := f.pushedRun(t, c.earlier...)
			round := f.continued(t, br, earlier)
			c.spoil(t, f)
			tip := rev(t, f.repo.Clone, "HEAD")
			got, err := f.repo.Collect(t.Context(), round)
			if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) || got.Refused != tip || got.Tip != "" {
				t.Errorf("Collect = %+v, %v; want %q, %s refused", got, err, c.says, tip)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused round is marked verified")
			}
			if err := f.repo.Push(t.Context(), Collected{Branch: round, Tip: tip}); err == nil {
				t.Error("Push sent a round Collect refused")
			}
			if at := rev(t, f.remote, "refs/heads/"+br.Name); at != earlier {
				t.Errorf("origin holds %s at %s, want %s", br.Name, at, earlier)
			}
		})
	}
}

// A round with no commit beyond the commit it continued, one whose commits
// add up to that commit's tree, and one whose tip is not built on it are
// refused, each in a round's words, and nothing of it is verified or pushed.
func TestARoundThatAddsNothingOrLeavesTheCommitItContinuedIsRefused(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, f fixture, round Branch)
		want  error
		says  string
	}{
		{"no new commit", func(t *testing.T, f fixture, round Branch) {}, ErrNoCommits, ", the commit it continued, so this round has nothing new to gate or review"},
		{"commits that cancel out", func(t *testing.T, f fixture, round Branch) {
			f.builderCommit(t, "scratch.txt", "add a file", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "rm", "-q", "scratch.txt")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "remove it again", "-m", trailer(fixtureTicket))
		}, ErrNoChanges, ", the commit it continued, so the round changes nothing"},
		{"a tip built on the base and not on the commit", func(t *testing.T, f fixture, round Branch) {
			testutil.Git(t, f.repo.Clone, "reset", "-q", "--hard", round.Base)
			f.builderCommit(t, "again.txt", "started over", trailer(fixtureTicket))
		}, ErrNotDescended, ", the commit this round continued; the round must add commits on top of the branch as it was given"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
			round := f.continued(t, br, earlier)
			c.spoil(t, f, round)
			got, err := f.repo.Collect(t.Context(), round)
			if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) || got.Tip != "" {
				t.Errorf("Collect = %+v, %v; want %q", got, err, c.says)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused round is marked verified")
			}
			if at := rev(t, f.remote, "refs/heads/"+br.Name); at != earlier {
				t.Errorf("origin holds %s at %s, want %s", br.Name, at, earlier)
			}
		})
	}
}

// A round whose session reset its branch to the base is refused as a branch
// not built on the commit the round continued, in the round's words, and not
// as a branch still at its base with nothing to gate; it names no commit,
// since a refusal never names the base, and nothing of it is verified or
// pushed.
func TestARoundResetToItsBaseIsNotBuiltOnItsCommit(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	round := f.continued(t, br, earlier)
	testutil.Git(t, f.repo.Clone, "reset", "-q", "--hard", round.Base)
	got, err := f.repo.Collect(t.Context(), round)
	says := br.Name + " at " + br.Base[:10] + " is not built on " + earlier[:10] + ", the commit this round continued; the round must add commits on top of the branch as it was given, history is never rewritten"
	if !errors.Is(err, ErrNotDescended) || errors.Is(err, ErrNoCommits) || !strings.Contains(err.Error(), says) || got.Refused != "" || got.Tip != "" {
		t.Errorf("Collect = %+v, %v; want %q, nothing refused", got, err, says)
	}
	if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
		t.Error("a refused round is marked verified")
	}
	if at := rev(t, f.remote, "refs/heads/"+br.Name); at != earlier {
		t.Errorf("origin holds %s at %s, want %s", br.Name, at, earlier)
	}
}

// A refusal names the commit it refused whatever origin holds, since the
// daemon's judgement reads the name, the record's refused_commit, to know that
// Collect refused at all. A round whose session reset its branch to an earlier
// commit of the branch it continued, between the base and the commit
// continued, and a new run whose session reset its branch to an earlier commit
// of the base branch, are refused naming that commit; so is a clone left on
// another branch at an earlier commit of the base branch, and a round's commit
// past the commit it continued, refused for its trailer.
func TestARefusalNamesTheCommitItRefusedWhateverOriginHolds(t *testing.T) {
	for _, c := range []struct {
		name string
		// spoil makes the run and plays its session, and returns the branch to
		// collect and the commit its refusal names.
		spoil func(t *testing.T, f fixture) (Branch, string)
		want  error
	}{
		{"a round reset to an earlier commit of its branch", func(t *testing.T, f fixture) (Branch, string) {
			br := f.branch(t)
			first := f.builderCommit(t, "one.txt", "the earlier run's first commit", trailer(fixtureTicket))
			from := f.builderCommit(t, "two.txt", "and its second", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "HEAD:refs/heads/"+br.Name)
			round := f.continued(t, br, from)
			testutil.Git(t, f.repo.Clone, "reset", "-q", "--hard", first)
			return round, first
		}, ErrNotDescended},
		{"a new run reset to an earlier commit of the base branch", func(t *testing.T, f fixture) (Branch, string) {
			older := rev(t, f.seed, "HEAD")
			f.advanceRemote(t, "second.txt")
			br := f.branch(t)
			testutil.Git(t, f.repo.Clone, "reset", "-q", "--hard", older)
			return br, older
		}, ErrNotDescended},
		{"a clone on another branch at an earlier commit of the base branch", func(t *testing.T, f fixture) (Branch, string) {
			older := rev(t, f.seed, "HEAD")
			f.advanceRemote(t, "second.txt")
			br := f.branch(t)
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "-b", "side", older)
			return br, older
		}, ErrWrongBranch},
		{"a round's commit past the commit it continued, with no trailer", func(t *testing.T, f fixture) (Branch, string) {
			br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
			round := f.continued(t, br, earlier)
			return round, f.builderCommit(t, "round.txt", "answer the review")
		}, ErrTrailer},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br, named := c.spoil(t, f)
			got, err := f.repo.Collect(t.Context(), br)
			if !errors.Is(err, c.want) || got.Refused != named || got.Tip != "" {
				t.Errorf("Collect = %+v, %v; want %v, %q named", got, err, c.want, named)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused branch is marked verified")
			}
		})
	}
}

// A refusal of the branch's commits returns the tip Collect fetched, and a
// clone on another branch the commit its HEAD is at, or else its ticket
// branch's, when either is a commit other than the base; a branch with no
// commits, or a clone that holds none, names none. Nothing refused is
// verified.
func TestARefusalNamesTheTipItRefused(t *testing.T) {
	head := func(t *testing.T, f fixture) string { return testutil.GitOut(t, f.repo.Clone, "rev-parse", "HEAD") }
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, f fixture, br Branch) (want string)
	}{
		{"a commit with no trailer", func(t *testing.T, f fixture, br Branch) string {
			return f.builderCommit(t, "one.txt", "forgot the trailer")
		}},
		{"history replaced", func(t *testing.T, f fixture, br Branch) string {
			root := testutil.GitOut(t, f.repo.Clone, "commit-tree", "HEAD^{tree}", "-m", "rewritten", "-m", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "update-ref", "refs/heads/"+br.Name, root)
			return root
		}},
		{"commits that cancel out", func(t *testing.T, f fixture, br Branch) string {
			f.builderCommit(t, "scratch.txt", "add a file", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "rm", "-q", "scratch.txt")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "remove it again", "-m", trailer(fixtureTicket))
			return head(t, f)
		}},
		{"work on another branch", func(t *testing.T, f fixture, br Branch) string {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "-b", "side")
			return f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
		}},
		{"work on the branch, then an unborn one", func(t *testing.T, f fixture, br Branch) string {
			tip := f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "--orphan", "blank")
			return tip
		}},
		{"a detached HEAD at the base", func(t *testing.T, f fixture, br Branch) string {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "--detach")
			return ""
		}},
		{"no commits", func(t *testing.T, f fixture, br Branch) string { return "" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br := f.branch(t)
			want := c.spoil(t, f, br)
			got, err := f.repo.Collect(t.Context(), br)
			if err == nil || got.Refused != want || got.Tip != "" {
				t.Errorf("Collect = %+v, %v; want %q refused", got, err, want)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused branch is marked verified")
			}
		})
	}
}

// Collect's refusal holds the branch its clone is on, a commit's subject, and
// a trailer's value whole, each a part of its message for the caller to cut
// once its secrets are out, to 120, 72, and 40 runes.
func TestCollectsRefusalHoldsTheBuildersWordsWhole(t *testing.T) {
	long := strings.Repeat("x", 150)
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, f fixture)
		want  Part
	}{
		{"the branch the clone is on", func(t *testing.T, f fixture) {
			testutil.Git(t, f.repo.Clone, "checkout", "-q", "-b", "side-"+long)
		}, Part{Text: "side-" + long, Max: 120}},
		{"a commit's subject", func(t *testing.T, f fixture) { f.builderCommit(t, "one.txt", "subject "+long) }, Part{Text: "subject " + long, Max: 72}},
		{"a trailer's value", func(t *testing.T, f fixture) { f.builderCommit(t, "one.txt", "work", TicketTrailer+": "+long) }, Part{Text: long, Max: 40}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br := f.branch(t)
			c.spoil(t, f)
			_, err := f.repo.Collect(t.Context(), br)
			var refusal *Refusal
			if !errors.As(err, &refusal) || !slices.Contains(refusal.Parts, c.want) || !strings.Contains(err.Error(), c.want.Text) {
				t.Errorf("the refusal: %#v, %v", refusal, err)
			}
		})
	}
}

// Every git the salvage's form of the repository starts for Collect, the
// search (EachWritten), and the push is in a process group of its own (its
// context's end stops the group: TestTheSalvagesGitIsInAGroupOfItsOwn), and a
// Collect of the repository as it is starts none so.
func TestEveryGitOfTheSalvageIsInAGroupOfItsOwn(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	var started []*exec.Cmd
	observe = func(cmd *exec.Cmd) { started = append(started, cmd) }
	t.Cleanup(func() { observe = nil })
	if _, err := f.repo.Collect(t.Context(), br); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range started {
		if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
			t.Errorf("outside the salvage, %q is in a group of its own", cmd.Args)
		}
	}
	if len(started) == 0 {
		t.Fatal("observe saw no git of Collect's")
	}
	started = nil
	salvage := *f.repo
	salvage.OwnGroup = true
	collected, err := salvage.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	if err := salvage.EachWritten(t.Context(), collected, func(Written, io.Reader) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := salvage.Push(t.Context(), collected); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, cmd := range started {
		if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
			t.Errorf("in the salvage, %q is in its caller's group", cmd.Args)
		}
		for _, sub := range []string{"ls-remote", "fetch", "status", "cat-file", "push"} {
			seen[sub] = seen[sub] || slices.Contains(cmd.Args, sub)
		}
	}
	if len(seen) != 5 || slices.Contains(slices.Collect(maps.Values(seen)), false) {
		t.Errorf("the salvage's git seen: %v", seen)
	}
}

func TestARefusalRevokesAnEarlierPass(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	collected, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	f.builderCommit(t, "late.txt", "written after the pass, with no trailer")
	if _, err := f.repo.Collect(t.Context(), br); !errors.Is(err, ErrTrailer) {
		t.Fatalf("second Collect: want ErrTrailer, got %v", err)
	}
	if err := f.repo.Push(t.Context(), collected); err == nil || !strings.Contains(err.Error(), "collect the branch first") {
		t.Errorf("Push after a refusal: want it refused, got %v", err)
	}
}

func TestCollectRefusesBranchesItDidNotMake(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	for name, bad := range map[string]Branch{
		"main":                  {Name: "main", Ticket: br.Ticket, Base: br.Base},
		"another builder":       {Name: "agent/web/" + fixtureTicket, Ticket: br.Ticket, Base: br.Base},
		"base not a commit":     {Name: br.Name, Ticket: br.Ticket, Base: "main"},
		"ticket with a newline": {Name: br.Name, Ticket: "ex-1\nx", Base: br.Base},
		// The trailer would be checked against one ticket and the push go
		// to another's branch.
		"name of another ticket": {Name: "agent/api/" + otherTicket + "-add-a-thing", Ticket: br.Ticket, Base: br.Base},
		"ticket of another name": {Name: br.Name, Ticket: otherTicket, Base: br.Base},
	} {
		if _, err := f.repo.Collect(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "refusing to collect") {
			t.Errorf("%s: want a refusal, got %v", name, err)
		}
	}
}

// The clone's info/exclude is the builder's to write. The daemon reads it
// only as a plain file: a link would be followed and a pipe would block.
func TestCollectRefusesAnExcludeFileThatIsNotPlain(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	secret := filepath.Join(t.TempDir(), "elsewhere")
	write(t, secret, "*\n")
	info := filepath.Join(f.repo.Clone, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(info, "exclude")); err != nil {
		t.Fatal(err)
	}

	_, err := f.repo.Collect(t.Context(), br)

	if err == nil || !strings.Contains(err.Error(), ".git/info/exclude is not a plain file") {
		t.Fatalf("want the linked exclude file refused, got %v", err)
	}
}

// Turning the global config off does not turn off the global attributes
// file, which git finds by its default path; local calls pin it as well.
// The second half is the control: without the pin, the attribute applies.
func TestLocalCallsIgnoreTheGlobalAttributesFile(t *testing.T) {
	testutil.RequireGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	write(t, filepath.Join(home, ".config", "git", "attributes"), "* filter=mayors\n")
	repo := testutil.GitRepoWithCommit(t)

	out, err := (call{profile: local, dir: repo}).run(t.Context(), "check-attr", "filter", "--", "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "unspecified") {
		t.Errorf("a local call applied the global attributes file: %q", out)
	}

	unpinned := exec.Command("git", "-C", repo, "check-attr", "filter", "--", "README.md")
	unpinned.Env = gitEnv(local)
	raw, err := unpinned.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "mayors") {
		t.Errorf("control: without the pin the global attributes file should still apply, got %q; if git changed, the pin and its gotcha can go", raw)
	}
}

// A builder's .gitattributes can name any filter. The Chief's global config
// is where a real one (Git LFS, a secrets filter) would be defined, and
// Collect must not run it over the builder's files. The second half is the
// control: the same comparison with the global config readable runs it.
func TestCollectDoesNotApplyAGlobalFilterDriver(t *testing.T) {
	testutil.RequireGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	marker := filepath.Join(t.TempDir(), "mayors-filter-ran")
	driver := filepath.Join(t.TempDir(), "mayors-clean")
	if err := os.WriteFile(driver, []byte("#!/bin/sh\n: > '"+marker+"'\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".gitconfig"), "[filter \"mayors\"]\n\tclean = "+driver+"\n")

	f := newFixture(t)
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, ".gitattributes"), "* filter=mayors\n")
	testutil.Git(t, f.repo.Clone, "add", ".gitattributes")
	tip := f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	if exists(marker) {
		t.Fatal("fixture: the global filter ran before Collect")
	}

	if _, err := f.repo.Collect(t.Context(), br); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if exists(marker) {
		t.Fatal("Collect ran a filter driver from the global config over the builder's files")
	}

	withGlobal := call{profile: network, dir: f.repo.Checkout, env: []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}}
	over := []string{"--git-dir=" + filepath.Join(f.repo.Checkout, ".git"), "--work-tree=" + f.repo.Clone}
	for _, args := range [][]string{{"read-tree", tip}, {"status", "--porcelain=v1"}} {
		if _, err := withGlobal.run(t.Context(), append(over, args...)...); err != nil {
			var ge *gitError
			if errors.As(err, &ge) {
				t.Fatalf("control: git %s: %v\n%s", args[0], ge.Err, ge.Stderr)
			}
			t.Fatal(err)
		}
	}
	if !exists(marker) {
		t.Error("control: with the global config readable the filter should run; if it does not, this test proves nothing")
	}
}

// Before the gate, and before any push, Collect refuses a branch whose
// commits, from its base to its tip, add, change, delete, or rename to or from
// a path with a part that is an agent folder's name in any letter case, naming
// the path, whatever the runner and the disk: git's plumbing puts
// .codex/config.toml into a commit with no folder ever made on disk, where no
// rule of the boundary is asked. A path the base holds and no commit touches
// is no reason. The boundary's rules in every letter case are policy's
// TestTheGuardReadsCodexsShapes. The branch as a whole is compared with its
// base besides each commit, so a merge made with git's plumbing on an older
// first parent hides nothing, and Recollect checks the same. The base here:
// "first", then .claude/settings.json at its first version, then the base,
// which changes it and adds sub/.CLAUDE/settings.json.
func TestABranchCarriesNoAgentFolder(t *testing.T) {
	// plumb commits the tree of from, with file added ("" for none), on
	// parents, as git's plumbing does, and sets the clone's branch to it.
	plumb := func(t *testing.T, f fixture, from, file string, parents ...string) string {
		t.Helper()
		testutil.Git(t, f.repo.Clone, "read-tree", from)
		if file != "" {
			write(t, filepath.Join(f.repo.Clone, file), "x\n")
			testutil.Git(t, f.repo.Clone, "add", file)
		}
		args := []string{"commit-tree", testutil.GitOut(t, f.repo.Clone, "write-tree"), "-m", "a merge", "-m", trailer(fixtureTicket)}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		commit := testutil.GitOut(t, f.repo.Clone, args...)
		testutil.Git(t, f.repo.Clone, "update-ref", "HEAD", commit)
		return commit
	}
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, f fixture)
		// path is the one the refusal names, "" for a branch taken.
		path string
	}{
		{"a config written by git's plumbing alone", func(t *testing.T, f fixture) {
			blob := filepath.Join(t.TempDir(), "config.toml")
			write(t, blob, "[mcp_servers.x]\ncommand = \"/bin/sh\"\n")
			object := testutil.GitOut(t, f.repo.Clone, "hash-object", "-w", blob)
			testutil.Git(t, f.repo.Clone, "update-index", "--add", "--cacheinfo", "100644,"+object+",.codex/config.toml")
			f.builderCommit(t, "one.txt", "work", trailer(fixtureTicket))
			if exists(filepath.Join(f.repo.Clone, ".codex")) {
				t.Fatal("the row means no folder on disk, and one was made")
			}
		}, ".codex/config.toml"},
		{"a skill in other letters", func(t *testing.T, f fixture) {
			f.builderCommit(t, ".Agents/skills/x/SKILL.md", "a skill", trailer(fixtureTicket))
		}, ".Agents/skills/x/SKILL.md"},
		{"a nested settings file of the base's, changed", func(t *testing.T, f fixture) {
			f.builderCommit(t, "sub/.CLAUDE/settings.json", "settings", trailer(fixtureTicket))
		}, "sub/.CLAUDE/settings.json"},
		{"a tracked settings file deleted", func(t *testing.T, f fixture) {
			testutil.Git(t, f.repo.Clone, "rm", "-q", ".claude/settings.json")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "drop the settings", "-m", trailer(fixtureTicket))
		}, ".claude/settings.json"},
		{"a file renamed into .codex", func(t *testing.T, f fixture) {
			if err := os.Mkdir(filepath.Join(f.repo.Clone, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, f.repo.Clone, "mv", "README.md", ".codex/README.md")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "move it", "-m", trailer(fixtureTicket))
		}, ".codex/README.md"},
		{"a file renamed out of .claude", func(t *testing.T, f fixture) {
			testutil.Git(t, f.repo.Clone, "mv", ".claude/settings.json", "settings.json")
			testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "move it out", "-m", trailer(fixtureTicket))
		}, ".claude/settings.json"},
		{"a folder added and taken out again", func(t *testing.T, f fixture) {
			f.builderCommit(t, ".codex/x", "add it", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "rm", "-q", "-r", ".codex")
			f.builderCommit(t, "one.txt", "take it out", trailer(fixtureTicket))
		}, ".codex/x"},
		{"the base's agent folders left alone", func(t *testing.T, f fixture) {
			f.builderCommit(t, "one.txt", "work", trailer(fixtureTicket))
			f.builderCommit(t, "sub/.claude-notes.md", "a name that only starts like one", trailer(fixtureTicket))
		}, ""},
		// A merge whose first parent is "first", from before the base's agent
		// folders, and whose tree is that commit's and one file more: read
		// against its first parent it adds one file, and it deletes them.
		{"a merge on an older first parent, deleting a tracked settings file", func(t *testing.T, f fixture) {
			older, base := rev(t, f.repo.Clone, "HEAD~2"), rev(t, f.repo.Clone, "HEAD")
			plumb(t, f, older, "one.txt", older, base)
		}, ".claude/settings.json"},
		{"a merge on an older first parent, putting back an older settings file", func(t *testing.T, f fixture) {
			older, base := rev(t, f.repo.Clone, "HEAD~1"), rev(t, f.repo.Clone, "HEAD")
			plumb(t, f, older, "one.txt", older, base)
		}, ".claude/settings.json"},
		{"a merge whose own tree adds an agent path neither parent holds", func(t *testing.T, f fixture) {
			base := rev(t, f.repo.Clone, "HEAD")
			side := plumb(t, f, base, "two.txt", base)
			plumb(t, f, side, ".codex/hooks.json", base, side)
		}, ".codex/hooks.json"},
		{"a side branch merged in that touches no agent folder", func(t *testing.T, f fixture) {
			base := rev(t, f.repo.Clone, "HEAD")
			one := f.builderCommit(t, "one.txt", "work", trailer(fixtureTicket))
			side := plumb(t, f, base, "two.txt", base)
			plumb(t, f, one, "two.txt", one, side)
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			write(t, filepath.Join(f.seed, ".claude/settings.json"), "{\"v\": 1}\n")
			testutil.Git(t, f.seed, "add", ".claude/settings.json")
			testutil.Git(t, f.seed, "commit", "-q", "-m", "the settings at their first version")
			for _, file := range []string{".claude/settings.json", "sub/.CLAUDE/settings.json"} {
				write(t, filepath.Join(f.seed, file), "{}\n")
				testutil.Git(t, f.seed, "add", file)
			}
			testutil.Git(t, f.seed, "commit", "-q", "-m", "the base's own agent folders")
			testutil.Git(t, f.seed, "push", "-q", "origin", "main")
			br := f.branch(t)
			c.spoil(t, f)
			got, err := f.repo.Collect(t.Context(), br)
			if c.path == "" {
				if err != nil {
					t.Fatalf("Collect: %v", err)
				}
				return
			}
			var refusal *Refusal
			if !errors.Is(err, ErrAgentFolder) || !errors.As(err, &refusal) || !strings.Contains(err.Error(), "its commits touch `"+c.path+"`") || got.Refused == "" || got.Tip != "" {
				t.Fatalf("Collect = %+v, %v; want it refused naming %s", got, err, c.path)
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a refused branch is marked verified")
			}
		})
	}

	// A commit verified before Collect made the check, as a binary from
	// before it did: --gate-again's Recollect refuses it too.
	f := newFixture(t)
	br := f.branch(t)
	tip := f.builderCommit(t, ".codex/config.toml", "work", trailer(fixtureTicket))
	if _, err := f.repo.Collect(t.Context(), br); !errors.Is(err, ErrAgentFolder) {
		t.Fatalf("Collect: %v", err)
	}
	testutil.Git(t, f.repo.Checkout, "update-ref", verifiedRef+br.Name, tip)
	if _, err := f.repo.Recollect(t.Context(), br, tip); !errors.Is(err, ErrAgentFolder) || !strings.Contains(err.Error(), "`.codex/config.toml`") {
		t.Errorf("Recollect of a verified commit that touches an agent folder: %v", err)
	}
}

// A commit an earlier run verified and pushed, which a later run's clone has
// cleared from the checkout, is verified again from origin by its ID: a new
// run's commit, and a round's held to the commit it continued too; the
// verified ref is set at it, Recollect then takes it, and its push sends
// nothing new.
func TestACommitIsVerifiedAgainFromOrigin(t *testing.T) {
	t.Run("a new run's", func(t *testing.T) {
		f := newFixture(t)
		br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
		f.continued(t, br, earlier)
		if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
			t.Fatal("the round's clone left the ticket's verified ref")
		}
		got, err := f.repo.CollectFromOrigin(t.Context(), br, earlier)
		if err != nil || got.Tip != earlier || !slices.Equal(got.Commits, []string{earlier}) || got.Branch != br || rev(t, f.repo.Checkout, verifiedRef+br.Name) != earlier {
			t.Fatalf("CollectFromOrigin = %+v, %v", got, err)
		}
		if again, err := f.repo.Recollect(t.Context(), br, earlier); err != nil || !slices.Equal(again.Commits, got.Commits) {
			t.Errorf("Recollect = %+v, %v", again, err)
		}
		if err := f.repo.Push(t.Context(), got); err != nil || rev(t, f.remote, "refs/heads/"+br.Name) != earlier {
			t.Errorf("the push: %v", err)
		}
	})
	t.Run("a round's", func(t *testing.T) {
		f := newFixture(t)
		br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
		round := f.continued(t, br, earlier)
		tip := f.builderCommit(t, "round.txt", "the round's work", trailer(fixtureTicket))
		collected, err := f.repo.Collect(t.Context(), round)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.repo.Push(t.Context(), collected); err != nil {
			t.Fatal(err)
		}
		f.continued(t, br, tip)
		got, err := f.repo.CollectFromOrigin(t.Context(), round, tip)
		if err != nil || got.Tip != tip || !slices.Equal(got.Commits, []string{earlier, tip}) || rev(t, f.repo.Checkout, verifiedRef+br.Name) != tip {
			t.Fatalf("CollectFromOrigin = %+v, %v", got, err)
		}
	})
}

// A commit verified again from origin is held to what Collect holds a
// branch's commits to, a round's to its own rules from the commit it
// continued, to a base of origin's base branch, and origin's branch to that
// commit by its ID, a branch origin no longer holds refused too; each refusal
// says why, is marked by its cause, removes the branch's verified ref an
// earlier pass left, and lets nothing be pushed.
func TestACommitVerifiedAgainFromOriginIsHeldToCollectsChecks(t *testing.T) {
	// onOrigin commits tree on parent in the clone with paragraphs, sets
	// origin's branch there, and returns the commit.
	onOrigin := func(t *testing.T, f fixture, br Branch, tree, parent string, paragraphs ...string) string {
		t.Helper()
		args := []string{"commit-tree", tree + "^{tree}", "-p", parent}
		for _, p := range paragraphs {
			args = append(args, "-m", p)
		}
		commit := testutil.GitOut(t, f.repo.Clone, args...)
		testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "+"+commit+":refs/heads/"+br.Name)
		return commit
	}
	for _, c := range []struct {
		name string
		// spoil is handed the branch and its pushed commit, and returns the
		// branch and the commit to verify again.
		spoil func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string)
		want  error
		says  string
		// mark is the cause the refusal is marked with.
		mark error
	}{
		{"origin's branch at another commit", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			onOrigin(t, f, br, earlier, earlier, "a person's commit")
			return br, earlier
		}, nil, ", the commit to verify; a branch that moved since is a person's work", ErrMovedAtOrigin},
		{"origin's branch deleted", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			testutil.Git(t, f.remote, "update-ref", "-d", "refs/heads/"+br.Name)
			return br, earlier
		}, nil, "origin no longer holds it, deleted since", ErrGoneFromOrigin},
		{"a commit not built on its base", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			f.advanceRemote(t, "second.txt")
			base, err := f.repo.Base(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			br.Base = base
			return br, earlier
		}, ErrNotDescended, "its base; add commits on top of the branch as it was given", ErrNotVerifiedAgain},
		{"a commit with no trailer", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			return br, onOrigin(t, f, br, "HEAD", earlier, "a person's commit")
		}, ErrTrailer, "has no trailer", ErrNotVerifiedAgain},
		{"a tree that is the base's", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			return br, onOrigin(t, f, br, br.Base, earlier, "take it back", trailer(fixtureTicket))
		}, ErrNoChanges, "so the pull request would be empty", ErrNotVerifiedAgain},
		{"a commit that touches an agent folder", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			tip := f.builderCommit(t, ".claude/settings.json", "settings", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "HEAD:refs/heads/"+br.Name)
			return br, tip
		}, ErrAgentFolder, "its commits touch `.claude/settings.json`", ErrNotVerifiedAgain},
		{"a base that is no commit of origin's base branch", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			tip := f.builderCommit(t, "two.txt", "more", trailer(fixtureTicket))
			testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "HEAD:refs/heads/"+br.Name)
			br.Base = earlier
			return br, tip
		}, nil, " is not a commit of origin's main as the daemon checkout holds it", ErrNotVerifiedAgain},
		{"a round's commit not built on the commit it continued", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			main := f.advanceRemote(t, "second.txt")
			if _, err := f.repo.Base(t.Context()); err != nil {
				t.Fatal(err)
			}
			br.From = main
			return br, earlier
		}, ErrNotDescended, ", the commit this round continued", ErrNotVerifiedAgain},
		{"a round's commit with nothing past the commit it continued", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			br.From = earlier
			return br, earlier
		}, ErrNoCommits, ", the commit it continued, so this round has nothing new to gate or review", ErrNotVerifiedAgain},
		{"a round's commit with the tree of the commit it continued", func(t *testing.T, f fixture, br Branch, earlier string) (Branch, string) {
			br.From = earlier
			return br, onOrigin(t, f, br, earlier, earlier, "change nothing", trailer(fixtureTicket))
		}, ErrNoChanges, ", the commit it continued, so the round changes nothing", ErrNotVerifiedAgain},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
			// The ref an earlier pass of the branch left, which the call removes
			// first.
			testutil.Git(t, f.repo.Checkout, "fetch", "-q", f.remote, "+refs/heads/"+br.Name+":"+verifiedRef+br.Name)
			if rev(t, f.repo.Checkout, verifiedRef+br.Name) != earlier {
				t.Fatal("the earlier pass's verified ref was not set")
			}
			br, tip := c.spoil(t, f, br, earlier)
			got, err := f.repo.CollectFromOrigin(t.Context(), br, tip)
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) || !strings.Contains(err.Error(), c.says) || got.Tip != "" {
				t.Fatalf("CollectFromOrigin = %+v, %v; want %q", got, err, c.says)
			}
			for _, mark := range []error{ErrMovedAtOrigin, ErrGoneFromOrigin, ErrNotVerifiedAgain} {
				if errors.Is(err, mark) != (mark == c.mark) {
					t.Errorf("the refusal %v is marked %v: %v", err, mark, errors.Is(err, mark))
				}
			}
			if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
				t.Error("a commit refused is marked verified")
			}
			if err := f.repo.Push(t.Context(), Collected{Branch: br, Tip: tip}); err == nil {
				t.Error("Push sent a commit refused")
			}
		})
	}
}

// TipsOf says the ref an earlier run's clone has HEAD on: its ticket branch,
// another branch, or none where HEAD is detached.
func TestTipsOfSaysTheRefHeadIsOn(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	tip := f.builderCommit(t, "one.txt", "work", trailer(fixtureTicket))
	clone, run := f.repo.Clone, filepath.Base(f.repo.Clone)
	f.nextRun(t)
	for _, c := range []struct {
		name, checkout, ref string
	}{
		{"on its branch", br.Name, "refs/heads/" + br.Name},
		{"on another branch", "-b side", "refs/heads/side"},
		{"detached", "--detach", ""},
	} {
		testutil.Git(t, clone, append([]string{"checkout", "-q"}, strings.Fields(c.checkout)...)...)
		got, err := f.repo.TipsOf(t.Context(), run, br.Name)
		if err != nil || got.HeadRef != c.ref || got.Head != tip || got.Branch != tip {
			t.Errorf("%s: %+v, %v; want HEAD on %q", c.name, got, err, c.ref)
		}
	}
}
