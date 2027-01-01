package cmd

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestDriveDetailsOutput(t *testing.T) {
	const downloadSecret = "synthetic-download-secret"
	for _, tc := range []struct {
		name, command, id, body, row, selected, label string
	}{
		{
			name: "file", command: "get", id: syntheticLongItemID,
			body: `{"id":"` + syntheticLongItemID + `","name":"Sun\tny\nfile","size":2048,"file":{"mimeType":"text/plain"},` +
				`"createdDateTime":"2026-03-10T12:00:00Z","createdBy":{"user":{"displayName":"Robin\tExample"}},` +
				`"parentReference":{"path":"/drive/root:/Reports"},"webUrl":"https://example.com/item",` +
				`"@microsoft.graph.downloadUrl":"https://example.com/dl?token=` + downloadSecret + `"}`,
			row:      syntheticLongItemID + "\tSun ny file\tfile\t2.0 KB\ttext/plain\t\t2026-03-10 12:00\t\tRobin Example\t\t/drive/root:/Reports\thttps://example.com/item",
			selected: "file\t" + syntheticLongItemID, label: "Name:     Sun ny file",
		},
		{
			name: "folder", command: "get", id: "folder-id",
			body:     `{"id":"folder-id","name":"Meadow","size":4096,"folder":{"childCount":3}}`,
			row:      "folder-id\tMeadow\tfolder\t\t\t3\t\t\t\t\t\t",
			selected: "folder\tfolder-id", label: "Children: 3",
		},
		{
			name: "drive", command: "info", id: syntheticLongDriveID,
			body: `{"id":"` + syntheticLongDriveID + `","name":"Meadow","driveType":"business",` +
				`"quota":{"used":1024,"total":3072,"remaining":2048,"state":"normal"}}`,
			row:      syntheticLongDriveID + "\tMeadow\tbusiness\t\t\t1.0 KB\t3.0 KB\t2.0 KB\tnormal\t",
			selected: "business\t" + syntheticLongDriveID, label: "Name:      Meadow",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(flags ...string) string {
				t.Helper()
				args := []string{"--tz", "UTC"}
				if tc.command == "get" {
					args = append(args, tc.id, "--drive-id", "synthetic-drive")
				}
				got := runDriveListing(t, []string{"drive", tc.command}, append(args, flags...), tc.body)
				if strings.Contains(got, downloadSecret) {
					t.Fatal("unexpected download URL")
				}
				return got
			}
			if got := run("--plain"); got != tc.row+"\n" {
				t.Errorf("TSV = %q, want %q", got, tc.row+"\n")
			}
			if got := run("--plain", "--select", "type,Id"); got != tc.selected+"\n" {
				t.Errorf("selected TSV = %q, want %q", got, tc.selected+"\n")
			}
			if got := run("--select", "id"); got != "ID\n"+tc.id+"\n" {
				t.Errorf("selected table = %q", got)
			}
			if got := run(); !strings.Contains(got, tc.label+"\n") {
				t.Errorf("missing labeled detail %q in %q", tc.label, got)
			}
			var envelope struct {
				Results struct{ ID string } `json:"results"`
				Count   int                 `json:"count"`
			}
			if err := json.Unmarshal([]byte(run("--json")), &envelope); err != nil || envelope.Results.ID != tc.id || envelope.Count != 1 {
				t.Errorf("JSON = %+v, error = %v", envelope, err)
			}
		})
	}
}

func TestDriveDetailFieldPresence(t *testing.T) {
	const responseStart = `{"id":"fixture-id","name":"Meadow",`
	for _, tc := range []struct {
		name, command, response, plain, selected, labels, jsonFields string
	}{
		{
			name: "zero children", command: "get", response: `"folder":{"childCount":0}`,
			plain: "fixture-id\tMeadow\tfolder\t\t\t0\t\t\t\t\t\t", selected: "0",
		},
		{
			name: "missing children", command: "get", response: `"folder":{}`,
			plain: "fixture-id\tMeadow\tfolder\t\t\t\t\t\t\t\t\t",
		},
		{
			name: "missing quota", command: "info", response: `"driveType":"business"`,
			plain: "fixture-id\tMeadow\tbusiness\t\t\t\t\t\t\t", selected: "\t\t\t",
			labels:     "Used:      0 B\nTotal:     0 B\nRemaining: 0 B\nState:     \n",
			jsonFields: `"quotaTotal":0,"quotaUsed":0,"quotaRemaining":0,"quotaState":""`,
		},
		{
			name: "zero quota", command: "info",
			response: `"driveType":"business","quota":{"used":0,"total":0,"remaining":0,"state":"normal"}`,
			plain:    "fixture-id\tMeadow\tbusiness\t\t\t0 B\t0 B\t0 B\tnormal\t", selected: "0 B\t0 B\t0 B\tnormal",
			labels:     "Used:      0 B\nTotal:     0 B\nRemaining: 0 B\nState:     normal\n",
			jsonFields: `"quotaTotal":0,"quotaUsed":0,"quotaRemaining":0,"quotaState":"normal"`,
		},
		{
			name: "partial quota", command: "info",
			response: `"driveType":"business","quota":{"used":0,"total":2048}`,
			plain:    "fixture-id\tMeadow\tbusiness\t\t\t0 B\t2.0 KB\t\t\t", selected: "\t2.0 KB\t0 B\t",
			labels:     "Used:      0 B\nTotal:     2.0 KB\nRemaining: 0 B\nState:     \n",
			jsonFields: `"quotaTotal":2048,"quotaUsed":0,"quotaRemaining":0,"quotaState":""`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			columns := "remaining,total,used,state"
			labels := "ID:        fixture-id\nName:      Meadow\nType:      business\n" + tc.labels
			result := `"driveType":"business","webUrl":"",` + tc.jsonFields
			if tc.command == "get" {
				args = []string{"fixture-id", "--drive-id", "synthetic-drive"}
				columns = "children"
				labels = "ID:       fixture-id\nName:     Meadow\nType:     folder\nCreated:  \nModified: \n"
				result = `"itemType":"folder","size":0,"createdDateTime":"","lastModifiedDateTime":"","webUrl":""`
			}
			run := func(flags ...string) string {
				t.Helper()
				return runDriveListing(t, []string{"drive", tc.command}, append(args, flags...), responseStart+tc.response+"}")
			}
			if got := run("--plain"); got != tc.plain+"\n" {
				t.Errorf("TSV = %q, want %q", got, tc.plain+"\n")
			}
			if got := run("--plain", "--select", columns); got != tc.selected+"\n" {
				t.Errorf("selected TSV = %q, want %q", got, tc.selected+"\n")
			}
			if tc.command == "get" {
				if got := run("--select", columns); got != "CHILDREN\n"+tc.selected+"\n" {
					t.Errorf("selected table = %q, want %q", got, "CHILDREN\n"+tc.selected+"\n")
				}
			}
			if got := run(); got != labels {
				t.Errorf("labeled output = %q, want %q", got, labels)
			}
			var want, got map[string]any
			if err := json.Unmarshal([]byte(responseStart+result+"}"), &want); err != nil {
				t.Fatalf("decode expected JSON: %v", err)
			}
			if err := json.Unmarshal([]byte(run("--json", "--results-only", "--select", columns)), &got); err != nil {
				t.Fatalf("decode JSON output: %v", err)
			}
			if !maps.Equal(got, want) {
				t.Errorf("JSON = %v, want %v", got, want)
			}
		})
	}
}

func TestDriveDetailFileSizePresence(t *testing.T) {
	for _, tc := range []struct {
		name, sizeField, wantSize string
	}{
		{name: "missing size"},
		{name: "zero size", sizeField: `,"size":0`, wantSize: "0 B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"id":"fixture-id","name":"Meadow","file":{}` + tc.sizeField + `}`
			run := func(flags ...string) string {
				t.Helper()
				args := append([]string{"fixture-id", "--drive-id", "synthetic-drive"}, flags...)
				return runDriveListing(t, []string{"drive", "get"}, args, body)
			}
			if got, want := run("--plain"), "fixture-id\tMeadow\tfile\t"+tc.wantSize+"\t\t\t\t\t\t\t\t\n"; got != want {
				t.Errorf("TSV = %q, want %q", got, want)
			}
			if got, want := run("--plain", "--select", "size"), tc.wantSize+"\n"; got != want {
				t.Errorf("selected TSV = %q, want %q", got, want)
			}
			if got, want := run("--select", "size"), "SIZE\n"+tc.wantSize+"\n"; got != want {
				t.Errorf("selected table = %q, want %q", got, want)
			}
			if got := run(); !strings.Contains(got, "Size:     0 B\n") {
				t.Errorf("missing labeled size in %q", got)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(run("--json", "--results-only")), &got); err != nil {
				t.Fatalf("decode JSON output: %v", err)
			}
			want := map[string]any{
				"id": "fixture-id", "name": "Meadow", "itemType": "file", "size": float64(0),
				"createdDateTime": "", "lastModifiedDateTime": "", "webUrl": "",
			}
			if !maps.Equal(got, want) {
				t.Errorf("JSON = %v, want %v", got, want)
			}
		})
	}
}
