package charter

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Job is a kind of work a project can have done after hours, by the name an
// [[after_hours]] table writes. A charter that loads holds none but those of
// jobs.
type Job string

// JobFailToPass is the check, after a merge, of the tests a ticket added:
// that one of them fails without the ticket's change.
const JobFailToPass Job = "fail-to-pass"

// jobs are the jobs there are, as a refusal names them.
var jobs = []Job{JobFailToPass}

// AfterHours is one of charter.toml's [[after_hours]] tables: a job the
// project has done after hours, on each machine in the hours that the
// machine's own config gives.
type AfterHours struct {
	Job Job `toml:"job"`
	// wrong is what the table's read found wrong in it, which the charter's
	// check refuses with the table named by its place.
	wrong []string
}

// errNoTables is the refusal of an after_hours that is no list of tables.
var errNoTables = errors.New("after_hours is no list of tables: a charter names each job in a table of its own, [[after_hours]] with its job, and the hours are each machine's own, in the [after_hours] of its config.toml")

// oneAfterHoursTable reports whether the text of a charter.toml that did not
// decode writes after_hours as one table, as a machine's config writes its
// hours: the decoder's own words on it name neither the key nor the two files.
func oneAfterHoursTable(raw []byte) bool {
	var file struct {
		AfterHours any `toml:"after_hours"`
	}
	if _, err := toml.Decode(string(raw), &file); err != nil {
		return false
	}
	_, table := file.AfterHours.(map[string]any)
	return table
}

// UnmarshalTOML reads one table, taking any value and keeping what is wrong
// with it (wrong), as the decoder's own refusal could not name the table.
func (t *AfterHours) UnmarshalTOML(v any) error {
	table, ok := v.(map[string]any)
	if !ok {
		return errNoTables
	}
	value, given := table["job"]
	name, text := value.(string)
	switch {
	case !given:
		t.wrong = append(t.wrong, fmt.Sprintf("has no job: each names one, as job = %q", JobFailToPass))
	case !text:
		t.wrong = append(t.wrong, "writes job as no name: it is a job's name, written in quotes")
	case !slices.Contains(jobs, Job(name)):
		t.wrong = append(t.wrong, fmt.Sprintf("names the job %q, which this saasy does not know; the jobs there are: %s (a typo, or a newer saasy's job)", printable(name), jobNames()))
	default:
		t.Job = Job(name)
	}
	var unknown []string
	for _, key := range slices.Sorted(maps.Keys(table)) {
		if key != "job" {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		t.wrong = append(t.wrong, fmt.Sprintf("has keys saasy does not know: %s (a typo, or a charter written for a newer saasy); an [[after_hours]] table takes job alone, and the hours are each machine's own, in its config.toml", strings.Join(unknown, ", ")))
	}
	return nil
}

// jobNames are the jobs there are, for a refusal.
func jobNames() string {
	names := make([]string, 0, len(jobs))
	for _, j := range jobs {
		names = append(names, string(j))
	}
	return strings.Join(names, ", ")
}

// checkAfterHours refuses a table that something is wrong in, and a job that
// two tables name, each table named by its place.
func (c *Contents) checkAfterHours() error {
	at := map[Job]int{}
	for i, t := range c.AfterHours {
		if len(t.wrong) > 0 {
			return fmt.Errorf("the %s [[after_hours]] table %s", ordinal(i+1), strings.Join(t.wrong, "; "))
		}
		if first, twice := at[t.Job]; twice {
			return fmt.Errorf("the %s [[after_hours]] table names the job %q, which the %s names too: give each job once", ordinal(i+1), t.Job, ordinal(first+1))
		}
		at[t.Job] = i
	}
	return nil
}

// Jobs are the jobs the charter lists for after hours, in the file's order;
// none for a charter that lists none.
func (c *Contents) Jobs() []Job {
	var listed []Job
	for _, t := range c.AfterHours {
		listed = append(listed, t.Job)
	}
	return listed
}
