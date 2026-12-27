package config

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// The after hours of a machine whose config gives none.
const (
	DefaultAfterHoursStart = "02:00"
	DefaultAfterHoursEnd   = "06:00"
)

const (
	dayMinutes = 24 * 60
	// shortestHours is what the hours must be longer than, in minutes. It is
	// as much as a change of the clock takes out of a night, so that no night
	// is lost to one.
	shortestHours = 60
	// lastMinutes are those at the end of the hours in which no piece of work
	// starts, because one that starts there would end long past them.
	lastMinutes = 30
)

// AfterHours is the [after_hours] table of the config: when saasy may do the
// work a project's charter lists for after hours, each a time of day by this
// machine's own clock. Both are given or neither.
type AfterHours struct {
	Start string `toml:"start,omitempty"`
	End   string `toml:"end,omitempty"`
}

// Hours are the after hours read: from start up to end, in minutes of the day.
// An end that is earlier on the clock is the next day's.
type Hours struct{ start, end int }

var clockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)

// minuteOf is a time of day as its minute, false for a text of another form.
func minuteOf(text string) (int, bool) {
	m := clockRe.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	hour, _ := strconv.Atoi(m[1])
	minute, _ := strconv.Atoi(m[2])
	return hour*60 + minute, true
}

// Hours reads the table, the defaults where it gives neither time, and says
// what is wrong with it.
func (a AfterHours) Hours() (Hours, error) {
	switch {
	case a.Start == "" && a.End == "":
		a = AfterHours{Start: DefaultAfterHoursStart, End: DefaultAfterHoursEnd}
	case a.End == "":
		return Hours{}, fmt.Errorf("after_hours.start is given without after_hours.end: give both, or remove both to get %s to %s", DefaultAfterHoursStart, DefaultAfterHoursEnd)
	case a.Start == "":
		return Hours{}, fmt.Errorf("after_hours.end is given without after_hours.start: give both, or remove both to get %s to %s", DefaultAfterHoursStart, DefaultAfterHoursEnd)
	}
	var h Hours
	for _, given := range []struct {
		key, text string
		minute    *int
	}{{"start", a.Start, &h.start}, {"end", a.End, &h.end}} {
		var ok bool
		if *given.minute, ok = minuteOf(given.text); !ok {
			return Hours{}, notAClock(given.key, given.text)
		}
	}
	if long := h.minutesTo(h.start); long <= shortestHours {
		return Hours{}, fmt.Errorf("after_hours runs from %s to %s, which is %d minutes: it is longer than %d, because nothing starts in the last %d and a change of the clock can take an hour out of a night", a.Start, a.End, long, shortestHours, lastMinutes)
	}
	return h, nil
}

// notAClock is the refusal of a time that is not written as one.
func notAClock(key, text string) error {
	return fmt.Errorf("after_hours.%s is %q: it is a time of day on a 24-hour clock, written \"HH:MM\", from \"00:00\" to \"23:59\", such as %q", key, text, DefaultAfterHoursStart)
}

// Hours are the machine's after hours. A config that load read, or that
// Validate passed, holds hours that can be read; for another they are the
// defaults.
func (c *Config) Hours() Hours {
	h, err := c.AfterHours.Hours()
	if err != nil {
		h, _ = AfterHours{}.Hours()
	}
	return h
}

// String is the hours as a person reads them.
func (h Hours) String() string { return h.Start() + " to " + h.End() }

// Start and End are the hours' two times of day, as the config writes them.
func (h Hours) Start() string { return clockOf(h.start) }
func (h Hours) End() string   { return clockOf(h.end) }

func clockOf(minute int) string { return fmt.Sprintf("%02d:%02d", minute/60, minute%60) }

// minutesTo is how long it is on the clock from the minute of the day to the
// end of the hours, a day at most.
func (h Hours) minutesTo(minute int) int { return (h.end - minute + dayMinutes) % dayMinutes }

// Night is what the hours say of a moment. Start and MayStart are set only
// inside them.
type Night struct {
	// In says whether the moment is inside the hours: from the minute they
	// start in, up to the minute they end at, which is outside.
	In bool
	// Start is when this night's hours started. Its date names the night, the
	// day before's where the hours cross midnight.
	Start time.Time
	// MayStart says whether a piece of work may still start. One going at the
	// end finishes.
	MayStart bool
}

// At says where now is in the hours, by the clock of now's own location. It
// goes by the hour and the minute on the clock and never by a moment that has
// to be met, because a change of the clock leaves out some and brings others
// twice, and a machine that slept wakes at any. Hours never read hold no moment.
func (h Hours) At(now time.Time) Night {
	noon, in := h.dayOf(now)
	if !in {
		return Night{}
	}
	return Night{In: true, Start: firstOf(noon, h.start), MayStart: h.minutesTo(minuteOn(now)) > lastMinutes}
}

// WholeNight is one night's hours, from the first minute in them up to the
// minute they end at.
type WholeNight struct{ Start, End time.Time }

// OnOrNext is the night that is on at now, or else the one that comes next, by
// the clock of now's own location, as At goes by it. A night is on up to its
// End, also in the minutes for which a clock set back takes it out of the
// hours. Hours never read have none.
func (h Hours) OnOrNext(now time.Time) WholeNight {
	if h.start == h.end {
		return WholeNight{}
	}
	if noon, in := h.dayOf(now); in {
		return h.nightOf(noon)
	}
	for day := now.Day() - 1; ; day++ {
		if night := h.nightOf(noonOf(now, day)); night.End.After(now) {
			return night
		}
	}
}

// LastPassed is the night whose hours ended last at now, by the clock of now's
// own location, as OnOrNext goes by it: one that is on has not ended. Hours
// never read have none.
func (h Hours) LastPassed(now time.Time) WholeNight {
	if h.start == h.end {
		return WholeNight{}
	}
	for day := now.Day(); ; day-- {
		if night := h.nightOf(noonOf(now, day)); !night.End.After(now) {
			return night
		}
	}
}

// Date names a night by the date it starts on, "" for none.
func (n WholeNight) Date() string {
	if n.Start.IsZero() {
		return ""
	}
	return n.Start.Format(time.DateOnly)
}

// minuteOn is the minute of the day on t's clock.
func minuteOn(t time.Time) int { return t.Hour()*60 + t.Minute() }

// noonOf is the noon of a day of now's month, which may be one before its
// first or past its last. Every day has a noon, whatever a change of the clock
// takes out of it.
func noonOf(now time.Time, day int) time.Time {
	return time.Date(now.Year(), now.Month(), day, 12, 0, 0, 0, now.Location())
}

// dayOf is the day whose night t is in, as its noon, and false for a moment
// outside the hours.
func (h Hours) dayOf(t time.Time) (noon time.Time, in bool) {
	minute, day := minuteOn(t), t.Day()
	switch {
	case h.start == h.end:
		return time.Time{}, false
	case h.start < h.end:
		in = minute >= h.start && minute < h.end
	case minute < h.end:
		in, day = true, day-1
	default:
		in = minute >= h.start
	}
	if !in {
		return time.Time{}, false
	}
	return noonOf(t, day), true
}

// firstOf is the first minute of the day of noon that is at or past a minute
// on the clock: looked for a minute at a time from the evening before, so that
// one the clock leaves out is the minute it goes on from, and one it brings
// twice is the first.
func firstOf(noon time.Time, minute int) time.Time {
	t := noon.Add(-14 * time.Hour)
	for t.Day() != noon.Day() || minuteOn(t) < minute {
		t = t.Add(time.Minute)
	}
	return t
}

// clockBack is more than any clock is set back by at once.
const clockBack = 3 * time.Hour

// nightOf is the night that starts on the day of noon. Its end is looked for a
// minute at a time past the first one, because a clock set back brings a part
// of the night again.
func (h Hours) nightOf(noon time.Time) WholeNight {
	last := noon
	if h.start > h.end {
		last = noonOf(noon, noon.Day()+1)
	}
	night := WholeNight{Start: firstOf(noon, h.start), End: firstOf(last, h.end)}
	for t, until := night.End, night.End.Add(clockBack); t.Before(until); t = t.Add(time.Minute) {
		if day, in := h.dayOf(t); in && day.Equal(noon) {
			night.End = t.Add(time.Minute)
		}
	}
	return night
}
