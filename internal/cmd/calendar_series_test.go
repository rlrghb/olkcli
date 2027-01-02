package cmd

import (
	"net/http"
	"strings"
	"testing"
)

func TestCalendarSeriesPreview(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		ok   bool
	}{
		{"inclusive", []string{"--recurrence", "weekly", "--event-timezone", "America/New_York", "--recurrence-end", "2030-01-15"}, true},
		{"bad date", []string{"--recurrence", "weekly", "--event-timezone", "UTC", "--recurrence-end", "2030-02-30"}, false},
		{"before first", []string{"--recurrence", "weekly", "--event-timezone", "UTC", "--recurrence-end", "2030-01-14"}, false},
		{"no zone", []string{"--recurrence", "weekly", "--recurrence-end", "2030-02-15"}, false},
		{"not weekly", []string{"--recurrence", "daily", "--event-timezone", "UTC", "--recurrence-end", "2030-02-15"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, calls, err := runCalendarReminderCommand(t, "create", append(tc.args, "--dry-run"), func(req *http.Request) *http.Response { return graphJSONResponse(req, "{}") })
			if calls != 0 || (err == nil) != tc.ok || (tc.ok && !strings.Contains(out, "2030-01-15 (America/New_York)")) {
				t.Fatalf("preview %q, calls %d, err %v", out, calls, err)
			}
		})
	}
}

func weeklyCreateArgs(start, end string) []string {
	return []string{"--subject", "Practice", "--start", start, "--end", end,
		"--recurrence", "weekly", "--event-timezone", "America/New_York", "--recurrence-end", "2030-12-31"}
}

func TestCalendarSeriesRequiresOffsets(t *testing.T) {
	for _, tc := range []struct{ start, end, flag string }{
		{"2030-01-15T09:00", "2030-01-15T10:00", "--start"},
		{"2030-01-15T09:00", "2030-01-15T10:00:00-05:00", "--start"},
		{"2030-01-15T09:00:00-05:00", "2030-01-15T10:00", "--end"},
		{"2030-01-15", "2030-01-16", "--start"},
	} {
		args := weeklyCreateArgs(tc.start, tc.end)
		for _, argv := range [][]string{args, append(args, "--dry-run")} {
			_, calls, err := runMailCommand(t, []string{"calendar", "create"}, argv, func(req *http.Request) *http.Response {
				return graphJSONResponse(req, "{}")
			})
			if calls != 0 || err == nil || !strings.Contains(err.Error(), tc.flag) || !strings.Contains(err.Error(), "offset") {
				t.Fatalf("%v: calls=%d err=%v", argv, calls, err)
			}
		}
	}
}

func TestCalendarSeriesLocalTimes(t *testing.T) {
	for _, tc := range []struct{ start, end, localStart, localEnd, offset, day string }{
		{"2030-01-15T09:00:00-05:00", "2030-01-15T10:00:00-05:00", "2030-01-15T09:00:00", "2030-01-15T10:00:00", "-05:00", "Tuesday"},
		{"2030-01-15T14:00:00Z", "2030-01-15T15:00:00Z", "2030-01-15T09:00:00", "2030-01-15T10:00:00", "-05:00", "Tuesday"},
		{"2030-07-16T09:00:00Z", "2030-07-16T10:00:00Z", "2030-07-16T05:00:00", "2030-07-16T06:00:00", "-04:00", "Tuesday"},
		{"2030-01-15T01:00:00Z", "2030-01-15T02:00:00Z", "2030-01-14T20:00:00", "2030-01-14T21:00:00", "-05:00", "Monday"},
	} {
		t.Run(tc.start, func(t *testing.T) {
			args := weeklyCreateArgs(tc.start, tc.end)
			var body struct {
				Start, End struct{ DateTime, TimeZone string }
				Recurrence struct {
					Pattern struct{ DaysOfWeek []string }
					Range   struct{ StartDate, EndDate, RecurrenceTimeZone string }
				}
			}
			post := func(req *http.Request) *http.Response {
				if req.Method != http.MethodPost {
					t.Fatalf("unexpected method %s", req.Method)
				}
				if err := decodeGraphJSON(req.Body, &body); err != nil {
					t.Fatal(err)
				}
				return graphJSONResponse(req, `{"id":"master"}`)
			}
			path := []string{"calendar", "create"}
			out, calls, err := runMailCommand(t, path, append(args, "--dry-run"), post)
			if err != nil || calls != 0 || !strings.Contains(out, "Weekly on "+tc.day+" through 2030-12-31 (America/New_York)") ||
				!strings.Contains(out, "Start: "+tc.localStart+tc.offset) || !strings.Contains(out, "End: "+tc.localEnd+tc.offset) {
				t.Fatalf("preview=%q calls=%d err=%v", out, calls, err)
			}
			_, calls, err = runMailCommand(t, path, args, post)
			days, dates := body.Recurrence.Pattern.DaysOfWeek, body.Recurrence.Range
			if err != nil || calls != 1 || body.Start.DateTime != tc.localStart || body.End.DateTime != tc.localEnd ||
				body.Start.TimeZone != "America/New_York" || body.End.TimeZone != "America/New_York" ||
				len(days) != 1 || !strings.EqualFold(days[0], tc.day) || dates.StartDate != tc.localStart[:10] ||
				dates.EndDate != "2030-12-31" || dates.RecurrenceTimeZone != "America/New_York" {
				t.Fatalf("request=%+v calls=%d err=%v", body, calls, err)
			}
		})
	}
}

func TestCalendarCreateWithoutSeriesEndAcceptsLocalTimes(t *testing.T) {
	args := []string{"--subject", "Practice", "--start", "2030-01-15T09:00", "--end", "2030-01-15T10:00", "--dry-run"}
	for _, argv := range [][]string{args, append(args, "--recurrence", "weekly")} {
		out, calls, err := runMailCommand(t, []string{"calendar", "create"}, argv, func(req *http.Request) *http.Response {
			return graphJSONResponse(req, "{}")
		})
		if calls != 0 || err != nil || !strings.Contains(out, "Start: 2030-01-15T09:00") {
			t.Fatalf("preview=%q calls=%d err=%v", out, calls, err)
		}
	}
}
