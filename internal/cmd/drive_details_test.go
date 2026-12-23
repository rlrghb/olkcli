package cmd

import (
	"encoding/json"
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
