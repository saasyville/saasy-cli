package vcs

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// Through fakeGit, each way the checkout does not hold a commit as its
// branch's verified one is a *NotVerifiedError of its own cause, whose words
// name the branch, the commits it is about, and what to do next where a person
// can do it; and a git command that failed at any of the same steps is none,
// and carries git's own words.
func TestACommitNotHeldAsVerifiedIsToldFromAGitThatFailed(t *testing.T) {
	const verified, stands, onBase, history, onOrigin = "verified", "show-ref", "on its base", "rev-list", "on origin"
	step := func(args []string) string {
		last := args[len(args)-1]
		switch {
		case slices.Contains(args, "rev-parse"):
			return verified
		case slices.Contains(args, stands):
			return stands
		case slices.Contains(args, history):
			return history
		case slices.Contains(args, "merge-base") && last == fakeTip:
			return onBase
		case slices.Contains(args, "merge-base"):
			return onOrigin
		}
		return ""
	}
	other := strings.Repeat("9", 40)
	broken := fake{sh: `echo "fatal: the disk went away" >&2; exit 128`}
	const gits = "the disk went away"
	for name, c := range map[string]struct {
		answers map[string]fake
		want    *NotVerifiedError
		facts   []string
	}{
		"no commit verified":                       {map[string]fake{verified: {status: 1}, stands: {status: 2}}, &NotVerifiedError{Why: NotVerifiedYet}, []string{"has not verified", "collect the branch first"}},
		"another commit verified":                  {map[string]fake{verified: {out: other}}, &NotVerifiedError{Why: VerifiedAtAnother, Held: other}, []string{"verified " + fakeBranch + " at " + other[:10], "not at " + fakeTip[:10], "collect the branch again"}},
		"a commit not built on its base":           {map[string]fake{onBase: {status: 1}}, &NotVerifiedError{Why: NotOnItsBase}, []string{fakeBase[:10]}},
		"a base no part of the commit's history":   {map[string]fake{onBase: broken, history: {out: fakeTip + "\n" + other + "\n"}}, &NotVerifiedError{Why: NotOnItsBase}, []string{fakeBase[:10]}},
		"a base that is not origin's":              {map[string]fake{onOrigin: {status: 1}}, &NotVerifiedError{Why: BaseNotOrigins}, []string{fakeBase[:10], "origin", "main"}},
		"a verified ref whose commit is not read":  {map[string]fake{verified: {status: 1}, stands: {}}, nil, nil},
		"a verified ref that cannot be looked up":  {map[string]fake{verified: {status: 1}, stands: {status: 1}}, nil, nil},
		"git failed on the verified ref":           {map[string]fake{verified: broken}, nil, []string{gits}},
		"git failed on the commit's history":       {map[string]fake{onBase: broken, history: broken}, nil, []string{fakeBase[:10], gits}},
		"git failed on a base the history lists":   {map[string]fake{onBase: broken, history: {out: fakeTip + "\n" + fakeBase + "\n"}}, nil, []string{fakeBase[:10], gits}},
		"git failed on the base's place at origin": {map[string]fake{onOrigin: broken}, nil, []string{fakeBase[:10], gits}},
	} {
		t.Run(name, func(t *testing.T) {
			var followUp []string
			fakeGit(t, func(args []string) fake {
				at := step(args)
				if at == stands || at == history {
					followUp = append(followUp, args[slices.Index(args, at):]...)
				}
				if answer, told := c.answers[at]; told {
					return answer
				}
				if at == verified {
					return fake{out: fakeTip}
				}
				return fake{}
			})
			_, err := fakeRepo(t).Changes(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip})
			// Each follow-up is asked exactly where the row gives it an
			// answer, even when both answers lead to the same git error.
			var wantArgs []string
			if _, ok := c.answers[stands]; ok {
				wantArgs = []string{stands, "--exists", verifiedRef + fakeBranch}
			}
			if _, ok := c.answers[history]; ok {
				wantArgs = []string{history, fakeTip}
			}
			if !slices.Equal(followUp, wantArgs) {
				t.Errorf("git follow-up %q, want %q", followUp, wantArgs)
			}
			if err == nil {
				t.Fatal("not refused")
			}
			for _, fact := range append(c.facts, fakeBranch) {
				if !strings.Contains(err.Error(), fact) {
					t.Errorf("refused as %q, want it to say %q", err, fact)
				}
			}
			var got *NotVerifiedError
			if errors.As(err, &got) != (c.want != nil) {
				t.Fatalf("the refusal is %+v, want %+v", got, c.want)
			}
			if c.want == nil {
				return
			}
			want := *c.want
			want.Branch, want.Tip, want.Base, want.BaseBranch = fakeBranch, fakeTip, fakeBase, "main"
			if *got != want {
				t.Errorf("the refusal is %+v, want %+v", *got, want)
			}
		})
	}
}
