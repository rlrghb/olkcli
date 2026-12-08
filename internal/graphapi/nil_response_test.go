package graphapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestDeltaAndListEndpointsNilResponse(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := now.Add(24 * time.Hour)

	client := testGraphClient(t, func(req *http.Request) *http.Response {
		return graphEmptyResponse(req)
	})

	cases := []struct {
		name string
		call func() error
	}{
		{
			name: "DeltaMessages initial",
			call: func() error {
				_, _, err := client.DeltaMessages(ctx, "", "inbox", "", 10)
				return err
			},
		},
		{
			name: "DeltaMessages continuation",
			call: func() error {
				_, _, err := client.DeltaMessages(ctx, "", "inbox", "https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$skiptoken=abc", 10)
				return err
			},
		},
		{
			name: "DeltaCalendarView initial",
			call: func() error {
				_, _, err := client.DeltaCalendarView(ctx, "", "", now, end, 10)
				return err
			},
		},
		{
			name: "DeltaCalendarView continuation",
			call: func() error {
				_, _, err := client.DeltaCalendarView(ctx, "", "https://graph.microsoft.com/v1.0/me/calendarView/delta?$skiptoken=abc", now, end, 10)
				return err
			},
		},
		{
			name: "DeltaContacts initial",
			call: func() error {
				_, _, err := client.DeltaContacts(ctx, "", "", 10)
				return err
			},
		},
		{
			name: "DeltaContacts continuation",
			call: func() error {
				_, _, err := client.DeltaContacts(ctx, "", "https://graph.microsoft.com/v1.0/me/contacts/delta?$skiptoken=abc", 10)
				return err
			},
		},
		{
			name: "GetSchedule",
			call: func() error {
				_, err := client.GetSchedule(ctx, []string{"alice@example.com"}, now, end)
				return err
			},
		},
		{
			name: "ListEvents default calendar",
			call: func() error {
				_, err := client.ListEvents(ctx, "", now, end, "", 10, MessageBodyDefault)
				return err
			},
		},
		{
			name: "ListEvents specific calendar",
			call: func() error {
				_, err := client.ListEvents(ctx, "", now, end, "cal-id", 10, MessageBodyDefault)
				return err
			},
		},
		{
			name: "ListCalendars",
			call: func() error {
				_, err := client.ListCalendars(ctx, "")
				return err
			},
		},
		{
			name: "ListCategories",
			call: func() error {
				_, err := client.ListCategories(ctx, "")
				return err
			},
		},
		{
			name: "ListContacts",
			call: func() error {
				_, err := client.ListContacts(ctx, "", 10, 0, "")
				return err
			},
		},
		{
			name: "SearchContacts",
			call: func() error {
				_, err := client.SearchContacts(ctx, "", "alice", 10)
				return err
			},
		},
		{
			name: "ListDrafts",
			call: func() error {
				_, err := client.ListDrafts(ctx, "", 10)
				return err
			},
		},
		{
			name: "ListDrives",
			call: func() error {
				_, err := client.ListDrives(ctx)
				return err
			},
		},
		{
			name: "ListDriveChildren",
			call: func() error {
				_, err := client.ListDriveChildren(ctx, "drive-id", "root", 10)
				return err
			},
		},
		{
			name: "ListDriveChildrenByPath",
			call: func() error {
				_, err := client.ListDriveChildrenByPath(ctx, "drive-id", "/docs", 10)
				return err
			},
		},
		{
			name: "SearchDrive",
			call: func() error {
				_, err := client.SearchDrive(ctx, "drive-id", "report", 10)
				return err
			},
		},
		{
			name: "RecentDriveItems",
			call: func() error {
				_, err := client.RecentDriveItems(ctx, "drive-id")
				return err
			},
		},
		{
			name: "SharedWithMeItems",
			call: func() error {
				_, err := client.SharedWithMeItems(ctx, "drive-id")
				return err
			},
		},
		{
			name: "ListDriveItemVersions",
			call: func() error {
				_, err := client.ListDriveItemVersions(ctx, "drive-id", "item-id")
				return err
			},
		},
		{
			name: "ListMailRules",
			call: func() error {
				_, err := client.ListMailRules(ctx, "")
				return err
			},
		},
		{
			name: "SearchPeople",
			call: func() error {
				_, err := client.SearchPeople(ctx, "alice", 10)
				return err
			},
		},
		{
			name: "SearchDirectory",
			call: func() error {
				_, err := client.SearchDirectory(ctx, "alice", 10)
				return err
			},
		},
		{
			name: "ListTodoLists",
			call: func() error {
				_, err := client.ListTodoLists(ctx, "")
				return err
			},
		},
		{
			name: "ListTodoTasks",
			call: func() error {
				_, err := client.ListTodoTasks(ctx, "", "list-id", 10, "")
				return err
			},
		},
		{
			name: "ListChecklistItems",
			call: func() error {
				_, err := client.ListChecklistItems(ctx, "", "list-id", "task-id")
				return err
			},
		},
		{
			name: "ListTodoAttachments",
			call: func() error {
				_, err := client.ListTodoAttachments(ctx, "", "list-id", "task-id")
				return err
			},
		},
		{
			name: "ListLinkedResources",
			call: func() error {
				_, err := client.ListLinkedResources(ctx, "", "list-id", "task-id")
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if !errors.Is(err, errNilResponse) {
				t.Fatalf("%s() error = %v, want errNilResponse", tc.name, err)
			}
		})
	}
}
