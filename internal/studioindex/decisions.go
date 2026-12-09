package studioindex

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/scan"
)

// The decisions' format: each decision a file named by its ID, a date and a
// short name; its front matter its status, its layer, whether a framework
// decision keeps the guarantee, and the decisions it revises; its title the
// first heading, and its status line the paragraph right after it.

// maxID bounds a decision's ID: the date, its hyphen, and up to 53
// characters of short name, within the most a new name holds.
const maxID = MaxName

// shortNameRe is a short name: words of lowercase letters and digits joined
// by single hyphens.
var shortNameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var (
	decisionFields   = []string{"status", "layer", "keeps-guarantee", "revises"}
	decisionStatuses = []string{"intact", "revised", "superseded"}
)

// decision is what the links between decisions are checked by.
type decision struct {
	status, statusLine string
	revises            []string
}

// exampleName opens the short names kept for examples, which tests and
// documents use for a decision that is no studio's.
const exampleName = "example"

// isID reports whether s is a decision's ID: in the form the leak scan holds
// one to, a real date, a hyphen, and a short name (scan.IsDecisionID), within
// maxID characters.
func isID(s string) bool { return len(s) <= maxID && scan.IsDecisionID(s) }

func shortName(id string) string { return id[len(time.DateOnly)+1:] }

// Decisions makes the decisions' index, sorted by ID, and finds every way the
// folder breaks the decisions' format: each file's own problems, and those
// between files, a short name two decisions have and a revises whose two
// ends do not match. synced is the IDs the last synced commit holds in the
// folder, origin's last commit or the studio's own where it has no remote,
// each a file's name without .md: an ID is final once synced, so each one the
// folder lacks is a Removed problem, and of two decisions sharing a short
// name the one not synced yet is the one to rename. Nothing is compared where
// it is empty. A missing folder is no problem but for the IDs synced.
func Decisions(studio string, synced []string) Result {
	read := map[string]decision{}
	res, ids, listed := build(studio, format{
		dir: config.StudioDecisionsDir, heading: "Decisions", columns: "ID | Title | Layer | Status",
		lists: []string{"revises"},
		name: func(id string) *Problem {
			if isID(id) {
				return nil
			}
			return problem(NotAnID, fmt.Sprintf("rename it to the date it was made, a hyphen, and a short name of lowercase letters and digits in words joined by single hyphens, within %d characters before .md, as 2026-01-02-example-choice.md", maxID), "its name is not a decision's ID")
		},
		row: func(id string, doc document) ([]string, []Problem) {
			var found []Problem
			for key := range doc.fields {
				if !slices.Contains(decisionFields, key) {
					found = append(found, *problem(UnknownField, "take it out: a decision's fields are status, layer, keeps-guarantee, and revises", "field %q is not a decision's", key))
				}
			}
			slices.SortFunc(found, func(a, b Problem) int { return strings.Compare(a.Text, b.Text) })
			found = append(found, missing(doc, "status", "layer")...)
			status, layer := doc.fields["status"], doc.fields["layer"]
			if status != "" && !slices.Contains(decisionStatuses, status) {
				found = append(found, *problem(UnknownValue, "use intact, revised, or superseded", "unknown decision status %q", status))
			}
			switch guarantee, ok := doc.fields["keeps-guarantee"]; {
			case !ok && layer == "framework":
				found = append(found, *problem(MissingField, "add keeps-guarantee: yes or keeps-guarantee: no", "missing field %q, which a framework decision takes", "keeps-guarantee"))
			case ok && guarantee != "yes" && guarantee != "no":
				found = append(found, *problem(UnknownValue, "use yes or no", "field %q is %q", "keeps-guarantee", guarantee))
			}
			title, ok := markdown.Parse([]byte(doc.body)).FirstHeading()
			if !ok {
				found = append(found, *noHeading())
			}
			if isID(id) {
				read[id] = decision{status: status, statusLine: title.Following, revises: doc.lists["revises"]}
			}
			return []string{title.Text, layer, status}, found
		},
	})
	if !listed {
		return res
	}
	var present []string
	for _, id := range ids {
		if isID(id) {
			present = append(present, id)
		}
	}
	res.Problems = append(res.Problems, takenNames(present, synced)...)
	res.Problems = append(res.Problems, links(present, read)...)
	res.Problems = append(res.Problems, removed(ids, synced)...)
	slices.SortStableFunc(res.Problems, func(a, b Problem) int { return strings.Compare(a.File, b.File) })
	return res
}

func decisionFile(id string) string { return path.Join(config.StudioDecisionsDir, id+".md") }

// takenNames is a problem for each decision whose short name another
// decision of the folder has, its mend naming the one to rename: one not
// synced yet, since the sync refuses a synced ID the folder lacks.
func takenNames(ids, synced []string) []Problem {
	byName := map[string][]string{}
	for _, id := range ids {
		byName[shortName(id)] = append(byName[shortName(id)], id)
	}
	var found []Problem
	for _, id := range ids {
		others := slices.DeleteFunc(slices.Clone(byName[shortName(id)]), func(o string) bool { return o == id })
		if len(others) == 0 {
			continue
		}
		unsynced := slices.DeleteFunc(slices.Clone(others), func(o string) bool { return slices.Contains(synced, o) })
		mend := "give it a short name of its own: it is not synced yet, so it may still be renamed"
		switch {
		case !slices.Contains(synced, id):
		case len(unsynced) > 0:
			mend = fmt.Sprintf("rename %s, not synced yet, with a short name of its own: this one is synced, and its ID is final", quoted(unsynced))
		default:
			mend = "each of them is synced, so the sync refuses a rename of any: rename one, commit the rename by hand with git, and push it where the studio has a remote, then sync again"
		}
		found = append(found, Problem{Kind: NameTaken, File: decisionFile(id),
			Text: fmt.Sprintf("its short name %q is that of %s too", shortName(id), quoted(others)),
			Mend: mend})
	}
	return found
}

// links is a problem for each end of a revision that does not match the
// other: an ID in revises that names its own decision or no decision of the
// folder, a decision revises names that is not marked revised or superseded
// or whose status line does not name its reviser, a decision marked so that
// no revises names, and each decision in a cycle of revisions. A decision of
// the folder that could not be read is left to its own problem.
func links(ids []string, read map[string]decision) []Problem {
	var found []Problem
	revised := map[string]bool{}
	next := map[string][]string{}
	for _, id := range ids {
		next[id] = read[id].revises
		for _, target := range read[id].revises {
			if target == id {
				found = append(found, Problem{Kind: NamesItself, File: decisionFile(id),
					Text: "its revises names its own ID",
					Mend: "take its own ID out of revises: a decision's revises names the earlier decisions it changes"})
				continue
			}
			revised[target] = true
			t, ok := read[target]
			switch {
			case !ok && !slices.Contains(ids, target):
				found = append(found, Problem{Kind: RevisesNothing, File: decisionFile(id),
					Text: fmt.Sprintf("revises names %q, which is no decision of the folder", target),
					Mend: "name each decision it revises by its full ID, as its file is named without .md, or take the ID out"})
			case !ok:
			case t.status == "intact":
				found = append(found, Problem{Kind: NotMarkedRevised, File: decisionFile(target),
					Text: fmt.Sprintf("%q revises it, and its status is intact", id),
					Mend: "set its status to revised, or to superseded where it is replaced whole, and name its reviser in its status line"})
			case (t.status == "revised" || t.status == "superseded") && !holdsID(t.statusLine, id):
				found = append(found, Problem{Kind: ReviserUnnamed, File: decisionFile(target),
					Text: fmt.Sprintf("%q revises it, and its status line does not name it", id),
					Mend: fmt.Sprintf("name %s in its status line, the first paragraph after its title", id)})
			}
		}
	}
	for _, id := range ids {
		if d, ok := read[id]; ok && (d.status == "revised" || d.status == "superseded") && !revised[id] {
			found = append(found, Problem{Kind: NoReviser, File: decisionFile(id),
				Text: fmt.Sprintf("its status is %q, and no decision's revises names it", d.status),
				Mend: "add its ID to the revises of each decision that changed it, or set its status to intact"})
		}
	}
	in := cycles(ids, next)
	for _, id := range ids {
		if with, ok := in[id]; ok {
			found = append(found, Problem{Kind: Cycle, File: decisionFile(id),
				Text: fmt.Sprintf("its revises lead back to it through %s", quoted(with)),
				Mend: "a decision revises only decisions made before it: take the later decision's ID out of the earlier one's revises, and its name out of that one's status line"})
		}
	}
	return found
}

// cycles maps each of ids from which next leads back to it through other
// IDs to the others of its cycle, in ids' order. A step from an ID to itself
// is left to its own problem.
func cycles(ids []string, next map[string][]string) map[string][]string {
	reach := map[string]map[string]bool{}
	for _, id := range ids {
		seen := map[string]bool{}
		for stack := []string{id}; len(stack) > 0; {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, m := range next[n] {
				if m != n && !seen[m] {
					seen[m] = true
					stack = append(stack, m)
				}
			}
		}
		reach[id] = seen
	}
	found := map[string][]string{}
	for _, id := range ids {
		if !reach[id][id] {
			continue
		}
		var with []string
		for _, other := range ids {
			if other != id && reach[id][other] && reach[other][id] {
				with = append(with, other)
			}
		}
		found[id] = with
	}
	return found
}

// removed is a problem for each decision ID synced holds that ids, the
// folder's entries, lack.
func removed(ids, synced []string) []Problem {
	var found []Problem
	for _, id := range synced {
		if isID(id) && !slices.Contains(ids, id) {
			found = append(found, Problem{Kind: Removed, File: decisionFile(id),
				Text: fmt.Sprintf("the last synced commit holds the decision %q, and the folder lacks it", id),
				Mend: "put it back under its ID, which is final once synced: reword its title in its first heading, or end it by setting its status to superseded and naming it in the revises of the decision that replaces it"})
		}
	}
	return found
}

// holdsID reports whether text holds id whole, with no character of an ID
// right before or after it.
func holdsID(text, id string) bool {
	idByte := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' }
	for from := 0; ; {
		i := strings.Index(text[from:], id)
		if i < 0 {
			return false
		}
		at, end := from+i, from+i+len(id)
		if (at == 0 || !idByte(text[at-1])) && (end == len(text) || !idByte(text[end])) {
			return true
		}
		from = at + 1
	}
}

// quoted is names, each quoted, joined by commas.
func quoted(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}
