package schedule

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // for a system that has no time zone database
)

// at reads a time in RFC 3339 form.
func at(t *testing.T, value string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustParse(t *testing.T, value, zone string) *Schedule {
	t.Helper()
	s, err := Parse(value, zone)
	if err != nil {
		t.Fatalf("Parse(%q, %q): %v", value, zone, err)
	}
	return s
}

// row is one schedule, one time t, and the expected result. An empty want
// is the zero time.
type row struct {
	value, zone, t, want string
}

// prevRows has the expected results of Prev: the fields, the lists, the
// ranges, the steps, the two words, the calendar, and the time zones.
var prevRows = []row{
	// The fields, the lists, the ranges, and the steps. 2027-01-04 is a
	// Monday.
	{"0 4 * * 1", "UTC", "2027-01-06T12:00:00Z", "2027-01-04T04:00:00Z"},
	{"0 4 * * 1", "UTC", "2027-01-04T04:00:00Z", "2027-01-04T04:00:00Z"},
	{"0 4 * * 1", "UTC", "2027-01-04T03:59:59Z", "2026-12-28T04:00:00Z"},
	{"30 */6 * * *", "UTC", "2027-01-04T13:00:00Z", "2027-01-04T12:30:00Z"},
	{"15 1-3 * * *", "UTC", "2027-01-04T00:00:00Z", "2027-01-03T03:15:00Z"},
	{"0 9,17 * * *", "UTC", "2027-01-04T16:59:00Z", "2027-01-04T09:00:00Z"},
	{"0 8-18/5 * * *", "UTC", "2027-01-04T17:00:00Z", "2027-01-04T13:00:00Z"},
	{"0 0 1 */3 *", "UTC", "2027-03-15T00:00:00Z", "2027-01-01T00:00:00Z"},
	{"0 0 1-31/10 * *", "UTC", "2027-01-25T00:00:00Z", "2027-01-21T00:00:00Z"},
	{"0 12 * 2 *", "UTC", "2027-03-10T00:00:00Z", "2027-02-28T12:00:00Z"},
	{"5 0 * * 1-5", "UTC", "2027-01-03T12:00:00Z", "2027-01-01T00:05:00Z"},
	{"0 0 * * 7", "UTC", "2027-01-06T00:00:00Z", "2027-01-03T00:00:00Z"},
	{"0 0 * * 5-7", "UTC", "2027-01-04T12:00:00Z", "2027-01-03T00:00:00Z"},
	{"00 04 * * 01", "UTC", "2027-01-06T12:00:00Z", "2027-01-04T04:00:00Z"},
	// The two words.
	{"@weekly", "UTC", "2027-01-06T12:00:00Z", "2027-01-03T00:00:00Z"},
	{"@weekly", "UTC", "2027-01-03T00:00:00Z", "2027-01-03T00:00:00Z"},
	{"@monthly", "UTC", "2027-02-15T00:00:00Z", "2027-02-01T00:00:00Z"},
	{"@monthly", "Europe/Berlin", "2027-02-15T00:00:00Z", "2027-02-01T00:00:00+01:00"},
	// The last day of a month, 29 February, and a change of the year.
	{"0 0 31 * *", "UTC", "2027-05-15T00:00:00Z", "2027-03-31T00:00:00Z"},
	{"0 0 29 2 *", "UTC", "2027-01-01T00:00:00Z", "2024-02-29T00:00:00Z"},
	{"0 0 28-31 2 *", "UTC", "2028-03-01T00:00:00Z", "2028-02-29T00:00:00Z"},
	{"0 0 28-31 2 *", "UTC", "2027-03-01T00:00:00Z", "2027-02-28T00:00:00Z"},
	{"0 0 1 1 *", "UTC", "2026-12-31T23:59:00Z", "2026-01-01T00:00:00Z"},
	{"0 23 31 12 *", "UTC", "2027-01-01T00:00:00Z", "2026-12-31T23:00:00Z"},
	{"0 0 29 2 *", "UTC", "2104-01-01T00:00:00Z", "2096-02-29T00:00:00Z"},
	// The two days of 2025 on which the clocks change. These dates are in
	// the past, because a government can change the rules of a later year.
	// Then the result depends on the version of the time zone database.
	//
	// In Europe/Berlin, 2025-03-30 02:00 becomes 03:00, and 2025-10-26
	// 03:00 becomes 02:00.
	{"0 4 * * *", "Europe/Berlin", "2025-03-30T12:00:00Z", "2025-03-30T04:00:00+02:00"},
	{"0 4 * * *", "Europe/Berlin", "2025-03-30T01:59:00Z", "2025-03-29T04:00:00+01:00"},
	{"30 2 * * 0", "Europe/Berlin", "2025-03-30T12:00:00Z", "2025-03-30T03:30:00+02:00"},
	{"0 4 * * *", "Europe/Berlin", "2025-10-26T12:00:00Z", "2025-10-26T04:00:00+01:00"},
	{"30 2 * * 0", "Europe/Berlin", "2025-10-26T12:00:00Z", "2025-10-26T02:30:00+02:00"},
	{"30 2 * * 0", "Europe/Berlin", "2025-10-26T01:45:00Z", "2025-10-26T02:30:00+02:00"},
	// In America/New_York, 2025-03-09 02:00 becomes 03:00, and 2025-11-02
	// 02:00 becomes 01:00.
	{"30 2 * * 0", "America/New_York", "2025-03-09T12:00:00Z", "2025-03-09T03:30:00-04:00"},
	{"0 12 * * *", "America/New_York", "2025-03-09T18:00:00Z", "2025-03-09T12:00:00-04:00"},
	{"30 1 * * 0", "America/New_York", "2025-11-02T12:00:00Z", "2025-11-02T01:30:00-04:00"},
	{"30 1 * * 0", "America/New_York", "2025-11-02T06:00:00Z", "2025-11-02T01:30:00-04:00"},
	{"0 12 * * *", "America/New_York", "2025-11-02T18:00:00Z", "2025-11-02T12:00:00-05:00"},
	// In America/Havana, 2025-03-09 00:00 becomes 01:00.
	{"@weekly", "America/Havana", "2025-03-09T12:00:00Z", "2025-03-09T01:00:00-04:00"},
	// One date and time. The result is in the time zone of the schedule,
	// also for a value with an offset.
	{"2027-01-04T04:00", "Europe/Berlin", "2027-01-04T02:59:59Z", ""},
	{"2027-01-04T04:00", "Europe/Berlin", "2027-01-04T03:00:00Z", "2027-01-04T04:00:00+01:00"},
	{"2027-01-04T04:00", "Europe/Berlin", "2028-01-01T00:00:00Z", "2027-01-04T04:00:00+01:00"},
	{"2027-01-04T04:00:00+05:00", "Europe/Berlin", "2027-01-03T22:59:00Z", ""},
	{"2027-01-04T04:00:00+05:00", "Europe/Berlin", "2027-01-03T23:00:00Z", "2027-01-04T00:00:00+01:00"},
	{"2027-01-04T04:00:00Z", "America/New_York", "2027-01-04T04:00:00Z", "2027-01-03T23:00:00-05:00"},
	{"2025-03-30T02:30", "Europe/Berlin", "2025-03-30T12:00:00Z", "2025-03-30T03:30:00+02:00"},
	{"2025-10-26T02:30", "Europe/Berlin", "2025-10-26T12:00:00Z", "2025-10-26T02:30:00+02:00"},
	// The value none.
	{"none", "UTC", "2027-01-04T12:00:00Z", ""},
}

// nextRows has the expected results of Next.
var nextRows = []row{
	{"0 4 * * 1", "UTC", "2027-01-06T12:00:00Z", "2027-01-11T04:00:00Z"},
	{"0 4 * * 1", "UTC", "2027-01-04T04:00:00Z", "2027-01-11T04:00:00Z"},
	{"0 4 * * 1", "UTC", "2027-01-04T03:59:59Z", "2027-01-04T04:00:00Z"},
	{"30 */6 * * *", "UTC", "2027-01-04T13:00:00Z", "2027-01-04T18:30:00Z"},
	{"0 0 1 */3 *", "UTC", "2027-03-15T00:00:00Z", "2027-04-01T00:00:00Z"},
	{"0 0 31 * *", "UTC", "2027-04-01T00:00:00Z", "2027-05-31T00:00:00Z"},
	{"0 23 31 12 *", "UTC", "2026-12-31T23:00:00Z", "2027-12-31T23:00:00Z"},
	{"0 0 29 2 *", "UTC", "2097-01-01T00:00:00Z", "2104-02-29T00:00:00Z"},
	{"@weekly", "UTC", "2027-01-03T00:00:00Z", "2027-01-10T00:00:00Z"},
	{"@monthly", "UTC", "2027-12-15T00:00:00Z", "2028-01-01T00:00:00Z"},
	{"30 2 * * 0", "Europe/Berlin", "2025-03-29T12:00:00Z", "2025-03-30T03:30:00+02:00"},
	// The local time that occurs two times is one time of the schedule.
	{"30 2 * * 0", "Europe/Berlin", "2025-10-26T00:30:00Z", "2025-11-02T02:30:00+01:00"},
	{"30 1 * * 0", "America/New_York", "2025-11-02T05:30:00Z", "2025-11-09T01:30:00-05:00"},
	{"@weekly", "America/Havana", "2025-03-08T12:00:00Z", "2025-03-09T01:00:00-04:00"},
	{"2027-01-04T04:00", "Europe/Berlin", "2027-01-04T02:59:59Z", "2027-01-04T04:00:00+01:00"},
	{"2027-01-04T04:00", "Europe/Berlin", "2027-01-04T03:00:00Z", ""},
	{"2026-01-04T04:00", "Europe/Berlin", "2027-01-04T00:00:00Z", ""},
	{"none", "UTC", "2027-01-04T12:00:00Z", ""},
}

func checkRows(t *testing.T, rows []row, name string, f func(*Schedule, time.Time) time.Time) {
	t.Helper()
	for _, r := range rows {
		s := mustParse(t, r.value, r.zone)
		got := f(s, at(t, r.t))
		if r.want == "" {
			if !got.IsZero() {
				t.Errorf("%s(%q in %s, %s) = %s, want the zero time", name, r.value, r.zone, r.t, got.Format(time.RFC3339))
			}
			continue
		}
		// The result has the offset of the time zone of the schedule.
		if got.Format(time.RFC3339) != r.want {
			t.Errorf("%s(%q in %s, %s) = %s, want %s", name, r.value, r.zone, r.t, got.Format(time.RFC3339), r.want)
		}
	}
}

func TestPrev(t *testing.T) { checkRows(t, prevRows, "Prev", (*Schedule).Prev) }

func TestNext(t *testing.T) { checkRows(t, nextRows, "Next", (*Schedule).Next) }

// Next and Prev agree: Next(t) is the zero time or after t, and Prev of
// that time is the same time.
func TestNextAndPrevAgree(t *testing.T) {
	for _, r := range append(append([]row{}, prevRows...), nextRows...) {
		s := mustParse(t, r.value, r.zone)
		tt := at(t, r.t)
		n := s.Next(tt)
		if n.IsZero() {
			continue
		}
		if !n.After(tt) {
			t.Errorf("Next(%q in %s, %s) = %s, which is not after t", r.value, r.zone, r.t, n.Format(time.RFC3339))
		}
		if p := s.Prev(n); !p.Equal(n) {
			t.Errorf("%q in %s: Prev(Next(%s)) = %s, want %s", r.value, r.zone, r.t, p.Format(time.RFC3339), n.Format(time.RFC3339))
		}
	}
}

// days returns the days of the month of the times of a schedule in a
// month of 2027, from Next.
func days(t *testing.T, value string, month time.Month) []int {
	s := mustParse(t, value, "UTC")
	var out []int
	for c := s.Next(time.Date(2027, month, 1, 0, 0, 0, 0, time.UTC)); c.Month() == month; c = s.Next(c) {
		out = append(out, c.Day())
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// With two restricted day fields, a day agrees when one of the two agrees.
// "*/2" is a restricted field. In January 2027, the Mondays are 4, 11, 18,
// and 25.
func TestDayOfTheMonthAndDayOfTheWeek(t *testing.T) {
	odd := []int{1, 3, 5, 7, 9, 11, 13, 15, 17, 19, 21, 23, 25, 27, 29, 31}
	cases := []struct {
		value string
		want  []int
	}{
		{"0 4 */2 * 1", []int{1, 3, 4, 5, 7, 9, 11, 13, 15, 17, 18, 19, 21, 23, 25, 27, 29, 31}},
		{"0 4 * * 1", []int{4, 11, 18, 25}},
		{"0 4 */2 * *", odd},
		{"0 4 1-31 * 1", nil},
		{"0 4 1 * 1", []int{1, 4, 11, 18, 25}},
	}
	for _, c := range cases {
		want := c.want
		if want == nil {
			want = make([]int, 31)
			for i := range want {
				want[i] = i + 1
			}
		}
		if got := days(t, c.value, time.January); !sameInts(got, want) {
			t.Errorf("%q: days = %v, want %v", c.value, got, want)
		}
	}
}

// The calendar check uses no clock. Month 2 has 29 days for it.
func TestCalendarCheck(t *testing.T) {
	for _, value := range []string{"0 0 29 2 *", "0 0 31 1,4 *", "0 0 30,31 2,3 *", "0 0 30 2 1"} {
		if _, err := Parse(value, "UTC"); err != nil {
			t.Errorf("Parse(%q): %v", value, err)
		}
	}
	for _, value := range []string{"0 0 30 2 *", "0 0 31 4,6 *", "0 0 31 2,4,6,9,11 *", "0 0 30-31 2 *"} {
		_, err := Parse(value, "UTC")
		if err == nil || !strings.Contains(err.Error(), "no time in the calendar") {
			t.Errorf("Parse(%q): error = %v, want no time in the calendar", value, err)
		}
	}
	// The longest interval is 8 years, and Prev looks back 9 years.
	s := mustParse(t, "0 0 29 2 *", "UTC")
	if got := s.Prev(at(t, "2104-01-01T00:00:00Z")); !got.Equal(at(t, "2096-02-29T00:00:00Z")) {
		t.Errorf("Prev from 2104-01-01 = %v, want 2096-02-29", got)
	}
	if got := s.Next(at(t, "2096-03-01T00:00:00Z")); !got.Equal(at(t, "2104-02-29T00:00:00Z")) {
		t.Errorf("Next from 2096-03-01 = %v, want 2104-02-29", got)
	}
}

// A local time that does not exist moves later by the size of the change.
func TestLocalTimeInAGap(t *testing.T) {
	cases := []struct{ value, zone, t, want string }{
		{"@weekly", "America/Havana", "2025-03-09T23:00:00Z", "2025-03-09T01:00:00-04:00"},
		{"30 2 * * 0", "Europe/Berlin", "2025-03-30T23:00:00Z", "2025-03-30T03:30:00+02:00"},
		{"2025-03-30T02:30", "Europe/Berlin", "2025-03-30T23:00:00Z", "2025-03-30T03:30:00+02:00"},
		{"2025-03-30T02:30:00", "Europe/Berlin", "2025-03-30T23:00:00Z", "2025-03-30T03:30:00+02:00"},
	}
	for _, c := range cases {
		got := mustParse(t, c.value, c.zone).Prev(at(t, c.t))
		if got.Format(time.RFC3339) != c.want {
			t.Errorf("%q in %s: %s, want %s", c.value, c.zone, got.Format(time.RFC3339), c.want)
		}
	}
	if got := mustParse(t, "2025-03-30T02:30", "Europe/Berlin").String(); got != "2025-03-30T01:30:00Z" {
		t.Errorf("String = %s, want 2025-03-30T01:30:00Z", got)
	}
}

// A local time that occurs two times is one time of the schedule: the
// first one.
func TestLocalTimeTwoTimes(t *testing.T) {
	cases := []struct {
		value, zone, day, want string
	}{
		{"30 2 * * 0", "Europe/Berlin", "2025-10-26", "2025-10-26T02:30:00+02:00"},
		{"30 1 * * 0", "America/New_York", "2025-11-02", "2025-11-02T01:30:00-04:00"},
	}
	for _, c := range cases {
		s := mustParse(t, c.value, c.zone)
		from := at(t, c.day+"T00:00:00Z").Add(-24 * time.Hour)
		var times []string
		for n := s.Next(from); n.Before(from.Add(72 * time.Hour)); n = s.Next(n) {
			times = append(times, n.Format(time.RFC3339))
		}
		if len(times) != 1 || times[0] != c.want {
			t.Errorf("%q in %s: times = %v, want [%s]", c.value, c.zone, times, c.want)
		}
	}
}

// Each error of section 3.1 gives a clear message.
func TestParseErrors(t *testing.T) {
	cases := []struct{ value, zone, message string }{
		{"@daily", "UTC", "@weekly and @monthly"},
		{"@reboot", "UTC", "@weekly and @monthly"},
		{"0 4 * * MON", "UTC", "Names are not permitted"},
		{"0 4 * JAN *", "UTC", "Names are not permitted"},
		{"*/5 * * * *", "UTC", "the minute must be one number"},
		{"0,30 * * * *", "UTC", "the minute must be one number"},
		{"0-5 * * * *", "UTC", "the minute must be one number"},
		{"60 * * * *", "UTC", "the minute must be one number"},
		{"0 24 * * *", "UTC", "the hour \"24\" has a number that is not from 0 to 23"},
		{"0 0 0 * *", "UTC", "day of the month \"0\""},
		{"0 0 32 * *", "UTC", "day of the month \"32\""},
		{"0 0 * 13 *", "UTC", "the month \"13\""},
		{"0 0 * 0 *", "UTC", "the month \"0\""},
		{"0 0 * * 8", "UTC", "the day of the week \"8\""},
		{"0 5-1 * * *", "UTC", "from a larger to a smaller number"},
		{"0 */0 * * *", "UTC", "the hour \"*/0\" is not valid"},
		{"0 4/2 * * *", "UTC", "the hour \"4/2\" is not valid"},
		{"0 1,,2 * * *", "UTC", "the hour \"1,,2\" is not valid"},
		{"0 ? * * *", "UTC", "the hour \"?\" is not valid"},
		{"0 100 * * *", "UTC", "the hour \"100\" is not valid"},
		{"0 -1 * * *", "UTC", "the hour \"-1\" is not valid"},
		{"0 4 * *", "UTC", "5 fields"},
		{"0 4 * * * *", "UTC", "5 fields"},
		{"", "UTC", "5 fields"},
		{"0 0 30 2 *", "UTC", "no time in the calendar"},
		{"2027-01-04", "UTC", "is not a date and time of the form"},
		{"2027-01-04T24:00", "UTC", "is not a valid date and time"},
		{"0 4 * * 1", "Local", "\"Local\" is not permitted"},
		{"0 4 * * 1", "", "the time zone is empty"},
		{"0 4 * * 1", "Mars/Olympus_Mons", "not a known time zone"},
		{"0 4 * * 1", "../etc/passwd", "not a name of a time zone"},
		{"0 4 * * 1", "Europe/Berlin|x", "not a name of a time zone"},
		{"none", "Mars/Olympus_Mons", "not a known time zone"},
	}
	for _, c := range cases {
		_, err := Parse(c.value, c.zone)
		if err == nil || !strings.Contains(err.Error(), c.message) {
			t.Errorf("Parse(%q, %q): error = %v, want %q", c.value, c.zone, err, c.message)
		}
	}
}

// The names Local and an empty name are errors. UTC is valid.
func TestTimeZoneNames(t *testing.T) {
	for _, zone := range []string{"Local", ""} {
		if _, err := Parse("@weekly", zone); err == nil {
			t.Errorf("Parse(@weekly, %q): no error", zone)
		}
	}
	for _, zone := range []string{"UTC", "Europe/Berlin", "America/Argentina/Buenos_Aires", "Etc/GMT+5"} {
		if _, err := Parse("@weekly", zone); err != nil {
			t.Errorf("Parse(@weekly, %q): %v", zone, err)
		}
	}
}

// The exact forms of one date and time.
func TestOneDateAndTimeForms(t *testing.T) {
	valid := map[string]string{
		"2027-01-04T04:00":          "2027-01-04T03:00:00Z",
		"2027-01-04T04:00:30":       "2027-01-04T03:00:30Z",
		"2027-01-04T04:00Z":         "2027-01-04T04:00:00Z",
		"2027-01-04T04:00:00Z":      "2027-01-04T04:00:00Z",
		"2027-01-04T04:00+01:00":    "2027-01-04T03:00:00Z",
		"2027-01-04T04:00:00-05:30": "2027-01-04T09:30:00Z",
		"2027-01-04T04:00+23:59":    "2027-01-03T04:01:00Z",
	}
	for value, want := range valid {
		s, err := Parse(value, "Europe/Berlin")
		if err != nil {
			t.Errorf("Parse(%q): %v", value, err)
			continue
		}
		if got := s.String(); got != want {
			t.Errorf("%q: String = %s, want %s", value, got, want)
		}
	}
	for _, value := range []string{
		"2027-01-04",                 // a date with no time
		"2027-01-04 04:00",           // a space in place of T
		"2027-01-04T04:00:00.5",      // a fraction of a second
		"2027-01-04T04:00:00.000Z",   // a fraction of a second
		"2027-01-04T24:00",           // the hour 24
		"2027-01-04T04:00+01",        // an offset with no minutes
		"2027-01-04T04:00+0100",      // an offset with no ":"
		"2027-01-04t04:00",           // a lower-case t
		"2027-01-04T04:00z",          // a lower-case z
		"2027-02-30T04:00",           // a day that does not exist
		"2027-1-4T04:00",             // one digit
		"2027-01-04T04",              // no minutes
		"2027-01-04T04:00:60",        // the second 60
		"2027-01-04T04:00 ",          // a space at the end
		"+2027-01-04T04:00",          // a sign
		"2027-01-04T04:00:00+01:00x", // more text
		"2027-01-04T04:00+01:60",     // the offset minute 60
		"2027-01-04T04:00+24:00",     // the offset hour 24
		"2027-01-04T04:00-24:59",     // the offset hour 24
	} {
		if _, err := Parse(value, "UTC"); err == nil {
			t.Errorf("Parse(%q): no error", value)
		}
	}
}

// String gives the canonical text. Values with the same meaning give the
// same text.
func TestString(t *testing.T) {
	cases := []struct{ value, zone, want string }{
		{"0 4 * * 1-5", "Europe/Berlin", "0 4 * * 1,2,3,4,5 Europe/Berlin"},
		{"2027-01-04T04:00", "Europe/Berlin", "2027-01-04T03:00:00Z"},
		{"none", "Europe/Berlin", "none"},
		{"@weekly", "UTC", "0 0 * * 0 UTC"},
		{"@monthly", "UTC", "0 0 1 * * UTC"},
		{"00 04 */10 1-12/6 0,7", "UTC", "0 4 1,11,21,31 1,7 0 UTC"},
		{"0 0-23 * * *", "UTC", "0 0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23 * * * UTC"},
		{"0  4\t* * 5,1", "UTC", "0 4 * * 1,5 UTC"},
	}
	for _, c := range cases {
		if got := mustParse(t, c.value, c.zone).String(); got != c.want {
			t.Errorf("String(%q in %s) = %q, want %q", c.value, c.zone, got, c.want)
		}
	}
	same := [][]string{
		{"@weekly", "0 0 * * 0", "0 0 * * 7", "0 0 * * 0,7"},
		{"0 4 * * 1-5", "0 4 * * 1,2,3,4,5", "0 4 * * 5,4,3,2,1"},
		{"@monthly", "0 0 1 * *"},
	}
	for _, group := range same {
		want := mustParse(t, group[0], "UTC").String()
		for _, value := range group[1:] {
			if got := mustParse(t, value, "UTC").String(); got != want {
				t.Errorf("String(%q) = %q, want %q as for %q", value, got, want, group[0])
			}
		}
	}
}

// The value none has no time.
func TestNone(t *testing.T) {
	s := mustParse(t, "none", "UTC")
	if s == nil || !s.None() {
		t.Fatal("None() = false for none")
	}
	now := at(t, "2027-01-04T12:00:00Z")
	if !s.Prev(now).IsZero() || !s.Next(now).IsZero() {
		t.Error("none has a time")
	}
	if mustParse(t, "@weekly", "UTC").None() {
		t.Error("None() = true for @weekly")
	}
	// A nil schedule and a zero schedule also have no time.
	for _, s := range []*Schedule{nil, {}} {
		if !s.None() || !s.Prev(now).IsZero() || !s.Next(now).IsZero() || s.String() != "none" {
			t.Errorf("%#v has a time", s)
		}
	}
}

// Parse does not panic with hostile input in the policy file, and Prev(t)
// is never after t.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{"0 4 * * 1", "@weekly", "@monthly", "none", "2027-01-04T04:00", "0 0 29 2 *", "0 0 */2 * 1", "0 0-23/7 1,15 1-12/2 0-7"} {
		f.Add(seed, "UTC")
		f.Add(seed, "Europe/Berlin")
	}
	f.Add("30 2 * * 0", "America/Havana")
	times := []time.Time{
		time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC),
		time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC),
		time.Date(2104, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	f.Fuzz(func(t *testing.T, value, zone string) {
		s, err := Parse(value, zone)
		if err != nil {
			return
		}
		if strings.Contains(s.String(), "|") {
			t.Errorf("String() = %q has the character |", s.String())
		}
		for _, tt := range times {
			if p := s.Prev(tt); !p.IsZero() && p.After(tt) {
				t.Errorf("Prev(%v) = %v, which is after t", tt, p)
			}
			if n := s.Next(tt); !n.IsZero() && !n.After(tt) {
				t.Errorf("Next(%v) = %v, which is not after t", tt, n)
			}
		}
	})
}
