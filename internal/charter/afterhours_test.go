package charter

import (
	"slices"
	"strings"
	"testing"
)

// afterHours is the text of an [[after_hours]] table holding lines.
func afterHours(lines ...string) string {
	return "\n[[after_hours]]\n" + strings.Join(lines, "\n") + "\n"
}

// A charter's [[after_hours]] tables are read into its jobs as typed values,
// written as tables or as an inline array, and written back; a charter with
// none lists no job, and is written with none.
func TestACharterListsItsAfterHoursJobs(t *testing.T) {
	for name, text := range map[string]string{
		"a table":         builderHead + afterHours(`job = "fail-to-pass"`),
		"an inline array": head + "after_hours = [{ job = \"fail-to-pass\" }]\n" + apiBuilder,
	} {
		listed := parse(t, text)
		if got := listed.Jobs(); !slices.Equal(got, []Job{JobFailToPass}) {
			t.Errorf("%s: the jobs read: %q", name, got)
		}
		raw, err := listed.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if again := parse(t, string(raw)); !slices.Equal(again.Jobs(), listed.Jobs()) {
			t.Errorf("%s: the jobs lost in a round trip:\n%s", name, raw)
		}
	}
	none := parse(t, builderHead)
	if got := none.Jobs(); len(got) != 0 {
		t.Errorf("a charter with no such table lists %q", got)
	}
	raw, err := none.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if written := string(raw)[strings.Index(string(raw), "schema_version = 1"):]; strings.Contains(written, "after_hours") {
		t.Errorf("a charter with no job is written with one:\n%s", written)
	}
}

// The jobs are handed on in the file's order: shown over tables made here,
// because a file can name only one job today.
func TestAfterHoursJobsKeepTheFilesOrder(t *testing.T) {
	c := Contents{AfterHours: []AfterHours{{Job: "second-made-up"}, {Job: JobFailToPass}, {Job: "first-made-up"}}}
	if got := c.Jobs(); !slices.Equal(got, []Job{"second-made-up", JobFailToPass, "first-made-up"}) {
		t.Errorf("the jobs in another order than the tables': %q", got)
	}
}

// Each refusal of an [[after_hours]] table names the table by its place and
// says what is wrong; an unknown job's names the jobs there are and says that
// a newer saasy may know it.
func TestAnAfterHoursTableIsHeldToItsOneKey(t *testing.T) {
	listed := afterHours(`job = "fail-to-pass"`)
	for name, row := range map[string]struct {
		text  string
		facts []string
	}{
		"no job":                 {builderHead + afterHours(), []string{"the first [[after_hours]] table", "has no job"}},
		"no job in the second":   {builderHead + listed + afterHours(), []string{"the second [[after_hours]] table", "has no job"}},
		"a number for the job":   {builderHead + afterHours("job = 3"), []string{"the first [[after_hours]] table", "writes job as no name"}},
		"a list for the job":     {builderHead + afterHours(`job = ["fail-to-pass"]`), []string{"the first [[after_hours]] table", "writes job as no name"}},
		"a key it does not take": {builderHead + listed + afterHours(`job = "fail-to-pass"`, `days = "all"`), []string{"the second [[after_hours]] table", "does not know: days", "takes job alone"}},
		"a machine's hours":      {builderHead + afterHours(`job = "fail-to-pass"`, `start = "02:00"`), []string{"the first [[after_hours]] table", "does not know: start", "config.toml"}},
		"an unknown job":         {builderHead + listed + afterHours(`job = "sweep"`), []string{"the second [[after_hours]] table", `"sweep"`, "the jobs there are: fail-to-pass", "newer saasy"}},
		"an empty job":           {builderHead + afterHours(`job = ""`), []string{"the first [[after_hours]] table", `the job ""`, "the jobs there are: fail-to-pass"}},
		"a job in capitals":      {builderHead + afterHours(`job = "Fail-To-Pass"`), []string{"the first [[after_hours]] table", `"Fail-To-Pass"`, "the jobs there are: fail-to-pass"}},
		"a job given twice":      {builderHead + listed + listed, []string{"the second [[after_hours]] table", `"fail-to-pass"`, "the first names too"}},
		"a key in capitals":      {builderHead + afterHours(`Job = "fail-to-pass"`), []string{"after_hours.Job", "capital letter"}},
		"a machine's own table":  {builderHead + "\n[after_hours]\nstart = \"02:00\"\nend = \"06:00\"\n", []string{"no list of tables", "[[after_hours]]", "config.toml"}},
		"a list of names":        {head + "after_hours = [\"fail-to-pass\"]\n" + apiBuilder, []string{"no list of tables", "[[after_hours]]"}},
	} {
		_, err := Parse([]byte(row.text))
		if err == nil {
			t.Errorf("%s: read as a charter", name)
			continue
		}
		for _, fact := range row.facts {
			if !strings.Contains(err.Error(), fact) {
				t.Errorf("%s: the refusal lacks %q: %v", name, fact, err)
			}
		}
	}
}

// The charter's header shows an [[after_hours]] table with its one key, says
// where the hours are, and says that without one nothing is done.
func TestTheHeaderDescribesTheAfterHoursTables(t *testing.T) {
	_, after, found := strings.Cut(header, "# [[after_hours]] ")
	if !found {
		t.Fatal("the charter's header shows no [[after_hours]] table")
	}
	about, _, _ := strings.Cut(after, "\n#\n")
	about = strings.Join(strings.Fields(strings.ReplaceAll(about, "#", " ")), " ")
	for _, want := range []string{`job = "fail-to-pass"`, "with none it does nothing", "config.toml"} {
		if !strings.Contains(about, want) {
			t.Errorf("the header's lines on [[after_hours]] lack %q:\n%s", want, about)
		}
	}
}
