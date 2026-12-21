package tally

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// pull is one of the project's pull requests, by its address and the path of
// its repository in that address, with the harness and model of its build's
// first run.
type pull struct {
	address, repo  string
	harness, model string
}

// pulls are the project's pull requests by their number: each repository
// numbers its own from 1, so a number may be several repositories'.
type pulls map[int][]pull

// pullsOf are project's pull requests in the index's pull_requests view on
// conn, each number's in the order of their addresses.
func pullsOf(ctx context.Context, conn *sql.Conn, project string) (pulls, error) {
	rows, err := conn.QueryContext(ctx, `SELECT pr_url, pr, coalesce(harness, ''), coalesce(model, '') FROM main.pull_requests WHERE project = ? AND pr > 0 ORDER BY pr_url`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ps := pulls{}
	for rows.Next() {
		var p pull
		var pr int
		if err := rows.Scan(&p.address, &pr, &p.harness, &p.model); err != nil {
			return nil, err
		}
		p.repo = repoOf(p.address)
		ps[pr] = append(ps[pr], p)
	}
	return ps, rows.Err()
}

// key names the pull request a row of either table reads by its repo and
// number pr, so that rows of one pull request share it: its address where the
// row is matched to one of the project's, and otherwise its repo, in lower
// case, and number, so that rows matched to none still read one pull request
// together. A row that gives no repo for a number more than one repository's
// is out of the tables before this is asked (Tables.match).
func (ps pulls) key(repo string, pr int) string {
	if at := ps.address(repo, pr); at != "" {
		return at
	}
	return strings.ToLower(repo) + "#" + strconv.Itoa(pr)
}

// traced is the address of the project's pull request a finding's traced_to,
// written <owner>/<repo>#<number>, names, matched as a row's repo and pr are,
// "" where it names none.
func (ps pulls) traced(to string) string {
	at := strings.LastIndex(to, "#")
	if at < 0 {
		return ""
	}
	pr, err := strconv.Atoi(to[at+1:])
	if err != nil || pr <= 0 {
		return ""
	}
	return ps.address(to[:at], pr)
}

// repoOf is the path of the repository on its host in a pull request's
// address, as a row's repo gives it: owner/name in
// https://github.com/owner/name/pull/7.
func repoOf(address string) string {
	_, hosted, _ := strings.Cut(address, "://")
	_, path, _ := strings.Cut(hosted, "/")
	repo, _, _ := strings.Cut(path, "/pull/")
	return repo
}

// sameRepo is whether two paths of repositories on their host are one
// repository's: a code host takes a repository's owner and name in any letter
// case, and a person may write a row's so.
func sameRepo(a, b string) bool { return strings.EqualFold(a, b) }

// repos are the repositories whose pull requests are of number pr, each once
// whatever its letter case, as its first address spells it: one number's
// pull request may stand in the index under addresses that spell its
// repository in other letters, which are one repository still, so letter
// case alone never makes a number shared.
func (ps pulls) repos(pr int) []string {
	var repos []string
	for _, p := range ps[pr] {
		if !slices.ContainsFunc(repos, func(r string) bool { return sameRepo(r, p.repo) }) {
			repos = append(repos, p.repo)
		}
	}
	return repos
}

// address is the address of the project's pull request a row names by its
// repo and its number pr, "" for none: a row with a repo names that
// repository's pull request of the number alone, in any letter case, an
// address that spells the repository as the row does before one in other
// letters; a row without one names the pull request of the number where that
// number is one repository's, at the first of its addresses.
func (ps pulls) address(repo string, pr int) string {
	if repo == "" {
		repos := ps.repos(pr)
		if len(repos) != 1 {
			return ""
		}
		repo = repos[0]
	}
	folded := ""
	for _, p := range ps[pr] {
		if p.repo == repo {
			return p.address
		}
		if folded == "" && sameRepo(p.repo, repo) {
			folded = p.address
		}
	}
	return folded
}

// shared is whether a row names its pull request by its number pr alone, its
// repo "", where that number is more than one repository's.
func (ps pulls) shared(repo string, pr int) bool {
	return repo == "" && len(ps.repos(pr)) > 1
}

// unmatched is whether a row's repo, given, is the repository of none of the
// project's pull requests of its number pr.
func (ps pulls) unmatched(repo string, pr int) bool {
	return repo != "" && ps.address(repo, pr) == ""
}

// sharedName names the row of rel at line that gives no repo for pr, a number
// more than one repository's.
func (ps pulls) sharedName(rel string, line, pr int) string {
	return fmt.Sprintf("%s row %d: pr %d is a pull request's number in more than one repository (%s), so the row is matched to none of them and counts nowhere: give its repo, the path of the repository whose pull request it is",
		rel, line, pr, strings.Join(ps.repos(pr), ", "))
}

// unmatchedName names the row of rel at line whose repo and number pr name
// none of the project's pull requests, with the repositories of the number or
// that the project has none of it, and so, what follows for the row.
func (ps pulls) unmatchedName(rel string, line int, repo string, pr int, so string) string {
	in := fmt.Sprintf("it has none numbered %d", pr)
	if repos := ps.repos(pr); len(repos) > 0 {
		in = fmt.Sprintf("those numbered %d are in %s", pr, strings.Join(repos, ", "))
	}
	return fmt.Sprintf("%s row %d: repo %q and pr %d name none of the project's pull requests: %s, so %s", rel, line, printable(repo), pr, in, so)
}

// match takes the rows of t whose pull request among the project's, ps,
// cannot be told, and names, once, each of those and each row whose repo
// matches none. A row that gives no repo where its number is more than one
// repository's is taken out of t: whose pull request it is cannot be told, so
// it marks none, holds its finding for none, counts in no reader's reads or
// findings, and is no other reader of any read, and a finding's earlier name,
// which says it is held still, goes, as does a read's that says it is still
// another reader. A row whose repo is the repository of none of the project's
// pull requests of its number stays: it marks none and holds its finding for
// none, and counts for its reader as a row of a number no pull request has
// does, and a finding's earlier name no longer says it is held still. A
// read's other earlier names stay, as none says what it marks. A check and a
// comparison that gives a pr are matched the same way: one that gives no repo
// for a shared number is taken out, and one whose repo matches none stays, a
// check of no build and a shadow of no lead, each named.
func (t *Tables) match(ps pulls) {
	for _, m := range t.marking {
		switch {
		case ps.shared(m.repo, m.pr):
			// Before any name is taken out of LeftOut below, so the index
			// readTables kept is still the name's.
			if m.unknown {
				t.LeftOut[m.named] = unknownRead(m.line, m.reader, false)
			}
			t.LeftOut = append(t.LeftOut, ps.sharedName(ReadsFile, m.line, m.pr))
			delete(t.Marked, m.pr)
		case ps.unmatched(m.repo, m.pr):
			t.LeftOut = append(t.LeftOut, ps.unmatchedName(ReadsFile, m.line, m.repo, m.pr, "the read marks no pull request"))
		}
	}
	t.Reads = slices.DeleteFunc(t.Reads, func(r Read) bool { return ps.shared(r.Repo, r.PR) })
	t.readers = slices.DeleteFunc(t.readers, func(r readRow) bool { return ps.shared(r.repo, r.pr) })
	var findings []Finding
	for _, f := range t.Findings {
		named := -1
		if f.uncounted != "" {
			named = slices.Index(t.LeftOut, f.uncountedName())
		}
		switch {
		case ps.shared(f.Repo, f.PR):
			if named >= 0 {
				t.LeftOut = slices.Delete(t.LeftOut, named, named+1)
			}
			t.LeftOut = append(t.LeftOut, ps.sharedName(FindingsFile, f.Line, f.PR))
			continue
		case ps.unmatched(f.Repo, f.PR):
			f.unmatched = true
			if named >= 0 {
				t.LeftOut[named] = f.uncountedName()
			}
			t.LeftOut = append(t.LeftOut, ps.unmatchedName(FindingsFile, f.Line, f.Repo, f.PR, "the finding is held for no pull request"))
		}
		findings = append(findings, f)
	}
	t.Findings = findings
	t.matchBuilders(ps)
}

// matchBuilders is match for the checks and the comparisons, after the reads
// and the findings, in that order.
func (t *Tables) matchBuilders(ps pulls) {
	t.Checks = slices.DeleteFunc(t.Checks, func(c Check) bool {
		switch {
		case ps.shared(c.Repo, c.PR):
			t.LeftOut = append(t.LeftOut, ps.sharedName(ChecksFile, c.Line, c.PR))
			return true
		case ps.unmatched(c.Repo, c.PR):
			t.LeftOut = append(t.LeftOut, ps.unmatchedName(ChecksFile, c.Line, c.Repo, c.PR, "the check is of no build"))
		}
		return false
	})
	t.Comparisons = slices.DeleteFunc(t.Comparisons, func(c Comparison) bool {
		switch {
		case c.PR == 0:
		case ps.shared(c.Repo, c.PR):
			t.LeftOut = append(t.LeftOut, ps.sharedName(ComparisonsFile, c.Line, c.PR))
			return true
		case ps.unmatched(c.Repo, c.PR):
			t.LeftOut = append(t.LeftOut, ps.unmatchedName(ComparisonsFile, c.Line, c.Repo, c.PR, "its shadow has no lead"))
		}
		return false
	})
}
