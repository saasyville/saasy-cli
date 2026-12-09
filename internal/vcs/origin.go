package vcs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Origin is a Builder's repository as the daemon reaches it on its code host.
// It is asked before each call that reaches the repository, and gives the URL
// the call goes to, built from the parsed remote, and the HTTP header that
// carries the credential of the moment there, with when the host made that
// credential (Reach). The header goes to git through its configuration
// environment (GIT_CONFIG_COUNT) as http.<scheme>://<host>/.extraHeader, so
// that it is on no command line and in no file, and the call runs on the local
// profile: no global config, so no credential helper and no SSH command of the
// user's. Beside it http.followRedirects is set to initial. A URL that is a
// folder on this machine takes no header.
type Origin func(ctx context.Context) (Reach, error)

// Reach is where a call reaches a Builder's repository, and with what.
type Reach struct {
	// URL is the repository's address: https on its code host, or a folder on
	// this machine.
	URL string
	// Header is the HTTP header that carries the credential there; "" for a
	// folder, which takes none.
	Header string
	// Minted is when the host made the credential Header carries, set where
	// the host may refuse a credential for a short while after it is made, as
	// GitHub may an App's installation token; zero for any other credential,
	// whose refusal is believed at once (fetchTried).
	Minted time.Time
}

// reach is a git call run in dir that reaches origin, and the address it
// names origin by. With no Origin that is name, under remoteProfile; with
// one, the URL Origin gives, with its header in the call's environment alone
// and the credential's mint on the call.
func (r BuilderRepo) reach(ctx context.Context, dir, name string) (call, string, error) {
	if r.Origin == nil {
		return call{profile: remoteProfile(r.Remote), dir: dir, group: r.OwnGroup}, name, nil
	}
	to, err := r.Origin(ctx)
	if err != nil {
		return call{}, "", fmt.Errorf("no credential to reach %s with: %w", r.Remote, err)
	}
	env, err := headerEnv(to.URL, to.Header)
	if err != nil {
		return call{}, "", err
	}
	return call{profile: local, dir: dir, env: env, group: r.OwnGroup, minted: to.Minted}, to.URL, nil
}

// A code host may refuse a credential it has just made for a short while,
// until every server of its has it: GitHub has answered a fetch carrying an
// App's installation token "Repository not found" less than a second after
// the token's mint, and taken the same token moments later; the lag is a few
// seconds, rarely tens. So a fetch refused as not found or unauthenticated
// while its credential is under newFor old is run again with that same
// credential after each of refusedWaits in turn, since a credential made
// again would be as new. A real refusal costs about three quarters of a
// minute, and a fetch the host takes nothing.
const newFor = time.Minute

var refusedWaits = []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second}

// refusedRe is git's word that the host refused a fetch over HTTP as not
// found or unauthenticated: the host's own "Repository not found" and git's
// "repository '<url>' not found" for a 404, git's "Authentication failed"
// for a 401 to a credential it sent, its "could not read Username" for a 401
// it would have asked a person about, and the status curl or git's RPC names
// for a 401, a 403, or a 404. git runs under LC_ALL=C (gitEnv), so it says
// them in these words.
var refusedRe = regexp.MustCompile(`(?i)repository not found|repository '[^']*' not found|authentication failed for|could not read (username|password) for|returned error: 40[134]\b|\bHTTP 40[134]\b`)

// clock is the time a credential's age is read by, and pause waits d, or
// until ctx ends; variables, so that a test waits for nothing.
var (
	clock = time.Now
	pause = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
)

// fetchTried runs fetch, a fetch from origin that what names, with args, and
// runs it again, as it is and with the credential it carries, after each of
// refusedWaits in turn while git says the host refused it as not found or
// unauthenticated (refusedRe) and that credential is under newFor old. Each
// wait is said in one line through Waiting. A try that succeeds ends it; past
// the last try, once the credential is newFor old, for a credential that is
// not new, on any other failure, and when ctx ends during a wait, the last
// try's error is returned, git's own.
func (r BuilderRepo) fetchTried(ctx context.Context, what string, fetch call, args ...string) error {
	return fetchTried(ctx, r.Waiting, what, fetch, args...)
}

// fetchTried is BuilderRepo.fetchTried for any repository that fetches with
// a credential, each wait said through waiting where it is set.
func fetchTried(ctx context.Context, waiting func(string), what string, fetch call, args ...string) error {
	_, err := fetch.run(ctx, args...)
	for try, wait := range refusedWaits {
		var ge *gitError
		age := clock().Sub(fetch.minted)
		if err == nil || fetch.minted.IsZero() || age >= newFor || !errors.As(err, &ge) || !refusedRe.MatchString(ge.Stderr) {
			break
		}
		if waiting != nil {
			waiting(fmt.Sprintf("%s was refused (%s) with a credential the host made %s ago, which it may not take yet: try %d of %d in %s, with the same credential", what, printable(firstLine(ge.Stderr), 200), age.Round(time.Second), try+2, len(refusedWaits)+1, wait))
		}
		if pause(ctx, wait) != nil {
			break
		}
		_, err = fetch.run(ctx, args...)
	}
	return err
}

// headerEnv is the environment that sets header for addr's host alone, or none
// for a folder. A header is sent over HTTPS only, or over plain HTTP to this
// machine itself, which nothing between can read. http.followRedirects is
// written as initial, git's default: git follows a redirect on the first
// request of a call only, and the requests after it go where that redirect
// led, another host's included. Whether git sends the header to a host it was
// redirected to is not verified (.saasy/blueprints/knowledge/gotchas.md). It
// stays initial so that a renamed repository's redirect still works for a
// daemon that pushes unattended.
func headerEnv(addr, header string) ([]string, error) {
	if filepath.IsAbs(addr) {
		if header != "" {
			return nil, fmt.Errorf("%s is a folder on this machine, and a credential is sent to a code host only", addr)
		}
		return nil, nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname()))) {
		return nil, fmt.Errorf("%q is not an https URL with no name, password, query, or fragment in it: a credential is sent over https alone", addr)
	}
	if header == "" || strings.ContainsFunc(header, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return nil, errors.New("the header for the code host is empty, or more than one line of printable text")
	}
	return []string{
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=http." + u.Scheme + "://" + u.Host + "/.extraHeader", "GIT_CONFIG_VALUE_0=" + header,
		"GIT_CONFIG_KEY_1=http.followRedirects", "GIT_CONFIG_VALUE_1=initial",
	}, nil
}

// loopback reports whether host names this machine itself.
func loopback(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}
