package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBranchName(t *testing.T) {
	cases := []struct {
		name                   string
		builder, ticket, title string
		want                   string
	}{
		{"plain title", "api", "ex-3f9a1c2", "Add the vcs adapter", "agent/api/ex-3f9a1c2-add-the-vcs-adapter"},
		{"punctuation collapses to one dash", "api", "ex-3f9a1c2", "  Fix: `run` -- crashes (again)! ", "agent/api/ex-3f9a1c2-fix-run-crashes-again"},
		{"ref-hostile characters never survive", "api", "ex-3f9a1c2", "a..b~c^d:e?f*g[h\\i.lock", "agent/api/ex-3f9a1c2-a-b-c-d-e-f-g-h-i-lock"},
		{"non-ascii is dropped", "api", "ex-3f9a1c2", "Añadir café", "agent/api/ex-3f9a1c2-a-adir-caf"},
		{"nothing usable leaves the ticket alone", "api", "ex-3f9a1c2", "¡¿?!", "agent/api/ex-3f9a1c2"},
		{"long titles are cut without a trailing dash", "api", "ex-3f9a1c2", strings.Repeat("abcdefghi ", 10), "agent/api/ex-3f9a1c2-abcdefghi-abcdefghi-abcdefghi-abcdefghi"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := BranchName(c.builder, c.ticket, c.title)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("BranchName = %q, want %q", got, c.want)
			}
			if !(BuilderRepo{Builder: c.builder}).owns(got) {
				t.Errorf("%q is not recognised as a branch of builder %q", got, c.builder)
			}
		})
	}
}

func TestBranchNameRefusesUnsafeParts(t *testing.T) {
	cases := []struct{ name, builder, ticket, want string }{
		{"builder with a slash", "a/b", "ex-3f9a1c2", "builder name"},
		{"builder with dots", "..", "ex-3f9a1c2", "builder name"},
		{"builder uppercase", "Api", "ex-3f9a1c2", "builder name"},
		{"empty builder", "", "ex-3f9a1c2", "builder name"},
		{"ticket with a slash", "api", "ex/../main", "ticket"},
		{"ticket starting with a dash", "api", "-delete", "ticket"},
		{"empty ticket", "api", "", "ticket"},
		{"ticket prefix instead of the full ID", "api", "ex-3f9", "ticket"},
		{"ticket with a slug already on it", "api", "ex-3f9a1c2-extra", "ticket"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := BranchName(c.builder, c.ticket, "title")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error naming the %s, got %q, %v", c.want, got, err)
			}
		})
	}
}

// A branch name's slug of exactly 40 characters is kept whole, and one of 41
// is cut to 40.
func TestABranchNamesSlugIsCutAtFortyCharacters(t *testing.T) {
	forty := "add-the-poll-of-the-open-pull-requests-x"
	if len(forty) != 40 {
		t.Fatalf("the fixture's slug is %d characters", len(forty))
	}
	for title, want := range map[string]string{
		forty:       forty,
		forty + "y": forty,
	} {
		got, err := BranchName("api", "ex-3f9a1c2", title)
		if err != nil || got != "agent/api/ex-3f9a1c2-"+want {
			t.Errorf("a slug of %d characters: %q, %v; want its first 40 kept", len(title), got, err)
		}
	}
}

// takenOver is the branch of another Builder's that the rows below have the
// repository take over: one exact name.
const takenOver = "agent/web/ex-3f9a1c2-add-thing"

// The repository owns its own Builder's ticket branches, and beside them the
// one branch of another's it takes over, by its whole name: no other branch
// of that Builder's, of the same ticket or of another, and none in a shadow's
// namespace. A name to take over that is no ticket's branch adds nothing.
func TestOwnsOnlyThisBuildersTicketBranches(t *testing.T) {
	r := BuilderRepo{Builder: "api"}
	over := BuilderRepo{Builder: "api", TakesOver: takenOver}
	for name, want := range map[string]struct{ own, over bool }{
		"agent/api/ex-3f9a1c2-add-thing": {true, true},
		"agent/api/ex-3f9a1c2":           {true, true},
		"main":                           {},
		"agent/web/ex-3f9a1c2":           {},
		takenOver:                        {false, true},
		takenOver + "-again":             {},
		"agent/web/ex-0000001-add-thing": {},
		"agent/ops/ex-3f9a1c2-add-thing": {},
		"shadow/web/ex-3f9a1c2":          {},
		"agent/api/":                     {},
		"agent/api/../../main":           {},
		"agent/api/ex-3f9a1c2/extra":     {},
		"refs/heads/agent/api/ex-3f9a1c": {},
	} {
		if got := r.owns(name); got != want.own {
			t.Errorf("owns(%q) = %v, want %v", name, got, want.own)
		}
		if got := over.owns(name); got != want.over {
			t.Errorf("taking over %s, owns(%q) = %v, want %v", takenOver, name, got, want.over)
		}
	}
	for _, r := range []BuilderRepo{
		{Builder: "api", TakesOver: "main"},
		{Builder: "api", TakesOver: "agent/web/"},
		{Builder: "api", TakesOver: "shadow/web/ex-3f9a1c2"},
		{Builder: "api", TakesOver: takenOver, Prefix: ShadowPrefix},
	} {
		if r.owns(r.TakesOver) {
			t.Errorf("a repository of %s branches owns %q for being told to take it over", r.prefix(), r.TakesOver)
		}
	}
}

func TestOwnsForTiesABranchToItsTicket(t *testing.T) {
	r := BuilderRepo{Builder: "api"}
	over := BuilderRepo{Builder: "api", TakesOver: takenOver}
	cases := []struct {
		repo         BuilderRepo
		name, ticket string
		want         bool
	}{
		{r, "agent/api/ex-3f9a1c2-add-thing", "ex-3f9a1c2", true},
		{r, "agent/api/ex-3f9a1c2", "ex-3f9a1c2", true},
		{r, "agent/api/ex-3f9a1c2-add-thing", "ex-0000001", false},
		{r, "agent/api/ex-3f9a1c2", "ex-3f9a1c", false},
		{r, "agent/api/ex-3f9a1c2-add-thing", "ex-3f9a1c2-add", false},
		{r, "agent/web/ex-3f9a1c2", "ex-3f9a1c2", false},
		{r, "main", "ex-3f9a1c2", false},
		// The branch taken over is its own ticket's and no other's.
		{over, takenOver, "ex-3f9a1c2", true},
		{over, takenOver, "ex-0000001", false},
		{over, takenOver, "ex-3f9a1c2-add", false},
		{over, "agent/web/ex-3f9a1c2", "ex-3f9a1c2", false},
	}
	for _, c := range cases {
		if got := c.repo.ownsFor(c.name, c.ticket); got != c.want {
			t.Errorf("taking over %q, ownsFor(%q, %q) = %v, want %v", c.repo.TakesOver, c.name, c.ticket, got, c.want)
		}
	}
}

// The match a pull request's head is held to is the ticket's branch, with or
// without a slug, under the one builder's name it is given; the match
// OriginBranches goes by takes it under any builder's.
func TestATicketsBranchIsHeldToItsBuilder(t *testing.T) {
	for _, c := range []struct {
		name, builder, ticket string
		want, anyBuilder      bool
	}{
		{"agent/api/ex-3f9a1c2-add-thing", "api", "ex-3f9a1c2", true, true},
		{"agent/api/ex-3f9a1c2", "api", "ex-3f9a1c2", true, true},
		{"agent/web/ex-3f9a1c2-add-thing", "api", "ex-3f9a1c2", false, true},
		{"agent/api/ex-0000001-add-thing", "api", "ex-3f9a1c2", false, false},
		{"agent/api/ex-3f9a1c2x", "api", "ex-3f9a1c2", false, false},
		{"agent/api/ex-3f9a1c2/extra", "api", "ex-3f9a1c2", false, false},
		{"refs/heads/agent/api/ex-3f9a1c2", "api", "ex-3f9a1c2", false, false},
		{"agent/api/ex-3f9a1c2-add-thing", "api", "ex-3f9a1c", false, false},
		// A ticket that is no ticket's ID is no ticket's branch.
		{"agent/api/ex-3f9a1c2", "api", "ex", false, true},
		{"main", "api", "ex-3f9a1c2", false, false},
	} {
		if got := TicketBranchOf(c.name, c.builder, c.ticket); got != c.want {
			t.Errorf("TicketBranchOf(%q, %q, %q) = %v, want %v", c.name, c.builder, c.ticket, got, c.want)
		}
		if got := ticketBranch(c.name, c.ticket); got != c.anyBuilder {
			t.Errorf("ticketBranch(%q, %q) = %v, want %v", c.name, c.ticket, got, c.anyBuilder)
		}
	}
}

// The Builder a ticket's branch is named for is read from the name whichever
// Builder it is, and from no name that is not that ticket's branch: another
// ticket's, a shadow's, and a ticket that is no ticket's ID name none.
func TestATicketsBranchNamesTheBuilderThatOpenedIt(t *testing.T) {
	for _, c := range []struct{ name, ticket, want string }{
		{"agent/api/ex-3f9a1c2-add-thing", "ex-3f9a1c2", "api"},
		{"agent/web/ex-3f9a1c2", "ex-3f9a1c2", "web"},
		{"agent/web/ex-0000001", "ex-3f9a1c2", ""},
		{"shadow/web/ex-3f9a1c2", "ex-3f9a1c2", ""},
		{"agent/web/ex-3f9a1c2/extra", "ex-3f9a1c2", ""},
		{"agent/Web/ex-3f9a1c2", "ex-3f9a1c2", ""},
		{"agent/web/ex-3f9a1c2", "ex", ""},
		{"main", "ex-3f9a1c2", ""},
	} {
		if got, ok := TicketBranchBuilder(c.name, c.ticket); got != c.want || ok != (c.want != "") {
			t.Errorf("TicketBranchBuilder(%q, %q) = %q, %v; want %q", c.name, c.ticket, got, ok, c.want)
		}
	}
}

// Each of a round's two calls, FetchRound and ContinueAt, takes only a branch
// the repository owns for the ticket, and a base and a commit that are commit
// IDs, each refused before any git runs. A repository that takes over one
// branch of another Builder's is refused that Builder's others, and the one it
// takes over for another ticket, the same way, and a branch to take over that
// is no other Builder's ticket branch, or one named to a shadow's repository,
// refuses every call.
func TestContinueAtHoldsTheNameAndTheCommitsWithNoGit(t *testing.T) {
	r := fakeRepo(t)
	observe = func(cmd *exec.Cmd) { t.Errorf("git ran: %q", cmd.Args) }
	t.Cleanup(func() { observe = nil })
	refused := func(r BuilderRepo, name, ticket, want string) {
		t.Helper()
		if got, err := r.FetchRound(t.Context(), ticket, name, fakeBase, fakeTip); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("taking over %q, FetchRound(%q, %q) = %+v, %v; want %q", r.TakesOver, ticket, name, got, err, want)
		}
		if got, err := r.ContinueAt(t.Context(), Branch{Name: name, Ticket: ticket, Base: fakeBase, From: fakeTip}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("taking over %q, ContinueAt(%q, %q) = %+v, %v; want %q", r.TakesOver, ticket, name, got, err, want)
		}
	}
	over := r
	over.TakesOver = takenOver
	for _, c := range []struct{ name, ticket string }{
		{"agent/web/ex-3f9a1c2", "ex-3f9a1c2"},
		{"agent/web/ex-3f9a1c2-another-title", "ex-3f9a1c2"},
		{takenOver, "ex-0000001"},
		{"shadow/web/ex-3f9a1c2", "ex-3f9a1c2"},
	} {
		refused(over, c.name, c.ticket, "is not builder api's branch of ticket "+c.ticket)
		refused(over, c.name, c.ticket, takenOver+", the one branch it takes over")
	}
	for takes, want := range map[string]string{
		"main":                  "is not a ticket branch",
		"shadow/web/ex-3f9a1c2": "is not a ticket branch",
		"agent/web/":            "is not a ticket branch",
		fakeBranch:              "is the builder's own",
	} {
		over.TakesOver = takes
		refused(over, takes, "ex-3f9a1c2", want)
	}
	shadow := r
	shadow.Prefix, shadow.TakesOver = ShadowPrefix, takenOver
	refused(shadow, takenOver, "ex-3f9a1c2", "a shadow goes on under its own builder alone")
	for _, c := range []struct{ name, ticket, base, commit, want string }{
		{"agent/web/ex-3f9a1c2", "ex-3f9a1c2", fakeBase, fakeTip, "is not builder api's branch of ticket ex-3f9a1c2"},
		{"agent/api/ex-0000001-the-title", "ex-3f9a1c2", fakeBase, fakeTip, "is not builder api's branch of ticket ex-3f9a1c2"},
		{"main", "ex-3f9a1c2", fakeBase, fakeTip, "is not builder api's branch"},
		{fakeBranch, "ex-3f9a1c2-x", fakeBase, fakeTip, "is not builder api's branch"},
		{fakeBranch, "ex-3f9a1c2", "main", fakeTip, "must be commit IDs"},
		{fakeBranch, "ex-3f9a1c2", fakeBase, "HEAD", "must be commit IDs"},
		{fakeBranch, "ex-3f9a1c2", fakeBase, fakeTip[:12], "must be commit IDs"},
		{fakeBranch, "ex-3f9a1c2", fakeBase, "", "must be commit IDs"},
	} {
		if got, err := r.FetchRound(t.Context(), c.ticket, c.name, c.base, c.commit); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("FetchRound(%q, %q, %q, %q) = %+v, %v; want %q", c.ticket, c.name, c.base, c.commit, got, err, c.want)
		}
		round := Branch{Name: c.name, Ticket: c.ticket, Base: c.base, From: c.commit}
		if got, err := r.ContinueAt(t.Context(), round); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ContinueAt(%+v) = %+v, %v; want %q", round, got, err, c.want)
		}
	}
}

// Every call that refuses a branch by its name, before any git runs, says
// which branches the repository's Builder holds, the one it takes over named
// among them, so that the person who reads it sees which branch was expected.
func TestARefusedBranchIsToldBesideTheOneTakenOver(t *testing.T) {
	r := fakeRepo(t)
	r.TakesOver = takenOver
	observe = func(cmd *exec.Cmd) { t.Errorf("git ran: %q", cmd.Args) }
	t.Cleanup(func() { observe = nil })
	br := Branch{Name: "agent/web/ex-3f9a1c2-another-title", Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeTip}
	c := Collected{Branch: br, Tip: fakeTip}
	for name, refused := range map[string]func() error{
		"collected":              func() error { _, err := r.Collect(t.Context(), br); return err },
		"verified from origin":   func() error { _, err := r.CollectFromOrigin(t.Context(), br, fakeTip); return err },
		"collected again":        func() error { _, err := r.Recollect(t.Context(), br, fakeTip); return err },
		"judged by its changes":  func() error { _, err := r.Changes(t.Context(), c); return err },
		"pushed":                 func() error { return r.Push(t.Context(), c) },
		"asked of origin":        func() error { _, err := r.BranchAtOrigin(t.Context(), br.Name); return err },
		"fetched for a round":    func() error { _, err := r.FetchRound(t.Context(), br.Ticket, br.Name, fakeBase, fakeTip); return err },
		"cloned on, for a round": func() error { _, err := r.ContinueAt(t.Context(), br); return err },
	} {
		err := refused()
		if err == nil {
			t.Errorf("%s: a branch that is not taken over was let through", name)
			continue
		}
		for _, want := range []string{br.Name, "agent/api/<ticket>", takenOver} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: refused as %q; want it to name %s", name, err, want)
			}
		}
	}
}

// Through fakeGit, a round's first call fetches the ticket's branch into a ref
// under refs/saasy/, keyed on the run's ID from the clone's path, never under
// refs/heads/, holds the base to be an ancestor of the commit and a commit of
// origin's base branch as the checkout holds it, and makes no clone. A base
// origin's base branch does not hold is refused naming both, before any clone,
// and the fetched ref is deleted. Neither call asks git to check anything out,
// whatever the first answered: the prefetch reads the work tree where Base
// left it. The second call holds the fetched ref to the commit it is handed,
// and a commit the first call did not fetch is refused with the ref deleted.
func TestARoundsFetchedRefIsUnderSaasysAndItsBaseOnOriginsWithNoGit(t *testing.T) {
	// fakeRepo's clone is the run's, named for its ID.
	const ref = continuedRef + "00000000-0000-4000-8000-000000000001/" + fakeBranch
	origin := "refs/remotes/origin/main"
	checkedOut := func(calls []string) []string {
		return slices.DeleteFunc(slices.Clone(calls), func(call string) bool { return strings.Fields(call)[0] != "checkout" })
	}
	asked := func(seen *[]faked) []string {
		var calls []string
		for _, call := range *seen {
			calls = append(calls, strings.Join(call.args[slices.Index(call.args, "-C")+2:], " "))
		}
		return calls
	}
	for _, c := range []struct {
		name     string
		onOrigin bool
		want     string
		clean    bool
	}{
		{"a base origin's base branch holds", true, "", true},
		{"a base origin's base branch does not hold", false, "refusing to continue " + fakeBranch + ": its base " + fakeBase[:10] + " is not a commit of origin's main as the daemon checkout holds it (" + origin + ")", false},
	} {
		seen := fakeGit(t, func(args []string) fake {
			last := args[len(args)-1]
			switch {
			case slices.Contains(args, "merge-base") && last == origin && !c.onOrigin:
				return fake{status: 1}
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			}
			return fake{}
		})
		r := fakeRepo(t)
		round, err := r.FetchRound(t.Context(), "ex-3f9a1c2", fakeBranch, fakeBase, fakeTip)
		calls := strings.Join(asked(seen), "\n")
		if c.want == "" && (err != nil || round != (Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeTip})) {
			t.Errorf("%s: FetchRound = %+v, %v", c.name, round, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: FetchRound = %+v, %v; want %q", c.name, round, err, c.want)
		}
		for _, want := range []string{
			"fetch --quiet --no-tags --no-recurse-submodules --no-write-fetch-head --refmap= origin +refs/heads/" + fakeBranch + ":" + ref,
			"merge-base --is-ancestor " + fakeBase + " " + fakeTip,
			"merge-base --is-ancestor " + fakeBase + " " + origin,
		} {
			if !strings.Contains(calls, want) {
				t.Errorf("%s: git was not asked %q:\n%s", c.name, want, calls)
			}
		}
		if strings.Contains(calls, ":refs/heads/") || strings.Contains(calls, "clone") {
			t.Errorf("%s: the fetch lands in refs/heads, or a clone was made:\n%s", c.name, calls)
		}
		if out := checkedOut(asked(seen)); len(out) != 0 {
			t.Errorf("%s: the first call checked out %q", c.name, out)
		}
		if dropped := strings.HasSuffix(calls, "update-ref -d "+ref); dropped == c.clean {
			t.Errorf("%s: the fetched ref deleted %v:\n%s", c.name, dropped, calls)
		}
		// The second call, handed the round the first gives or would have
		// given: made, or refused at the base, with nothing checked out.
		*seen = nil
		round = Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeTip}
		if _, err := r.ContinueAt(t.Context(), round); (err == nil) != c.clean {
			t.Errorf("%s: ContinueAt: %v", c.name, err)
		}
		if out := checkedOut(asked(seen)); len(out) != 0 || len(*seen) == 0 {
			t.Errorf("%s: the second call checked out %q of %q", c.name, out, asked(seen))
		}
	}

	// The second call, handed a commit the ref does not hold: refused, the
	// ref deleted, no clone.
	seen := fakeGit(t, func(args []string) fake {
		if slices.Contains(args, "rev-parse") {
			return fake{out: fakeTip + "\n"}
		}
		return fake{}
	})
	const recorded = "fedcba9876543210fedcba9876543210fedcba98"
	if _, err := fakeRepo(t).ContinueAt(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: recorded}); err == nil || !strings.Contains(err.Error(), "FetchRound did not fetch it at that commit in this run") {
		t.Errorf("a commit FetchRound did not fetch: %v", err)
	}
	if calls := strings.Join(asked(seen), "\n"); strings.Contains(calls, "clone") || !strings.HasSuffix(calls, "update-ref -d "+ref) {
		t.Errorf("the second call refused:\n%s", calls)
	}
}

// Through fakeGit, the run's ID a round's fetched ref is keyed on is the
// clone path's last element as validate reads it, cleaned, so a BuilderRepo
// whose clone path ends in "/." fetches into refs/saasy/continued/<the run's
// ID>/<name>, and a refusal after the fetch deletes that ref; no call names
// any other.
func TestARoundsRefIsKeyedOnTheCleanedClonePathWithNoGit(t *testing.T) {
	const ref = continuedRef + "00000000-0000-4000-8000-000000000001/" + fakeBranch
	const elsewhere = "fedcba9876543210fedcba9876543210fedcba98"
	for _, commit := range []string{fakeTip, elsewhere} {
		seen := fakeGit(t, func(args []string) fake {
			if slices.Contains(args, "rev-parse") {
				return fake{out: fakeTip + "\n"}
			}
			return fake{}
		})
		r := fakeRepo(t)
		r.Clone += string(filepath.Separator) + "."
		_, err := r.FetchRound(t.Context(), "ex-3f9a1c2", fakeBranch, fakeBase, commit)
		if refused := commit != fakeTip; (err != nil) != refused {
			t.Errorf("FetchRound at %s: %v", commit[:10], err)
		}
		// The refs every call names: the fetch's destination, the read's
		// revision, and the deletion's.
		var named []string
		for _, call := range *seen {
			for _, arg := range call.args {
				if _, after, ok := strings.Cut(arg, continuedRef); ok {
					named = append(named, continuedRef+strings.TrimSuffix(after, "^{commit}"))
				}
			}
		}
		want := []string{ref, ref}
		if commit != fakeTip {
			want = append(want, ref)
		}
		if !slices.Equal(named, want) {
			t.Errorf("FetchRound at %s named %q; want %q, fetched, read, and deleted on a refusal", commit[:10], named, want)
		}
	}
}

// Through fakeGit, the ticket's next clone deletes, beside its incoming and
// verified refs, every continued ref of the ticket another run fetched and
// left, refused between its two calls, under any slug and any Builder's name,
// since the ticket may have gone from one Builder of the repository to
// another; this run's own is left for dropContinued, and another ticket's is
// kept, whichever Builder's, and a shadow's. A shadow's clone deletes its own
// Builder's shadow's refs of the ticket alone.
func TestAContinuedRefAnotherRunLeftIsClearedWithNoGit(t *testing.T) {
	const own, other = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	cleared := func(r BuilderRepo, refs []string) (listed, deleted []string) {
		t.Helper()
		seen := fakeGit(t, func(args []string) fake {
			if at := slices.Index(args, "for-each-ref"); at >= 0 {
				var under []string
				for _, ref := range refs {
					if slices.ContainsFunc(args[at+2:], func(prefix string) bool { return strings.HasPrefix(ref, prefix) }) {
						under = append(under, ref)
					}
				}
				return fake{out: strings.Join(under, "\n") + "\n"}
			}
			return fake{}
		})
		if err := r.clearTicketRefs(t.Context(), "ex-3f9a1c2"); err != nil {
			t.Fatal(err)
		}
		for _, call := range *seen {
			switch args := call.args[slices.Index(call.args, "-C")+2:]; args[0] {
			case "for-each-ref":
				listed = args[2:]
			case "update-ref":
				deleted = append(deleted, args[len(args)-1])
			}
		}
		return listed, deleted
	}
	refs := []string{
		incomingRef + fakeBranch + "-a-title",
		verifiedRef + fakeBranch,
		continuedRef + other + "/" + fakeBranch,
		continuedRef + other + "/" + fakeBranch + "-an-older-title",
		incomingRef + "agent/web/ex-3f9a1c2",
		verifiedRef + "agent/web/ex-3f9a1c2-a-title",
		continuedRef + other + "/agent/web/ex-3f9a1c2",
		continuedRef + own + "/" + fakeBranch,
		continuedRef + other + "/agent/api/ex-0000001",
		continuedRef + other + "/agent/web/ex-0000001",
		continuedRef + other + "/shadow/web/ex-3f9a1c2",
		verifiedRef + "agent/api/ex-0000001",
		verifiedRef + "agent/web/ex-0000001",
		verifiedRef + "shadow/api/ex-3f9a1c2",
	}
	listed, deleted := cleared(fakeRepo(t), refs)
	if want := refs[:7]; !slices.Equal(deleted, want) || !slices.Contains(listed, continuedRef) {
		t.Errorf("listed %q and deleted %q; want %q deleted", listed, deleted, want)
	}

	shadow := fakeRepo(t)
	shadow.Prefix = ShadowPrefix
	refs = []string{
		incomingRef + "shadow/api/ex-3f9a1c2",
		verifiedRef + "shadow/api/ex-3f9a1c2",
		continuedRef + other + "/shadow/api/ex-3f9a1c2",
		verifiedRef + "shadow/web/ex-3f9a1c2",
		continuedRef + other + "/shadow/web/ex-3f9a1c2",
		verifiedRef + fakeBranch,
		continuedRef + other + "/" + fakeBranch,
	}
	if _, deleted := cleared(shadow, refs); !slices.Equal(deleted, refs[:3]) {
		t.Errorf("a shadow's clone deleted %q; want %q", deleted, refs[:3])
	}
}

// A round's Collect, a Branch whose From is set, asks git of the branch from
// its base as a new run's does, through fakeGit, and of the commits beyond
// From besides: the tip's descent from the base and from From, the trailers
// of base..tip, the commits of From..tip, and the tip's tree against the
// base's and From's; and refuses a tip not built on From, no commit beyond
// it, and commits that change nothing beyond it, each in a round's words.
func TestARoundIsCollectedFromItsCommitWithNoGit(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	onBranch := "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + fakeTip + "\tHEAD\n" + fakeTip + "\trefs/heads/" + fakeBranch + "\n"
	round := Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeFrom}
	for _, c := range []struct {
		name    string
		change  func(args []string) (fake, bool)
		refusal error
		says    string
	}{
		{"commits beyond From", func([]string) (fake, bool) { return fake{}, false }, nil, ""},
		{"a tip not built on From", func(args []string) (fake, bool) {
			return fake{status: 1}, slices.Contains(args, "merge-base") && slices.Contains(args, fakeFrom)
		}, ErrNotDescended, "is not built on " + fakeFrom[:10] + ", the commit this round continued; the round must add commits on top of the branch as it was given"},
		{"no commit beyond From", func(args []string) (fake, bool) {
			return fake{}, slices.Contains(args, "--reverse") && strings.HasPrefix(args[len(args)-1], fakeFrom+"..")
		}, ErrNoCommits, "is still at " + fakeFrom[:10] + ", the commit it continued"},
		{"commits that change nothing beyond From", func(args []string) (fake, bool) {
			last := args[len(args)-1]
			return fake{out: "the same tree\n"}, last == fakeFrom+"^{tree}" || last == fakeTip+"^{tree}"
		}, ErrNoChanges, "add up to exactly the tree of " + fakeFrom[:10] + ", the commit it continued"},
	} {
		seen := fakeGit(t, func(args []string) fake {
			last := args[len(args)-1]
			if f, ok := c.change(args); ok {
				return f
			}
			switch {
			case slices.Contains(args, "ls-remote"):
				return fake{out: onBranch}
			case strings.HasSuffix(last, "^{tree}"):
				return fake{out: last[:8] + "\n"}
			case slices.Contains(args, "rev-parse"):
				return fake{out: fakeTip + "\n"}
			case slices.Contains(args, "--reverse"):
				return fake{out: fakeTip + "\nex-3f9a1c2\n"}
			}
			return fake{}
		})
		got, err := collectable(t).Collect(t.Context(), round)
		if c.refusal == nil {
			if err != nil || got.Tip != fakeTip || !slices.Equal(got.Commits, []string{fakeTip}) || got.Branch != round {
				t.Errorf("%s: Collect = %+v, %v", c.name, got, err)
			}
		} else if !errors.Is(err, c.refusal) || !strings.Contains(err.Error(), c.says) || got.Tip != "" {
			t.Errorf("%s: Collect = %+v, %v; want %q", c.name, got, err, c.says)
		}
		var asked []string
		for _, call := range *seen {
			asked = append(asked, strings.Join(call.args[slices.Index(call.args, "-C")+2:], " "))
		}
		if all := strings.Join(asked, "\n"); !strings.Contains(all, "merge-base --is-ancestor "+fakeBase+" "+fakeTip) ||
			!strings.Contains(all, " "+fakeBase+".."+fakeTip) || !strings.Contains(all, fakeBase+"^{tree}") ||
			(c.refusal == nil && (!strings.Contains(all, "merge-base --is-ancestor "+fakeFrom+" "+fakeTip) || !strings.Contains(all, " "+fakeFrom+".."+fakeTip) ||
				!strings.Contains(all, fakeFrom+"^{tree}"))) {
			t.Errorf("%s: git was asked:\n%s", c.name, all)
		}
	}
	if _, err := fakeRepo(t).Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: "HEAD"}); err == nil || !strings.Contains(err.Error(), "refusing to collect") {
		t.Errorf("a From that is not a commit: %v", err)
	}
}

// logged is a fake git log of NUL-terminated records, printed by the shell,
// since no argument a process is started with can hold a NUL.
func logged(records string) fake {
	return fake{sh: "printf '" + strings.NewReplacer("\x00", `\000`, "\n", `\n`).Replace(records) + "'"}
}

// Through fakeGit, a round is verified as a new run's branch is, from its
// base, and then from From, which narrows what passes and never widens it. A
// tip whose tree is the base's is refused as a new run's would be, the branch
// as a whole changing nothing, though it changes From's; an earlier commit
// with no trailer is refused, though the round's own commits carry it, and so
// is a round's commit with another ticket's; each names the tip it refused,
// and none names From, which origin holds. A tip not built on From says so,
// and not that the branch does not descend from its base; so does a branch
// reset to its base, which names no commit. What passes lists the commits
// from the base. git is not asked whether the tip each refusal names is
// origin's.
func TestARoundIsVerifiedAsANewRunIsWithNoGit(t *testing.T) {
	const fakeFrom = "fedcba9876543210fedcba9876543210fedcba98"
	onBranch := func(tip string) string {
		return "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + tip + "\tHEAD\n" + tip + "\trefs/heads/" + fakeBranch + "\n"
	}
	for _, c := range []struct {
		name string
		// tip is where the clone's branch stands; base and beyond what git
		// lists of base..tip and From..tip, a commit and its trailers each.
		tip          string
		base, beyond string
		sameTree     bool
		notOnFrom    bool
		refusal      error
		says, refuse string
	}{
		{"commits beyond From", fakeTip, fakeFrom + "\nex-3f9a1c2\n\x00" + fakeTip + "\nex-3f9a1c2\n", fakeTip + "\nex-3f9a1c2\n", false, false, nil, "", ""},
		{"a tip whose tree is the base's", fakeTip, fakeFrom + "\nex-3f9a1c2\n\x00" + fakeTip + "\nex-3f9a1c2\n", fakeTip + "\nex-3f9a1c2\n", true, false,
			ErrNoChanges, "the 2 commit(s) on " + fakeBranch + " since its base " + fakeBase[:10] + " add up to exactly the base's tree, so with this round the branch as a whole now changes nothing against its base. If the ticket needs no change, say so in a ticket comment and make no commits", fakeTip},
		{"an earlier commit with no trailer", fakeTip, fakeFrom + "\n\x00" + fakeTip + "\nex-3f9a1c2\n", fakeTip + "\nex-3f9a1c2\n", false, false, ErrTrailer, "commit " + fakeFrom[:10], fakeTip},
		{"a round's commit with another ticket's trailer", fakeTip, fakeFrom + "\nex-3f9a1c2\n\x00" + fakeTip + "\nex-0000001\n", fakeTip + "\nex-0000001\n", false, false, ErrTrailer, "carries the trailer Saasy-Ticket with the value `ex-0000001`", fakeTip},
		{"an earlier commit with no trailer and no commit beyond it", fakeFrom, fakeFrom + "\n\x00", "", false, false, ErrTrailer, "commit " + fakeFrom[:10], ""},
		{"a tip not built on From", fakeTip, fakeTip + "\nex-3f9a1c2\n", fakeTip + "\nex-3f9a1c2\n", false, true, ErrNotDescended, "the ticket branch is not built on the commit its run was given: " + fakeBranch + " at " + fakeTip[:10] + " is not built on " + fakeFrom[:10] + ", the commit this round continued", fakeTip},
		{"a branch reset to its base", fakeBase, "", "", false, false, ErrNotDescended, "the ticket branch is not built on the commit its run was given: " + fakeBranch + " at " + fakeBase[:10] + " is not built on " + fakeFrom[:10] + ", the commit this round continued; the round must add commits on top of the branch as it was given, history is never rewritten", ""},
	} {
		var verified bool
		fakeGit(t, func(args []string) fake {
			last := args[len(args)-1]
			switch {
			case slices.Contains(args, "update-ref") && !slices.Contains(args, "-d"):
				verified = true
			case slices.Contains(args, "ls-remote"):
				return fake{out: onBranch(c.tip)}
			case slices.Contains(args, "merge-base") && slices.Contains(args, fakeFrom) && c.notOnFrom:
				return fake{status: 1}
			case strings.HasSuffix(last, "^{tree}") && c.sameTree && last != fakeFrom+"^{tree}":
				return fake{out: "the base's tree\n"}
			case strings.HasSuffix(last, "^{tree}"):
				return fake{out: last[:8] + "\n"}
			case slices.Contains(args, "rev-parse"):
				return fake{out: c.tip + "\n"}
			case slices.Contains(args, "--reverse") && strings.HasPrefix(last, fakeBase+".."):
				return logged(c.base)
			case slices.Contains(args, "--reverse") && strings.HasPrefix(last, fakeFrom+".."):
				return logged(c.beyond)
			case slices.Contains(args, "-1"):
				return fake{out: "a subject\n"}
			}
			return fake{}
		})
		got, err := collectable(t).Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase, From: fakeFrom})
		if c.refusal == nil {
			if err != nil || got.Tip != fakeTip || !slices.Equal(got.Commits, []string{fakeFrom, fakeTip}) || !verified {
				t.Errorf("%s: Collect = %+v, %v; want the commits from the base", c.name, got, err)
			}
			continue
		}
		if !errors.Is(err, c.refusal) || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "does not descend from its base commit") || got.Refused != c.refuse || got.Tip != "" || verified {
			t.Errorf("%s: Collect = %+v, %v; want %q, %q refused", c.name, got, err, c.says, c.refuse)
		}
	}
}

func TestRepoName(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:saasyville/example.git":     "example",
		"https://github.com/saasyville/example":     "example",
		"https://github.com/saasyville/example.git": "example",
		"ssh://git@host:2222/org/api.git/":          "api",
		"/srv/git/remote.git":                       "remote",
	} {
		got, err := RepoName(remote)
		if err != nil || got != want {
			t.Errorf("RepoName(%q) = %q, %v; want %q", remote, got, err, want)
		}
	}
	for _, remote := range []string{"", "/", "https://host/..", "git@host:org/.git"} {
		if got, err := RepoName(remote); err == nil {
			t.Errorf("RepoName(%q) = %q, want an error", remote, got)
		}
	}
}

// A repository's key is its remote's host, owner, and name as
// codehost.ParseRemote reads them, letter case folded, so ssh's short form, an
// https URL, and an ssh URL with a port and a trailing slash name one
// repository; another owner is another; a folder on this machine is its own
// key, its trailing slash taken off. The config's rows are config's test of
// this name, and the checkout's are
// TestSeveralBuildersShareTheirRepositorysCheckout.
func TestSeveralBuildersOnOneRepository(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:Acme/API.git":           "github.com/acme/api",
		"https://github.com/acme/api":           "github.com/acme/api",
		"https://GitHub.com/acme/api.git":       "github.com/acme/api",
		"ssh://git@github.com:22/acme/api.git/": "github.com/acme/api",
		"git@github.com:other/api.git":          "github.com/other/api",
		"https://gitlab.example/group/sub/api":  "gitlab.example/group/sub/api",
		"/srv/git/api.git":                      "/srv/git/api.git",
		"/srv/git/api.git/":                     "/srv/git/api.git",
		"/srv/git/API.git":                      "/srv/git/API.git",
	} {
		if got := RepoKey(remote); got != want {
			t.Errorf("RepoKey(%q) = %q, want %q", remote, got, want)
		}
	}
	if host, path, ok := SplitRemote("git@github.com:acme/api.git"); !ok || host != "github.com" || path != "acme/api" {
		t.Errorf("SplitRemote: %q %q %v", host, path, ok)
	}
	if _, _, ok := SplitRemote("/srv/git/api.git"); ok {
		t.Error("a folder on this machine names no code host")
	}
}

func TestValidateRefusesUnusableRepos(t *testing.T) {
	const run = "00000000-0000-4000-8000-000000000001"
	ok := BuilderRepo{Builder: "api", Remote: "r", Checkout: "/c/api", Clone: "/b/api/" + run}
	if err := ok.validate(); err != nil {
		t.Fatalf("baseline should validate: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*BuilderRepo)
		want   string
	}{
		{"relative checkout", func(r *BuilderRepo) { r.Checkout = "c/api" }, "absolute"},
		{"relative clone", func(r *BuilderRepo) { r.Clone = "b/api/" + run }, "absolute"},
		{"clone is the checkout", func(r *BuilderRepo) { r.Clone = "/c/api/" }, "same directory"},
		{"clone inside the checkout", func(r *BuilderRepo) { r.Clone = "/c/api/builders/api/" + run }, "must not contain one another"},
		{"checkout inside the clone", func(r *BuilderRepo) { r.Checkout = "/b/api/" + run + "/checkout" }, "must not contain one another"},
		{"clone in another builder's folder", func(r *BuilderRepo) { r.Clone = "/b/web/" + run }, "named for the run's ID"},
		{"clone is the builder's folder itself", func(r *BuilderRepo) { r.Clone = "/b/api" }, "named for the run's ID"},
		{"clone not named for a run", func(r *BuilderRepo) { r.Clone = "/b/api/latest" }, "named for the run's ID"},
		{"no remote", func(r *BuilderRepo) { r.Remote = "" }, "remote"},
		{"base branch with a refspec", func(r *BuilderRepo) { r.BaseBranch = "main:refs/heads/x" }, "base branch"},
		{"a branch to take over that is no ticket's", func(r *BuilderRepo) { r.TakesOver = "agent/web/*" }, "not a ticket branch"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ok
			c.mutate(&r)
			if err := r.validate(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestParseHead(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const name = "agent/api/ex-3f9a1c2"
	for out, want := range map[string]headState{
		"ref: refs/heads/agent/api/ex-3f9a1c2\tHEAD\n" + commit + "\tHEAD\n": {ref: "refs/heads/agent/api/ex-3f9a1c2", born: true, commit: commit},
		commit + "\tHEAD\n":                {born: true, commit: commit}, // detached
		"ref: refs/heads/blank\tHEAD\n":    {ref: "refs/heads/blank"},    // unborn, branch reported
		"":                                 {},                           // unborn, nothing reported
		"not-a-commit\tHEAD\n":             {},                           // a line that is neither
		commit + "\trefs/heads/main\n":     {},                           // not HEAD, not the ticket's branch
		"ref: refs/heads/x\tHEAD\nnoise\n": {ref: "refs/heads/x"},
		// The ticket's branch, which a refusal names when HEAD is not on it.
		"ref: refs/heads/blank\tHEAD\n" + commit + "\trefs/heads/" + name + "\n": {ref: "refs/heads/blank", branch: commit},
	} {
		if got := parseHead(out, name); got != want {
			t.Errorf("parseHead(%q) = %+v, want %+v", out, got, want)
		}
	}
}

func TestCheckGitVersion(t *testing.T) {
	for _, out := range []string{
		"git version 2.50.1 (Apple Git-155)\n",
		"git version 2.45.1",
		"git version 2.45.2",
		"git version 2.46.0.rc1",
		"git version 2.45.1.windows.1",
		"git version 3.0",
	} {
		if err := checkGitVersion(out); err != nil {
			t.Errorf("%q should be accepted: %v", out, err)
		}
	}
	for out, want := range map[string]string{
		"git version 2.45.0":                 "older than 2.45.1",
		"git version 2.43.0":                 "older than 2.45.1",
		"git version 2.39.5 (Apple Git-154)": "older than 2.45.1",
		"git version 1.9":                    "older than 2.45.1",
		"zsh: command not found: git":        "cannot read a version",
		"":                                   "cannot read a version",
	} {
		if err := checkGitVersion(out); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want an error containing %q, got %v", out, want, err)
		}
	}
}

func TestParseStatus(t *testing.T) {
	// "A " and "D " are the index against the daemon checkout's HEAD: files
	// the branch added or removed, committed, and no change in the work tree.
	out := " M internal/a.go\x00?? notes with space.txt\x00 D gone.go\x00A  added-on-branch.go\x00D  removed-on-branch.go\x00AM added-then-edited.go\x00"
	want := []string{"M internal/a.go", "?? notes with space.txt", "D gone.go", "M added-then-edited.go"}
	if got := parseStatus(out); !reflect.DeepEqual(got, want) {
		t.Errorf("parseStatus = %q, want %q", got, want)
	}
	if got := parseStatus(""); len(got) != 0 {
		t.Errorf("a clean tree should give no entries, got %q", got)
	}
}

// The sweep leaves in place an earlier run's clone that Spare names a reason
// for, and says it in one line naming the run and why; the rest it removes as
// before. With no Spare it removes them all.
func TestTheSweepSparesWhatSpareNames(t *testing.T) {
	const kept, gone = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	parent := t.TempDir()
	for _, run := range []string{kept, gone} {
		if err := os.MkdirAll(filepath.Join(parent, run, "work"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	asked := map[string]bool{}
	r := BuilderRepo{Builder: "api", Spare: func(run string) string {
		asked[run] = true
		if run == kept {
			return "its verified commit 0123456789 never reached origin"
		}
		return ""
	}}
	if err := r.sweep(parent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(parent, kept, "work")); err != nil || !asked[gone] {
		t.Errorf("the spared clone: %v; asked %v", err, asked)
	}
	if _, err := os.Stat(filepath.Join(parent, gone)); !os.IsNotExist(err) {
		t.Errorf("the clone Spare did not name is still there: %v", err)
	}
	if log := logged.String(); strings.Count(log, "is kept") != 1 || !strings.Contains(log, "run="+kept) || !strings.Contains(log, "never reached origin") {
		t.Errorf("the spared clone was said as:\n%s", log)
	}
	r.Spare = nil
	if err := r.sweep(parent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(parent, kept)); !os.IsNotExist(err) {
		t.Errorf("with no Spare the sweep keeps a clone: %v", err)
	}
}

// The clone of a run that goes is kept with nothing said, and Spare, which
// would have let it go, is not asked of it; one whose run cannot be asked about
// is kept and said, and nobody is told to remove it; and the clone of a run
// that has ended is Spare's to judge. A staging folder is asked about the same
// way, by the run it is named for, and one that names no run goes.
func TestTheSweepKeepsTheCloneOfARunThatGoes(t *testing.T) {
	const going, unknown, ended = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	kept := map[string]bool{stagedPrefix + "1234567890": false}
	for run, want := range map[string]bool{going: true, unknown: true, ended: false} {
		kept[run], kept[stagedPrefix+run] = want, want
	}
	parent := t.TempDir()
	for name := range kept {
		if err := os.MkdirAll(filepath.Join(parent, name, "work"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	var asked []string
	r := BuilderRepo{Builder: "api",
		Goes: func(run string) (bool, error) {
			if run == unknown {
				return false, errors.New("its lock could not be opened")
			}
			return run == going, nil
		},
		Spare: func(run string) string { asked = append(asked, run); return "" },
	}
	if err := r.sweep(parent); err != nil {
		t.Fatal(err)
	}
	for name, want := range kept {
		_, err := os.Stat(filepath.Join(parent, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if (err == nil) != want {
			t.Errorf("clone %s: kept %v, want %v", name, err == nil, want)
		}
	}
	if len(asked) != 1 || asked[0] != ended {
		t.Errorf("Spare was asked of %v, want the ended run alone", asked)
	}
	log := logged.String()
	if strings.Contains(log, going) || strings.Contains(log, "by hand") || strings.Count(log, "is kept") != 2 || strings.Count(log, "its lock could not be opened") != 2 || !strings.Contains(log, filepath.Join(parent, unknown)) || !strings.Contains(log, stagedPrefix+unknown) {
		t.Errorf("the clones kept were said as:\n%s", log)
	}
}

// A git call of the salvage's form of the repository (OwnGroup), its
// checkout's and its origin's alike, is started in a process group of its
// own, as the gate starts a check, and its context's end stops the whole
// group; any other call stays in its caller's group, and its end stops the
// process alone. Each command is the one the package builds, seen through
// observe, with the program swapped for a shell that leaves a child behind in
// its group, so that no git is needed. The child left going, as the caller's
// group's is, or as a salvage's is when the row fails, ends by itself with
// the test's temp directory, and is not killed by its number.
func TestTheSalvagesGitIsInAGroupOfItsOwn(t *testing.T) {
	for _, salvage := range []bool{true, false} {
		r := BuilderRepo{Builder: "api", Remote: "/srv/git/api.git", Checkout: t.TempDir(), OwnGroup: salvage}
		reached, _, err := r.toOrigin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]call{"the checkout's": r.checkout(local), "origin's": reached} {
			var seen []*exec.Cmd
			observe = func(cmd *exec.Cmd) { seen = append(seen, cmd) }
			ctx, cancel := context.WithCancel(t.Context())
			cmd := c.command(ctx, []string{"status"})
			observe = nil
			if len(seen) != 1 || (cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid) != salvage {
				t.Fatalf("salvage %v, %s call: observed %d, its own group %v", salvage, name, len(seen), cmd.SysProcAttr)
			}
			// The child is the shell's; it is reached by a stop of the group
			// alone.
			cmd.Path, cmd.Args, cmd.Env = "/bin/sh", []string{"sh", "-c", lingering(aliveFile(t)) + " & echo $!; wait"}, nil
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var child int
			if _, err := fmt.Fscan(out, &child); err != nil {
				t.Fatal(err)
			}
			cancel()
			_ = cmd.Wait()
			gone := false
			for until := time.Now().Add(time.Second); !gone && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
				gone = syscall.Kill(child, 0) != nil
			}
			if gone != salvage {
				t.Errorf("salvage %v, %s call: the child in its group is gone %v after its context ended", salvage, name, gone)
			}
		}
	}
}

// The sweep's reading of a clone's answer for its HEAD and its ticket branch
// takes HEAD and the branch as parseHead does, passes over another ref the
// patterns matched by their tail (a clone made from the checkout holds
// refs/remotes/origin/HEAD), and refuses an answer with a line that is not a
// ref's, since what the clone holds is then not known.
func TestTheClonesAnswerIsReadWhole(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const name = "agent/api/ex-3f9a1c2"
	got, err := readHead("ref: refs/heads/"+name+"\tHEAD\n"+commit+"\tHEAD\n"+commit+"\trefs/heads/"+name+"\n"+
		"ref: refs/remotes/origin/"+name+"\trefs/remotes/origin/HEAD\n"+commit+"\trefs/remotes/origin/HEAD\n", name)
	if err != nil || got != (headState{ref: "refs/heads/" + name, born: true, commit: commit, branch: commit}) {
		t.Errorf("a whole answer: %+v, %v", got, err)
	}
	if got, err := readHead("", name); err != nil || got != (headState{}) {
		t.Errorf("an empty answer: %+v, %v", got, err)
	}
	for _, out := range []string{"not-a-commit\tHEAD\n", commit + "\tHEAD\nnoise\n", "ref: \tHEAD\n", commit + "\t\n"} {
		if _, err := readHead(out, name); err == nil || !strings.Contains(err.Error(), "holds a line that cannot be read") {
			t.Errorf("%q: %v", out, err)
		}
	}
}

// A refusal of Collect's holds the Builder's words whole in its message, and
// Said hands each to the caller's cut with its bound, saasy's own words
// passing as they are; the rule broken is what it unwraps to. Each Builder's
// part is set as code after its cut, so the cut keeps the closing backtick.
func TestARefusalHoldsTheBuildersWordsWhole(t *testing.T) {
	long := strings.Repeat("w", 200)
	err := &Refusal{Err: ErrTrailer, Parts: []Part{{Text: "commit 0123456789 ("}, {Text: long, Max: 72}, {Text: ") has no trailer"}}}
	if want := ErrTrailer.Error() + ": commit 0123456789 (`" + long + "`) has no trailer"; err.Error() != want || !errors.Is(err, ErrTrailer) {
		t.Errorf("the message: %q", err.Error())
	}
	var cut []string
	said := err.Said(func(s string, max int) string {
		cut = append(cut, fmt.Sprintf("%d %d", len(s), max))
		return "<" + s[:max] + ">"
	})
	if !slices.Equal(cut, []string{"200 72"}) || !strings.Contains(said, "(`<"+long[:72]+">`) has no trailer") {
		t.Errorf("said: %q; cut %q", said, cut)
	}
}

func TestParseTrailerLog(t *testing.T) {
	out := "aaa\nex-1\n\x00bbb\n\x00ccc\nex-1\nex-2\n\x00"
	want := []commitTickets{
		{ID: "aaa", Tickets: []string{"ex-1"}},
		{ID: "bbb"},
		{ID: "ccc", Tickets: []string{"ex-1", "ex-2"}},
	}
	if got := parseTrailerLog(out); !reflect.DeepEqual(got, want) {
		t.Errorf("parseTrailerLog = %+v, want %+v", got, want)
	}
	if got := parseTrailerLog(""); len(got) != 0 {
		t.Errorf("no commits should give no records, got %+v", got)
	}
}

func TestSummarizeBoundsAndCleansBuilderText(t *testing.T) {
	changes := make([]string, 0, dirtyShown+3)
	for i := 0; i < dirtyShown+3; i++ {
		changes = append(changes, "?? file\x1b[31m\n")
	}
	got := summarize(changes)
	if strings.ContainsAny(got, "\x1b\n") {
		t.Errorf("control characters must not reach a message: %q", got)
	}
	if !strings.HasSuffix(got, "and 3 more") {
		t.Errorf("want the overflow counted, got %q", got)
	}
	if changes[0] != "?? file\x1b[31m\n" {
		t.Errorf("summarize must not rewrite its input, got %q", changes[0])
	}
}

// A message is cut after the secrets are taken out: summarize keeps each path
// it shows whole, however long, for the run to take its secrets out of the
// message before it cuts it.
func TestSummarizeLeavesAPathWhole(t *testing.T) {
	long := "?? " + strings.Repeat("d", 150) + "/ghp_secretThatStandsAcrossTheOldCut.txt"
	if got := summarize([]string{long}); got != long {
		t.Errorf("summarize cut the path: %q", got)
	}
}

func TestGitEnvDropsInheritedGitVariables(t *testing.T) {
	t.Setenv("GIT_DIR", "/somewhere/else/.git")
	t.Setenv("GIT_INDEX_FILE", "/somewhere/else/index")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.fsmonitor")
	t.Setenv("GIT_CONFIG_VALUE_0", "/evil")
	t.Setenv("GIT_SSH_COMMAND", "/evil")
	t.Setenv("SAASY_KEPT", "yes")

	has := func(env []string, kv string) bool {
		for _, e := range env {
			if e == kv {
				return true
			}
		}
		return false
	}
	for _, p := range []profile{local, network} {
		env := gitEnv(p, "GIT_INDEX_FILE=/ours")
		for _, e := range env {
			if strings.HasPrefix(e, "GIT_") && strings.Contains(e, "evil") || strings.Contains(e, "/somewhere/else") {
				t.Errorf("profile %d: inherited %q must be dropped", p, e)
			}
		}
		if has(env, "GIT_CONFIG_COUNT=1") {
			t.Errorf("profile %d: inherited GIT_CONFIG_COUNT must be dropped", p)
		}
		for _, want := range []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_INDEX_FILE=/ours", "SAASY_KEPT=yes"} {
			if !has(env, want) {
				t.Errorf("profile %d: want %s in the environment", p, want)
			}
		}
		if got := has(env, "GIT_CONFIG_GLOBAL="+os.DevNull); got != (p == local) {
			t.Errorf("profile %d: global config off = %v, want %v", p, got, p == local)
		}
	}
}
