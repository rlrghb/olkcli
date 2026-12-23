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
