package studioindex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The project's own rules: their words in one Markdown file, each item of a
// list at its top level one rule, and which roles each is written for in a
// TOML file beside it, one [[rule]] table for each. readRules is the one
// reader of the two, whether they come from the studio's folder, for the
// sync's check, or from a commit of it, for a workspace and for each Builder's
// run, so that what was checked is what each is given.

const (
	rulesFile = config.StudioRulesFile
	rolesFile = config.StudioRuleRolesFile
	rowMend   = "write one [[rule]] table for each rule, holding its id and its roles alone, each key in lower case, as id = \"example-rule\" and roles = [\"architect\"]"
	rolesMend = "list the roles the rule is written for, as roles = [\"architect\"], or take the rule and its table out"
	// sameID ends a mend that changes a rule's ID: its table names the rule by
	// it, so the ID changed in one file alone would be refused next.
	sameID = "; its table in " + rolesFile + " takes the same ID"
	// twiceMend is how one ID on two rules is mended.
	twiceMend = "give one of the two rules an ID of its own: a finding cites a rule by its ID, and the tally counts by it"
)

// MaxValueLines bounds the lines one key's value may take in the roles' file.
// An ID or a list of three roles takes a few; the bound keeps the search for
// a value's end short.
const MaxValueLines = 100

// Rule is one of a project's rules: its ID; the roles it is written for, as
// its table lists them; and Text, its item of the rules' file whole
// (markdown.WholeItem), which is written as it stands and never run as a
// template. Line is the item's line, and List which of the file's lists it is
// in.
type Rule struct {
	ID    string
	Roles []string
	Text  string
	Line  int
	List  int
}

// RulesFor is the words of the rules written for role but those leaveOut
// names, in their file's order, "" where none is left. A blank line parts two
// rules of different lists: an item with another marker may not open a list
// right under a paragraph.
func RulesFor(rules []Rule, role string, leaveOut []string) string {
	var out strings.Builder
	list := 0
	for _, r := range rules {
		if !slices.Contains(r.Roles, role) || slices.Contains(leaveOut, r.ID) {
			continue
		}
		if out.Len() > 0 && r.List != list {
			out.WriteByte('\n')
		}
		out.WriteString(r.Text)
		list = r.List
	}
	return out.String()
}

// Rules is the sync's check of the project's rules. It reads the two files off
// the disk, reports what readRules finds in them, and looks each rule up in
// builtin, the IDs saasy's own rules have or had, because a finding names a
// rule by nothing but its ID and could not say which of two it meant. An old
// one may open with no prefix that would tell it apart. That is looked up here
// alone: a commit's rules, which RulesAt reads for the sessions given them,
// were free to take an ID that a later saasy came to list. Most studios
// keep no rules here: without the folder there is nothing to report, while a
// folder with one file of the two is judged as if the other were empty, so
// that the half that is missing is said. No index comes of it.
func Rules(studio string, builtin []string) Result {
	res := Result{Folder: config.StudioRulesDir, judges: func(p string) bool { return p == rulesFile || p == rolesFile }}
	var texts [2][]byte
	for i, file := range []string{rulesFile, rolesFile} {
		raw, p, missing := readFile(studio, file)
		switch {
		case p != nil && !slices.Contains(res.Problems, *p):
			res.Problems = append(res.Problems, *p)
		case p == nil && !missing:
			res.Read = append(res.Read, File{Path: file, Object: blobID(raw)})
			texts[i] = raw
		}
	}
	if len(res.Problems) > 0 {
		return res
	}
	rules, found := readRules(texts[0], texts[1])
	for _, r := range rules {
		if slices.Contains(builtin, r.ID) {
			found = append(found, lined{r.Line, Problem{Kind: NameTaken, File: rulesFile, Text: fmt.Sprintf("the rule's ID %q is one that a rule of saasy's own has or had", r.ID),
				Mend: "give the rule an ID of its own: saasy's own rules and the project's are one set, and an ID saasy once used may still be cited for its rule" + sameID}})
		}
	}
	res.Problems = inLines(found)
	return res
}

// lined is a problem and the line it is on, which inLines says in its words.
type lined struct {
	line int
	p    Problem
}

// inLines are the problems of found by their files, each file's in the order
// of their lines, each naming its line.
func inLines(found []lined) []Problem {
	slices.SortStableFunc(found, func(a, b lined) int {
		if c := strings.Compare(a.p.File, b.p.File); c != 0 {
			return c
		}
		return a.line - b.line
	})
	var out []Problem
	for _, f := range found {
		f.p.Text = fmt.Sprintf("line %d: %s", f.line, f.p.Text)
		out = append(out, f.p)
	}
	return out
}

// badOpening is what is wrong with how a rule's item opens, nil where nothing
// is: its bold title and its ID not in their form, an ID that is not one, or
// one opening with the prefix of saasy's own rules.
func badOpening(item markdown.TaggedItem) *Problem {
	switch id := item.Code; {
	case !item.Exact:
		return problem(Shape, "write the rule's ID right after its bold title and one space, alone in a code span in parentheses, as - **Title** (`example-rule`); a parenthesis of other words goes after the title's sentence", "the item opens with a bold title and a parenthesis holding code, and not in a rule's form")
	case !IsTrackID(id):
		return problem(NotAnID, "write the ID in lowercase letters and digits, in words joined by single hyphens, within 64 characters, as example-rule", "the rule's ID %q is not in a rule ID's form", id)
	case strings.HasPrefix(id, templates.RulePrefix):
		return problem(NameTaken, fmt.Sprintf("give the rule an ID of its own that does not open with %s: saasy's own rules and the project's are one set, and the prefix keeps them apart", templates.RulePrefix), "the rule's ID %q opens with %s, which only saasy's own rules' IDs do", id, templates.RulePrefix)
	}
	return nil
}

// readRules reads the rules' file, text, against the roles' file, roles, and
// finds each problem of their form with its line. A rule whose opening is
// broken is not among those returned; one whose table is missing or broken is,
// with the roles that were read.
//
// A role is given a rule's text apart from its file, and other text after it,
// saasy's safety rules in the end. So that text is held to read by itself as
// the one item it is in the file (readsAlone): a line of it that opened a
// block of code, once out of the file, would take in every rule after it.
func readRules(text, roles []byte) (rules []Rule, found []lined) {
	add := func(line int, file string, kind Kind, mend, text string, args ...any) {
		found = append(found, lined{line, Problem{Kind: kind, File: file, Text: fmt.Sprintf(text, args...), Mend: mend}})
	}
	if at := notUTF8(text); at > 0 {
		add(at, rulesFile, NotPlain, "save the file as UTF-8", "the line is not UTF-8")
		return nil, found
	}
	rows, found, read := readRoles(roles)
	first := map[string]int{}
	// named is every ID the file gives a rule, one in a broken form too, whose
	// table is then not refused beside it.
	named := map[string]bool{}
	doc := markdown.Parse(text)
	for _, item := range doc.WholeItems() {
		if item.Tag == nil {
			add(item.Line, rulesFile, MissingField, "open the rule with its bold title and its ID, alone in a code span in parentheses, as - **Title** (`example-rule`), and give it a table in "+rolesFile+"; what is no rule goes outside the lists, or under its rule as a sub-item", "the rule has no ID: each item of the file's lists is a rule")
			continue
		}
		id := item.Tag.Code
		named[id] = true
		if p := badOpening(*item.Tag); p != nil {
			if p.Kind != Shape {
				p.Mend += sameID
			}
			add(item.Line, rulesFile, p.Kind, p.Mend, "%s", p.Text)
			continue
		}
		if first[id] > 0 {
			add(item.Line, rulesFile, Twice, twiceMend+"; it takes a table of its own in "+rolesFile+" with it", "the rule's ID %q is the rule's on line %d too", id, first[id])
			continue
		}
		first[id] = item.Line
		if at := readsAlone(item); at > 0 {
			add(item.Line, rulesFile, Shape, "write the item at the start of its line, with no space before its marker, and indent its later lines to its text", "the rule %q is not one item as a role is given it, the spaces before its marker taken off each of its lines: line %d then reads otherwise than here", id, at)
		}
		rule := Rule{ID: id, Text: item.Source, Line: item.Line, List: item.List}
		row := slices.IndexFunc(rows, func(r roleRow) bool { return r.id == id })
		switch {
		case row >= 0:
			rule.Roles = rows[row].roles
		case read:
			add(item.Line, rulesFile, NoRoles, fmt.Sprintf("give it one there, a [[rule]] table with id = %q and its roles, of %s", id, strings.Join(templates.Roles, ", ")), "the rule %q has no table in %s, so no role is given it", id, rolesFile)
		}
		rules = append(rules, rule)
	}
	// inner is each ID an item inside another one or a block quote opens with,
	// and its line. Such an item is no rule of its own, but a session reads its
	// ID as it does a rule's, so none may pass for one of saasy's.
	inner := map[string]int{}
	for _, item := range doc.InnerTaggedItems() {
		if inner[item.Code] == 0 {
			inner[item.Code] = item.Line
		}
		if strings.HasPrefix(item.Code, templates.RulePrefix) {
			p := badOpening(item)
			add(item.Line, rulesFile, p.Kind, p.Mend, "%s", p.Text)
		}
	}
	for _, r := range rows {
		switch at := inner[r.id]; {
		case r.id == "" || named[r.id]:
		case at > 0:
			add(r.line, rolesFile, NoRule, "write that item at the start of its line, outside what it stands in, where it is a rule of its own; take the table out where it is not", "the table is for %q, which is inside another item or a block quote, on line %d of %s, and so is no rule of its own", r.id, at, rulesFile)
		default:
			add(r.line, rolesFile, NoRule, "take the table out, or write its id as the rule's item gives it", "the table is for %q, which is no rule of %s", r.id, rulesFile)
		}
	}
	return rules, found
}

// readsAlone is 0 where a rule's text, read by itself, is one item that opens
// with the rule's ID and nothing beside it, and otherwise the line of the
// rules' file where that stops being so.
func readsAlone(item markdown.WholeItem) int {
	doc := markdown.Parse([]byte(item.Source))
	if at := doc.OutsideFirstItem(); at > 0 {
		return item.Line + at - 1
	}
	if tag := doc.WholeItems()[0].Tag; tag == nil || !tag.Exact || tag.Code != item.Tag.Code {
		return item.Line
	}
	return 0
}

// notUTF8 is the first line of raw, from 1, that is not UTF-8, 0 where each
// is.
func notUTF8(raw []byte) int {
	for i, line := range strings.SplitAfter(string(raw), "\n") {
		if !utf8.ValidString(line) {
			return i + 1
		}
	}
	return 0
}

// roleRow is one [[rule]] table of the roles' file: its line, its ID, "" where
// it gives none that reads, and the roles it gives.
type roleRow struct {
	line  int
	id    string
	roles []string
}

// readRoles reads the roles' file into its tables, and finds each problem of
// its form with its line. A second table for an ID is a problem, and not
// returned. read is false where the file does not read, or not to its end: a
// rule with no table among those returned may then have one.
//
// The TOML reader gives a line only for a file that is not TOML. So the file
// is held to TOML whole, and then read one statement at a time
// (nextStatement), each on the line it opens on.
func readRoles(raw []byte) (rows []roleRow, found []lined, read bool) {
	add := func(line int, kind Kind, mend, text string, args ...any) {
		found = append(found, lined{line, Problem{Kind: kind, File: rolesFile, Text: fmt.Sprintf(text, args...), Mend: mend}})
	}
	if _, err := toml.Decode(string(raw), &map[string]any{}); err != nil {
		line, words := 1, err.Error()
		if at := (toml.ParseError{}); errors.As(err, &at) {
			line, words = max(at.Position.Line, 1), at.Message
		}
		add(line, Shape, rowMend, "it does not read as TOML: %s", words)
		return nil, found, false
	}
	first := map[string]int{}
	// row is the [[rule]] table being read, nil above the first and in a table
	// of another name, whose keys are said with it.
	var row *roleRow
	hasID, hasRoles, other := false, false, false
	end := func() {
		if row == nil {
			return
		}
		if !hasID {
			add(row.line, MissingField, rowMend, "the table has no id")
		}
		if !hasRoles {
			add(row.line, MissingField, rolesMend, "the table gives its rule to no role: it has no roles")
		}
		if at := first[row.id]; row.id != "" && at > 0 {
			add(row.line, Twice, "keep one table for the rule, with every role it is written for", "the table is a second one for %q: the first is on line %d", row.id, at)
		} else {
			first[row.id] = row.line
			rows = append(rows, *row)
		}
		row = nil
	}
	lines := strings.SplitAfter(string(raw), "\n")
	for at := 0; at < len(lines); {
		s, ok := nextStatement(lines[at:])
		line := at + 1
		if !ok {
			// What the table goes on to hold is not read, so it lacks nothing
			// that is known.
			hasID, hasRoles = true, true
			end()
			add(line, Shape, rowMend, "the value that opens here takes more than %d lines", MaxValueLines)
			return rows, found, false
		}
		at += s.lines
		switch {
		case s.key == nil:
		case s.table:
			end()
			if other = !s.array || s.key.String() != "rule"; other {
				add(line, UnknownField, rowMend, "its table %q is not one of its form's", s.key.String())
				continue
			}
			row, hasID, hasRoles = &roleRow{line: line}, false, false
		case other:
		case row != nil && s.key.String() == "id":
			hasID = true
			id, isText := s.value.(string)
			if !isText || id == "" {
				add(line, UnknownValue, rowMend, "the id is not a rule's ID in quotes")
			}
			row.id = id
		case row != nil && s.key.String() == "roles":
			hasRoles = true
			list, _ := s.value.([]any)
			if len(list) == 0 {
				add(line, UnknownValue, rolesMend, "the roles are not a list with a role in it")
			}
			for _, v := range list {
				role, _ := v.(string)
				switch {
				case !slices.Contains(templates.Roles, role):
					add(line, UnknownValue, fmt.Sprintf("write the roles the rule is written for, of %s, each in quotes and in lower case", strings.Join(templates.Roles, ", ")), "the role %q is none saasy has", fmt.Sprint(v))
				case slices.Contains(row.roles, role):
					add(line, Twice, "give each role once", "the role %q is given twice", role)
				default:
					row.roles = append(row.roles, role)
				}
			}
		default:
			add(line, UnknownField, rowMend, "its key %q is not one of its form's", s.key.String())
		}
	}
	end()
	return rows, found, true
}

// statement is one statement of a TOML file, or a line that holds none: how
// many lines it takes; its key, nil where it has none; whether it opens a
// table, and one of an array of tables; and the value a key is given.
type statement struct {
	lines        int
	key          toml.Key
	table, array bool
	value        any
}

// probe is a key no file of saasy's has. Written after a statement, it shows,
// by where the TOML reader puts it, whether the statement opened a table.
const probe = "saasy-reads-the-statement-above"

// nextStatement is the statement that lines, the rest of a file that reads as
// TOML, open with: the fewest lines that the TOML reader reads by themselves,
// since a value cut before its end does not read. ok is false where
// MaxValueLines lines do not end it.
func nextStatement(lines []string) (s statement, ok bool) {
	for n := 1; n <= min(MaxValueLines, len(lines)); n++ {
		var doc map[string]any
		md, err := toml.Decode(strings.Join(lines[:n], "")+"\n"+probe+" = 1\n", &doc)
		if err != nil {
			continue
		}
		s = statement{lines: n}
		keys := md.Keys()
		last := keys[len(keys)-1]
		switch {
		case len(last) > 1:
			s.key, s.table = last[:len(last)-1], true
			s.array = md.Type(s.key...) == "ArrayHash"
		case len(keys) > 1:
			s.key = keys[0]
			s.value = doc[s.key[0]]
		}
		return s, true
	}
	return statement{}, false
}

// SyncedRef is the ref of the studio's own repository that keeps the commit
// this machine last synced the studio at, which the project's rules are read
// from. It is no branch, no pull or push moves it, and it stands in the
// studio's git folder, which no session can write.
const SyncedRef = "refs/saasy/synced"

// UnknownRulesError is that a machine cannot tell which of the project's rules
// are in force on it. Cause is why. SyncMends is whether `saasy studio sync`
// mends it, as it does where no commit is kept, or where the one kept does not
// read; git refused or failing in the studio's folder stops a sync too, and
// Cause then says what there is to mend. A caller whose reader cannot sync, or
// that names the commands left to run itself, says Cause alone.
type UnknownRulesError struct {
	Cause     error
	SyncMends bool
}

func (e *UnknownRulesError) Error() string {
	said := "which of the project's rules are in force on this machine is not known: " + e.Cause.Error()
	if e.SyncMends {
		said += ". Run `saasy studio sync`, which checks the rules as they stand and keeps the commit it leaves"
	}
	return said
}

func (e *UnknownRulesError) Unwrap() error { return e.Cause }

// errNoSyncedCommit is a studio whose last commit holds a rules' folder, on a
// machine that keeps no commit it synced the studio at.
var errNoSyncedCommit = errors.New("the studio's last commit holds some, in " + config.StudioRulesDir + "/, and this machine keeps no commit it last synced the studio at")

// RulesInForce reads the project's rules in force on this machine, and the
// commit they are of: the one SyncedRef keeps in repo, the studio's held
// repository. The two come of one reading of the ref, so that a sync that
// moves it meanwhile cannot part them. The studio's folder, what a fetch
// brings, and HEAD, which a refused sync's pull may have moved, put no rule in
// force. So where no commit is kept, which gives commit "", a studio with no
// commit yet, or whose last commit holds no rules' folder, has no rules, and
// any other is an error. Every error is an UnknownRulesError.
func RulesInForce(ctx context.Context, repo vcs.Repo) (rules []Rule, commit string, err error) {
	unknown := func(syncMends bool, cause error) ([]Rule, string, error) {
		return nil, "", &UnknownRulesError{Cause: cause, SyncMends: syncMends}
	}
	commit, err = repo.KeptCommit(ctx, SyncedRef)
	if err != nil {
		return unknown(false, fmt.Errorf("could not find the commit this machine last synced the studio at: %w", err))
	}
	if commit != "" {
		rules, err := RulesAt(ctx, repo, commit)
		if err != nil {
			return unknown(true, fmt.Errorf("could not read those at %s, the commit this machine last synced the studio at: %w", commit, err))
		}
		return rules, commit, nil
	}
	head, err := repo.Head(ctx)
	if err != nil {
		return unknown(false, fmt.Errorf("could not find the studio's last commit: %w", err))
	}
	if head == "" {
		return nil, "", nil
	}
	folder, err := repo.FolderAt(ctx, head, config.StudioRulesDir)
	if err != nil {
		return unknown(false, fmt.Errorf("could not tell whether the studio's last commit holds rules: %w", err))
	}
	if folder != nil {
		return unknown(true, errNoSyncedCommit)
	}
	return nil, "", nil
}

// RulesAsChecked is RulesAt for a commit a sync is about to put in force,
// checked being what Rules read before it: an error where the commit's two
// files are not those very bytes. A commit another hand made meanwhile may
// hold rules that nothing has checked and no person has synced.
func RulesAsChecked(ctx context.Context, repo vcs.Repo, commit string, checked Result) ([]Rule, error) {
	entries, err := repo.FolderAt(ctx, commit, config.StudioRulesDir)
	if err != nil {
		return nil, err
	}
	held := map[string]string{}
	for _, e := range entries {
		held[e.Path] = ""
		if e.Regular() {
			held[e.Path] = e.Object
		}
	}
	if others := checked.Unchecked(held); len(others) > 0 {
		var said []string
		for _, o := range others {
			said = append(said, o.String())
		}
		return nil, fmt.Errorf("it holds other rules than the ones this sync checked: %s", strings.Join(said, ", "))
	}
	return RulesAt(ctx, repo, commit)
}

// RulesAt reads the project's rules that commit of the studio holds, none
// where it holds no rules' folder. Rules in a broken form are an error, which
// says the first problem: a sync commits none such, and another tool may.
func RulesAt(ctx context.Context, repo vcs.Repo, commit string) ([]Rule, error) {
	entries, err := repo.FolderAt(ctx, commit, config.StudioRulesDir)
	if err != nil {
		return nil, err
	}
	texts := map[string][]byte{}
	for _, e := range entries {
		if e.Path != rulesFile && e.Path != rolesFile {
			continue
		}
		if texts[e.Path], err = repo.Blob(ctx, e, maxEntry); err != nil {
			return nil, err
		}
	}
	rules, found := readRules(texts[rulesFile], texts[rolesFile])
	if problems := inLines(found); len(problems) > 0 {
		return nil, &BrokenRulesError{Places: len(problems), First: problems[0]}
	}
	return rules, nil
}

// BrokenRulesError is that the rules a commit holds break their form, in
// Places places, First the first of them.
type BrokenRulesError struct {
	Places int
	First  Problem
}

func (e *BrokenRulesError) Error() string {
	return fmt.Sprintf("the rules break their form in %d place(s), the first %s", e.Places, e.First)
}

// RuleChange is one change of the project's rules between two commits: the
// rule's ID, and what changed of it.
type RuleChange struct {
	ID     string      `json:"id"`
	Change RuleChanged `json:"change"`
}

// RuleChanged is what changed of a rule.
type RuleChanged string

const (
	RuleAdded    RuleChanged = "added"
	RuleRemoved  RuleChanged = "removed"
	RuleReworded RuleChanged = "reworded"
	// RuleRoles is a rule whose table gives it to other roles.
	RuleRoles RuleChanged = "roles"
)

// RuleChangeKinds are the kinds of change, each once.
var RuleChangeKinds = []RuleChanged{RuleAdded, RuleRemoved, RuleReworded, RuleRoles}

// ruleWords are what a person reads of each kind of change, before the rule's
// ID.
var ruleWords = map[RuleChanged]string{
	RuleAdded:    "added",
	RuleRemoved:  "removed",
	RuleReworded: "reworded",
	RuleRoles:    "given to other roles:",
}

// Words are ruleWords' for the change, "" for a kind that has none.
func (c RuleChanged) Words() string { return ruleWords[c] }

// RuleChanges are the changes from the rules before to those now: each rule
// added or reworded, and each given to other roles, in the order they stand
// now, then each removed. A rule both reworded and given to other roles is
// two changes; one that only moved, or whose roles are the same in another
// order, is none.
func RuleChanges(before, now []Rule) []RuleChange {
	changes := []RuleChange{}
	find := func(rules []Rule, id string) int {
		return slices.IndexFunc(rules, func(r Rule) bool { return r.ID == id })
	}
	sorted := func(roles []string) []string { return slices.Sorted(slices.Values(roles)) }
	for _, r := range now {
		i := find(before, r.ID)
		if i < 0 {
			changes = append(changes, RuleChange{r.ID, RuleAdded})
			continue
		}
		if r.Text != before[i].Text {
			changes = append(changes, RuleChange{r.ID, RuleReworded})
		}
		if !slices.Equal(sorted(r.Roles), sorted(before[i].Roles)) {
			changes = append(changes, RuleChange{r.ID, RuleRoles})
		}
	}
	for _, r := range before {
		if find(now, r.ID) < 0 {
			changes = append(changes, RuleChange{r.ID, RuleRemoved})
		}
	}
	return changes
}
