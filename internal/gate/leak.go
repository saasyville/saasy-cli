package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Bounds of the leak scan's reads: the allow-list at the base commit, and a
// file an entry of it names, read at the branch's commit to see that the
// entry still matches.
const (
	allowMax = 1 << 20
	entryMax = 32 << 20
)

// shownHits is how many hits a failed scan's sentence names; its output file
// names every one.
const shownHits = 20

// leakScan finds in the lines the branch adds or edits, `.saasy/` included and
// a binary file skipped, what public text may not hold (package scan): the
// project's ticket IDs, the charter's private words, the studio's exact list
// the run handed it, whole, so that a decision of the repository's own log
// named like a studio's is a hit like any other and no file of a studio ID's
// name excuses it, and the old numbered forms where the charter sets them. A
// hit passes only by an entry of the allow-list as the base commit holds it,
// so that no branch excuses its own. It reports whether the run goes on. A
// hit is the work's to mend, and the commands still run after it, so a round
// sees every failure at once; a branch that adds, changes, or deletes the
// allow-list, an entry stale at the branch's commit
// (scan.Scanner.Unmatched), and a list that cannot be used are the Chief's,
// and end the run as the other checks of the diff do; so do the added lines
// or the base's list that could not be read, the machine's. Where the scan
// fails more than one way it is marked the Chief's over the machine's, since
// a gate run again cannot mend what waits for a person, and the machine's
// over the work's, since hits read beside a failed read are not the branch's
// whole account.
func (r *run) leakScan(ctx context.Context) bool {
	base, tip := r.spec.Collected.Branch.Base, r.spec.Collected.Tip
	var chief, machine []string
	s, err := scan.New(scan.Forms{Prefix: r.spec.TicketPrefix, Words: r.spec.PrivateWords, OldIDForms: r.spec.OldIDForms, List: r.spec.ScanList})
	if err != nil {
		r.fail(CheckLeakScan, MendChief, "the charter's private words cannot be scanned for: %v. No command was run", err)
		return false
	}
	for _, ch := range r.changes {
		if fold(ch.Path) == fold(scan.AllowFile) {
			chief = append(chief, fmt.Sprintf("the branch changes the allow-list, %s: it is read from the base commit, so that no branch excuses its own hits, and only the Chief changes it, in a pull request of the Chief's own. Restore it, and ask the Chief in a ticket comment for any exception", change(ch)))
		}
	}
	var allowed scan.Allowed
	raw, listed, err := r.spec.Repo.FileAt(ctx, base, scan.AllowFile, allowMax)
	switch {
	case err != nil:
		machine = append(machine, fmt.Sprintf("the allow-list %s could not be read from the base commit %s: %v", scan.AllowFile, shortID(base), err))
	case listed:
		if allowed, err = scan.ParseAllowed(raw); err != nil {
			listed = false
			chief = append(chief, fmt.Sprintf("the allow-list at the base commit %s cannot be used: %v. It is read from the base commit, so a branch cannot mend it; the Chief does, on the base branch", shortID(base), err))
		}
	}
	var hits, passed []scan.Hit
	lines := 0
	err = r.spec.Repo.AddedLines(ctx, r.spec.Collected, func(l vcs.AddedLine) error {
		lines++
		for _, f := range s.Line(l.Text) {
			h := scan.Hit{File: l.Path, Line: l.Number, Finding: f}
			if allowed.Passes(h) {
				passed = append(passed, h)
			} else {
				hits = append(hits, h)
			}
		}
		return nil
	})
	if err != nil {
		machine = append(machine, fmt.Sprintf("the lines the branch adds could not be read: %v", err))
	}
	if listed {
		unmatched, err := s.Unmatched(allowed, func(file string) ([]byte, bool, error) {
			return r.spec.Repo.FileAt(ctx, tip, file, entryMax)
		})
		if err != nil {
			chief = append(chief, fmt.Sprintf("the allow-list's entries could not be held to the branch's commit %s: %v", shortID(tip), err))
		}
		for _, e := range unmatched {
			chief = append(chief, fmt.Sprintf("the allow-list's entry for %q in %s matches nothing at the branch's commit, and an exception that excuses nothing is taken out of the list: the Chief does, on the base branch, or the branch puts back what the entry names", printable(e.Text), printable(e.File)))
		}
	}

	var body []string
	for _, p := range append(chief, machine...) {
		body = append(body, "problem: "+p)
	}
	found := make([]string, 0, len(hits))
	for _, h := range hits {
		found = append(found, fmt.Sprintf("%s:%d: a %s, %q", printable(h.File), h.Line, h.Kind, printable(h.Text)))
	}
	body = append(body, found...)
	for _, h := range passed {
		body = append(body, fmt.Sprintf("passed by the allow-list: %s:%d: a %s, %q", printable(h.File), h.Line, h.Kind, printable(h.Text)))
	}
	res := Result{Check: CheckLeakScan, Passed: true, Detail: fmt.Sprintf("none of the %d lines the branch adds holds an ID of the private design or a private word (%d passed by the allow-list)", lines, len(passed))}
	switch {
	case len(chief) > 0:
		res.Passed, res.Mend = false, MendChief
		res.Detail = strings.Join(chief, "; ") + ". No command was run"
	case len(machine) > 0:
		res.Passed, res.Mend = false, MendMachine
		res.Detail = strings.Join(machine, "; ") + ". No command was run"
	case len(hits) > 0:
		res.Passed, res.Mend = false, MendWork
		shown := found[:min(len(found), shownHits)]
		if more := len(found) - len(shown); more > 0 {
			shown = append(shown, fmt.Sprintf("and %d more, every one in the check's output file", more))
		}
		res.Detail = fmt.Sprintf("the lines the branch adds hold what public text may not: %s. Public text names no decision, spec, statement, or ticket by its ID, no test for one, and none of the charter's private words: give the reason in its own words, name a test for what it checks, and build a test's own example of a form from parts at run time. The commands still run, so this round sees every failure at once", strings.Join(shown, "; "))
	}
	res = r.add(res, strings.Join(body, "\n"))
	return res.Passed || res.Mend == MendWork
}
