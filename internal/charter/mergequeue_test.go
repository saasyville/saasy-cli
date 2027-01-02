package charter

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

func approverTable(login string) string {
	return "[merge_queue]\napprover = \"" + login + "\"\n"
}

// The charter's [merge_queue] names one person's login, written back as it
// was read, and a charter without the table names nobody. The table with no
// approver, a login of another form than a person's, and a key it does not
// take are refused.
func TestTheMergeQueueTableNamesThePersonWhoseApprovalCounts(t *testing.T) {
	t.Parallel()
	for _, login := range []string{"octocat", "Second-Reader", "ann_acme"} {
		named := parse(t, head+approverTable(login))
		if named.MergeQueue.Approver != login {
			t.Errorf("%s: read as %+v", login, named.MergeQueue)
		}
		raw, err := named.Encode()
		if err != nil || parse(t, string(raw)).MergeQueue != named.MergeQueue {
			t.Errorf("%s: written back as\n%s", login, raw)
		}
	}
	none := parse(t, head)
	raw, err := none.Encode()
	if err != nil || none.MergeQueue != (MergeQueue{}) || strings.Contains(string(raw)[strings.Index(string(raw), "schema_version = 1"):], "merge_queue") {
		t.Errorf("a charter without the table: %+v, %v, written back as\n%s", none.MergeQueue, err, raw)
	}
	if !(MergeQueue{Approver: "octocat"}).IsApprover("OctoCat") || (MergeQueue{Approver: "octocat"}).IsApprover("octo") || none.MergeQueue.IsApprover("") {
		t.Error("the approver is known by their login in any letter case, and is nobody where the charter names nobody")
	}

	for name, c := range map[string]struct {
		text, want string
		code       cli.ErrorCode
	}{
		"a table without an approver": {"[merge_queue]\n", "[merge_queue] names no approver", CodeApproverMissing},
		"an empty login":              {approverTable(""), `[merge_queue] approver "" is not a person's login`, CodeApproverNotAPersons},
		"an App's bot":                {approverTable("saasy-reviewer[bot]"), `approver "saasy-reviewer[bot]" is not a person's login`, CodeApproverNotAPersons},
		"two logins in one":           {approverTable("octocat, mayor"), "is not a person's login", CodeApproverNotAPersons},
		"a list of logins":            {"[merge_queue]\napprover = [\"octocat\"]\n", "cannot be read", ""},
		"a key it does not take":      {approverTable("octocat") + "order = \"fifo\"\n", "keys saasy does not know: merge_queue.order", ""},
	} {
		_, err := Parse([]byte(head + c.text))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error holding %q", name, err, c.want)
			continue
		}
		if v := cli.ValuesOf(err); v.Code != c.code || (c.code != "") != strings.Contains(v.Hint, "approver = ") {
			t.Errorf("%s: code %q, hint %q; want %q", name, v.Code, v.Hint, c.code)
		}
	}
}

func TestTheHeaderSaysWhatTheMergeQueueTableIsFor(t *testing.T) {
	t.Parallel()
	said := strings.Join(strings.Fields(strings.ReplaceAll(header, "#", " ")), " ")
	_, table, _ := strings.Cut(said, "[merge_queue] optional")
	for _, fact := range []string{"whose approval", "ready to merge", "asks that person for their review", "merges it once they have approved it", "a rule on main that asks for an approval", "Without the table a person merges by hand", `approver = "octocat" required`, "one login", "for the whole project", "never an App's bot's"} {
		if !strings.Contains(table, fact) {
			t.Errorf("the charter's header does not say %q of [merge_queue]:\n%s", fact, table)
		}
	}
}
