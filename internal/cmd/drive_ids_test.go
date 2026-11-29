package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	syntheticLongItemID  = "01SYNTHETICITEM0123456789ABCDEFGHIJKLMNOP"
	syntheticLongDriveID = "b!syntheticDrive0123456789_ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

func TestDriveItemListingsKeepFullIDs(t *testing.T) {
	longName := strings.Repeat("n", 60)
	wantName := strings.Repeat("n", 47) + "..."
	body := `{"value":[{"id":"` + syntheticLongItemID + `","name":"` + longName +
		`","size":2048,"file":{"mimeType":"text/plain"}}]}`

	for _, command := range []string{"ls", "shared"} {
		path := []string{"drive", command}
		args := []string{"--drive-id", "synthetic-drive"}

		t.Run(command+"/default", func(t *testing.T) {
			output := runDriveListing(t, path, args, body)
			row := lastLineFields(t, output)
			if got := row[0]; got != wantName {
				t.Errorf("table name = %q, want %q", got, wantName)
			}
			if got := row[len(row)-1]; got != syntheticLongItemID {
				t.Errorf("table ID = %q, want %q", got, syntheticLongItemID)
			}
		})

		t.Run(command+"/plain", func(t *testing.T) {
			output := runDriveListing(t, path, append([]string{"--plain"}, args...), body)
			// MODIFIED is empty because the synthetic item has no timestamp.
			want := wantName + "\tfile\t2.0 KB\t\t" + syntheticLongItemID + "\n"
			if output != want {
				t.Errorf("plain output = %q, want %q", output, want)
			}
		})

		t.Run(command+"/json", func(t *testing.T) {
			output := runDriveListing(t, path, append([]string{"--json"}, args...), body)
			result := firstJSONMessage(t, output)
			if got := result["id"]; got != syntheticLongItemID {
				t.Errorf("JSON id = %v, want %q", got, syntheticLongItemID)
			}
			if got := result["name"]; got != longName {
				t.Errorf("JSON name = %v, want %q", got, longName)
			}
		})
	}
}

func TestDriveListKeepsFullDriveIDs(t *testing.T) {
	body := `{"value":[{"id":"` + syntheticLongDriveID +
		`","name":"Meadow","driveType":"business","quota":{"used":1024,"total":2048}}]}`
	path := []string{"drive", "list"}

	t.Run("default", func(t *testing.T) {
		output := runDriveListing(t, path, nil, body)
		if got := lastLineFields(t, output)[0]; got != syntheticLongDriveID {
			t.Errorf("table ID = %q, want %q", got, syntheticLongDriveID)
		}
	})

	t.Run("plain", func(t *testing.T) {
		output := runDriveListing(t, path, []string{"--plain"}, body)
		want := syntheticLongDriveID + "\tMeadow\tbusiness\t1.0 KB\t2.0 KB\n"
		if output != want {
			t.Errorf("plain output = %q, want %q", output, want)
		}
	})

	t.Run("json", func(t *testing.T) {
		output := runDriveListing(t, path, []string{"--json"}, body)
		var envelope struct {
			Results []map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(output), &envelope); err != nil {
			t.Fatalf("decode JSON output: %v\n%s", err, output)
		}
		if len(envelope.Results) != 1 || envelope.Results[0]["id"] != syntheticLongDriveID {
			t.Errorf("JSON results = %v, want id %q", envelope.Results, syntheticLongDriveID)
		}
	})
}

func runDriveListing(t *testing.T, path, args []string, body string) string {
	t.Helper()
	output, calls, err := runMailCommand(t, path, args, func(req *http.Request) *http.Response {
		return graphJSONResponse(req, body)
	})
	if err != nil {
		t.Fatalf("run %s: %v", strings.Join(path, " "), err)
	}
	if calls != 1 {
		t.Fatalf("Graph handler calls = %d, want 1", calls)
	}
	return output
}

func lastLineFields(t *testing.T, output string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 2 {
		t.Fatalf("table output = %q, want a header and one row", output)
	}
	return strings.Fields(lines[1])
}
