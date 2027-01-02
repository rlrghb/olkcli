package graphapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFiniteWeeklyLocalTimePayload(t *testing.T) {
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		if req.Method != "POST" || !strings.Contains(req.URL.Path, "/calendars/private/events") {
			t.Fatalf("wrong request: %s %s", req.Method, req.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		start := body["start"].(map[string]any)
		if start["dateTime"] != "2026-11-23T20:00:00" || start["timeZone"] != "America/New_York" {
			t.Fatalf("start: %#v", start)
		}
		rec := body["recurrence"].(map[string]any)
		pattern := rec["pattern"].(map[string]any)
		if days := pattern["daysOfWeek"].([]any); len(days) != 1 || days[0] != "monday" {
			t.Fatalf("local weekday: %v", days)
		}
		rr := rec["range"].(map[string]any)
		if rr["endDate"] != "2027-06-21" || rr["type"] != "endDate" || rr["recurrenceTimeZone"] != "America/New_York" || rr["startDate"] != "2026-11-23" {
			t.Fatalf("range: %#v", rr)
		}
		if body["attendees"] != nil {
			t.Fatalf("unexpected attendees: %#v", body)
		}
		return graphJSONResponse(req, `{"id":"master"}`)
	})
	a, _ := time.Parse(time.RFC3339, "2026-11-24T01:00:00Z")
	_, err := client.CreateEvent(context.Background(), "", &CreateEventOptions{CalendarID: "private", Subject: "Class", Start: a, End: a.Add(2 * time.Hour), Recurrence: "weekly", RecurrenceEnd: "2027-06-21", TimeZone: "America/New_York"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEndSeriesConditionalRangeOnly(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		writes := 0
		client := testGraphClient(t, func(req *http.Request) *http.Response {
			if req.Method == "GET" {
				return graphJSONResponse(req, `{"id":"master","@odata.etag":"W/\"v1\"","changeKey":"v1","type":"seriesMaster","attendees":[],"recurrence":{"pattern":{"type":"weekly","interval":1,"daysOfWeek":["monday"]},"range":{"type":"noEnd","startDate":"2026-06-01","recurrenceTimeZone":"UTC"}}}`)
			}
			writes++
			if req.Method != "PATCH" || req.Header.Get("If-Match") != "W/\"v1\"" {
				t.Fatalf("request guard: %s %#v", req.Method, req.Header)
			}
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			delete(body, "@odata.type")
			if len(body) != 1 {
				t.Fatalf("must patch only recurrence: %#v", body)
			}
			rr := body["recurrence"].(map[string]any)["range"].(map[string]any)
			if rr["type"] != "endDate" || rr["endDate"] != "2026-10-19" || rr["startDate"] != "2026-06-01" {
				t.Fatal(rr)
			}
			return graphJSONResponse(req, `{"id":"master"}`)
		})
		version := "v1"
		if conflict {
			version = "old"
		}
		_, err := client.UpdateEvent(context.Background(), "", &UpdateEventOptions{EventID: "master", RecurrenceEnd: "2026-10-19", ExpectedChangeKey: version})
		if conflict {
			if err == nil || writes != 0 {
				t.Fatal("conflict wrote")
			}
		} else if err != nil || writes != 1 {
			t.Fatalf("%v writes %d", err, writes)
		}
	}
}

func TestEndSeriesReadOnlyPreflightNeverPatches(t *testing.T) {
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		if req.Method != "GET" {
			t.Fatalf("read-only preflight attempted %s", req.Method)
		}
		return graphJSONResponse(req, `{"id":"master","@odata.etag":"W/\"v1\"","changeKey":"v1","type":"seriesMaster","attendees":[],"recurrence":{"pattern":{"type":"weekly","interval":1,"daysOfWeek":["monday"]},"range":{"type":"noEnd","startDate":"2026-06-01","endDate":"0001-01-01"}}}`)
	})
	client.SetGuards(true, true)
	_, err := client.UpdateEvent(context.Background(), "", &UpdateEventOptions{EventID: "master", RecurrenceEnd: "2026-10-19", ExpectedChangeKey: "v1", ValidateOnly: true})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShortenSeriesRespectsGuards(t *testing.T) {
	for _, tc := range []struct {
		write, send bool
		want        error
	}{{true, false, ErrNoWrite}, {false, true, ErrNoSend}} {
		c := testGraphClient(t, func(*http.Request) *http.Response { t.Fatal("unexpected request"); return nil })
		c.SetGuards(tc.write, tc.send)
		_, err := c.UpdateEvent(t.Context(), "", &UpdateEventOptions{EventID: "master", ExpectedChangeKey: "v1", RecurrenceEnd: "2030-05-01"})
		if !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}

func TestShortenSeriesRequiresSafeMaster(t *testing.T) {
	const master = `{"id":"master","@odata.etag":"W/\"v1\"","changeKey":"v1","type":"seriesMaster","attendees":[],"recurrence":{"pattern":{"type":"weekly","interval":1,"daysOfWeek":["monday"]},"range":{"type":"endDate","startDate":"2026-06-01","endDate":"2026-11-01"}}}`
	for name, body := range map[string]string{
		"extension":         strings.Replace(master, "2026-11-01", "2026-09-01", 1),
		"numbered":          strings.Replace(master, "endDate", "numbered", 1),
		"missing etag":      strings.Replace(master, "@odata.etag", "other", 1),
		"occurrence":        strings.Replace(master, "seriesMaster", "occurrence", 1),
		"attendees":         strings.Replace(master, "[]", "[{}]", 1),
		"unknown attendees": strings.Replace(master, `"attendees":[],`, "", 1),
		"before start":      strings.Replace(master, "2026-06-01", "2026-10-30", 1),
	} {
		t.Run(name, func(t *testing.T) {
			c := testGraphClient(t, func(req *http.Request) *http.Response {
				if req.Method != "GET" || !strings.Contains(req.URL.Path, "/users/shared/events/master") {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
				}
				return graphJSONResponse(req, body)
			})
			_, err := c.UpdateEvent(t.Context(), "shared", &UpdateEventOptions{EventID: "master", ExpectedChangeKey: "v1", RecurrenceEnd: "2026-10-19"})
			if err == nil {
				t.Fatal("accepted unsafe change")
			}
		})
	}
}
