package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/rlrghb/olkcli/internal/graphapi"
	"github.com/rlrghb/olkcli/internal/outfmt"
)

type CalendarCmd struct {
	Events       CalendarEventsCmd       `cmd:"" help:"List calendar events"`
	Delta        CalendarDeltaCmd        `cmd:"" help:"Incremental sync of calendar events (delta)"`
	Get          CalendarGetCmd          `cmd:"" help:"Get event details"`
	Create       CalendarCreateCmd       `cmd:"" help:"Create a calendar event"`
	Update       CalendarUpdateCmd       `cmd:"" help:"Update a calendar event"`
	Delete       CalendarDeleteCmd       `cmd:"" help:"Delete a calendar event"`
	Respond      CalendarRespondCmd      `cmd:"" help:"Respond to an event invitation"`
	Calendars    CalendarCalendarsCmd    `cmd:"" help:"List available calendars"`
	Attachments  CalendarAttachmentsCmd  `cmd:"" help:"Event attachment operations"`
	Availability CalendarAvailabilityCmd `cmd:"" help:"Check availability / free-busy"`
	View         CalendarViewCmd         `cmd:"" help:"Calendar view with expanded recurring events"`
	FindTimes    CalendarFindTimesCmd    `cmd:"" help:"Find available meeting times" name:"find-times"`
}

type CalendarEventsCmd struct {
	Days       int     `help:"Number of days to look ahead" default:"7" short:"d"`
	After      string  `help:"Start date (ISO 8601)"`
	Before     string  `help:"End date (ISO 8601)"`
	Calendar   string  `help:"Calendar ID"`
	Top        int32   `help:"Max events to return" default:"25" short:"n"`
	BodyFormat *string `help:"Request provider-returned event body representation" enum:"text,html"`
}

func (c *CalendarEventsCmd) Run(ctx *RunContext) error {
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	days := c.Days
	if days <= 0 {
		days = 7
	}
	if days > 365 {
		days = 365
	}
	start := time.Now()
	end := start.AddDate(0, 0, days)

	if c.After != "" {
		t, err := time.Parse(time.RFC3339, c.After)
		if err != nil {
			t, err = time.Parse("2006-01-02", c.After)
			if err != nil {
				return fmt.Errorf("invalid --after date: %w", err)
			}
		}
		start = t
	}
	if c.Before != "" {
		t, err := time.Parse(time.RFC3339, c.Before)
		if err != nil {
			t, err = time.Parse("2006-01-02", c.Before)
			if err != nil {
				return fmt.Errorf("invalid --before date: %w", err)
			}
		}
		end = t
	}

	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}

	bodyFormat := ""
	if c.BodyFormat != nil {
		bodyFormat = *c.BodyFormat
	}
	preference, err := graphapi.ParseBodyPreference(bodyFormat)
	if err != nil {
		return err
	}
	events, err := client.ListEvents(ctx.Ctx, target, start, end, c.Calendar, c.Top, preference)
	if err != nil {
		return err
	}

	printer := ctx.Printer()
	if ctx.Flags.JSON {
		return printer.PrintJSON(events, len(events), "")
	}

	loc, _ := ctx.Timezone()
	headers := []string{"ID", "SUBJECT", "START", "END", "LOCATION", "STATUS", "RECURRENCE"}
	rows := make([][]string, 0, len(events))
	for i := range events {
		e := &events[i]
		id := outfmt.Truncate(e.ID, 15)
		subject := outfmt.Truncate(e.Subject, 40)
		startStr := outfmt.Truncate(outfmt.ConvertTime(e.Start, loc), 16)
		endStr := outfmt.Truncate(outfmt.ConvertTime(e.End, loc), 16)
		rows = append(rows, []string{id, subject, startStr, endStr, e.Location, e.Status, e.Recurrence})
	}

	return printer.Print(headers, rows, events, len(events), "")
}

type CalendarGetCmd struct {
	ID         string  `arg:"" help:"Event ID"`
	BodyFormat *string `help:"Request provider-returned event body representation" enum:"text,html"`
}

func (c *CalendarGetCmd) Run(ctx *RunContext) error {
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}

	bodyFormat := ""
	if c.BodyFormat != nil {
		bodyFormat = *c.BodyFormat
	}
	preference, err := graphapi.ParseBodyPreference(bodyFormat)
	if err != nil {
		return err
	}
	event, err := client.GetEvent(ctx.Ctx, target, c.ID, preference)
	if err != nil {
		return err
	}

	printer := ctx.Printer()
	if ctx.Flags.JSON {
		return printer.PrintJSON(event, 1, "")
	}

	loc, _ := ctx.Timezone()
	fmt.Printf("Subject:   %s\n", outfmt.Sanitize(event.Subject))
	fmt.Printf("Start:     %s\n", outfmt.Sanitize(displayCalendarBoundary(event.Start, event.IsAllDay, loc)))
	fmt.Printf("End:       %s\n", outfmt.Sanitize(displayCalendarBoundary(event.End, event.IsAllDay, loc)))
	if event.IsAllDay && event.StartTimeZone != "" {
		fmt.Printf("Response Time Zone: %s\n", outfmt.Sanitize(event.StartTimeZone))
	}
	fmt.Printf("Location:  %s\n", outfmt.Sanitize(event.Location))
	fmt.Printf("Organizer: %s\n", outfmt.Sanitize(event.Organizer))
	fmt.Printf("Status:    %s\n", outfmt.Sanitize(event.Status))
	if event.Recurrence != "" {
		fmt.Printf("Recurrence: %s\n", outfmt.Sanitize(event.Recurrence))
	}
	fmt.Printf("All Day:   %v\n", event.IsAllDay)
	fmt.Printf("Online:    %v\n", event.IsOnline)
	if event.OnlineURL != "" {
		fmt.Printf("Meeting URL: %s\n", outfmt.Sanitize(event.OnlineURL))
	}
	if len(event.Attendees) > 0 {
		fmt.Printf("Attendees: %s\n", outfmt.Sanitize(strings.Join(event.Attendees, ", ")))
	}
	if event.Body != "" {
		fmt.Println(strings.Repeat("-", 60))
		fmt.Println(outfmt.SanitizeMultiline(event.Body))
	}

	return nil
}

type CalendarCreateCmd struct {
	RecurrenceEnd   string   `help:"Inclusive final local date for weekly recurrence (requires RFC3339 --start and --end with offsets or Z)" name:"recurrence-end"`
	Subject         string   `help:"Event subject" required:"" short:"s"`
	Start           string   `help:"Start time (ISO 8601)" required:""`
	End             string   `help:"End time (ISO 8601)" required:""`
	Calendar        string   `help:"Calendar ID (default calendar when omitted)"`
	Location        string   `help:"Event location" short:"l"`
	Attendees       []string `help:"Attendee email addresses" short:"a"`
	AllDay          bool     `help:"All-day event"`
	EventTimeZone   string   `help:"Named time zone for all-day or finite weekly events (e.g. America/Los_Angeles)" name:"event-timezone"`
	OnlineMeeting   bool     `help:"Create online meeting"`
	Recurrence      string   `help:"Recurrence: daily|weekdays|weekly|monthly|yearly" short:"r"`
	TransactionID   string   `help:"Retry-safe provider transaction ID" name:"transaction-id"`
	NoReminder      bool     `help:"Disable event reminders" name:"no-reminder"`
	ReminderMinutes *int32   `help:"Enable reminder this many minutes before the event" name:"reminder-minutes"`
	Body            *string  `help:"Event body" short:"b"`
	HTML            bool     `help:"Treat --body as HTML"`
}

func (c *CalendarCreateCmd) Run(ctx *RunContext) error {
	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}
	reminderOn, err := calendarReminder(c.NoReminder, c.ReminderMinutes)
	if err != nil {
		return err
	}
	parse := parseTime
	if c.RecurrenceEnd != "" {
		parse = parseWeeklyTime
	}
	start, err := parse(c.Start)
	if err != nil {
		return fmt.Errorf("invalid --start: %w", err)
	}
	end, err := parse(c.End)
	if err != nil {
		return fmt.Errorf("invalid --end: %w", err)
	}

	if !end.After(start) {
		return fmt.Errorf("--end must be after --start")
	}
	if c.EventTimeZone != "" && !c.AllDay && c.RecurrenceEnd == "" {
		return fmt.Errorf("--event-timezone requires --all-day")
	}
	if c.AllDay && !calendarAllDayRange(start, end) {
		return fmt.Errorf("all-day events require --start and --end at midnight with --end after --start")
	}
	var body *graphapi.EventBodyInput
	if c.Body != nil {
		body = &graphapi.EventBodyInput{Content: *c.Body, HTML: c.HTML}
	} else if c.HTML {
		return fmt.Errorf("--html requires --body")
	}

	opts := &graphapi.CreateEventOptions{
		CalendarID: c.Calendar, Subject: c.Subject, Start: start, End: end,
		Location: c.Location, Attendees: c.Attendees, IsAllDay: c.AllDay, TimeZone: c.EventTimeZone,
		IsOnlineMeeting: c.OnlineMeeting, Recurrence: c.Recurrence, RecurrenceEnd: c.RecurrenceEnd,
		TransactionID: c.TransactionID, ReminderOn: reminderOn, ReminderMinutes: c.ReminderMinutes, Body: body,
	}
	if ctx.Flags.DryRun {
		startText, endText := c.Start, c.End
		if c.RecurrenceEnd != "" {
			weekly, err := opts.WeeklyRange()
			if err != nil {
				return err
			}
			startText, endText = weekly.Start.Format(time.RFC3339), weekly.End.Format(time.RFC3339)
			fmt.Printf("Weekly on %s through %s (%s)\n", weekly.Start.Weekday(), weekly.Last.Format(time.DateOnly), outfmt.Sanitize(c.EventTimeZone))
		}
		fmt.Printf("Would create event:\n  Subject: %s\n  Start: %s\n  End: %s\n", outfmt.Sanitize(c.Subject), startText, endText)
		printDryRunMailbox(target)
		if c.Calendar != "" {
			fmt.Printf("  Calendar: %s\n", outfmt.Sanitize(c.Calendar))
		}
		if c.ReminderMinutes != nil {
			fmt.Printf("  Reminder: %d minutes before start\n", *c.ReminderMinutes)
		}
		if c.Body != nil {
			fmt.Printf("  Body: %s\n", outfmt.Sanitize(*c.Body))
		}
		return nil
	}

	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	event, err := client.CreateEvent(ctx.Ctx, target, opts)
	if err != nil {
		return err
	}

	if ctx.Flags.JSON {
		return ctx.Printer().PrintJSON(event, 1, "")
	}
	fmt.Printf("Event created: %s (ID: %s)\n", outfmt.Sanitize(event.Subject), event.ID)
	return nil
}

type CalendarUpdateCmd struct {
	ID              string  `arg:"" help:"Event ID"`
	Subject         string  `help:"New subject" short:"s"`
	Start           string  `help:"New start time (ISO 8601)"`
	End             string  `help:"New end time (ISO 8601)"`
	Location        string  `help:"New location" short:"l"`
	AllDay          *bool   `help:"Convert event to an all-day event" name:"all-day"`
	Timed           *bool   `help:"Convert event to a timed event"`
	EventTimeZone   string  `help:"Named time zone for all-day boundaries (e.g. America/Los_Angeles)" name:"event-timezone"`
	NoReminder      bool    `help:"Disable event reminders" name:"no-reminder"`
	ReminderMinutes *int32  `help:"Enable reminder this many minutes before the event" name:"reminder-minutes"`
	Body            *string `help:"Replace event body" short:"b"`
	HTML            bool    `help:"Treat --body as HTML"`
	ClearBody       bool    `help:"Clear the event body" name:"clear-body"`

	RecurrenceEnd     string `help:"Shorten an existing series to this inclusive local date" name:"recurrence-end"`
	ExpectedChangeKey string `help:"Required current version for ending a series" name:"expected-change-key"`
}

func (c *CalendarUpdateCmd) Run(ctx *RunContext) error {
	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}
	reminderOn, err := calendarReminder(c.NoReminder, c.ReminderMinutes)
	if err != nil {
		return err
	}
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	var subject, location *string
	var start, end *time.Time

	if c.Subject != "" {
		subject = &c.Subject
	}
	if c.Location != "" {
		value := c.Location
		if strings.EqualFold(value, "none") {
			value = ""
		}
		location = &value
	}
	if c.Start != "" {
		t, err := parseTime(c.Start)
		if err != nil {
			return fmt.Errorf("invalid --start: %w", err)
		}
		start = &t
	}
	if c.End != "" {
		t, err := parseTime(c.End)
		if err != nil {
			return fmt.Errorf("invalid --end: %w", err)
		}
		end = &t
	}

	// --timed asks for a conversion; --timed=false asks for none.
	timed := c.Timed != nil && *c.Timed
	if c.AllDay != nil && timed {
		return fmt.Errorf("--all-day and --timed are mutually exclusive")
	}
	if c.Body != nil && c.ClearBody {
		return fmt.Errorf("--body and --clear-body are mutually exclusive")
	}
	if c.HTML && c.Body == nil {
		return fmt.Errorf("--html requires --body")
	}
	var allDay *bool
	if c.AllDay != nil {
		allDay = c.AllDay
	}
	if timed {
		v := false
		allDay = &v
	}
	if c.EventTimeZone != "" && (allDay == nil || !*allDay) {
		return fmt.Errorf("--event-timezone requires --all-day")
	}
	if allDay != nil && *allDay && (start == nil || end == nil || !calendarAllDayRange(*start, *end)) {
		return fmt.Errorf("all-day updates require --start and --end at midnight with --end after --start")
	}
	var body *graphapi.EventBodyInput
	if c.ClearBody {
		body = &graphapi.EventBodyInput{}
	} else if c.Body != nil {
		body = &graphapi.EventBodyInput{Content: *c.Body, HTML: c.HTML}
	}
	if c.ExpectedChangeKey != "" && c.RecurrenceEnd == "" {
		return fmt.Errorf("--expected-change-key requires --recurrence-end")
	}
	if ctx.Flags.DryRun && c.RecurrenceEnd == "" {
		fmt.Printf("Would update event %s%s\n", outfmt.Sanitize(c.ID), mailboxSuffix("in", target))
		return nil
	}

	event, err := client.UpdateEvent(ctx.Ctx, target, &graphapi.UpdateEventOptions{
		ValidateOnly: ctx.Flags.DryRun, EventID: c.ID, Subject: subject, Start: start, End: end, Location: location,
		RecurrenceEnd: c.RecurrenceEnd, ExpectedChangeKey: c.ExpectedChangeKey,
		AllDay: allDay, TimeZone: c.EventTimeZone, ReminderOn: reminderOn, ReminderMinutes: c.ReminderMinutes, Body: body,
	})
	if err != nil {
		return err
	}

	if ctx.Flags.DryRun {
		if !ctx.Flags.JSON {
			fmt.Printf("Would end series %s on %s%s\n", outfmt.Sanitize(c.ID), c.RecurrenceEnd, mailboxSuffix("in", target))
			return nil
		}
		return ctx.Printer().PrintJSON(event, 1, "")
	}
	fmt.Printf("Event updated: %s\n", outfmt.Sanitize(event.Subject))
	return nil
}

func calendarAllDayRange(start, end time.Time) bool {
	return start.Hour() == 0 && start.Minute() == 0 && start.Second() == 0 && start.Nanosecond() == 0 &&
		end.Hour() == 0 && end.Minute() == 0 && end.Second() == 0 && end.Nanosecond() == 0 && end.After(start)
}

func displayCalendarBoundary(value string, allDay bool, location *time.Location) string {
	if allDay {
		if t, err := time.Parse(time.RFC3339, value); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return outfmt.ConvertTime(value, location)
}

func calendarReminder(noReminder bool, minutes *int32) (*bool, error) {
	if minutes != nil {
		if noReminder {
			return nil, fmt.Errorf("--no-reminder and --reminder-minutes are mutually exclusive")
		}
		if *minutes < 0 {
			return nil, fmt.Errorf("--reminder-minutes must be nonnegative")
		}
	}
	if noReminder || minutes != nil {
		on := !noReminder
		return &on, nil
	}
	return nil, nil
}

type CalendarDeleteCmd struct {
	ID string `arg:"" help:"Event ID"`
}

func (c *CalendarDeleteCmd) Run(ctx *RunContext) error {
	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	if !ctx.Flags.Force {
		return fmt.Errorf("delete event %s: use --force to confirm deletion", outfmt.Sanitize(c.ID))
	}

	if ctx.Flags.DryRun {
		fmt.Printf("Would delete event %s%s\n", outfmt.Sanitize(c.ID), mailboxSuffix("in", target))
		return nil
	}

	err = client.DeleteEvent(ctx.Ctx, target, c.ID)
	if err != nil {
		return err
	}

	fmt.Println("Event deleted.")
	return nil
}

type CalendarRespondCmd struct {
	ID       string `arg:"" help:"Event ID"`
	Response string `arg:"" help:"Response: accept|decline|tentative" enum:"accept,decline,tentative"`
}

func (c *CalendarRespondCmd) Run(ctx *RunContext) error {
	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	if ctx.Flags.DryRun {
		fmt.Printf("Would respond '%s' to event %s%s\n", c.Response, outfmt.Sanitize(c.ID), mailboxSuffix("in", target))
		return nil
	}

	err = client.RespondToEvent(ctx.Ctx, target, c.ID, c.Response)
	if err != nil {
		return err
	}

	fmt.Printf("Responded '%s' to event.\n", c.Response)
	return nil
}

type CalendarCalendarsCmd struct{}

func (c *CalendarCalendarsCmd) Run(ctx *RunContext) error {
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}

	calendars, err := client.ListCalendars(ctx.Ctx, target)
	if err != nil {
		return err
	}

	printer := ctx.Printer()
	if ctx.Flags.JSON {
		return printer.PrintJSON(calendars, len(calendars), "")
	}

	headers := []string{"ID", "NAME", "COLOR", "OWNER"}
	rows := make([][]string, 0, len(calendars))
	for _, cal := range calendars {
		rows = append(rows, []string{cal.ID, cal.Name, cal.Color, cal.Owner})
	}

	return printer.Print(headers, rows, calendars, len(calendars), "")
}

func parseWeeklyTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("finite weekly events require an RFC3339 timestamp with an explicit offset or Z (e.g. 2030-01-15T09:00:00-05:00)")
	}
	return t, nil
}

func parseTime(s string) (time.Time, error) {
	// Try RFC3339 first, then date-only
	t, err := time.Parse(time.RFC3339, s)
	if err == nil {
		return t, nil
	}
	t, err = time.Parse("2006-01-02T15:04", s)
	if err == nil {
		return t, nil
	}
	t, err = time.Parse("2006-01-02", s)
	if err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cannot parse %q as time (try RFC3339 or 2006-01-02T15:04 format)", s)
}
