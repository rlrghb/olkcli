package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestMailListingIDsKeepFullValueWhenRequested(t *testing.T) {
	id := strings.Repeat("A", 130) + "unique"
	cases := []struct {
		name string
		path []string
		args []string
	}{
		{"list", []string{"mail", "list"}, nil},
		{"search", []string{"mail", "search"}, []string{"hello"}},
		{"thread", []string{"mail", "thread"}, []string{"conversation"}},
		{"delta", []string{"mail", "delta"}, nil},
		{"drafts", []string{"mail", "drafts", "list"}, nil},
		{"rules", []string{"mail", "rules", "list"}, nil},
		{"categories", []string{"mail", "categories", "list"}, nil},
	}
	for _, tc := range cases {
		for _, format := range []struct {
			name string
			args []string
			full bool
		}{
			{"plain", []string{"--plain"}, true},
			{"plain select", []string{"--plain", "--select", "id"}, true},
			{"table select", []string{"--select", "Id"}, true},
			{"default table", nil, false},
		} {
			t.Run(tc.name+"/"+format.name, func(t *testing.T) {
				output, calls, err := runMailCommand(t, tc.path, append(append([]string{}, tc.args...), format.args...), func(req *http.Request) *http.Response {
					return graphJSONResponse(req, fmt.Sprintf(`{"value":[{"id":%q,"conversationId":"conversation","subject":"Hello","displayName":"Name"}]}`, id))
				})
				if err != nil || calls != 1 {
					t.Fatalf("command error = %v, requests = %d", err, calls)
				}
				want := id
				if !format.full {
					width := 15
					if tc.name == "categories" {
						width = 20
					}
					want = id[:width-3] + "..."
				}
				fields := strings.Fields(output)
				if format.name == "table select" || format.name == "default table" {
					_, row, _ := strings.Cut(output, "\n")
					fields = strings.Fields(row)
				}
				if len(fields) == 0 || fields[0] != want {
					t.Errorf("expected first ID %q, got %q", want, output)
				}
			})
		}
	}
}

func TestMailBatchPlainKeepsFullID(t *testing.T) {
	id := strings.Repeat("B", 130) + "unique"
	output, calls, err := runMailCommand(t, []string{"mail", "batch"}, []string{"--plain", "--id", id}, func(req *http.Request) *http.Response {
		var batch struct {
			Requests []struct {
				ID string `json:"id"`
			} `json:"requests"`
		}
		if err := decodeGraphJSON(req.Body, &batch); err != nil || len(batch.Requests) != 1 {
			t.Fatalf("batch request: %v, steps: %d", err, len(batch.Requests))
		}
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":%q}}]}`, batch.Requests[0].ID, id))
	})
	if err != nil || calls != 1 {
		t.Fatalf("batch error = %v, requests = %d", err, calls)
	}
	if !strings.HasPrefix(output, id+"\t") {
		t.Errorf("batch plain output lost ID: %q", output)
	}
}

func TestMailListFullIDsKeepOtherOutputRules(t *testing.T) {
	id := strings.Repeat("C", 130) + "end"
	subject := strings.Repeat("s", 70)
	respond := func(req *http.Request) *http.Response {
		return graphJSONResponse(req, fmt.Sprintf(`{"value":[{"id":%q,"subject":%q}]}`, id, subject))
	}
	plain, _, err := runMailCommand(t, []string{"mail", "list"}, []string{"--plain"}, respond)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(strings.TrimSuffix(plain, "\n"), "\t")
	if len(fields) != 6 || fields[0] != id || fields[2] != strings.Repeat("s", 57)+"..." {
		t.Errorf("plain columns or subject shortening changed: %q", plain)
	}

	jsonOutput, _, err := runMailCommand(t, []string{"mail", "list"}, []string{"--json", "--select", "id,subject"}, respond)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Results []struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(jsonOutput), &envelope); err != nil || len(envelope.Results) != 1 {
		t.Fatalf("JSON result: %v, %q", err, jsonOutput)
	}
	if got := envelope.Results[0]; got.ID != id || got.Subject != subject {
		t.Errorf("JSON fields changed: %+v", got)
	}
}
