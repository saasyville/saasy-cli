package vcs

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pairsBefore reads a git command line as git reads it: the -c pairs before
// its command, the last of each key having the last word, and the command.
// -C takes the next argument; every other option before the command is one
// argument.
func pairsBefore(args []string) (pairs map[string]string, command string) {
	pairs = map[string]string{}
	for i := 1; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c" && i+1 < len(args):
			i++
			key, value, _ := strings.Cut(args[i], "=")
			pairs[strings.ToLower(key)] = value
		case a == "-C":
			i++
		case !strings.HasPrefix(a, "-"):
			return pairs, a
		}
	}
	return pairs, ""
}

// The keys pinned on a held repository hold no spare capacity, so that an
// append onto them makes an array of its own, and two appends never write the
// same place.
func TestTheHeldKeysHoldNoSpareCapacity(t *testing.T) {
	if cap(heldConfig) != len(heldConfig) {
		t.Errorf("heldConfig holds %d pairs in an array of %d: two appends onto it write the same place", len(heldConfig), cap(heldConfig))
	}
}

// The fetch that fills a gate checkout passes the two keys that start no
// housekeeping, as -c pairs before its command, so that nothing it started
// goes on writing in the folder once it has returned, and the gate's removal
// of the folder meets none. Through fakeGit, with no git run: the command
// line as the package builds it.
func TestTheGateCheckoutsFetchStartsNoHousekeeping(t *testing.T) {
	seen := fakeGit(t, func(args []string) fake {
		if slices.Contains(args, "rev-parse") {
			return fake{out: fakeTip + "\n"}
		}
		return fake{}
	})
	c := Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip}
	if err := fakeRepo(t).Snapshot(t.Context(), c, fakeTip, filepath.Join(t.TempDir(), "gate"), nil); err != nil {
		t.Fatal(err)
	}
	var fetches [][]string
	for _, call := range *seen {
		if _, command := pairsBefore(call.args); command == "fetch" {
			fetches = append(fetches, call.args)
		}
	}
	if len(fetches) != 1 || !slices.Contains(fetches[0], "+"+verifiedRef+fakeBranch+":"+gateRef) {
		t.Fatalf("the gate checkout's fetches: %q; want the one that fills it", fetches)
	}
	if pairs, _ := pairsBefore(fetches[0]); pairs["gc.auto"] != "0" || pairs["maintenance.auto"] != "false" {
		t.Errorf("the gate checkout's fetch %q does not pass -c gc.auto=0 -c maintenance.auto=false before its command", fetches[0])
	}
}

// Every fetch a Builder's repository makes into its daemon checkout passes
// the same two keys, as -c pairs before its command, with no Origin and with
// one: EnsureCheckout's, and so Base's, Branch's, and FreshClone's;
// FetchRound's; and Collect's. So nothing a fetch started goes on in the
// checkout once it has returned (what that leaves unpacked is in
// .saasy/blueprints/knowledge/gotchas.md). Through fakeGit, with no git run:
// each row's one fetch, told by its refspec, as the package builds it.
func TestTheDaemonCheckoutsFetchesStartNoHousekeeping(t *testing.T) {
	onBranch := "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + fakeTip + "\tHEAD\n" + fakeTip + "\trefs/heads/" + fakeBranch + "\n"
	base := "+refs/heads/main:refs/remotes/origin/main"
	for _, c := range []struct {
		name    string
		call    func(r BuilderRepo) error
		refspec string
	}{
		{"EnsureCheckout", func(r BuilderRepo) error { return r.EnsureCheckout(t.Context()) }, base},
		{"Base", func(r BuilderRepo) error { _, err := r.Base(t.Context()); return err }, base},
		{"Branch", func(r BuilderRepo) error { _, err := r.Branch(t.Context(), "ex-3f9a1c2", "a title"); return err }, base},
		{"FreshClone", func(r BuilderRepo) error { return r.FreshClone(t.Context()) }, base},
		{"FetchRound", func(r BuilderRepo) error {
			_, err := r.FetchRound(t.Context(), "ex-3f9a1c2", fakeBranch, fakeBase, fakeTip)
			return err
		}, "+refs/heads/" + fakeBranch + ":" + continuedRef + "00000000-0000-4000-8000-000000000001/" + fakeBranch},
		{"Collect", func(r BuilderRepo) error {
			gitFolder(t, r.Clone)
			_, err := r.Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase})
			return err
		}, "+refs/heads/" + fakeBranch + ":" + incomingRef + fakeBranch},
	} {
		for _, origin := range []bool{false, true} {
			name := c.name + " with no Origin"
			seen := fakeGit(t, func(args []string) fake {
				last := args[len(args)-1]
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
			r := fakeRepo(t)
			if origin {
				name = c.name + " with an Origin"
				r.Origin = func(context.Context) (Reach, error) {
					return Reach{URL: "https://github.com/org/api.git", Header: "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dG9r"}, nil
				}
			}
			if err := c.call(r); err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			var fetches [][]string
			for _, call := range *seen {
				if _, command := pairsBefore(call.args); command == "fetch" {
					fetches = append(fetches, call.args)
				}
			}
			if len(fetches) != 1 || !slices.Contains(fetches[0], c.refspec) {
				t.Errorf("%s: the fetches into the daemon checkout: %q; want the one of %s", name, fetches, c.refspec)
				continue
			}
			if pairs, _ := pairsBefore(fetches[0]); pairs["gc.auto"] != "0" || pairs["maintenance.auto"] != "false" {
				t.Errorf("%s: the fetch %q does not pass -c gc.auto=0 -c maintenance.auto=false before its command", name, fetches[0])
			}
		}
	}
}
