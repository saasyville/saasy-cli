package vcs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// The credential's header is set for the URL's own host through git's
// configuration environment, and only over https, or plain http to this
// machine; a folder takes none. Beside it, http.followRedirects is written as
// initial, git's default written out: git follows a redirect of a call's first
// request only, and the requests after it go where that redirect led; whether
// git sends the header to a host it was redirected to is not verified
// (.saasy/blueprints/knowledge/gotchas.md).
func TestTheHeaderGoesToTheHostOverHTTPSAlone(t *testing.T) {
	const header = "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dG9r"
	for addr, key := range map[string]string{
		"https://github.com/org/api.git":    "http.https://github.com/.extraHeader",
		"http://127.0.0.1:8080/org/api.git": "http.http://127.0.0.1:8080/.extraHeader",
	} {
		env, err := headerEnv(addr, header)
		if want := []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=" + key, "GIT_CONFIG_VALUE_0=" + header, "GIT_CONFIG_KEY_1=http.followRedirects", "GIT_CONFIG_VALUE_1=initial"}; err != nil || !slices.Equal(env, want) {
			t.Errorf("%s: %q, %v; want %q", addr, env, err, want)
		}
	}
	if env, err := headerEnv("/srv/git/api.git", ""); err != nil || env != nil {
		t.Errorf("a folder: %q, %v", env, err)
	}
	for _, c := range []struct{ addr, header, want string }{
		{"http://github.com/org/api.git", header, "a credential is sent over https alone"},
		{"https://x-access-token:tok@github.com/org/api.git", header, "no name, password"},
		{"https://github.com/org/api.git?x=1", header, "no name, password, query"},
		{"ssh://git@github.com/org/api.git", header, "is not an https URL"},
		{"git@github.com:org/api.git", header, "is not an https URL"},
		{"https://github.com/org/api.git", "", "empty"},
		{"https://github.com/org/api.git", header + "\nX-Other: 1", "more than one line"},
		{"/srv/git/api.git", header, "a credential is sent to a code host only"},
	} {
		env, err := headerEnv(c.addr, c.header)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "eC1hY2Nl") {
			t.Errorf("%s with %q: %q, %v; want a refusal holding %q and not the header", c.addr, c.header, env, err, c.want)
		}
	}
}

// What git says on standard error when the host refused a fetch, as fakeGit
// plays it: GitHub's 404 to the first request and to the second, a 401 git
// would have asked a person about, a 403, and a ref origin does not hold.
const (
	refusedNotFound = "remote: Repository not found.\nfatal: repository 'https://github.com/org/api.git/' not found"
	refusedRPC      = "error: RPC failed; HTTP 404 curl 22 The requested URL returned error: 404\nfatal: expected flush after ref listing"
	refusedNoLogin  = "fatal: could not read Username for 'https://github.com': terminal prompts disabled"
	refusedDenied   = "remote: Permission to org/api.git denied to example[bot].\nfatal: unable to access 'https://github.com/org/api.git/': The requested URL returned error: 403"
	refusedNoRef    = "fatal: couldn't find remote ref refs/heads/" + fakeBranch
)

// newCredentialWorld plays, through fakeGit, a host whose fetches and pushes
// are refused with each of refused in turn and taken after them, on a clock
// of the test's that only pause moves; and a Builder's repository whose
// Origin hands a header of its own at each ask, minted age before the clock's
// start, or with no mint when age is negative. It returns the repository, the
// git commands seen, the waits paused, and the lines said.
func newCredentialWorld(t *testing.T, age time.Duration, refused ...string) (BuilderRepo, *[]faked, *[]time.Duration, *[]string) {
	t.Helper()
	now := time.Date(2026, 11, 9, 10, 16, 0, 0, time.UTC)
	waited, said := &[]time.Duration{}, &[]string{}
	was := pause
	clock = func() time.Time { return now }
	pause = func(_ context.Context, d time.Duration) error {
		*waited = append(*waited, d)
		now = now.Add(d)
		return nil
	}
	t.Cleanup(func() { clock, pause = time.Now, was })
	reached := 0
	seen := fakeGit(t, func(args []string) fake {
		switch {
		case slices.Contains(args, "fetch") || slices.Contains(args, "push"):
			if reached++; reached <= len(refused) {
				return fake{sh: `printf '%s\n' "$1" >&2; exit 128`, out: refused[reached-1]}
			}
		case slices.Contains(args, "rev-parse"):
			return fake{out: fakeTip + "\n"}
		}
		return fake{}
	})
	r := fakeRepo(t)
	minted, asks := now.Add(-age), 0
	if age < 0 {
		minted = time.Time{}
	}
	r.Origin = func(context.Context) (Reach, error) {
		asks++
		return Reach{URL: "https://github.com/org/api.git", Header: fmt.Sprintf("Authorization: Basic eC1hY2Nlc3MtdG9rZW46a%d", asks), Minted: minted}, nil
	}
	r.Waiting = func(line string) { *said = append(*said, line) }
	return r, seen, waited, said
}

// A fetch from origin, the base's or a round's, refused as not found or
// unauthenticated while the credential it carries is under a minute old is
// run again as it was, with that same credential and no new ask of Origin,
// after 3, then 10, then 30 seconds, each wait said through Waiting in one
// line naming the fetch, the try, and the wait; a try the host takes goes on
// as before. Past the last try, once the credential is a minute old, for a
// credential with no mint, and on a failure of another kind, the fetch fails
// with git's own error and is not run again.
func TestAFetchRefusedWithANewCredentialIsTriedAgainWithTheSameOne(t *testing.T) {
	const (
		baseFetch  = "the fetch of main from /srv/git/api.git"
		roundFetch = "the fetch of " + fakeBranch + " from /srv/git/api.git to continue it"
	)
	all := []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second}
	for _, c := range []struct {
		name string
		// round is FetchRound's fetch, else Base's.
		round bool
		// age is the credential's age at the fetch's first try; negative for a
		// credential with no mint.
		age     time.Duration
		refused []string
		waits   []time.Duration
		// failed is what the fetch's error holds; "" for a fetch taken.
		failed string
	}{
		{"the base's fetch, taken at its second try", false, 0, []string{refusedNotFound}, all[:1], ""},
		{"the base's fetch, taken at its third try", false, time.Second, []string{refusedRPC, refusedNoLogin}, all[:2], ""},
		{"a round's fetch, taken at its second try", true, 0, []string{refusedDenied}, all[:1], ""},
		{"a round's fetch, taken at its third try", true, 2 * time.Second, []string{refusedNotFound, refusedRPC}, all[:2], ""},
		{"the base's fetch, refused at every try", false, 0, []string{refusedNotFound, refusedNotFound, refusedNotFound, refusedNotFound}, all, "fetching main from /srv/git/api.git: git fetch --quiet --no-recurse-submodules https://github.com/org/api.git +refs/heads/main:refs/remotes/origin/main: remote: Repository not found."},
		{"a round's fetch, refused at every try", true, 0, []string{refusedRPC, refusedRPC, refusedRPC, refusedRPC}, all, "fetching " + fakeBranch + " from /srv/git/api.git to continue it: git fetch --quiet --no-tags --no-recurse-submodules --no-write-fetch-head --refmap= https://github.com/org/api.git +refs/heads/" + fakeBranch + ":" + continuedRef + "00000000-0000-4000-8000-000000000001/" + fakeBranch + ": error: RPC failed; HTTP 404"},
		{"the base's fetch with a credential a minute old", false, time.Minute, []string{refusedNotFound}, nil, "remote: Repository not found."},
		{"the base's fetch as its credential turns a minute old", false, 50 * time.Second, []string{refusedNotFound, refusedNotFound, refusedNotFound}, all[:2], "remote: Repository not found."},
		{"a round's fetch with a credential that has no mint", true, -1, []string{refusedNotFound}, nil, "remote: Repository not found."},
		{"the base's fetch with a credential that has no mint", false, -1, []string{refusedNoLogin}, nil, "could not read Username"},
		{"a round's fetch failed for another reason", true, 0, []string{refusedNoRef}, nil, "couldn't find remote ref"},
	} {
		r, seen, waited, said := newCredentialWorld(t, c.age, c.refused...)
		var err error
		what := baseFetch
		if c.round {
			what = roundFetch
			_, err = r.FetchRound(t.Context(), "ex-3f9a1c2", fakeBranch, fakeBase, fakeTip)
		} else {
			_, err = r.Base(t.Context())
		}
		if (c.failed == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.failed) {
			t.Errorf("%s: %v; want %q", c.name, err, c.failed)
		}
		// The header each try carried: Origin hands another at each ask.
		var headers []string
		for _, call := range *seen {
			if slices.Contains(call.args, "fetch") {
				header := ""
				for _, kv := range call.env {
					if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_VALUE_0="); ok {
						header = v
					}
				}
				headers = append(headers, header)
			}
		}
		if len(headers) != len(c.waits)+1 || len(slices.Compact(slices.Clone(headers))) != 1 || headers[0] == "" {
			t.Errorf("%s: the fetch ran %d times with %q; want %d with one credential", c.name, len(headers), headers, len(c.waits)+1)
		}
		if !slices.Equal(*waited, c.waits) || len(*said) != len(c.waits) {
			t.Errorf("%s: waited %v and said %q; want %v, each said", c.name, *waited, *said, c.waits)
			continue
		}
		for i, line := range *said {
			if want := fmt.Sprintf("try %d of 4 in %s, with the same credential", i+2, c.waits[i]); !strings.HasPrefix(line, what+" was refused (") || !strings.HasSuffix(line, want) || strings.ContainsAny(line, "\r\n") {
				t.Errorf("%s: wait %d said %q; want one line naming %q and ending %q", c.name, i+1, line, what, want)
			}
		}
	}
}

// The push is not tried again, whatever its refusal and however new its
// credential: it comes long after the credential's mint.
func TestAPushRefusedWithANewCredentialIsNotTriedAgain(t *testing.T) {
	r, seen, waited, said := newCredentialWorld(t, 0, refusedNotFound)
	err := r.Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip})
	pushes := 0
	for _, call := range *seen {
		if slices.Contains(call.args, "push") {
			pushes++
		}
	}
	if err == nil || !strings.Contains(err.Error(), "Repository not found") || pushes != 1 || len(*waited) != 0 || len(*said) != 0 {
		t.Errorf("a refused push: %v; pushed %d times, waited %v, said %q", err, pushes, *waited, *said)
	}
}

// git's words for a fetch the host refused as not found or unauthenticated
// over HTTP, a 401, a 403, or a 404 in any of the forms git gives them, are
// told from every other failure of a fetch, which is not tried again.
func TestOnlyANotFoundOrUnauthenticatedRefusalIsTriedAgain(t *testing.T) {
	for stderr, want := range map[string]bool{
		refusedNotFound: true,
		refusedRPC:      true,
		refusedNoLogin:  true,
		refusedDenied:   true,
		"fatal: repository 'https://github.com/org/api.git/' not found":                                    true,
		"fatal: Authentication failed for 'https://github.com/org/api.git/'":                               true,
		"error: RPC failed; HTTP 401 curl 22 The requested URL returned error: 401":                        true,
		"fatal: unable to access 'https://github.com/org/api.git/': The requested URL returned error: 403": true,
		refusedNoRef: false,
		"fatal: unable to access 'https://github.com/org/api.git/': Could not resolve host: github.com":    false,
		"fatal: unable to access 'https://github.com/org/api.git/': The requested URL returned error: 500": false,
		"error: RPC failed; HTTP 502 curl 22 The requested URL returned error: 502":                        false,
		"fatal: the remote end hung up unexpectedly":                                                       false,
		"fatal: unable to access 'https://github.com/org/api.git/': The requested URL returned error: 429": false,
	} {
		if got := refusedRe.MatchString(stderr); got != want {
			t.Errorf("%q tried again: %v, want %v", stderr, got, want)
		}
	}
}
