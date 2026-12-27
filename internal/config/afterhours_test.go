package config

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

// hoursFile is the text of a config with an [after_hours] table of lines.
func hoursFile(lines ...string) string {
	return "schema_version = 1\n[after_hours]\n" + strings.Join(lines, "\n") + "\n"
}

// The machine's after hours are the config's, and 02:00 to 06:00 where it
// gives none; an end earlier than the start is the next day's; the times
// survive a rewrite of the file, and a file without them is written without.
func TestTheAfterHoursAreTheMachines(t *testing.T) {
	for name, row := range map[string]struct{ text, want string }{
		"no table":              {"schema_version = 1\n", "02:00 to 06:00"},
		"an empty table":        {hoursFile(), "02:00 to 06:00"},
		"hours of its own":      {hoursFile(`start = "01:15"`, `end = "05:45"`), "01:15 to 05:45"},
		"across midnight":       {hoursFile(`start = "22:30"`, `end = "04:00"`), "22:30 to 04:00"},
		"up to midnight":        {hoursFile(`start = "21:00"`, `end = "00:00"`), "21:00 to 00:00"},
		"61 minutes":            {hoursFile(`start = "02:00"`, `end = "03:01"`), "02:00 to 03:01"},
		"a minute short of day": {hoursFile(`start = "02:00"`, `end = "01:59"`), "02:00 to 01:59"},
	} {
		path := writeConfig(t, row.text)
		cfg, err := loadFile(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := cfg.Hours().String(); got != row.want {
			t.Errorf("%s: the hours are %s, want %s", name, got, row.want)
		}
		given := cfg.AfterHours
		if err := Write(path, cfg); err != nil {
			t.Fatal(err)
		}
		if cfg, err = loadFile(path); err != nil || cfg.AfterHours != given {
			t.Errorf("%s: rewritten as %+v, was %+v: %v", name, cfg.AfterHours, given, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// The comments a config starts with show the table; a line of its own is
		// what the file holds.
		holds := slices.ContainsFunc(strings.Split(string(raw), "\n"), func(line string) bool {
			return strings.Contains(line, "after_hours") && !strings.HasPrefix(line, "#")
		})
		if holds != (given != AfterHours{}) {
			t.Errorf("%s: the file written holds after_hours %v:\n%s", name, holds, raw)
		}
	}
	if got := (&Config{AfterHours: AfterHours{Start: "soon"}}).Hours().String(); got != "02:00 to 06:00" {
		t.Errorf("a config nothing has checked, with a time that cannot be read, gives %s", got)
	}
}

// The config is refused where its after hours are half given, of another
// form, or of 60 minutes or less, the refusal naming what is wrong.
func TestAfterHoursThatCannotBeKeptAreRefused(t *testing.T) {
	for name, row := range map[string]struct {
		text  string
		facts []string
	}{
		"a start alone":         {hoursFile(`start = "02:00"`), []string{"after_hours.start", "without after_hours.end"}},
		"an end alone":          {hoursFile(`end = "06:00"`), []string{"after_hours.end", "without after_hours.start"}},
		"an hour of one digit":  {hoursFile(`start = "2:00"`, `end = "06:00"`), []string{`after_hours.start is "2:00"`, "HH:MM"}},
		"no colon":              {hoursFile(`start = "02:00"`, `end = "0600"`), []string{`after_hours.end is "0600"`, "HH:MM"}},
		"a clock of 12 hours":   {hoursFile(`start = "02:00"`, `end = "06:00 am"`), []string{`after_hours.end is "06:00 am"`, "24-hour"}},
		"seconds":               {hoursFile(`start = "02:00:00"`, `end = "06:00"`), []string{`after_hours.start is "02:00:00"`}},
		"an hour of 24":         {hoursFile(`start = "20:00"`, `end = "24:00"`), []string{`after_hours.end is "24:00"`, "23:59"}},
		"a minute of 60":        {hoursFile(`start = "02:60"`, `end = "06:00"`), []string{`after_hours.start is "02:60"`}},
		"an empty start":        {hoursFile(`start = ""`, `end = "06:00"`), []string{`after_hours.start is ""`}},
		"an empty end alone":    {hoursFile(`end = ""`), []string{`after_hours.end is ""`}},
		"a line end after it":   {hoursFile(`start = "02:00\n"`, `end = "06:00"`), []string{"after_hours.start is"}},
		"60 minutes":            {hoursFile(`start = "02:00"`, `end = "03:00"`), []string{"02:00 to 03:00", "60 minutes", "longer than 60"}},
		"60 across midnight":    {hoursFile(`start = "23:30"`, `end = "00:30"`), []string{"23:30 to 00:30", "60 minutes"}},
		"two equal times":       {hoursFile(`start = "02:00"`, `end = "02:00"`), []string{"02:00 to 02:00", "0 minutes"}},
		"a TOML time":           {hoursFile("start = 02:00:00", `end = "06:00"`), []string{"start"}},
		"a key it lacks":        {hoursFile(`days = "all"`), []string{"does not know", "after_hours.days"}},
		"a charter's key there": {hoursFile(`job = "fail-to-pass"`), []string{"after_hours.job", "charter.toml"}},
	} {
		_, err := loadFile(writeConfig(t, row.text))
		if err == nil {
			t.Errorf("%s: read as a config", name)
			continue
		}
		for _, fact := range row.facts {
			if !strings.Contains(err.Error(), fact) {
				t.Errorf("%s: the refusal lacks %q: %v", name, fact, err)
			}
		}
	}
}

// Where a moment is in the hours, at each edge and the first minute past it,
// over midnight, and over both changes of the clock in a year. A night is
// named by the date it started on.
func TestAMomentIsJudgedByTheClockAgainstTheAfterHours(t *testing.T) {
	zone := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	newYork, berlin, havana := zone("America/New_York"), zone("Europe/Berlin"), zone("America/Havana")
	const out, last, open = "outside", "inside, nothing starts", "inside, work may start"
	at := func(loc *time.Location, text string) time.Time {
		moment, err := time.ParseInLocation("2006-01-02 15:04:05", text, loc)
		if err != nil {
			t.Fatal(err)
		}
		return moment
	}
	// utc is a moment the clock of loc shows twice or that follows one it
	// leaves out, given in UTC, which has neither.
	utc := func(loc *time.Location, text string) time.Time { return at(time.UTC, text).In(loc) }
	early, late, short := AfterHours{}, AfterHours{Start: "22:00", End: "01:00"}, AfterHours{Start: "02:00", End: "03:01"}
	for name, row := range map[string]struct {
		hours AfterHours
		now   time.Time
		want  string
		start string
	}{
		"midday":                             {early, at(newYork, "2026-12-01 12:00:00"), out, ""},
		"the last second before the start":   {early, at(newYork, "2026-12-01 01:59:59"), out, ""},
		"the start":                          {early, at(newYork, "2026-12-01 02:00:00"), open, "2026-12-01 02:00"},
		"a minute past the start":            {early, at(newYork, "2026-12-01 02:01:00"), open, "2026-12-01 02:00"},
		"the last minute work may start in":  {early, at(newYork, "2026-12-01 05:29:59"), open, "2026-12-01 02:00"},
		"30 minutes before the end":          {early, at(newYork, "2026-12-01 05:30:00"), last, "2026-12-01 02:00"},
		"a minute past that":                 {early, at(newYork, "2026-12-01 05:31:00"), last, "2026-12-01 02:00"},
		"the last minute":                    {early, at(newYork, "2026-12-01 05:59:59"), last, "2026-12-01 02:00"},
		"the end":                            {early, at(newYork, "2026-12-01 06:00:00"), out, ""},
		"a minute past the end":              {early, at(newYork, "2026-12-01 06:01:00"), out, ""},
		"midnight before the hours":          {early, at(newYork, "2026-12-01 00:00:00"), out, ""},
		"the last minute before a late one":  {late, at(newYork, "2026-12-31 21:59:59"), out, ""},
		"a late start":                       {late, at(newYork, "2026-12-31 22:00:00"), open, "2026-12-31 22:00"},
		"the last minute of its day":         {late, at(newYork, "2026-12-31 23:59:59"), open, "2026-12-31 22:00"},
		"midnight, in the night before's":    {late, at(newYork, "2027-01-01 00:00:00"), open, "2026-12-31 22:00"},
		"past midnight, work may start":      {late, at(newYork, "2027-01-01 00:29:59"), open, "2026-12-31 22:00"},
		"past midnight, the last 30 minutes": {late, at(newYork, "2027-01-01 00:30:00"), last, "2026-12-31 22:00"},
		"past midnight, the last minute":     {late, at(newYork, "2027-01-01 00:59:59"), last, "2026-12-31 22:00"},
		"the end past midnight":              {late, at(newYork, "2027-01-01 01:00:00"), out, ""},
		"a minute past that end":             {late, at(newYork, "2027-01-01 01:01:00"), out, ""},

		// 2026-03-08: from 01:59 EST the clock goes on at 03:00 EDT.
		"spring, the minute before the change":    {early, utc(newYork, "2026-03-08 06:59:59"), out, ""},
		"spring, the change, past the start":      {early, utc(newYork, "2026-03-08 07:00:00"), open, "2026-03-08 03:00"},
		"spring, later that night":                {early, at(newYork, "2026-03-08 05:29:59"), open, "2026-03-08 03:00"},
		"spring, the end by the clock":            {early, at(newYork, "2026-03-08 06:00:00"), out, ""},
		"spring, all but a minute of hours of 61": {short, utc(newYork, "2026-03-08 07:00:00"), last, "2026-03-08 03:00"},
		// 2026-03-08 in Havana: from 23:59 the clock goes on at 01:00.
		"spring, a start at the midnight left out": {AfterHours{Start: "00:00", End: "04:00"}, utc(havana, "2026-03-08 05:00:00"), open, "2026-03-08 01:00"},
		// 2026-11-01: from 01:59 EDT the clock goes back to 01:00 EST.
		"autumn, 01:30 the first time":  {AfterHours{Start: "01:30", End: "05:00"}, utc(newYork, "2026-11-01 05:30:00"), open, "2026-11-01 01:30 EDT"},
		"autumn, back before the start": {AfterHours{Start: "01:30", End: "05:00"}, utc(newYork, "2026-11-01 06:00:00"), out, ""},
		"autumn, 01:30 again":           {AfterHours{Start: "01:30", End: "05:00"}, utc(newYork, "2026-11-01 06:30:00"), open, "2026-11-01 01:30 EDT"},
		"autumn, 02:00 comes once":      {early, utc(newYork, "2026-11-01 07:00:00"), open, "2026-11-01 02:00"},
		// 2026-10-25 in Berlin: from 02:59 CEST the clock goes back to 02:00 CET.
		"autumn, 02:00 the first time":     {early, utc(berlin, "2026-10-25 00:00:00"), open, "2026-10-25 02:00 CEST"},
		"autumn, 02:00 the second time":    {early, utc(berlin, "2026-10-25 01:00:00"), open, "2026-10-25 02:00 CEST"},
		"autumn, the end by the clock":     {early, utc(berlin, "2026-10-25 05:00:00"), out, ""},
		"autumn, past the end, back in it": {AfterHours{Start: "23:00", End: "02:30"}, utc(berlin, "2026-10-25 01:00:00"), last, "2026-10-24 23:00"},
	} {
		hours, err := row.hours.Hours()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		night := hours.At(row.now)
		got := out
		switch {
		case night.In && night.MayStart:
			got = open
		case night.In:
			got = last
		}
		if got != row.want || !night.In && night != (Night{}) {
			t.Errorf("%s: %s is %s, want %s (%+v)", name, row.now, got, row.want, night)
		}
		if start := night.Start.Format("2006-01-02 15:04 MST"); night.In && !strings.HasPrefix(start, row.start) {
			t.Errorf("%s: the night of %s started at %s, want %s", name, row.now, start, row.start)
		}
	}
}

// The night that is on, or else the next one, with its start and its end, for
// a moment before, inside, and after the hours, for hours that cross midnight,
// and over both changes of the clock in a year. Its start is the one At gives
// for each moment it holds inside the hours, and a moment before its end is
// answered with it still.
func TestTheNightThatIsOnOrComesNextHasItsStartAndItsEndByTheClock(t *testing.T) {
	zone := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	newYork, berlin, havana := zone("America/New_York"), zone("Europe/Berlin"), zone("America/Havana")
	at := func(loc *time.Location, text string) time.Time {
		moment, err := time.ParseInLocation("2006-01-02 15:04:05", text, loc)
		if err != nil {
			t.Fatal(err)
		}
		return moment
	}
	// utc is a moment given in UTC, for a clock that shows it twice.
	utc := func(loc *time.Location, text string) time.Time { return at(time.UTC, text).In(loc) }
	early, late := AfterHours{}, AfterHours{Start: "22:00", End: "01:00"}
	for name, row := range map[string]struct {
		hours      AfterHours
		now        time.Time
		start, end string
	}{
		"before the hours":           {early, at(newYork, "2026-12-01 01:59:59"), "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"at their start":             {early, at(newYork, "2026-12-01 02:00:00"), "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"inside them":                {early, at(newYork, "2026-12-01 04:10:20"), "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"in their last second":       {early, at(newYork, "2026-12-01 05:59:59"), "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"at their end":               {early, at(newYork, "2026-12-01 06:00:00"), "2026-12-02 02:00 EST", "2026-12-02 06:00 EST"},
		"after them":                 {early, at(newYork, "2026-12-31 21:00:00"), "2027-01-01 02:00 EST", "2027-01-01 06:00 EST"},
		"before a late start":        {late, at(newYork, "2026-12-31 12:00:00"), "2026-12-31 22:00 EST", "2027-01-01 01:00 EST"},
		"before midnight, inside":    {late, at(newYork, "2026-12-31 23:59:59"), "2026-12-31 22:00 EST", "2027-01-01 01:00 EST"},
		"past midnight, inside":      {late, at(newYork, "2027-01-01 00:59:59"), "2026-12-31 22:00 EST", "2027-01-01 01:00 EST"},
		"at an end past midnight":    {late, at(newYork, "2027-01-01 01:00:00"), "2027-01-01 22:00 EST", "2027-01-02 01:00 EST"},
		"an end at midnight, before": {AfterHours{Start: "21:00", End: "00:00"}, at(newYork, "2026-12-31 20:00:00"), "2026-12-31 21:00 EST", "2027-01-01 00:00 EST"},

		// 2026-03-08: from 01:59 EST the clock goes on at 03:00 EDT.
		"spring, the day before, a day of 23 hours": {early, at(newYork, "2026-03-07 06:00:00"), "2026-03-08 03:00 EDT", "2026-03-08 06:00 EDT"},
		"spring, the minute before the change":      {early, utc(newYork, "2026-03-08 06:59:59"), "2026-03-08 03:00 EDT", "2026-03-08 06:00 EDT"},
		"spring, the day after":                     {early, at(newYork, "2026-03-08 06:00:00"), "2026-03-09 02:00 EDT", "2026-03-09 06:00 EDT"},
		"spring, an end the clock leaves out":       {AfterHours{Start: "23:00", End: "02:30"}, at(newYork, "2026-03-07 23:30:00"), "2026-03-07 23:00 EST", "2026-03-08 03:00 EDT"},
		// 2026-03-08 in Havana: from 23:59 the clock goes on at 01:00.
		"spring, an end at the midnight left out": {AfterHours{Start: "21:00", End: "00:00"}, at(havana, "2026-03-07 12:00:00"), "2026-03-07 21:00 CST", "2026-03-08 01:00 CDT"},
		// 2026-11-01: from 01:59 EDT the clock goes back to 01:00 EST.
		"autumn, the day before, a day of 25 hours": {early, at(newYork, "2026-10-31 06:00:00"), "2026-11-01 02:00 EST", "2026-11-01 06:00 EST"},
		"autumn, a start that comes twice":          {AfterHours{Start: "01:30", End: "05:00"}, utc(newYork, "2026-11-01 05:00:00"), "2026-11-01 01:30 EDT", "2026-11-01 05:00 EST"},
		"autumn, back before that start":            {AfterHours{Start: "01:30", End: "05:00"}, utc(newYork, "2026-11-01 06:00:00"), "2026-11-01 01:30 EDT", "2026-11-01 05:00 EST"},
		// 2026-10-25 in Berlin: from 02:59 CEST the clock goes back to 02:00 CET.
		"autumn, an end that comes twice":  {AfterHours{Start: "23:00", End: "02:30"}, at(berlin, "2026-10-24 20:00:00"), "2026-10-24 23:00 CEST", "2026-10-25 02:30 CET"},
		"autumn, past that end once":       {AfterHours{Start: "23:00", End: "02:30"}, utc(berlin, "2026-10-25 00:45:00"), "2026-10-24 23:00 CEST", "2026-10-25 02:30 CET"},
		"autumn, past it for good":         {AfterHours{Start: "23:00", End: "02:30"}, utc(berlin, "2026-10-25 01:30:00"), "2026-10-25 23:00 CET", "2026-10-26 02:30 CET"},
		"autumn, a start the clock is in":  {early, utc(berlin, "2026-10-25 01:00:00"), "2026-10-25 02:00 CEST", "2026-10-25 06:00 CET"},
		"a day of hours but for a minute":  {AfterHours{Start: "02:00", End: "01:59"}, at(newYork, "2026-12-01 01:59:30"), "2026-12-01 02:00 EST", "2026-12-02 01:59 EST"},
		"a leap day, by the calendar's":    {early, at(newYork, "2028-02-28 12:00:00"), "2028-02-29 02:00 EST", "2028-02-29 06:00 EST"},
		"a machine that goes by UTC alone": {early, at(time.UTC, "2026-03-08 07:00:00"), "2026-03-09 02:00 UTC", "2026-03-09 06:00 UTC"},
	} {
		hours, err := row.hours.Hours()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		night := hours.OnOrNext(row.now)
		const minute = "2006-01-02 15:04 MST"
		if start, end := night.Start.Format(minute), night.End.Format(minute); start != row.start || end != row.end || night.Start.Second()+night.End.Second() != 0 {
			t.Errorf("%s: at %s the night is %s to %s, want %s to %s", name, row.now, start, end, row.start, row.end)
			continue
		}
		if in := hours.At(row.now); in.In && !in.Start.Equal(night.Start) {
			t.Errorf("%s: the night %s is in started at %s by the one, and %s by the other", name, row.now, in.Start, night.Start)
		}
		if last := hours.At(night.End.Add(-time.Second)); !last.In || !last.Start.Equal(night.Start) || hours.At(night.End).Start.Equal(night.Start) {
			t.Errorf("%s: %s is not where the night of %s ends", name, night.End, night.Start)
		}
		if again := hours.OnOrNext(night.End.Add(-time.Second)); !again.Start.Equal(night.Start) || !again.End.Equal(night.End) {
			t.Errorf("%s: in its last second the night is %+v, and was %+v", name, again, night)
		}
	}
	if night := (Hours{}).OnOrNext(at(newYork, "2026-12-01 12:00:00")); night != (WholeNight{}) {
		t.Errorf("hours never read have the night %+v", night)
	}
}

// The night whose hours ended last, with its date, its start, and its end, for a
// moment before, inside, and after the hours, for hours that cross midnight, and
// over both changes of the clock in a year. It is the one that OnOrNext gave up
// to its end, and none has ended between its end and the moment.
func TestTheNightThatPassedLastIsTheOneWhoseHoursEndedLastByTheClock(t *testing.T) {
	at := func(loc *time.Location, text string) time.Time {
		moment, err := time.ParseInLocation("2006-01-02 15:04:05", text, loc)
		if err != nil {
			t.Fatal(err)
		}
		return moment
	}
	zone := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	newYork, berlin := zone("America/New_York"), zone("Europe/Berlin")
	early, late := AfterHours{}, AfterHours{Start: "22:00", End: "01:00"}
	for name, row := range map[string]struct {
		hours            AfterHours
		now              time.Time
		date, start, end string
	}{
		"before the hours":        {early, at(newYork, "2026-12-01 01:59:59"), "2026-11-30", "2026-11-30 02:00 EST", "2026-11-30 06:00 EST"},
		"inside them":             {early, at(newYork, "2026-12-02 04:10:20"), "2026-12-01", "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"in their last second":    {early, at(newYork, "2026-12-02 05:59:59"), "2026-12-01", "2026-12-01 02:00 EST", "2026-12-01 06:00 EST"},
		"at their end":            {early, at(newYork, "2026-12-02 06:00:00"), "2026-12-02", "2026-12-02 02:00 EST", "2026-12-02 06:00 EST"},
		"after them":              {early, at(newYork, "2026-12-02 23:00:00"), "2026-12-02", "2026-12-02 02:00 EST", "2026-12-02 06:00 EST"},
		"on a year's first day":   {early, at(newYork, "2027-01-01 01:00:00"), "2026-12-31", "2026-12-31 02:00 EST", "2026-12-31 06:00 EST"},
		"before a late start":     {late, at(newYork, "2026-12-31 12:00:00"), "2026-12-30", "2026-12-30 22:00 EST", "2026-12-31 01:00 EST"},
		"before midnight, inside": {late, at(newYork, "2026-12-31 23:59:59"), "2026-12-30", "2026-12-30 22:00 EST", "2026-12-31 01:00 EST"},
		"past midnight, inside":   {late, at(newYork, "2027-01-01 00:59:59"), "2026-12-30", "2026-12-30 22:00 EST", "2026-12-31 01:00 EST"},
		"at an end past midnight": {late, at(newYork, "2027-01-01 01:00:00"), "2026-12-31", "2026-12-31 22:00 EST", "2027-01-01 01:00 EST"},
		// 2026-03-08: from 01:59 EST the clock goes on at 03:00 EDT.
		"spring, after the change":      {early, at(newYork, "2026-03-08 06:00:00"), "2026-03-08", "2026-03-08 03:00 EDT", "2026-03-08 06:00 EDT"},
		"spring, that night going on":   {early, at(newYork, "2026-03-08 03:00:00"), "2026-03-07", "2026-03-07 02:00 EST", "2026-03-07 06:00 EST"},
		"spring, an end it leaves out":  {AfterHours{Start: "23:00", End: "02:30"}, at(newYork, "2026-03-08 03:00:00"), "2026-03-07", "2026-03-07 23:00 EST", "2026-03-08 03:00 EDT"},
		"autumn, after the change":      {early, at(newYork, "2026-11-01 06:00:00"), "2026-11-01", "2026-11-01 02:00 EST", "2026-11-01 06:00 EST"},
		"autumn, a start it has twice":  {AfterHours{Start: "01:30", End: "05:00"}, at(newYork, "2026-11-01 05:00:00"), "2026-11-01", "2026-11-01 01:30 EDT", "2026-11-01 05:00 EST"},
		"autumn, past its end but once": {AfterHours{Start: "23:00", End: "02:30"}, at(time.UTC, "2026-10-25 00:45:00").In(berlin), "2026-10-23", "2026-10-23 23:00 CEST", "2026-10-24 02:30 CEST"},
		"autumn, past its end for good": {AfterHours{Start: "23:00", End: "02:30"}, at(time.UTC, "2026-10-25 01:30:00").In(berlin), "2026-10-24", "2026-10-24 23:00 CEST", "2026-10-25 02:30 CET"},
		"a day of hours but for a minute": {AfterHours{Start: "02:00", End: "01:59"}, at(newYork, "2026-12-01 01:59:30"),
			"2026-11-30", "2026-11-30 02:00 EST", "2026-12-01 01:59 EST"},
	} {
		hours, err := row.hours.Hours()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		night := hours.LastPassed(row.now)
		const minute = "2006-01-02 15:04 MST"
		if start, end := night.Start.Format(minute), night.End.Format(minute); start != row.start || end != row.end || night.Date() != row.date {
			t.Errorf("%s: at %s the night that passed last is %s, %s to %s, want %s, %s to %s", name, row.now, night.Date(), start, end, row.date, row.start, row.end)
			continue
		}
		if was := hours.OnOrNext(night.End.Add(-time.Second)); was != night {
			t.Errorf("%s: before its end the night was %+v, and is %+v", name, was, night)
		}
		if next := hours.OnOrNext(night.End); !next.End.After(row.now) {
			t.Errorf("%s: the night of %s ended since", name, next.Start)
		}
	}
	if night := (Hours{}).LastPassed(at(newYork, "2026-12-01 12:00:00")); night != (WholeNight{}) || night.Date() != "" {
		t.Errorf("hours never read have the night %+v", night)
	}
}

// The starter config's comments show the [after_hours] table and both its
// keys, by the defaults.
func TestTheStarterConfigDescribesTheAfterHours(t *testing.T) {
	_, about, found := strings.Cut(configHeader, "# [after_hours] ")
	if !found {
		t.Fatal("the starter config shows no [after_hours] table")
	}
	about, _, _ = strings.Cut(about, "\n#\n")
	for _, want := range []string{`#   start = "` + DefaultAfterHoursStart + `"`, `#   end = "` + DefaultAfterHoursEnd + `"`, "last 30 minutes", "60 minutes", "charter"} {
		if !strings.Contains(about, want) {
			t.Errorf("the starter config's lines on [after_hours] lack %q:\n%s", want, about)
		}
	}
}
