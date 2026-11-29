package cmd

import (
	"net/http"
	"strings"
	"testing"
)

func TestDraftDeleteCommandChecksDraft(t *testing.T) {
	for _, mailbox := range []string{"", "shared@example.com"} {
		for _, tc := range []struct {
			name, body, wantError string
			status                int
			wantDeletes           int
		}{
			{"draft", `{"isDraft":true}`, "", http.StatusOK, 1},
			{"received or sent", `{"isDraft":false}`, "is not a draft", http.StatusOK, 0},
			{"missing draft state", `{}`, "is not a draft", http.StatusOK, 0},
			{"lookup failure", `{"error":{"code":"ErrorItemNotFound","message":"Fictitious message not found"}}`, "checking draft", http.StatusNotFound, 0},
		} {
			t.Run(mailbox+"/"+tc.name, func(t *testing.T) {
				args := []string{"test-message", "--force"}
				path := "/v1.0/me/messages/test-message"
				if mailbox != "" {
					args = append(args, "--mailbox", mailbox)
					path = "/v1.0/users/" + mailbox + "/messages/test-message"
				}
				gets, deletes := 0, 0
				_, calls, err := runDraftEditCommand(t, []string{"mail", "drafts", "delete"}, args, func(req *http.Request) *http.Response {
					if req.URL.Path != path {
						t.Fatalf("path=%s, want %s", req.URL.Path, path)
					}
					switch req.Method {
					case http.MethodGet:
						gets++
						if req.URL.Query().Get("$select") != "isDraft" {
							t.Fatalf("query=%s", req.URL.RawQuery)
						}
						resp := graphJSONResponse(req, tc.body)
						resp.StatusCode = tc.status
						return resp
					case http.MethodDelete:
						deletes++
						if gets != 1 {
							t.Error("DELETE must follow one draft lookup")
						}
						resp := graphJSONResponse(req, "")
						resp.StatusCode = http.StatusNoContent
						return resp
					default:
						t.Fatalf("unexpected method: %s", req.Method)
						return nil
					}
				})
				if (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) {
					t.Errorf("error=%v, want %q", err, tc.wantError)
				}
				if gets != 1 || deletes != tc.wantDeletes || calls != 1+tc.wantDeletes {
					t.Errorf("GET=%d DELETE=%d calls=%d, want 1/%d/%d", gets, deletes, calls, tc.wantDeletes, 1+tc.wantDeletes)
				}
			})
		}
	}
}

func TestDraftDeleteCommandControls(t *testing.T) {
	for _, tc := range []struct {
		name, wantError string
		flags           []string
	}{
		{"confirmation required", "use --force", nil},
		{"dry run requires confirmation", "use --force", []string{"--dry-run"}},
		{"dry run", "", []string{"--force", "--dry-run"}},
		{"no write", "--no-write", []string{"--force", "--no-write"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"test-message", "--mailbox", "shared@example.com"}, tc.flags...)
			output, calls, err := runDraftEditCommand(t, []string{"mail", "drafts", "delete"}, args, func(req *http.Request) *http.Response {
				t.Fatalf("unexpected Graph request: %s %s", req.Method, req.URL)
				return nil
			})
			if calls != 0 || (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) {
				t.Fatalf("error=%v calls=%d, want %q and zero calls", err, calls, tc.wantError)
			}
			if tc.wantError == "" && !strings.Contains(output, "Would delete draft test-message") {
				t.Fatalf("output=%q", output)
			}
		})
	}
}
