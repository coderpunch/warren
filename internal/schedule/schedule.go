// Package schedule reads the reset schedule of a policy and gives its times
// (docs/specs/05-scheduled-reset.md, sections 3.1 and 4.1).
//
// A schedule is "@weekly", "@monthly", a cron expression with five fields,
// one date and time, or "none". The package has no cron library: rule 5 of
// CONTRIBUTING.md, section 6, applies.
package schedule

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// kind is the form of a schedule. The zero value is "none": a zero
// Schedule has no time.
type kind int

const (
	kindNone kind = iota
	kindCron
	kindOnce
)

// years is the maximum time in years that Prev looks back and that Next
// looks forward. A cron expression that Parse accepts has a time in each
// period of 9 years: the longest interval is 8 years, from 29 February 2096
// to 29 February 2104.
const years = 9

// Schedule is a parsed reset schedule. A Schedule does not change after
// Parse, thus many goroutines can use it at the same time.
type Schedule struct {
	kind kind
	// zone is the name of the time zone, as the policy file gives it.
	zone string
	loc  *time.Location
	// once is the time of the form "one date and time".
	once time.Time
	// The fields of a cron expression. Bit n of a mask is the number n.
	minute  int
	hours   uint32
	days    uint32 // the days of the month, bits 1 to 31
	months  uint16 // bits 1 to 12
	weekday uint8  // bits 0 to 6. 0 is Sunday.
	// The fields that are open record the text "*".
	hoursOpen, daysOpen, monthsOpen, weekdayOpen bool
}

// field is the range of one field of a cron expression.
type field struct {
	name     string
	min, max int
}

var (
	minuteField  = field{"minute", 0, 59}
	hourField    = field{"hour", 0, 23}
	dayField     = field{"day of the month", 1, 31}
	monthField   = field{"month", 1, 12}
	weekdayField = field{"day of the week", 0, 7}
)

// monthDays is the maximum number of days of each month. Month 2 has 29
// days for the calendar check of Parse.
var monthDays = [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// zonePattern is the form of a name of the IANA time zone database. The
// name goes into the text of String, thus it cannot have the character "|".
var zonePattern = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)

// oncePattern is the exact form of one date and time. time.Parse accepts
// more forms, for example a fraction of a second that its layout does not
// have.
var oncePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(:[0-9]{2})?(Z|[+-][0-9]{2}:[0-9]{2})?$`)

// Parse reads a schedule value and a time zone name. It reads no clock.
func Parse(value, zone string) (*Schedule, error) {
	loc, err := location(zone)
	if err != nil {
		return nil, err
	}
	s := &Schedule{zone: zone, loc: loc}
	switch {
	case value == "none":
		return s, nil
	case value == "@weekly":
		value = "0 0 * * 0"
	case value == "@monthly":
		value = "0 0 1 * *"
	case strings.HasPrefix(value, "@"):
		return nil, fmt.Errorf("%q is not a schedule: the only words that start with @ are @weekly and @monthly", value)
	case isDate(value):
		if err := s.parseOnce(value); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err := s.parseCron(value); err != nil {
		return nil, err
	}
	return s, nil
}

// location reads a name of the time zone database.
func location(zone string) (*time.Location, error) {
	// time.LoadLocation accepts "" and "Local". The result of "Local"
	// depends on the environment of the process.
	if zone == "" {
		return nil, errors.New("the time zone is empty (remove the key to use UTC)")
	}
	if zone == "Local" {
		return nil, errors.New("the time zone \"Local\" is not permitted: give a name such as Europe/Berlin or UTC")
	}
	if len(zone) > 64 || !zonePattern.MatchString(zone) {
		return nil, fmt.Errorf("%q is not a name of a time zone, for example Europe/Berlin", zone)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("%q is not a known time zone, for example Europe/Berlin", zone)
	}
	return loc, nil
}

// isDate reports whether a value starts as a date: four digits and "-".
// A number of a cron expression has a maximum of two digits.
func isDate(value string) bool {
	if len(value) < 5 || value[4] != '-' {
		return false
	}
	for _, c := range value[:4] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// parseOnce reads one date and time.
func (s *Schedule) parseOnce(value string) error {
	const example = "for example 2027-01-04T04:00, 2027-01-04T04:00:00, or 2027-01-04T04:00:00Z"
	m := oncePattern.FindStringSubmatch(value)
	if m == nil {
		return fmt.Errorf("%q is not a date and time of the form YYYY-MM-DDThh:mm or YYYY-MM-DDThh:mm:ss with an optional Z or +hh:mm, %s", value, example)
	}
	// time.Parse accepts the offset hours 24 and the offset minutes 60. The
	// offset of RFC 3339 has the hours 00 to 23 and the minutes 00 to 59.
	if off := m[2]; len(off) == 6 && (off[1:3] > "23" || off[4:6] > "59") {
		return fmt.Errorf("%q has an offset that is not valid: the hours must be 00 to 23 and the minutes 00 to 59, %s", value, example)
	}
	layout := "2006-01-02T15:04"
	if m[1] != "" {
		layout += ":05"
	}
	if m[2] != "" {
		layout += "Z07:00"
	}
	t, err := time.Parse(layout, value)
	if err != nil {
		return fmt.Errorf("%q is not a valid date and time, %s", value, example)
	}
	if m[2] == "" {
		// A local time in the time zone of the schedule.
		t = s.instant(t)
	}
	// The text of String has the time in UTC with a year of four digits.
	if y := t.UTC().Year(); y < 1 || y > 9999 {
		return fmt.Errorf("%q is out of the range of dates", value)
	}
	s.kind = kindOnce
	s.once = t.In(s.loc)
	return nil
}

// parseCron reads a cron expression with five fields.
func (s *Schedule) parseCron(value string) error {
	fields := strings.Fields(value)
	if len(fields) != 5 {
		return fmt.Errorf("%q is not a schedule: give @weekly, @monthly, a cron expression with 5 fields (minute, hour, day of the month, month, day of the week), one date and time, or none", value)
	}
	// The minute is one number. Thus a schedule has a maximum of one time
	// in each hour.
	minute, ok := number(fields[0])
	if !ok || minute > minuteField.max {
		return fmt.Errorf("%q: the minute must be one number from 0 to 59. A schedule has a maximum of one time in each hour", value)
	}
	s.minute = minute
	var err error
	var mask uint64
	if mask, s.hoursOpen, err = parseField(fields[1], hourField); err != nil {
		return fmt.Errorf("%q: %w", value, err)
	}
	s.hours = uint32(mask)
	if mask, s.daysOpen, err = parseField(fields[2], dayField); err != nil {
		return fmt.Errorf("%q: %w", value, err)
	}
	s.days = uint32(mask)
	if mask, s.monthsOpen, err = parseField(fields[3], monthField); err != nil {
		return fmt.Errorf("%q: %w", value, err)
	}
	s.months = uint16(mask)
	if mask, s.weekdayOpen, err = parseField(fields[4], weekdayField); err != nil {
		return fmt.Errorf("%q: %w", value, err)
	}
	// The numbers 0 and 7 are Sunday.
	if mask&(1<<7) != 0 {
		mask = mask&^(1<<7) | 1
	}
	s.weekday = uint8(mask)
	// With an open day of the week, the day of the month decides. The
	// expression then has no time when no listed month has a listed day.
	// This check uses no clock.
	if s.weekdayOpen && !s.daysOpen {
		found := false
		for month := 1; month <= 12 && !found; month++ {
			if s.months&(1<<month) == 0 {
				continue
			}
			for day := 1; day <= monthDays[month]; day++ {
				if s.days&(1<<day) != 0 {
					found = true
					break
				}
			}
		}
		if !found {
			return fmt.Errorf("%q has no time in the calendar: no listed month has a listed day of the month", value)
		}
	}
	s.kind = kindCron
	return nil
}

// parseField reads one field: "*", a number, a range "a-b", a step "*/n" or
// "a-b/n", or a list of these items with ",". open is true only for the
// text "*".
func parseField(text string, f field) (mask uint64, open bool, err error) {
	if text == "*" {
		for n := f.min; n <= f.max; n++ {
			mask |= 1 << n
		}
		return mask, true, nil
	}
	bad := func() error {
		return fmt.Errorf("the %s %q is not valid. Give *, a number from %d to %d, a range a-b, a step */n or a-b/n, or a list with \",\". Names are not permitted", f.name, text, f.min, f.max)
	}
	for _, item := range strings.Split(text, ",") {
		rng, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, ok := number(stepText)
			if !ok || n == 0 {
				return 0, false, bad()
			}
			step = n
		}
		var lo, hi int
		switch a, b, isRange := strings.Cut(rng, "-"); {
		case rng == "*":
			if !hasStep {
				return 0, false, bad()
			}
			lo, hi = f.min, f.max
		case isRange:
			var okA, okB bool
			lo, okA = number(a)
			hi, okB = number(b)
			if !okA || !okB {
				return 0, false, bad()
			}
			if lo > hi {
				return 0, false, fmt.Errorf("the %s %q has a range from a larger to a smaller number", f.name, text)
			}
		default:
			n, ok := number(rng)
			// A step needs "*" or a range.
			if !ok || hasStep {
				return 0, false, bad()
			}
			lo, hi = n, n
		}
		if lo < f.min || hi > f.max {
			return 0, false, fmt.Errorf("the %s %q has a number that is not from %d to %d", f.name, text, f.min, f.max)
		}
		for n := lo; n <= hi; n += step {
			mask |= 1 << n
		}
	}
	return mask, false, nil
}

// number reads a decimal number of one or two digits.
func number(text string) (int, bool) {
	if len(text) == 0 || len(text) > 2 {
		return 0, false
	}
	n := 0
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// None reports whether the schedule is the value "none". Such a schedule
// has no time. A nil schedule also has no time.
func (s *Schedule) None() bool { return s == nil || s.kind == kindNone }

// Prev returns the last time of the schedule that is not after t. It
// returns the zero time if the schedule has no such time.
func (s *Schedule) Prev(t time.Time) time.Time {
	switch {
	case s.None():
		return time.Time{}
	case s.kind == kindOnce:
		if s.once.After(t) {
			return time.Time{}
		}
		return s.once
	}
	today := date(t.In(s.loc))
	limit := today.AddDate(-years, 0, 0)
	var best time.Time
	found := false
	// A time of one day can be on a different day in UTC after a change of
	// the clocks. Thus the search starts one day after t, and it examines
	// two more days after the day of the first result.
	for d := today.AddDate(0, 0, 1); !d.Before(limit); d = d.AddDate(0, 0, -1) {
		for _, c := range s.times(d) {
			if !c.After(t) && (!found || c.After(best)) {
				if !found {
					limit = latest(limit, d.AddDate(0, 0, -2))
				}
				best, found = c, true
			}
		}
	}
	return best
}

// Next returns the first time of the schedule that is after t. It returns
// the zero time if the schedule has no such time.
func (s *Schedule) Next(t time.Time) time.Time {
	switch {
	case s.None():
		return time.Time{}
	case s.kind == kindOnce:
		if s.once.After(t) {
			return s.once
		}
		return time.Time{}
	}
	today := date(t.In(s.loc))
	limit := today.AddDate(years, 0, 0)
	var best time.Time
	found := false
	for d := today.AddDate(0, 0, -1); !d.After(limit); d = d.AddDate(0, 0, 1) {
		for _, c := range s.times(d) {
			if c.After(t) && (!found || c.Before(best)) {
				if !found {
					limit = earliest(limit, d.AddDate(0, 0, 2))
				}
				best, found = c, true
			}
		}
	}
	return best
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// date returns the date of t as midnight in UTC. The search steps over
// dates in UTC, where each day has 24 hours.
func date(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// times returns the times of the schedule on the local date d. d is
// midnight in UTC.
func (s *Schedule) times(d time.Time) []time.Time {
	if !s.matches(d) {
		return nil
	}
	var out []time.Time
	for h := 0; h < 24; h++ {
		if s.hours&(1<<h) != 0 {
			out = append(out, s.instant(d.Add(time.Duration(h)*time.Hour+time.Duration(s.minute)*time.Minute)))
		}
	}
	return out
}

// matches reports whether the local date d is a day of the schedule.
func (s *Schedule) matches(d time.Time) bool {
	if s.months&(1<<int(d.Month())) == 0 {
		return false
	}
	day := s.days&(1<<d.Day()) != 0
	weekday := s.weekday&(1<<int(d.Weekday())) != 0
	switch {
	case s.daysOpen && s.weekdayOpen:
		return true
	case s.daysOpen:
		return weekday
	case s.weekdayOpen:
		return day
	}
	// Two restricted day fields: one of the two must agree.
	return day || weekday
}

// instant returns the time of the local time w in the zone of the
// schedule. w has the local date and time in the location UTC.
//
// time.Date does not guarantee its result for a local time that does not
// exist or that occurs two times. Thus instant reads w with two offsets:
// the offset of the zone 24 hours before w, and 24 hours after w. A
// candidate is correct when its local time is w. With one or two correct
// candidates, the result is the earlier one: a local time that occurs two
// times is the first time. With no correct candidate, w is in a gap of a
// change of the clocks. The result is then the candidate with the offset
// from before the change: the time moves later by the size of the change.
func (s *Schedule) instant(w time.Time) time.Time {
	var result, gap time.Time
	found := false
	for i, probe := range []time.Time{w.Add(-24 * time.Hour), w.Add(24 * time.Hour)} {
		_, offset := probe.In(s.loc).Zone()
		c := w.Add(-time.Duration(offset) * time.Second)
		if i == 0 {
			gap = c
		}
		if sameClock(c.In(s.loc), w) && (!found || c.Before(result)) {
			result, found = c, true
		}
	}
	if !found {
		result = gap
	}
	return result.In(s.loc)
}

// sameClock reports whether a and b have the same date and time on the
// clock, in their own locations.
func sameClock(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd && a.Hour() == b.Hour() && a.Minute() == b.Minute() && a.Second() == b.Second()
}

// String returns the canonical text of the schedule. The annotation
// reset-schedule has this text (docs/specs/05-scheduled-reset.md,
// section 4.2). Two values with the same meaning give the same text. The
// form of the text must not change: a different text writes each mark
// again, and warren then does not do a reset that it missed.
//
// A cron expression gives its five fields in the normal form and the name
// of the time zone. One date and time gives the time in UTC in RFC 3339
// form with seconds and "Z". The value "none" gives "none".
func (s *Schedule) String() string {
	switch {
	case s.None():
		return "none"
	case s.kind == kindOnce:
		return s.once.UTC().Format("2006-01-02T15:04:05Z")
	}
	return strings.Join([]string{
		strconv.Itoa(s.minute),
		fieldText(uint64(s.hours), s.hoursOpen, hourField),
		fieldText(uint64(s.days), s.daysOpen, dayField),
		fieldText(uint64(s.months), s.monthsOpen, monthField),
		fieldText(uint64(s.weekday), s.weekdayOpen, field{max: 6}),
		s.zone,
	}, " ")
}

// fieldText gives the normal form of a field: "*" for the text "*", and
// else the list of its numbers in increasing sequence.
func fieldText(mask uint64, open bool, f field) string {
	if open {
		return "*"
	}
	var out []string
	for n := f.min; n <= f.max; n++ {
		if mask&(1<<n) != 0 {
			out = append(out, strconv.Itoa(n))
		}
	}
	return strings.Join(out, ",")
}
