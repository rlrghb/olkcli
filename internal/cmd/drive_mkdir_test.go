package cmd

import (
	"net/http"
	"strings"
	"testing"
)

func TestDriveMkdirTrailingSlashCreatesChildOfParent(t *testing.T) {
	for _, tc := range []struct {
		path, parentPath, name string
	}{
		{"/a/b/", "/root:/a:", "b"},
		{"/a/", "/items/root", "a"},
		{"/a/b", "/root:/a:", "b"},
		{"./name", "/items/root", "name"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			step := 0
			_, calls, err := runMailCommand(t, []string{"drive", "mkdir"}, []string{tc.path, "--drive-id", "test-drive"}, func(req *http.Request) *http.Response {
				step++
				if step == 1 && tc.parentPath != "/items/root" {
					if req.Method != http.MethodGet || !strings.Contains(req.URL.Path, tc.parentPath) {
						t.Errorf("parent request = %s %s, want GET containing %s", req.Method, req.URL.Path, tc.parentPath)
					}
					return graphJSONResponse(req, `{"id":"parent-id","name":"a","folder":{}}`)
				}
				if req.Method != http.MethodPost {
					t.Errorf("create method = %s, want POST", req.Method)
				}
				wantParent := "/items/parent-id/children"
				if tc.parentPath == "/items/root" {
					wantParent = "/items/root/children"
				}
				if !strings.Contains(req.URL.Path, wantParent) {
					t.Errorf("create path = %s, want %s", req.URL.Path, wantParent)
				}
				var body struct {
					Name string `json:"name"`
				}
				if err := decodeGraphJSON(req.Body, &body); err != nil {
					t.Errorf("decode create body: %v", err)
				} else if body.Name != tc.name {
					t.Errorf("create name = %q, want %q", body.Name, tc.name)
				}
				return graphJSONResponse(req, `{"id":"new-id","name":"`+tc.name+`","folder":{}}`)
			})
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := 2
			if tc.parentPath == "/items/root" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("requests = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestDriveMkdirRejectsRootAndDotNames(t *testing.T) {
	for _, path := range []string{"/", "/a/."} {
		t.Run(path, func(t *testing.T) {
			_, calls, err := runMailCommand(t, []string{"drive", "mkdir"}, []string{path, "--drive-id", "test-drive"}, func(req *http.Request) *http.Response {
				t.Errorf("unexpected Graph request: %s", req.URL)
				return graphJSONResponse(req, `{}`)
			})
			if err == nil || !strings.Contains(err.Error(), "invalid folder path") {
				t.Errorf("error = %v, want invalid folder path", err)
			}
			if calls != 0 {
				t.Errorf("requests = %d, want 0", calls)
			}
		})
	}
}
