package graphapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCalendarViewShortFirstPageContinuation(t *testing.T) {
	for _, calendar := range []string{"", "private"} {
		for _, mode := range []string{"complete", "cap", "error", "missing-preference", "wrong-body", "loop", "foreign-calendar", "empty-page"} {
			t.Run(calendar+"/"+mode, func(t *testing.T) {
				calls := 0
				path := "/v1.0/me/calendarView"
				if calendar != "" {
					path = "/v1.0/me/calendars('private')/calendarView"
				}
				next := "https://graph.microsoft.com" + path + "?$skip=1&$top=25"
				client := testGraphClient(t, func(req *http.Request) *http.Response {
					calls++
					if req.Method != "GET" {
						t.Fatalf("unexpected mutation: %s", req.Method)
					}
					prefer := strings.Join(req.Header.Values("Prefer"), ",")
					if !strings.Contains(prefer, `outlook.body-content-type="text"`) {
						t.Fatalf("missing body request on page %d", calls)
					}
					if strings.Contains(prefer, "IdType") {
						t.Fatalf("calendar identity changed on page %d", calls)
					}
					if calls == 1 && req.URL.Query().Get("$top") != "100" && mode != "cap" {
						t.Fatal("page size not separate from total cap")
					}
					body := `{"value":[{"id":"first","body":{"contentType":"text","content":"a"}}],"@odata.nextLink":` + fmt.Sprintf("%q", next) + `}`
					if mode == "foreign-calendar" {
						body = strings.ReplaceAll(body, "graph.microsoft.com", "example.com")
					}
					if calls > 1 {
						if req.URL.Query().Get("$skip") != "1" {
							t.Fatal("continuation URL was rebuilt")
						}
						body = `{"value":[{"id":"second","body":{"contentType":"text","content":"b"}},{"id":"third","body":{"contentType":"text","content":"c"}}]}`
						switch mode {
						case "error":
							r := graphJSONResponse(req, `{"error":{"code":"ErrorAccessDenied","message":"later failure"}}`)
							r.StatusCode = 403
							return r
						case "wrong-body":
							body = strings.ReplaceAll(body, `"contentType":"text"`, `"contentType":"html"`)
						case "loop":
							body = `{"value":[],"@odata.nextLink":` + fmt.Sprintf("%q", next) + `}`
						}
					} else if mode == "empty-page" {
						body = `{"value":[],"@odata.nextLink":` + fmt.Sprintf("%q", next) + `}`
					}
					r := graphJSONResponse(req, body)
					if mode != "missing-preference" || calls == 1 {
						r.Header.Set("Preference-Applied", `outlook.body-content-type="text"`)
					}
					return r
				})
				client.SetImmutableIDs(true)
				client.SetGuards(true, true)
				top := int32(1000)
				if mode == "cap" {
					top = 2
				}
				rows, err := client.ListEvents(context.Background(), "", time.Now(), time.Now().Add(time.Hour), calendar, top, BodyText)
				success := mode == "complete" || mode == "cap" || mode == "empty-page"
				if !success {
					if err == nil || rows != nil {
						t.Fatalf("partial success: rows=%v err=%v", rows, err)
					}
					return
				}
				want := 3
				if mode == "cap" || mode == "empty-page" {
					want = 2
				}
				if err != nil || len(rows) != want || calls != 2 {
					t.Fatalf("rows=%v calls=%d err=%v", rows, calls, err)
				}
			})
		}
	}
}

func TestCalendarContinuationScope(t *testing.T) {
	for _, calendar := range []string{"", "private"} {
		collection := "calendarView"
		if calendar != "" {
			collection = "calendars/private/calendarView"
		}
		good := "https://graph.microsoft.com/v1.0/users/person/" + collection + "?$skiptoken=opaque"
		if err := validateGraphContinuation(good, calendarViewScope("person", calendar)); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{strings.Replace(good, "https:", "http:", 1), strings.Replace(good, "/person/", "/other/", 1), good + "#fragment", strings.Replace(good, "graph.microsoft.com", "graph.microsoft.com:444", 1), strings.Replace(good, "graph.microsoft.com", "user@graph.microsoft.com", 1), strings.Replace(good, "calendarView", "events", 1)} {
			if validateGraphContinuation(bad, calendarViewScope("person", calendar)) == nil {
				t.Fatal("accepted outside scope")
			}
		}
	}
}

func TestCalendarViewDelegatedContinuation(t *testing.T) {
	const path = "/v1.0/users/shared/calendars/team/calendarView"
	calls := 0
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		calls++
		if req.URL.Path != path {
			t.Fatalf("wrong mailbox or calendar: %s", req.URL.Path)
		}
		if calls == 1 {
			return graphJSONResponse(req, `{"value":[{"id":"a"}],"@odata.nextLink":"https://graph.microsoft.com`+path+`?$skiptoken=opaque"}`)
		}
		if req.URL.Query().Get("$skiptoken") != "opaque" {
			t.Fatal("lost continuation token")
		}
		return graphJSONResponse(req, `{"value":[{"id":"b"}],"@odata.nextLink":"https://graph.microsoft.com`+path+`?$skiptoken=unused"}`)
	})
	start := time.Now()
	rows, err := client.ListCalendarView(t.Context(), "shared", start, start.Add(time.Hour), "team", 2, BodyDefault)
	if err != nil || calls != 2 || len(rows) != 2 || rows[0].ID != "a" || rows[1].ID != "b" {
		t.Fatalf("got %v after %d calls: %v", rows, calls, err)
	}
}
