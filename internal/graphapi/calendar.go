package graphapi

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	abstractions "github.com/microsoft/kiota-abstractions-go"
	"github.com/microsoft/kiota-abstractions-go/serialization"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/users"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

var dayNameTitle = cases.Title(language.English)

// CalendarEvent is a simplified calendar event for output
type CalendarEvent struct {
	ID                    string               `json:"id"`
	Subject               string               `json:"subject" untrusted:"true"`
	Start                 string               `json:"start"`
	End                   string               `json:"end"`
	StartTimeZone         string               `json:"startTimeZone,omitempty" untrusted:"true"`
	EndTimeZone           string               `json:"endTimeZone,omitempty" untrusted:"true"`
	OriginalStartTimeZone string               `json:"originalStartTimeZone,omitempty" untrusted:"true"`
	OriginalEndTimeZone   string               `json:"originalEndTimeZone,omitempty" untrusted:"true"`
	Location              string               `json:"location" untrusted:"true"`
	Organizer             string               `json:"organizer" untrusted:"true"`
	Attendees             []string             `json:"attendees,omitempty" untrusted:"true" concise:"omit"`
	IsAllDay              bool                 `json:"isAllDay"`
	IsOnline              bool                 `json:"isOnlineMeeting"`
	OnlineURL             string               `json:"onlineMeetingUrl,omitempty" untrusted:"true"`
	Status                string               `json:"showAs"`
	Recurrence            string               `json:"recurrence,omitempty"`
	BodyPreview           string               `json:"bodyPreview,omitempty" untrusted:"true" concise:"omit"`
	Body                  string               `json:"body,omitempty" untrusted:"true" concise:"omit"`
	BodyType              string               `json:"bodyType,omitempty"`
	ICalUID               string               `json:"iCalUId,omitempty"`
	ChangeKey             string               `json:"changeKey,omitempty"`
	CreatedAt             string               `json:"createdDateTime,omitempty"`
	ModifiedAt            string               `json:"lastModifiedDateTime,omitempty"`
	EventType             string               `json:"type,omitempty"`
	SeriesMasterID        string               `json:"seriesMasterId,omitempty"`
	OriginalStart         string               `json:"originalStart,omitempty"`
	IsCancelled           bool                 `json:"isCancelled"`
	IsReminderOn          *bool                `json:"isReminderOn,omitempty"`
	ReminderMinutes       *int32               `json:"reminderMinutesBeforeStart,omitempty"`
	TransactionID         string               `json:"transactionId,omitempty"`
	AttendeeDetails       []AttendeeDetails    `json:"attendeeDetails,omitempty" concise:"omit"`
	ResponseStatus        *EventResponseStatus `json:"responseStatus,omitempty" concise:"omit"`
	RecurrenceDetails     *RecurrenceDetails   `json:"recurrenceDetails,omitempty" concise:"omit"`
}

type AttendeeDetails struct {
	Name         string `json:"name,omitempty" untrusted:"true"`
	Address      string `json:"address,omitempty" untrusted:"true"`
	Type         string `json:"type,omitempty"`
	Response     string `json:"response,omitempty"`
	ResponseTime string `json:"responseTime,omitempty"`
}
type EventResponseStatus struct {
	Response string `json:"response,omitempty"`
	Time     string `json:"time,omitempty"`
}
type RecurrenceDetails struct {
	TimeZone            string   `json:"recurrenceTimeZone,omitempty"`
	PatternType         string   `json:"patternType,omitempty"`
	Interval            int32    `json:"interval,omitempty"`
	DaysOfWeek          []string `json:"daysOfWeek,omitempty"`
	DayOfMonth          int32    `json:"dayOfMonth,omitempty"`
	Month               int32    `json:"month,omitempty"`
	Index               string   `json:"index,omitempty"`
	RangeType           string   `json:"rangeType,omitempty"`
	StartDate           string   `json:"startDate,omitempty"`
	EndDate             string   `json:"endDate,omitempty"`
	NumberOfOccurrences int32    `json:"numberOfOccurrences,omitempty"`
}

// EventBodyInput describes the caller-authored body of an event. A nil input
// means that the body should be omitted from an update.
type EventBodyInput struct {
	Content string
	HTML    bool
}

// CreateEventOptions contains the fields supported when creating an event.
type CreateEventOptions struct {
	RecurrenceEnd   string
	CalendarID      string
	Subject         string
	Start           time.Time
	End             time.Time
	Location        string
	Attendees       []string
	IsAllDay        bool
	TimeZone        string
	IsOnlineMeeting bool
	Recurrence      string
	TransactionID   string
	ReminderOn      *bool
	ReminderMinutes *int32
	Body            *EventBodyInput
}

// UpdateEventOptions contains only the fields that should be patched. Nil
// pointers preserve the existing event values.
type UpdateEventOptions struct {
	EventID         string
	Subject         *string
	Start           *time.Time
	End             *time.Time
	Location        *string
	AllDay          *bool
	TimeZone        string
	ReminderOn      *bool
	ReminderMinutes *int32
	Body            *EventBodyInput

	ValidateOnly      bool
	RecurrenceEnd     string
	ExpectedChangeKey string
}

// CalendarInfo is a simplified calendar representation
type CalendarInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name" untrusted:"true"`
	Color string `json:"color"`
	Owner string `json:"owner" untrusted:"true"`
}

// ListEvents returns calendar events in [startTime, endTime] from the target
// mailbox, or the signed-in user's calendar when target is empty. Targeting
// another mailbox requires the calling token to carry Calendars.Read.Shared
// and the calling user to have Exchange Full Access delegation on the target.
func (c *Client) ListEvents(ctx context.Context, target string, startTime, endTime time.Time, calendarID string, top int32, preference BodyPreference) ([]CalendarEvent, error) {
	top = clampTop(top)

	if calendarID != "" {
		if err := validateID(calendarID, "calendar ID"); err != nil {
			return nil, err
		}
	}
	// Keep the caller's total cap separate from the provider page size.
	pageSize := min(top, 100)
	startStr := startTime.UTC().Format("2006-01-02T15:04:05")
	endStr := endTime.UTC().Format("2006-01-02T15:04:05")

	queryParams := &users.ItemCalendarViewRequestBuilderGetQueryParameters{
		StartDateTime: &startStr,
		EndDateTime:   &endStr,
		Top:           &pageSize,
		Select:        []string{"id", "subject", "start", "end", "originalStartTimeZone", "originalEndTimeZone", "location", "organizer", "attendees", "isAllDay", "isOnlineMeeting", "onlineMeetingUrl", "showAs", "bodyPreview", "recurrence", "iCalUId", "changeKey", "type", "seriesMasterId", "originalStart", "isCancelled", "isReminderOn", "reminderMinutesBeforeStart", "responseStatus", "transactionId"},
		Orderby:       []string{"start/dateTime"},
	}
	if preference != BodyDefault {
		queryParams.Select = append(queryParams.Select, "body")
	}

	events := make([]CalendarEvent, 0, top)
	scope := calendarViewScope(target, calendarID)
	next := ""
	seen := make(map[string]bool)
	for page := 0; ; page++ {
		if page >= 1000 {
			return nil, fmt.Errorf("listing events: continuation page limit reached")
		}
		headers, options, contract, err := newBodyResponseContract(preference)
		if err != nil {
			return nil, err
		}
		var resp models.EventCollectionResponseable
		if calendarID != "" {
			builder := c.targetUser(target).Calendars().ByCalendarId(calendarID).CalendarView()
			config := &users.ItemCalendarsItemCalendarViewRequestBuilderGetRequestConfiguration{Headers: headers, Options: options}
			if next == "" {
				config.QueryParameters = &users.ItemCalendarsItemCalendarViewRequestBuilderGetQueryParameters{
					StartDateTime: &startStr, EndDateTime: &endStr, Top: &pageSize,
					Select: queryParams.Select, Orderby: queryParams.Orderby,
				}
			} else {
				builder = builder.WithUrl(next)
			}
			resp, err = builder.Get(ctx, config)
		} else {
			builder := c.targetUser(target).CalendarView()
			config := &users.ItemCalendarViewRequestBuilderGetRequestConfiguration{Headers: headers, Options: options}
			if next == "" {
				config.QueryParameters = queryParams
			} else {
				builder = builder.WithUrl(next)
			}
			resp, err = builder.Get(ctx, config)
		}
		if err != nil {
			return nil, fmt.Errorf("listing events: %w", err)
		}
		if resp == nil {
			return nil, fmt.Errorf("listing events: %w", errNilResponse)
		}
		if err := contract.verify(); err != nil {
			return nil, fmt.Errorf("listing events: %w", err)
		}
		values := make([]CalendarEvent, 0, len(resp.GetValue()))
		for _, e := range resp.GetValue() {
			if e == nil {
				return nil, fmt.Errorf("listing events: nil event")
			}
			values = append(values, convertEvent(e))
		}
		if err := verifyCalendarBody(values, preference); err != nil {
			return nil, fmt.Errorf("listing events: %w", err)
		}
		events = append(events, values...)
		if len(events) >= int(top) {
			return events[:top], nil
		}
		next = derefStr(resp.GetOdataNextLink())
		if next == "" {
			return events, nil
		}
		if seen[next] {
			return nil, fmt.Errorf("listing events: repeated continuation")
		}
		seen[next] = true
		if err := validateGraphContinuation(next, scope); err != nil {
			return nil, fmt.Errorf("listing events: %w", err)
		}
	}
}

// GetEvent returns a single event from the target mailbox, or the signed-in
// user's calendar when target is empty. See ListEvents for scope requirements.
func (c *Client) GetEvent(ctx context.Context, target, eventID string, preference BodyPreference) (*CalendarEvent, error) {
	if err := validateID(eventID, "event ID"); err != nil {
		return nil, err
	}
	headers, options, contract, err := newBodyResponseContract(preference)
	if err != nil {
		return nil, err
	}
	event, err := c.targetUser(target).Events().ByEventId(eventID).Get(ctx, &users.ItemEventsEventItemRequestBuilderGetRequestConfiguration{Headers: headers, Options: options})
	if err != nil {
		return nil, fmt.Errorf("getting event: %w", err)
	}
	if err := contract.verify(); err != nil {
		return nil, fmt.Errorf("getting event: %w", err)
	}
	e := convertEvent(event)
	if event.GetBody() != nil && event.GetBody().GetContent() != nil {
		e.Body = *event.GetBody().GetContent()
	}
	if err := verifyCalendarBody([]CalendarEvent{e}, preference); err != nil {
		return nil, fmt.Errorf("getting event: %w", err)
	}
	return &e, nil
}

func verifyCalendarBody(events []CalendarEvent, preference BodyPreference) error {
	if preference == BodyDefault {
		return nil
	}
	for i := range events {
		if !strings.EqualFold(events[i].BodyType, string(preference)) {
			return fmt.Errorf("provider body type = %q, want %q", events[i].BodyType, preference)
		}
	}
	return nil
}

// WeeklySchedule holds the first occurrence in the event zone and the inclusive final date.
type WeeklySchedule struct {
	Start, End, Last time.Time
}

// WeeklyRange validates the local dates for a finite weekly appointment.
// The CLI also calls it for previews, which never submit a create request.
func (opts *CreateEventOptions) WeeklyRange() (WeeklySchedule, error) {
	if opts.Recurrence != "weekly" || opts.TimeZone == "" || opts.TimeZone == "Local" || opts.IsAllDay || len(opts.Attendees) > 0 {
		return WeeklySchedule{}, fmt.Errorf("--recurrence-end requires a timed weekly event, a named time zone and no attendees")
	}
	zone, err := time.LoadLocation(opts.TimeZone)
	if err != nil {
		return WeeklySchedule{}, fmt.Errorf("invalid event time zone: %w", err)
	}
	start := opts.Start.In(zone)
	last, err := time.Parse(time.DateOnly, opts.RecurrenceEnd)
	if err != nil || opts.RecurrenceEnd < start.Format(time.DateOnly) {
		return WeeklySchedule{}, fmt.Errorf("invalid --recurrence-end")
	}
	return WeeklySchedule{Start: start, End: opts.End.In(zone), Last: last}, nil
}

func (c *Client) CreateEvent(ctx context.Context, target string, opts *CreateEventOptions) (*CalendarEvent, error) {
	if opts == nil {
		return nil, fmt.Errorf("event options are required")
	}
	if err := c.ensureWritable(); err != nil {
		return nil, err
	}
	if len(opts.Attendees) > 0 {
		if err := c.ensureMaySend(); err != nil {
			return nil, err
		}
	}
	if opts.CalendarID != "" {
		if err := validateID(opts.CalendarID, "calendar ID"); err != nil {
			return nil, err
		}
	}
	if err := ValidateTransactionID(opts.TransactionID); err != nil {
		return nil, err
	}
	if opts.TimeZone != "" && !opts.IsAllDay && opts.RecurrenceEnd == "" {
		return nil, fmt.Errorf("event time zone is only supported for all-day events")
	}
	start := opts.Start
	startStr, endStr := eventBoundary(start, opts.IsAllDay), eventBoundary(opts.End, opts.IsAllDay)
	var last time.Time
	if opts.RecurrenceEnd != "" {
		weekly, err := opts.WeeklyRange()
		if err != nil {
			return nil, err
		}
		last = weekly.Last
		// Graph uses the local weekday and wall time across daylight saving changes.
		start = weekly.Start
		const localLayout = "2006-01-02T15:04:05"
		startStr, endStr = start.Format(localLayout), weekly.End.Format(localLayout)
	} else if err := validateEventTimeZone(opts.TimeZone); err != nil {
		return nil, err
	}
	if opts.IsAllDay && !validAllDayRange(opts.Start, opts.End) {
		return nil, fmt.Errorf("all-day events require start and end at midnight with end after start")
	}
	event := models.NewEvent()
	event.SetSubject(&opts.Subject)
	startDt := models.NewDateTimeTimeZone()
	startDt.SetDateTime(&startStr)
	timeZone := opts.TimeZone
	if timeZone == "" {
		timeZone = graphTimeZoneUTC
	}
	startDt.SetTimeZone(&timeZone)
	event.SetStart(startDt)

	endDt := models.NewDateTimeTimeZone()
	endDt.SetDateTime(&endStr)
	endDt.SetTimeZone(&timeZone)
	event.SetEnd(endDt)

	event.SetIsAllDay(&opts.IsAllDay)
	event.SetIsOnlineMeeting(&opts.IsOnlineMeeting)
	if err := applyEventReminder(event, opts.ReminderOn, opts.ReminderMinutes); err != nil {
		return nil, err
	}
	if opts.TransactionID != "" {
		event.SetTransactionId(&opts.TransactionID)
	}
	if opts.Body != nil {
		event.SetBody(newEventBody(opts.Body.Content, opts.Body.HTML))
	}

	if opts.Location != "" {
		loc := models.NewLocation()
		loc.SetDisplayName(&opts.Location)
		event.SetLocation(loc)
	}

	if len(opts.Attendees) > 0 {
		var atts []models.Attendeeable
		for _, email := range opts.Attendees {
			if err := ValidateEmail(email); err != nil {
				return nil, fmt.Errorf("invalid attendee email: %w", err)
			}
			att := models.NewAttendee()
			addr := models.NewEmailAddress()
			e := email
			addr.SetAddress(&e)
			att.SetEmailAddress(addr)
			required := models.REQUIRED_ATTENDEETYPE
			att.SetTypeEscaped(&required)
			atts = append(atts, att)
		}
		event.SetAttendees(atts)
	}

	if opts.Recurrence != "" {
		rec, err := buildRecurrence(opts.Recurrence, start)
		if err != nil {
			return nil, err
		}
		if opts.RecurrenceEnd != "" {
			rr := rec.GetRangeEscaped()
			kind := models.ENDDATE_RECURRENCERANGETYPE
			rr.SetTypeEscaped(&kind)
			rr.SetEndDate(serialization.NewDateOnly(last))
			rr.SetRecurrenceTimeZone(&opts.TimeZone)
		}
		event.SetRecurrence(rec)
	}

	var created models.Eventable
	var err error
	if opts.CalendarID == "" {
		created, err = c.targetUser(target).Events().Post(ctx, event, nil)
	} else {
		created, err = c.targetUser(target).Calendars().ByCalendarId(opts.CalendarID).Events().Post(ctx, event, nil)
	}
	if err != nil {
		return nil, mailboxError("creating event", target, calendarGrantHint, err)
	}
	if created == nil {
		return nil, fmt.Errorf("creating event: %w", errNilResponse)
	}
	e := convertEvent(created)
	return &e, nil
}

func (c *Client) UpdateEvent(ctx context.Context, target string, opts *UpdateEventOptions) (*CalendarEvent, error) {
	if opts == nil {
		return nil, fmt.Errorf("event options are required")
	}
	if !opts.ValidateOnly {
		if err := c.ensureWritable(); err != nil {
			return nil, err
		}
	} else if opts.RecurrenceEnd == "" {
		return nil, fmt.Errorf("read-only preflight requires recurrence end")
	}
	if err := validateID(opts.EventID, "event ID"); err != nil {
		return nil, err
	}
	if opts.RecurrenceEnd != "" {
		return c.shortenSeries(ctx, target, opts)
	}
	if opts.ExpectedChangeKey != "" {
		return nil, fmt.Errorf("--expected-change-key requires --recurrence-end")
	}
	if err := c.ensureEventChangeMaySend(ctx, target, opts.EventID); err != nil {
		return nil, err
	}
	if opts.TimeZone != "" && (opts.AllDay == nil || !*opts.AllDay) {
		return nil, fmt.Errorf("event time zone is only supported when converting to an all-day event")
	}
	if err := validateEventTimeZone(opts.TimeZone); err != nil {
		return nil, err
	}
	if opts.AllDay != nil && *opts.AllDay && (opts.Start == nil || opts.End == nil || !validAllDayRange(*opts.Start, *opts.End)) {
		return nil, fmt.Errorf("all-day updates require start and end at midnight with end after start")
	}
	event := models.NewEvent()

	if opts.Subject != nil {
		event.SetSubject(opts.Subject)
	}
	if opts.Start != nil {
		startDt := models.NewDateTimeTimeZone()
		allDay := opts.AllDay != nil && *opts.AllDay
		startStr := eventBoundary(*opts.Start, allDay)
		startDt.SetDateTime(&startStr)
		timeZone := opts.TimeZone
		if timeZone == "" {
			timeZone = graphTimeZoneUTC
		}
		startDt.SetTimeZone(&timeZone)
		event.SetStart(startDt)
	}
	if opts.End != nil {
		endDt := models.NewDateTimeTimeZone()
		allDay := opts.AllDay != nil && *opts.AllDay
		endStr := eventBoundary(*opts.End, allDay)
		endDt.SetDateTime(&endStr)
		timeZone := opts.TimeZone
		if timeZone == "" {
			timeZone = graphTimeZoneUTC
		}
		endDt.SetTimeZone(&timeZone)
		event.SetEnd(endDt)
	}
	if opts.Location != nil {
		loc := models.NewLocation()
		loc.SetDisplayName(opts.Location)
		event.SetLocation(loc)
	}
	if opts.AllDay != nil {
		event.SetIsAllDay(opts.AllDay)
	}
	if err := applyEventReminder(event, opts.ReminderOn, opts.ReminderMinutes); err != nil {
		return nil, err
	}
	if opts.Body != nil {
		body, err := c.eventBodyForUpdate(ctx, target, opts.EventID, opts.Body)
		if err != nil {
			return nil, err
		}
		event.SetBody(body)
	}

	updated, err := c.targetUser(target).Events().ByEventId(opts.EventID).Patch(ctx, event, nil)
	if err != nil {
		return nil, mailboxError("updating event", target, calendarGrantHint, err)
	}
	e := convertEvent(updated)
	return &e, nil
}

func (c *Client) shortenSeries(ctx context.Context, target string, opts *UpdateEventOptions) (*CalendarEvent, error) {
	if opts.ExpectedChangeKey == "" || opts.Subject != nil || opts.Start != nil || opts.End != nil || opts.Location != nil ||
		opts.AllDay != nil || opts.Body != nil || opts.ReminderOn != nil || opts.ReminderMinutes != nil || opts.TimeZone != "" {
		return nil, fmt.Errorf("ending a series requires --expected-change-key and cannot include other edits")
	}
	last, err := time.Parse(time.DateOnly, opts.RecurrenceEnd)
	if err != nil {
		return nil, fmt.Errorf("invalid --recurrence-end: %w", err)
	}
	// Individual occurrences can have attendees even when the master has none.
	if !opts.ValidateOnly {
		if err := c.ensureMaySend(); err != nil {
			return nil, err
		}
	}
	current, err := c.targetUser(target).Events().ByEventId(opts.EventID).Get(ctx, nil)
	if err != nil {
		return nil, mailboxError("reading series", target, calendarGrantHint, err)
	}
	if current == nil {
		return nil, fmt.Errorf("reading series: %w", errNilResponse)
	}
	if current.GetChangeKey() == nil || *current.GetChangeKey() != opts.ExpectedChangeKey || current.GetAttendees() == nil || len(current.GetAttendees()) != 0 ||
		current.GetTypeEscaped() == nil || *current.GetTypeEscaped() != models.SERIESMASTER_EVENTTYPE {
		return nil, fmt.Errorf("series version, type or attendee conflict")
	}
	rec := current.GetRecurrence()
	if rec == nil || rec.GetRangeEscaped() == nil || rec.GetRangeEscaped().GetStartDate() == nil {
		return nil, fmt.Errorf("series recurrence missing")
	}
	rr := rec.GetRangeEscaped()
	if rr.GetTypeEscaped() == nil || opts.RecurrenceEnd < rr.GetStartDate().String() {
		return nil, fmt.Errorf("invalid series range")
	}
	switch *rr.GetTypeEscaped() {
	case models.NOEND_RECURRENCERANGETYPE:
	case models.NUMBERED_RECURRENCERANGETYPE:
		return nil, fmt.Errorf("cannot shorten a series defined by occurrence count")
	case models.ENDDATE_RECURRENCERANGETYPE:
		if rr.GetEndDate() == nil || opts.RecurrenceEnd >= rr.GetEndDate().String() {
			return nil, fmt.Errorf("new end date must precede the current end date")
		}
	default:
		return nil, fmt.Errorf("only noEnd and endDate ranges can be shortened")
	}
	original := rec.GetPattern()
	if original == nil || original.GetTypeEscaped() == nil || original.GetInterval() == nil {
		return nil, fmt.Errorf("series pattern missing")
	}
	var etag string
	switch value := current.GetAdditionalData()["@odata.etag"].(type) {
	case string:
		etag = value
	case *string:
		if value != nil {
			etag = *value
		}
	}
	if etag == "" {
		return nil, fmt.Errorf("provider omitted etag; cannot condition series update")
	}
	if opts.ValidateOnly {
		result := convertEvent(current)
		return &result, nil
	}
	// SDK-backed read models track dirty fields. Build a new recurrence so
	// PATCH carries the complete retained pattern and range, not an empty object.
	ended := models.NewPatternedRecurrence()
	pattern := models.NewRecurrencePattern()
	pattern.SetTypeEscaped(original.GetTypeEscaped())
	pattern.SetInterval(original.GetInterval())
	pattern.SetDaysOfWeek(original.GetDaysOfWeek())
	pattern.SetDayOfMonth(original.GetDayOfMonth())
	pattern.SetMonth(original.GetMonth())
	pattern.SetIndex(original.GetIndex())
	pattern.SetFirstDayOfWeek(original.GetFirstDayOfWeek())
	ended.SetPattern(pattern)
	endedRange := models.NewRecurrenceRange()
	kind := models.ENDDATE_RECURRENCERANGETYPE
	endedRange.SetTypeEscaped(&kind)
	endedRange.SetStartDate(rr.GetStartDate())
	endedRange.SetEndDate(serialization.NewDateOnly(last))
	endedRange.SetRecurrenceTimeZone(rr.GetRecurrenceTimeZone())
	ended.SetRangeEscaped(endedRange)
	event := models.NewEvent()
	event.SetRecurrence(ended)
	headers := abstractions.NewRequestHeaders()
	headers.Add("If-Match", etag)
	patchConfig := &users.ItemEventsEventItemRequestBuilderPatchRequestConfiguration{Headers: headers}
	updated, err := c.targetUser(target).Events().ByEventId(opts.EventID).Patch(ctx, event, patchConfig)
	if err != nil {
		return nil, mailboxError("updating event", target, calendarGrantHint, err)
	}
	if updated == nil {
		return nil, fmt.Errorf("updating series: %w", errNilResponse)
	}
	e := convertEvent(updated)
	return &e, nil
}

func validateEventTimeZone(name string) error {
	if name == "" {
		return nil
	}
	if _, err := time.LoadLocation(name); err != nil {
		return fmt.Errorf("invalid event time zone %q: %w", name, err)
	}
	return nil
}

func validAllDayRange(start, end time.Time) bool {
	return start.Hour() == 0 && start.Minute() == 0 && start.Second() == 0 && start.Nanosecond() == 0 &&
		end.Hour() == 0 && end.Minute() == 0 && end.Second() == 0 && end.Nanosecond() == 0 && end.After(start)
}

func eventBoundary(value time.Time, allDay bool) string {
	if allDay {
		// This is a wall-clock value paired with a separate Graph timeZone field.
		// Formatting the date in UTC avoids normalizing midnight across timezone transitions.
		return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05")
	}
	return value.UTC().Format("2006-01-02T15:04:05")
}

func applyEventReminder(event models.Eventable, on *bool, minutes *int32) error {
	if minutes != nil {
		if *minutes < 0 {
			return fmt.Errorf("reminder minutes must be nonnegative")
		}
		if on != nil && !*on {
			return fmt.Errorf("reminder minutes cannot be combined with a disabled reminder")
		}
		enabled := true
		event.SetIsReminderOn(&enabled)
		event.SetReminderMinutesBeforeStart(minutes)
	} else if on != nil {
		event.SetIsReminderOn(on)
	}
	return nil
}

func newEventBody(content string, isHTML bool) models.ItemBodyable {
	body := models.NewItemBody()
	body.SetContent(&content)
	contentType := models.TEXT_BODYTYPE
	if isHTML {
		contentType = models.HTML_BODYTYPE
	}
	body.SetContentType(&contentType)
	return body
}

// eventBodyForUpdate protects the provider-generated online-meeting section.
// Graph stores the join information inside the HTML body and warns that
// replacing it without preserving that section disables the online meeting.
func (c *Client) eventBodyForUpdate(ctx context.Context, target, eventID string, input *EventBodyInput) (models.ItemBodyable, error) {
	current, err := c.GetEvent(ctx, target, eventID, BodyHTML)
	if err != nil {
		return nil, fmt.Errorf("reading existing event body: %w", err)
	}
	if !current.IsOnline {
		return newEventBody(input.Content, input.HTML), nil
	}
	content, err := preserveOnlineMeetingBody(current.Body, input.Content, input.HTML)
	if err != nil {
		return nil, fmt.Errorf("updating online meeting body: %w", err)
	}
	return newEventBody(content, true), nil
}

func preserveOnlineMeetingBody(existing, replacement string, replacementHTML bool) (string, error) {
	lower := strings.ToLower(existing)
	marker := strings.Index(lower, `class="me-email-text"`)
	if marker < 0 {
		marker = strings.Index(lower, "join microsoft teams meeting")
	}
	if marker < 0 {
		return "", fmt.Errorf("could not identify the provider meeting section")
	}
	start := strings.LastIndex(lower[:marker], "<div")
	if start < 0 {
		return "", fmt.Errorf("could not identify the provider meeting section")
	}
	end := strings.LastIndex(lower, "</body>")
	if end < start {
		return "", fmt.Errorf("existing meeting body is malformed")
	}
	meetingHTML := existing[start:end]
	userHTML := replacement
	if !replacementHTML {
		userHTML = strings.ReplaceAll(html.EscapeString(replacement), "\n", "<br>\n")
	}
	return "<html><body>" + userHTML + meetingHTML + "</body></html>", nil
}

func (c *Client) DeleteEvent(ctx context.Context, target, eventID string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(eventID, "event ID"); err != nil {
		return err
	}
	if err := c.ensureEventChangeMaySend(ctx, target, eventID); err != nil {
		return err
	}
	err := c.targetUser(target).Events().ByEventId(eventID).Delete(ctx, nil)
	if err != nil {
		return mailboxError("deleting event", target, calendarGrantHint, err)
	}
	return nil
}

// ensureEventChangeMaySend refuses, under --no-send, changing or deleting an
// event unless the lookup shows it notifies no one: a copy of someone else's
// meeting, or a single event the mailbox organizes with no attendees. A series
// is refused, since an occurrence changed on its own may have attendees the
// series lacks. Anything the lookup leaves unclear is refused too.
//
// Someone could add attendees between this lookup and the change. Graph offers
// no precondition that would close that gap, and it needs a concurrent edit in
// another client, so it is accepted.
func (c *Client) ensureEventChangeMaySend(ctx context.Context, target, eventID string) error {
	if !c.noSend {
		return nil
	}
	refuse := func(why string) error { return fmt.Errorf("%w: %s", ErrNoSend, why) }
	event, err := c.targetUser(target).Events().ByEventId(eventID).Get(ctx, &users.ItemEventsEventItemRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemEventsEventItemRequestBuilderGetQueryParameters{
			Select: []string{"isOrganizer", "attendees", "type"},
		},
	})
	switch {
	case err != nil:
		return fmt.Errorf("%w: could not check whether the event notifies anyone: %w", ErrNoSend, err)
	case event == nil || event.GetIsOrganizer() == nil:
		return refuse("could not tell who organizes the event")
	case !*event.GetIsOrganizer():
		return nil
	case event.GetTypeEscaped() == nil:
		return refuse("could not tell whether the event is part of a series")
	case *event.GetTypeEscaped() == models.SERIESMASTER_EVENTTYPE:
		return refuse("the event is a recurring series, whose occurrences may have attendees")
	case event.GetAttendees() == nil:
		return refuse("could not tell whether the event has attendees")
	case len(event.GetAttendees()) > 0:
		return refuse("the event has attendees, who would be notified")
	}
	return nil
}

func (c *Client) RespondToEvent(ctx context.Context, target, eventID, response string) error {
	if err := c.ensureMaySend(); err != nil {
		return err
	}
	if err := validateID(eventID, "event ID"); err != nil {
		return err
	}
	event := c.targetUser(target).Events().ByEventId(eventID)
	var err error
	switch response {
	case "accept":
		err = event.Accept().Post(ctx, users.NewItemEventsItemAcceptPostRequestBody(), nil)
	case "decline":
		err = event.Decline().Post(ctx, users.NewItemEventsItemDeclinePostRequestBody(), nil)
	case "tentative":
		err = event.TentativelyAccept().Post(ctx, users.NewItemEventsItemTentativelyAcceptPostRequestBody(), nil)
	default:
		return fmt.Errorf("invalid response: %q (must be accept, decline, or tentative)", response)
	}
	if err != nil && target != "" {
		return sharedMailboxItemError("responding to event", target, calendarGrantHint, err)
	}
	return err
}

// ListCalendars returns calendars from the target mailbox, or the signed-in
// user's mailbox when target is empty. See ListEvents for scope requirements.
func (c *Client) ListCalendars(ctx context.Context, target string) ([]CalendarInfo, error) {
	resp, err := c.targetUser(target).Calendars().Get(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("listing calendars: %w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("listing calendars: %w", errNilResponse)
	}

	calendars := make([]CalendarInfo, 0, len(resp.GetValue()))
	for _, cal := range resp.GetValue() {
		ci := CalendarInfo{}
		if cal.GetId() != nil {
			ci.ID = *cal.GetId()
		}
		if cal.GetName() != nil {
			ci.Name = *cal.GetName()
		}
		if cal.GetColor() != nil {
			ci.Color = cal.GetColor().String()
		}
		if cal.GetOwner() != nil && cal.GetOwner().GetAddress() != nil {
			ci.Owner = *cal.GetOwner().GetAddress()
		}
		calendars = append(calendars, ci)
	}
	return calendars, nil
}

func convertEvent(e models.Eventable) CalendarEvent {
	ev := CalendarEvent{}
	ev.OriginalStartTimeZone = derefStr(e.GetOriginalStartTimeZone())
	ev.OriginalEndTimeZone = derefStr(e.GetOriginalEndTimeZone())
	if e.GetId() != nil {
		ev.ID = *e.GetId()
	}
	if e.GetSubject() != nil {
		ev.Subject = *e.GetSubject()
	}
	if e.GetStart() != nil && e.GetStart().GetDateTime() != nil {
		ev.Start = normalizeGraphUTC(*e.GetStart().GetDateTime())
		ev.StartTimeZone = derefStr(e.GetStart().GetTimeZone())
	}
	if e.GetEnd() != nil && e.GetEnd().GetDateTime() != nil {
		ev.End = normalizeGraphUTC(*e.GetEnd().GetDateTime())
		ev.EndTimeZone = derefStr(e.GetEnd().GetTimeZone())
	}
	if e.GetLocation() != nil && e.GetLocation().GetDisplayName() != nil {
		ev.Location = *e.GetLocation().GetDisplayName()
	}
	if e.GetOrganizer() != nil && e.GetOrganizer().GetEmailAddress() != nil && e.GetOrganizer().GetEmailAddress().GetAddress() != nil {
		ev.Organizer = *e.GetOrganizer().GetEmailAddress().GetAddress()
	}
	if e.GetAttendees() != nil {
		for _, a := range e.GetAttendees() {
			if a.GetEmailAddress() != nil && a.GetEmailAddress().GetAddress() != nil {
				ev.Attendees = append(ev.Attendees, *a.GetEmailAddress().GetAddress())
			}
			d := AttendeeDetails{}
			if a.GetEmailAddress() != nil {
				d.Name = derefStr(a.GetEmailAddress().GetName())
				d.Address = derefStr(a.GetEmailAddress().GetAddress())
			}
			if a.GetTypeEscaped() != nil {
				d.Type = a.GetTypeEscaped().String()
			}
			if a.GetStatus() != nil {
				if a.GetStatus().GetResponse() != nil {
					d.Response = a.GetStatus().GetResponse().String()
				}
				if a.GetStatus().GetTime() != nil {
					d.ResponseTime = a.GetStatus().GetTime().Format(time.RFC3339)
				}
			}
			ev.AttendeeDetails = append(ev.AttendeeDetails, d)
		}
	}
	if s := e.GetResponseStatus(); s != nil {
		ev.ResponseStatus = &EventResponseStatus{}
		if s.GetResponse() != nil {
			ev.ResponseStatus.Response = s.GetResponse().String()
		}
		if s.GetTime() != nil {
			ev.ResponseStatus.Time = s.GetTime().Format(time.RFC3339)
		}
	}
	if e.GetIsAllDay() != nil {
		ev.IsAllDay = *e.GetIsAllDay()
	}
	if e.GetIsOnlineMeeting() != nil {
		ev.IsOnline = *e.GetIsOnlineMeeting()
	}
	if e.GetOnlineMeetingUrl() != nil {
		ev.OnlineURL = *e.GetOnlineMeetingUrl()
	}
	if e.GetShowAs() != nil {
		ev.Status = e.GetShowAs().String()
	}
	if e.GetBodyPreview() != nil {
		ev.BodyPreview = *e.GetBodyPreview()
	}
	if e.GetBody() != nil {
		if e.GetBody().GetContent() != nil {
			ev.Body = *e.GetBody().GetContent()
		}
		if e.GetBody().GetContentType() != nil {
			ev.BodyType = e.GetBody().GetContentType().String()
		}
	}
	if e.GetICalUId() != nil {
		ev.ICalUID = *e.GetICalUId()
	}
	if e.GetChangeKey() != nil {
		ev.ChangeKey = *e.GetChangeKey()
	}
	if e.GetCreatedDateTime() != nil {
		ev.CreatedAt = e.GetCreatedDateTime().Format(time.RFC3339)
	}
	if e.GetLastModifiedDateTime() != nil {
		ev.ModifiedAt = e.GetLastModifiedDateTime().Format(time.RFC3339)
	}
	if e.GetTypeEscaped() != nil {
		ev.EventType = e.GetTypeEscaped().String()
	}
	if e.GetSeriesMasterId() != nil {
		ev.SeriesMasterID = *e.GetSeriesMasterId()
	}
	if e.GetOriginalStart() != nil {
		ev.OriginalStart = e.GetOriginalStart().Format(time.RFC3339)
	}
	if e.GetIsCancelled() != nil {
		ev.IsCancelled = *e.GetIsCancelled()
	}
	if e.GetIsReminderOn() != nil {
		v := *e.GetIsReminderOn()
		ev.IsReminderOn = &v
	}
	if e.GetReminderMinutesBeforeStart() != nil {
		v := *e.GetReminderMinutesBeforeStart()
		ev.ReminderMinutes = &v
	}
	if e.GetTransactionId() != nil {
		ev.TransactionID = *e.GetTransactionId()
	}
	if e.GetRecurrence() != nil {
		ev.Recurrence = formatRecurrence(e.GetRecurrence())
		ev.RecurrenceDetails = convertRecurrenceDetails(e.GetRecurrence())
	}
	return ev
}

func convertRecurrenceDetails(r models.PatternedRecurrenceable) *RecurrenceDetails {
	d := &RecurrenceDetails{}
	if p := r.GetPattern(); p != nil {
		if p.GetTypeEscaped() != nil {
			d.PatternType = p.GetTypeEscaped().String()
		}
		if p.GetInterval() != nil {
			d.Interval = *p.GetInterval()
		}
		for _, day := range p.GetDaysOfWeek() {
			d.DaysOfWeek = append(d.DaysOfWeek, day.String())
		}
		if p.GetDayOfMonth() != nil {
			d.DayOfMonth = *p.GetDayOfMonth()
		}
		if p.GetMonth() != nil {
			d.Month = *p.GetMonth()
		}
		if p.GetIndex() != nil {
			d.Index = p.GetIndex().String()
		}
	}
	if rr := r.GetRangeEscaped(); rr != nil {
		if rr.GetRecurrenceTimeZone() != nil {
			d.TimeZone = *rr.GetRecurrenceTimeZone()
		}
		if rr.GetTypeEscaped() != nil {
			d.RangeType = rr.GetTypeEscaped().String()
		}
		if rr.GetStartDate() != nil {
			d.StartDate = rr.GetStartDate().String()
		}
		if rr.GetEndDate() != nil {
			d.EndDate = rr.GetEndDate().String()
		}
		if rr.GetNumberOfOccurrences() != nil {
			d.NumberOfOccurrences = *rr.GetNumberOfOccurrences()
		}
	}
	return d
}

// buildRecurrence creates a PatternedRecurrence from a simple recurrence string.
func buildRecurrence(recurrence string, start time.Time) (models.PatternedRecurrenceable, error) {
	rec := models.NewPatternedRecurrence()
	pattern := models.NewRecurrencePattern()
	interval := int32(1)
	pattern.SetInterval(&interval)

	switch recurrence {
	case "daily":
		patType := models.DAILY_RECURRENCEPATTERNTYPE
		pattern.SetTypeEscaped(&patType)
	case "weekdays":
		patType := models.WEEKLY_RECURRENCEPATTERNTYPE
		pattern.SetTypeEscaped(&patType)
		pattern.SetDaysOfWeek([]models.DayOfWeek{
			models.MONDAY_DAYOFWEEK, models.TUESDAY_DAYOFWEEK,
			models.WEDNESDAY_DAYOFWEEK, models.THURSDAY_DAYOFWEEK,
			models.FRIDAY_DAYOFWEEK,
		})
	case "weekly":
		patType := models.WEEKLY_RECURRENCEPATTERNTYPE
		pattern.SetTypeEscaped(&patType)
		dow := dayOfWeekFromTime(start)
		pattern.SetDaysOfWeek([]models.DayOfWeek{dow})
	case "monthly":
		patType := models.ABSOLUTEMONTHLY_RECURRENCEPATTERNTYPE
		pattern.SetTypeEscaped(&patType)
		day := int32(start.Day())
		pattern.SetDayOfMonth(&day)
	case "yearly":
		patType := models.ABSOLUTEYEARLY_RECURRENCEPATTERNTYPE
		pattern.SetTypeEscaped(&patType)
		day := int32(start.Day())
		pattern.SetDayOfMonth(&day)
		month := int32(start.Month())
		pattern.SetMonth(&month)
	default:
		return nil, fmt.Errorf("invalid recurrence %q: use daily, weekdays, weekly, monthly, or yearly", recurrence)
	}

	rec.SetPattern(pattern)

	// Set range: no end date (recur forever)
	recRange := models.NewRecurrenceRange()
	rangeType := models.NOEND_RECURRENCERANGETYPE
	recRange.SetTypeEscaped(&rangeType)
	startDate := serialization.NewDateOnly(start)
	recRange.SetStartDate(startDate)
	rec.SetRangeEscaped(recRange)

	return rec, nil
}

func dayOfWeekFromTime(t time.Time) models.DayOfWeek {
	switch t.Weekday() {
	case time.Sunday:
		return models.SUNDAY_DAYOFWEEK
	case time.Monday:
		return models.MONDAY_DAYOFWEEK
	case time.Tuesday:
		return models.TUESDAY_DAYOFWEEK
	case time.Wednesday:
		return models.WEDNESDAY_DAYOFWEEK
	case time.Thursday:
		return models.THURSDAY_DAYOFWEEK
	case time.Friday:
		return models.FRIDAY_DAYOFWEEK
	case time.Saturday:
		return models.SATURDAY_DAYOFWEEK
	default:
		// time.Weekday is only Sunday..Saturday; keep default for the compiler.
		return models.SATURDAY_DAYOFWEEK
	}
}

// formatRecurrence converts a recurrence pattern to a human-readable string.
func formatRecurrence(r models.PatternedRecurrenceable) string {
	if r.GetPattern() == nil {
		return ""
	}
	p := r.GetPattern()
	if p.GetTypeEscaped() == nil {
		return ""
	}

	interval := int32(1)
	if p.GetInterval() != nil {
		interval = *p.GetInterval()
	}

	switch *p.GetTypeEscaped() {
	case models.DAILY_RECURRENCEPATTERNTYPE:
		if interval == 1 {
			return "Daily"
		}
		return fmt.Sprintf("Every %d days", interval)
	case models.WEEKLY_RECURRENCEPATTERNTYPE:
		days := formatDaysOfWeek(p.GetDaysOfWeek())
		if interval == 1 {
			return fmt.Sprintf("Weekly on %s", days)
		}
		return fmt.Sprintf("Every %d weeks on %s", interval, days)
	case models.ABSOLUTEMONTHLY_RECURRENCEPATTERNTYPE:
		day := int32(1)
		if p.GetDayOfMonth() != nil {
			day = *p.GetDayOfMonth()
		}
		if interval == 1 {
			return fmt.Sprintf("Monthly on day %d", day)
		}
		return fmt.Sprintf("Every %d months on day %d", interval, day)
	case models.RELATIVEMONTHLY_RECURRENCEPATTERNTYPE:
		days := formatDaysOfWeek(p.GetDaysOfWeek())
		if interval == 1 {
			return fmt.Sprintf("Monthly on %s", days)
		}
		return fmt.Sprintf("Every %d months on %s", interval, days)
	case models.ABSOLUTEYEARLY_RECURRENCEPATTERNTYPE:
		day := int32(1)
		if p.GetDayOfMonth() != nil {
			day = *p.GetDayOfMonth()
		}
		if interval == 1 {
			return fmt.Sprintf("Yearly on day %d", day)
		}
		return fmt.Sprintf("Every %d years on day %d", interval, day)
	case models.RELATIVEYEARLY_RECURRENCEPATTERNTYPE:
		days := formatDaysOfWeek(p.GetDaysOfWeek())
		if interval == 1 {
			return fmt.Sprintf("Yearly on %s", days)
		}
		return fmt.Sprintf("Every %d years on %s", interval, days)
	default:
		return "Recurring"
	}
}

func formatDaysOfWeek(days []models.DayOfWeek) string {
	if len(days) == 0 {
		return ""
	}
	names := make([]string, 0, len(days))
	for _, d := range days {
		names = append(names, dayNameTitle.String(d.String()))
	}
	return strings.Join(names, ", ")
}

// ListCalendarView returns expanded occurrences (including recurring) in a date range.
// ListCalendarView is an alias for ListEvents (which already calls the
// calendarView endpoint and expands recurrences). Kept for caller clarity.
func (c *Client) ListCalendarView(ctx context.Context, target string, startTime, endTime time.Time, calendarID string, top int32, preference BodyPreference) ([]CalendarEvent, error) {
	return c.ListEvents(ctx, target, startTime, endTime, calendarID, top, preference)
}

// MeetingTimeSuggestion represents a suggested meeting time
type MeetingTimeSuggestion struct {
	Start                  string                     `json:"start"`
	End                    string                     `json:"end"`
	Confidence             float64                    `json:"confidence"`
	OrganizerAvailability  string                     `json:"organizerAvailability"`
	AttendeeAvailabilities []AttendeeAvailabilityInfo `json:"attendeeAvailabilities,omitempty"`
}

// AttendeeAvailabilityInfo represents an attendee's availability for a time slot
type AttendeeAvailabilityInfo struct {
	Email        string `json:"email"`
	Availability string `json:"availability"`
}

// FindMeetingTimes finds available meeting times for the given attendees
func (c *Client) FindMeetingTimes(ctx context.Context, attendees []string, start, end time.Time, durationMinutes int32) ([]MeetingTimeSuggestion, error) {
	for _, email := range attendees {
		if err := ValidateEmail(email); err != nil {
			return nil, fmt.Errorf("invalid attendee email: %w", err)
		}
	}

	body := users.NewItemFindMeetingTimesPostRequestBody()

	// Set attendees
	attList := make([]models.AttendeeBaseable, 0, len(attendees))
	for _, email := range attendees {
		att := models.NewAttendeeBase()
		addr := models.NewEmailAddress()
		e := email
		addr.SetAddress(&e)
		att.SetEmailAddress(addr)
		required := models.REQUIRED_ATTENDEETYPE
		att.SetTypeEscaped(&required)
		attList = append(attList, att)
	}
	body.SetAttendees(attList)

	// Set time constraint
	tc := models.NewTimeConstraint()
	slot := models.NewTimeSlot()
	startDt := models.NewDateTimeTimeZone()
	startStr := start.UTC().Format("2006-01-02T15:04:05")
	utc := graphTimeZoneUTC
	startDt.SetDateTime(&startStr)
	startDt.SetTimeZone(&utc)
	slot.SetStart(startDt)

	endDt := models.NewDateTimeTimeZone()
	endStr := end.UTC().Format("2006-01-02T15:04:05")
	endDt.SetDateTime(&endStr)
	endDt.SetTimeZone(&utc)
	slot.SetEnd(endDt)

	tc.SetTimeSlots([]models.TimeSlotable{slot})
	body.SetTimeConstraint(tc)

	// Set duration
	duration := serialization.NewDuration(0, 0, 0, 0, int(durationMinutes), 0, 0)
	body.SetMeetingDuration(duration)

	resp, err := c.inner.Me().FindMeetingTimes().Post(ctx, body, nil)
	if err != nil {
		return nil, enterpriseError("finding meeting times", err)
	}

	// Check if the API returned a reason for no suggestions
	if resp.GetEmptySuggestionsReason() != nil && *resp.GetEmptySuggestionsReason() != "" {
		return nil, fmt.Errorf("no meeting times available: %s", *resp.GetEmptySuggestionsReason())
	}

	suggestions := make([]MeetingTimeSuggestion, 0, len(resp.GetMeetingTimeSuggestions()))
	for _, s := range resp.GetMeetingTimeSuggestions() {
		suggestion := MeetingTimeSuggestion{}
		if s.GetConfidence() != nil {
			suggestion.Confidence = *s.GetConfidence()
		}
		if s.GetOrganizerAvailability() != nil {
			suggestion.OrganizerAvailability = s.GetOrganizerAvailability().String()
		}
		if ts := s.GetMeetingTimeSlot(); ts != nil {
			if ts.GetStart() != nil && ts.GetStart().GetDateTime() != nil {
				suggestion.Start = normalizeGraphUTC(*ts.GetStart().GetDateTime())
			}
			if ts.GetEnd() != nil && ts.GetEnd().GetDateTime() != nil {
				suggestion.End = normalizeGraphUTC(*ts.GetEnd().GetDateTime())
			}
		}
		for _, a := range s.GetAttendeeAvailability() {
			ai := AttendeeAvailabilityInfo{}
			if a.GetAvailability() != nil {
				ai.Availability = a.GetAvailability().String()
			}
			if a.GetAttendee() != nil && a.GetAttendee().GetEmailAddress() != nil && a.GetAttendee().GetEmailAddress().GetAddress() != nil {
				ai.Email = *a.GetAttendee().GetEmailAddress().GetAddress()
			}
			suggestion.AttendeeAvailabilities = append(suggestion.AttendeeAvailabilities, ai)
		}
		suggestions = append(suggestions, suggestion)
	}
	return suggestions, nil
}
