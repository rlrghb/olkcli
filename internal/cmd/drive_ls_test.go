package cmd

import (
	"net/http"
	"testing"
)

func TestDriveLsSendsTopAndNameOrderForRootAndNamedFolders(t *testing.T) {
	for _, tc := range []struct {
		name, folder, top, wantPath, wantTop string
	}{
		{"root", "/", "1", "/v1.0/drives/test-drive/items/root/children", "1"},
		{"named", "/a/b", "1", "/v1.0/drives/test-drive/root:/a/b:/children", "1"},
		{"special", "/A B/#% folder", "1", "/v1.0/drives/test-drive/root:/A%20B/%23%25%20folder:/children", "1"},
		{"clamped", "/a", "1001", "/v1.0/drives/test-drive/root:/a:/children", "1000"},
		{"default", "/a", "", "/v1.0/drives/test-drive/root:/a:/children", "50"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{tc.folder, "--drive-id", "test-drive", "--json"}
			if tc.top != "" {
				args = append(args, "--top", tc.top)
			}
			_, calls, err := runMailCommand(t, []string{"drive", "ls"}, args, func(req *http.Request) *http.Response {
				if got := req.URL.EscapedPath(); got != tc.wantPath {
					t.Errorf("path = %q, want %q", got, tc.wantPath)
				}
				wantQuery := "$orderby=name%20asc&$top=" + tc.wantTop
				if got := req.URL.RawQuery; got != wantQuery {
					t.Errorf("query = %q, want %q", got, wantQuery)
				}
				return graphJSONResponse(req, `{"value":[]}`)
			})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Errorf("requests = %d, want 1", calls)
			}
		})
	}
}
