package graphapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	absauth "github.com/microsoft/kiota-abstractions-go/authentication"
	"github.com/microsoft/kiota-abstractions-go/serialization"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/users"
)

var (
	errNilMailFolderResponse = errors.New("graph returned no mail folder response")
	errNilMessageResponse    = errors.New("graph returned no message response")
)

// allowedOrderBy is the set of valid $orderby field values.
var allowedOrderBy = map[string]bool{
	"receivedDateTime desc":          true,
	"receivedDateTime asc":           true,
	"receivedDateTime":               true,
	"subject desc":                   true,
	"subject asc":                    true,
	"subject":                        true,
	"from/emailAddress/address desc": true,
	"from/emailAddress/address asc":  true,
	"from/emailAddress/address":      true,
}

// safeEmailPattern validates basic email format, including apostrophes and #EXT# guest UPNs.
var safeEmailPattern = regexp.MustCompile(`^[a-zA-Z0-9._%+\-'#]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

// maxAttachmentBytes is the hard limit for attachment downloads (50 MB).
// Applied in the API layer so oversized content is rejected before reaching callers.
const maxAttachmentBytes = 50 << 20

// MaxSendMailRequestBytes is Microsoft Graph's ~4 MB limit on the serialized
// JSON sendMail request body (4 MiB), including base64-encoded attachments
// and message/JSON overhead.
const MaxSendMailRequestBytes = 4 << 20

// allowedSelectFields is the set of valid $select field names for messages.
var allowedSelectFields = map[string]bool{
	"id": true, "subject": true, "from": true, "toRecipients": true,
	"ccRecipients": true, "bccRecipients": true, "receivedDateTime": true,
	"isRead": true, "hasAttachments": true, "bodyPreview": true, "body": true,
	"importance": true, "conversationId": true, "parentFolderId": true,
	"sender": true, "replyTo": true, "flag": true, "categories": true,
	"internetMessageId": true, "createdDateTime": true, "lastModifiedDateTime": true,
}

// MailMessage is a simplified mail message for output
type MailMessage struct {
	ID                string            `json:"id"`
	ParentFolderID    string            `json:"parentFolderId,omitempty"`
	ChangeKey         string            `json:"changeKey,omitempty"`
	Subject           string            `json:"subject" untrusted:"true"`
	From              string            `json:"from" untrusted:"true"`
	To                []string          `json:"to" untrusted:"true"`
	Cc                []string          `json:"cc" untrusted:"true"`
	Bcc               []string          `json:"bcc" untrusted:"true"`
	ReplyTo           []string          `json:"replyTo" untrusted:"true"`
	ReceivedAt        string            `json:"receivedDateTime"`
	IsRead            bool              `json:"isRead"`
	HasAttachments    bool              `json:"hasAttachments"`
	BodyPreview       string            `json:"bodyPreview,omitempty" untrusted:"true" concise:"omit"`
	Body              string            `json:"body,omitempty" untrusted:"true" concise:"omit"`
	BodyType          string            `json:"bodyType,omitempty"`
	Categories        []string          `json:"categories,omitempty"`
	ConversationID    string            `json:"conversationId,omitempty"`
	Flag              *MailFollowupFlag `json:"flag,omitempty"`
	InternetMessageID string            `json:"internetMessageId,omitempty" untrusted:"true"` // sender-supplied Message-ID header
	CreatedAt         string            `json:"createdDateTime,omitempty"`
	ModifiedAt        string            `json:"lastModifiedDateTime,omitempty"`
}

// MailFollowupFlag is the stable output shape for a provider follow-up flag.
type MailFollowupFlag struct {
	Status string `json:"status"`
}

// messageDetailSelect is the $select field set for a full single message (used by
// GetMessage and the batch fetch) — includes the body and conversation id.
var messageDetailSelect = []string{
	"id", "subject", "from", "toRecipients", "ccRecipients", "bccRecipients", "replyTo",
	"receivedDateTime", "isRead", "hasAttachments", "body", "bodyPreview", "conversationId",
	"parentFolderId", "changeKey", "flag", "categories", "internetMessageId", "createdDateTime", "lastModifiedDateTime",
}

// MailFolder is a simplified folder representation
type MailFolder struct {
	ID               string `json:"id"`
	WellKnownName    string `json:"wellKnownName,omitempty"`
	DisplayName      string `json:"displayName" untrusted:"true"`
	TotalCount       int32  `json:"totalItemCount"`
	UnreadCount      int32  `json:"unreadItemCount"`
	ChildFolderCount int32  `json:"childFolderCount"`
	ParentFolderID   string `json:"parentFolderId,omitempty"`
}

// protectedWellKnownMailFolders is the canonical folder set used by guarded
// mailbox moves. Each value is resolved through Graph's well-known-name route;
// display names are never interpreted as identity.
var protectedWellKnownMailFolders = map[string]bool{
	"archive":      true,
	"deleteditems": true,
	"inbox":        true,
	"junkemail":    true,
}

// MoveMessageReceipt is the stable provider-success result returned after
// Graph has created the destination message.
type MoveMessageReceipt struct {
	SourceID string `json:"sourceId"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Code     string `json:"code"`
}

// ListMessagesOptions for filtering messages
type ListMessagesOptions struct {
	FolderID string
	Top      int32
	Filter   string
	OrderBy  string
	Search   string
	Select   []string
}

// ListMessages returns messages from the target mailbox, or the signed-in user's
// mailbox when target is empty. Targeting another mailbox requires the calling
// token to carry the Mail.Read.Shared scope claim and the calling user to have
// Full Access delegation on the target mailbox in Exchange.
func (c *Client) ListMessages(ctx context.Context, target string, opts *ListMessagesOptions) ([]MailMessage, error) {
	if opts == nil {
		opts = &ListMessagesOptions{}
	}
	top := clampTop(opts.Top)

	hasInferenceClassification := strings.Contains(opts.Filter, "inferenceClassification")
	if opts.OrderBy != "" && hasInferenceClassification {
		return nil, fmt.Errorf("cannot combine orderBy with inferenceClassification filter")
	}
	orderBy := opts.OrderBy
	if orderBy == "" {
		orderBy = "receivedDateTime desc"
	}
	if !allowedOrderBy[orderBy] {
		return nil, fmt.Errorf("invalid orderBy value: %q", orderBy)
	}

	queryParams := &users.ItemMessagesRequestBuilderGetQueryParameters{
		Top: &top,
	}
	// Microsoft Graph does not support $orderBy combined with $search, an
	// inferenceClassification filter, or a conversationId filter ("restriction or
	// sort order is too complex"). Explicit classification ordering is rejected
	// above; search and conversation callers retain their existing semantics.
	skipOrderBy := opts.Search != "" || hasInferenceClassification || strings.Contains(opts.Filter, "conversationId")
	if !skipOrderBy {
		queryParams.Orderby = []string{orderBy}
	}
	if opts.Filter != "" {
		queryParams.Filter = &opts.Filter
	}
	if opts.Search != "" {
		queryParams.Search = &opts.Search
	}
	if len(opts.Select) > 0 {
		for _, f := range opts.Select {
			if !allowedSelectFields[f] {
				return nil, fmt.Errorf("invalid select field: %q", f)
			}
		}
		queryParams.Select = append([]string(nil), opts.Select...)
	} else {
		queryParams.Select = []string{
			"id", "subject", "from", "toRecipients", "ccRecipients",
			"bccRecipients", "replyTo", "receivedDateTime", "isRead",
			"hasAttachments", "bodyPreview", "categories", "conversationId",
			"internetMessageId", "createdDateTime", "lastModifiedDateTime",
		}
	}

	if opts.FolderID != "" {
		if err := validateID(opts.FolderID, "folder ID"); err != nil {
			return nil, err
		}
		folderQueryParams := &users.ItemMailFoldersItemMessagesRequestBuilderGetQueryParameters{
			Top:    &top,
			Select: queryParams.Select,
		}
		if !skipOrderBy {
			folderQueryParams.Orderby = []string{orderBy}
		}
		if opts.Filter != "" {
			folderQueryParams.Filter = &opts.Filter
		}
		if opts.Search != "" {
			folderQueryParams.Search = &opts.Search
		}
		messages, err := collectMessagePages(ctx, top,
			func(ctx context.Context, pageTop int32) (messagePage, error) {
				folderQueryParams.Top = &pageTop
				resp, err := c.targetUser(target).MailFolders().ByMailFolderId(opts.FolderID).Messages().Get(ctx, &users.ItemMailFoldersItemMessagesRequestBuilderGetRequestConfiguration{
					Headers:         c.messageIDHeaders(nil),
					QueryParameters: folderQueryParams,
				})
				if err != nil {
					return messagePage{}, err
				}
				if resp == nil {
					return messagePage{}, errNilMessageResponse
				}
				return messagePage{Values: resp.GetValue(), NextLink: derefStr(resp.GetOdataNextLink())}, nil
			},
			func(ctx context.Context, nextLink string, _ int32) (messagePage, error) {
				if err := validateGraphContinuation(nextLink, graphContinuationScope{
					host:           defaultGraphAPIHost,
					collectionPath: graphUserCollectionPath(target, "mailFolders/"+url.PathEscape(opts.FolderID)+"/messages"),
				}); err != nil {
					return messagePage{}, err
				}
				resp, err := users.NewItemMailFoldersItemMessagesRequestBuilder(nextLink, c.inner.GetAdapter()).Get(ctx, &users.ItemMailFoldersItemMessagesRequestBuilderGetRequestConfiguration{
					Headers: c.messageIDHeaders(nil),
				})
				if err != nil {
					return messagePage{}, err
				}
				if resp == nil {
					return messagePage{}, errNilMessageResponse
				}
				return messagePage{Values: resp.GetValue(), NextLink: derefStr(resp.GetOdataNextLink())}, nil
			},
		)
		if err != nil {
			return nil, fmt.Errorf("listing messages: %w", err)
		}
		result := make([]MailMessage, 0, len(messages))
		for _, msg := range messages {
			result = append(result, convertMessage(msg))
		}
		return result, nil
	}

	messages, err := c.collectUserMessagePages(ctx, target, top, false, queryParams)
	if err != nil {
		return nil, fmt.Errorf("listing messages: %w", err)
	}
	result := make([]MailMessage, 0, len(messages))
	for _, msg := range messages {
		result = append(result, convertMessage(msg))
	}
	return result, nil
}

// GetMessage returns a single message from the target mailbox, or the signed-in
// user's mailbox when target is empty. See ListMessages for scope requirements.
func (c *Client) GetMessage(ctx context.Context, target, messageID string, preference MessageBodyPreference) (*MailMessage, error) {
	if err := validateID(messageID, "message ID"); err != nil {
		return nil, err
	}
	headers, options, contract, err := newMessageBodyResponseContract(preference)
	if err != nil {
		return nil, err
	}
	msg, err := c.targetUser(target).Messages().ByMessageId(messageID).Get(ctx, &users.ItemMessagesMessageItemRequestBuilderGetRequestConfiguration{
		Headers: c.messageIDHeaders(headers),
		Options: options,
		QueryParameters: &users.ItemMessagesMessageItemRequestBuilderGetQueryParameters{
			Select: messageDetailSelect,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("getting message: %w", err)
	}
	if err := contract.verify(); err != nil {
		return nil, fmt.Errorf("getting message: %w", err)
	}
	m := convertMessage(msg)
	fillBody(&m, msg)
	if err := verifyMessageBody(&m, preference); err != nil {
		return nil, fmt.Errorf("getting message: %w", err)
	}
	return &m, nil
}

// SendMessageOptions carries the content of an outgoing message. It exists so
// that SendMessage can take a mailbox target without growing an eleventh
// positional parameter.
type SendMessageOptions struct {
	Subject     string
	Body        string
	To          []string
	CC          []string
	BCC         []string
	IsHTML      bool
	Attachments []AttachmentInput
	Importance  string
	ReadReceipt bool
}

// SendMessage sends from the target mailbox, or from the signed-in user's own
// mailbox when target is empty.
//
// Sending as another mailbox needs three grants that are easy to confuse, and
// holding one tells you nothing about the others:
//
//   - the token must carry the Mail.Send.Shared scope claim, requested at login
//     with `--scope Mail.Send.Shared`;
//   - the calling user must hold Send As or Send on Behalf Of on the target
//     mailbox in Exchange; and
//   - the calling user must hold Full Access on it as well.
//
// The third comes with the endpoint. Microsoft requires Full Access for
// /users/{target}/sendMail specifically, over and above the sending delegation:
// https://learn.microsoft.com/en-us/graph/outlook-send-mail-from-other-user
//
// That endpoint is chosen for where it files the sent copy. Posting to
// /users/{target}/sendMail saves it by default in the target's Sent Items, which
// is what a shared mailbox is for; the alternative, /me/sendMail with a from
// address, needs no Full Access but files the copy in the caller's own Sent Items
// where the team cannot see it. Either default can be overridden by mailbox
// configuration, so treat it as the documented default rather than a guarantee.
//
// Before this took a target, a send with --mailbox set silently went out from
// the caller's own address and still reported success, which is the failure
// mode this signature exists to prevent.
// ValidateSendMessage builds and serializes the Graph sendMail request body
// and verifies it fits under MaxSendMailRequestBytes (4 MB).
func (c *Client) ValidateSendMessage(opts *SendMessageOptions) error {
	_, err := c.buildAndValidateSendMailBody(opts)
	return err
}

func (c *Client) buildAndValidateSendMailBody(opts *SendMessageOptions) (users.ItemSendMailPostRequestBodyable, error) {
	if opts == nil {
		return nil, fmt.Errorf("send options are required")
	}
	subject, body := opts.Subject, opts.Body
	msg := models.NewMessage()
	msg.SetSubject(&subject)

	if opts.ReadReceipt {
		readReceipt := true
		msg.SetIsReadReceiptRequested(&readReceipt)
	}

	bodyObj := models.NewItemBody()
	bodyObj.SetContent(&body)
	if opts.IsHTML {
		html := models.HTML_BODYTYPE
		bodyObj.SetContentType(&html)
	} else {
		text := models.TEXT_BODYTYPE
		bodyObj.SetContentType(&text)
	}
	msg.SetBody(bodyObj)

	toR, err := makeRecipients(opts.To)
	if err != nil {
		return nil, fmt.Errorf("invalid to recipient: %w", err)
	}
	msg.SetToRecipients(toR)
	if len(opts.CC) > 0 {
		ccR, err := makeRecipients(opts.CC)
		if err != nil {
			return nil, fmt.Errorf("invalid cc recipient: %w", err)
		}
		msg.SetCcRecipients(ccR)
	}
	if len(opts.BCC) > 0 {
		bccR, err := makeRecipients(opts.BCC)
		if err != nil {
			return nil, fmt.Errorf("invalid bcc recipient: %w", err)
		}
		msg.SetBccRecipients(bccR)
	}

	if len(opts.Attachments) > 0 {
		var totalAttachmentBytes int
		atts := make([]models.Attachmentable, 0, len(opts.Attachments))
		for _, a := range opts.Attachments {
			if len(a.Content) >= MaxInlineAttachmentBytes {
				return nil, fmt.Errorf("attachment %q is %d bytes; inline attachments must be under 3 MB", a.Name, len(a.Content))
			}
			totalAttachmentBytes += len(a.Content)
			if totalAttachmentBytes >= MaxInlineAttachmentBytes {
				return nil, fmt.Errorf("total attachment size is %d bytes; inline attachments must be under 3 MB", totalAttachmentBytes)
			}
			fileAtt := models.NewFileAttachment()
			odataType := "#microsoft.graph.fileAttachment"
			fileAtt.SetOdataType(&odataType)
			name := a.Name
			fileAtt.SetName(&name)
			ct := a.ContentType
			fileAtt.SetContentType(&ct)
			fileAtt.SetContentBytes(a.Content)
			atts = append(atts, fileAtt)
		}
		msg.SetAttachments(atts)
	}

	if opts.Importance != "" {
		var imp models.Importance
		switch opts.Importance {
		case importanceLow:
			imp = models.LOW_IMPORTANCE
		case importanceNormal:
			imp = models.NORMAL_IMPORTANCE
		case importanceHigh:
			imp = models.HIGH_IMPORTANCE
		default:
			return nil, fmt.Errorf("invalid importance: %q (must be low, normal, or high)", opts.Importance)
		}
		msg.SetImportance(&imp)
	}

	sendBody := users.NewItemSendMailPostRequestBody()
	sendBody.SetMessage(msg)
	saveToSent := true
	sendBody.SetSaveToSentItems(&saveToSent)

	payload, err := c.marshalSendMailBody(sendBody)
	if err != nil {
		return nil, err
	}
	if len(payload) >= MaxSendMailRequestBytes {
		return nil, fmt.Errorf("sendMail request is %d bytes; total serialized request (including base64-encoded attachments and message overhead) must be under 4 MB", len(payload))
	}

	return sendBody, nil
}

func (c *Client) serializationWriterFactory() (serialization.SerializationWriterFactory, error) {
	if c != nil && c.inner != nil && c.inner.GetAdapter() != nil {
		if factory := c.inner.GetAdapter().GetSerializationWriterFactory(); factory != nil {
			return factory, nil
		}
	}
	adapter, err := msgraphsdk.NewGraphRequestAdapterWithParseNodeFactoryAndSerializationWriterFactoryAndHttpClient(
		&absauth.AnonymousAuthenticationProvider{}, nil, nil, &http.Client{},
	)
	if err != nil {
		return nil, fmt.Errorf("initializing JSON serializer: %w", err)
	}
	return adapter.GetSerializationWriterFactory(), nil
}

func (c *Client) marshalSendMailBody(sendBody serialization.Parsable) ([]byte, error) {
	factory, err := c.serializationWriterFactory()
	if err != nil {
		return nil, err
	}
	writer, err := factory.GetSerializationWriter("application/json")
	if err != nil {
		return nil, fmt.Errorf("creating JSON serializer: %w", err)
	}
	defer func() { _ = writer.Close() }()

	if err := writer.WriteObjectValue("", sendBody); err != nil {
		return nil, fmt.Errorf("serializing sendMail request: %w", err)
	}
	data, err := writer.GetSerializedContent()
	if err != nil {
		return nil, fmt.Errorf("reading serialized sendMail request: %w", err)
	}
	return data, nil
}

func (c *Client) SendMessage(ctx context.Context, target string, opts *SendMessageOptions) error {
	if err := c.ensureMaySend(); err != nil {
		return err
	}
	sendBody, err := c.buildAndValidateSendMailBody(opts)
	if err != nil {
		return err
	}

	if err := c.targetUser(target).SendMail().Post(ctx, sendBody, nil); err != nil {
		if target != "" {
			return sharedMailboxError("sending message", target, sendGrantHint, err)
		}
		return fmt.Errorf("sending message: %w", err)
	}
	return nil
}

// A missing scope and a missing Exchange delegation are hard to tell apart from
// what Graph returns: often a bare "Access is denied" naming neither, and even
// the clearer ErrorSendAsDenied speaks only to the sending delegation. These
// hints name all three grants so the reader can check the one they have not
// already ruled out.
//
// Full Access is on the list because Microsoft requires it for the endpoint this
// takes, /users/{target}/sendMail, on top of the sending delegation. See "Send
// Outlook messages from another user":
// https://learn.microsoft.com/en-us/graph/outlook-send-mail-from-other-user
const (
	errorSendAsDeniedCode = "ErrorSendAsDenied"
	errorAccessDeniedCode = "ErrorAccessDenied"

	sendGrantHint = "Sending as another mailbox needs three separate grants: the Mail.Send.Shared " +
		"scope (sign in again with --scope Mail.Send.Shared), Send As or Send on Behalf Of on that " +
		"mailbox in Exchange, and Full Access on it. Holding any one of the three implies nothing " +
		"about the others"

	replyIDHint = "Replying and forwarding also read the original from " +
		"that mailbox, so the message ID must be one listed from it: IDs are scoped to a mailbox, " +
		"and an ID taken from your own will not resolve in a shared one"
	delegatedMailboxNotFoundHint = "The target mailbox or item was not found. With delegated access, " +
		"this may mean the mailbox is unavailable or Full Access is missing, or that the ID is stale or " +
		"belongs to another mailbox. Verify Full Access and re-list the message from the target mailbox " +
		"before retrying"
	replyGrantHint = sendGrantHint + ".\n\n" + replyIDHint

	replyDraftGrantHint = "Creating a reply or forward draft in another mailbox needs the Mail.ReadWrite.Shared " +
		"scope (sign in again with --scope Mail.ReadWrite.Shared) and Full Access on that mailbox in " +
		"Exchange. It does not require Mail.Send.Shared, Send As, or Send on Behalf Of because the " +
		"draft is not sent"
	replyDraftIDHint = "Creating a reply or forward draft reads the original from that mailbox, so the message " +
		"ID must be one listed from it: IDs are scoped to a mailbox, and an ID taken from your own " +
		"will not resolve in a shared one"
	draftGrantHint = "Creating or modifying a draft in another mailbox needs the Mail.ReadWrite.Shared " +
		"scope and Full Access on that mailbox in Exchange. It does not require Mail.Send.Shared, " +
		"Send As, or Send on Behalf Of because the draft is not sent"
)

func sharedMailboxError(action, target, hint string, err error) error {
	// graphErrorMessage rather than %w for the text: ODataError.Error() returns
	// only the provider message, so wrapping alone loses the code and the whole
	// failure arrives as prose. Everything downstream — the reader, and the MCP
	// layer's error classification — needs the code to tell a refused send from a
	// stale ID. wrapGraph keeps the original reachable so --json can still report
	// the code and the HTTP status.
	message := graphErrorMessage(err)
	guidance := ""
	if delegatedPermissionRefusal(err, message) {
		guidance = hint
	} else if delegatedMessageNotFound(err, message) {
		guidance = delegatedMailboxNotFoundHint
	}
	format := "%s as %s: %s"
	if guidance != "" {
		return wrapGraph(err, format+"\n\n%s", action, target, message, guidance)
	}
	return wrapGraph(err, format, action, target, message)
}

// sharedMailboxItemError wraps a failure to act on an item inside another
// mailbox, phrased as "<action> in <target>", adding hint on a permission refusal
// and the neutral not-found guidance on a stale or foreign ID.
func sharedMailboxItemError(action, target, hint string, err error) error {
	message := graphErrorMessage(err)
	guidance := ""
	if delegatedPermissionRefusal(err, message) {
		guidance = hint
	} else if delegatedMessageNotFound(err, message) {
		guidance = delegatedMailboxNotFoundHint
	}
	format := "%s in %s: %s"
	if guidance != "" {
		return wrapGraph(err, format+"\n\n%s", action, target, message, guidance)
	}
	return wrapGraph(err, format, action, target, message)
}

// mailboxError wraps a Graph failure from a method that takes a mailbox target.
// For the signed-in user's own mailbox the text is the plain "<action>: <cause>"
// these methods have always returned; for another mailbox it names the mailbox
// and, on a refusal, says what access the operation needs.
func mailboxError(action, target, hint string, err error) error {
	if target == "" {
		return fmt.Errorf("%s: %w", action, err)
	}
	return sharedMailboxItemError(action, target, hint, err)
}

// The grant hints below name a scope only where Microsoft documents one for the
// operation. To Do, mailbox settings, inbox rules and categories are routed to
// the target mailbox all the same, since a refusal from Graph is better than a
// write to the wrong mailbox, but their hints say that access is undocumented.
const (
	organiseGrantHint = "Changing messages in another mailbox needs the Mail.ReadWrite.Shared scope " +
		"(sign in again with --scope Mail.ReadWrite.Shared) and Full Access on that mailbox in " +
		"Exchange. The message ID must be one listed from that mailbox"
	calendarGrantHint = "Changing events in another mailbox's calendar needs the " +
		"Calendars.ReadWrite.Shared scope (sign in again with --scope Calendars.ReadWrite.Shared), reading " +
		"them needs Calendars.Read.Shared, and either needs " +
		"delegate or shared access to that calendar in Exchange. The event ID must be one listed " +
		"from that mailbox"
	contactsGrantHint = "Changing contacts in another mailbox needs the Contacts.ReadWrite.Shared scope " +
		"(sign in again with --scope Contacts.ReadWrite.Shared) and access to that mailbox's contacts " +
		"folder in Exchange. The contact ID must be one listed from that mailbox"
	todoGrantHint = "Microsoft does not document signed-in access to another mailbox's To Do lists. " +
		"The Tasks.ReadWrite.Shared scope exists (sign in again with --scope Tasks.ReadWrite.Shared) " +
		"but no Graph method is published under it, so the request may be refused whatever access " +
		"you hold. List and task IDs must be ones listed from that mailbox"
	mailboxSettingsGrantHint = "Microsoft documents no shared-mailbox scope for mailbox settings, inbox " +
		"rules or categories, so a signed-in user may be refused another mailbox's whatever access " +
		"they hold on it in Exchange"
)

func sharedMailboxDraftError(action, target string, err error) error {
	message := graphErrorMessage(err)
	format := "%s in %s: %s"
	if delegatedPermissionRefusal(err, message) {
		return wrapGraph(err, format+"\n\n%s", action, target, message, draftGrantHint)
	}
	if delegatedMessageNotFound(err, message) {
		return wrapGraph(err, format+"\n\n%s", action, target, message, delegatedMailboxNotFoundHint)
	}
	return wrapGraph(err, format, action, target, message)
}

func sharedMailboxReadError(action, target string, err error) error {
	message := graphErrorMessage(err)
	if target != "" && delegatedMessageNotFound(err, message) {
		return wrapGraph(err, "%s in %s: %s\n\n%s", action, target, message, delegatedMailboxNotFoundHint)
	}
	return wrapGraph(err, "%s: %s", action, message)
}

func delegatedPermissionRefusal(err error, message string) bool {
	code, status := ErrorMetadata(err)
	lower := strings.ToLower(message)
	return code == errorSendAsDeniedCode || code == errorAccessDeniedCode ||
		strings.Contains(lower, "access is denied") ||
		strings.Contains(lower, "forbidden") ||
		(status == 403 && strings.Contains(lower, "denied"))
}

func delegatedMessageNotFound(err error, message string) bool {
	code, status := ErrorMetadata(err)
	lower := strings.ToLower(message)
	return code == "ErrorItemNotFound" || code == "ResourceNotFound" ||
		strings.Contains(lower, "item not found") || status == 404
}

// ReplyOptions carries the content, reply mode and added recipients for a
// reply that is sent at once. Cc and Bcc are added to the recipients Graph
// generates for the reply.
type ReplyOptions struct {
	Body     string
	ReplyAll bool
	IsHTML   bool
	Cc       []string
	Bcc      []string
}

// ReplyMessage replies to a message in the target mailbox, or in the signed-in
// user's own mailbox when target is empty.
//
// The target selects both the mailbox the original is read from and the identity
// the reply is sent as, because a message ID only resolves within the mailbox it
// was listed from. Without a target, an ID belonging to a shared mailbox fails to
// resolve at all, which is why replying from one was previously impossible rather
// than merely mis-attributed.
//
// A reply with added recipients is created as a draft, extended, and sent,
// because the recipients a reply-all generates are known only once Graph has
// created it. That path also needs write access to the mailbox.
func (c *Client) ReplyMessage(ctx context.Context, target, messageID string, opts *ReplyOptions) error {
	if err := c.ensureMaySend(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}
	if opts == nil {
		return fmt.Errorf("reply options are required")
	}
	if len(opts.Cc) > 0 || len(opts.Bcc) > 0 {
		return c.replyThroughDraft(ctx, target, messageID, opts)
	}
	action := "reply"
	if opts.ReplyAll {
		action = "reply all"
	}

	comment := opts.Body
	var err error
	if !opts.IsHTML {
		comment = plainTextHTML(opts.Body)
	}
	if opts.ReplyAll {
		body := users.NewItemMessagesItemReplyAllPostRequestBody()
		if opts.IsHTML {
			body.SetMessage(htmlMessageBody(comment))
		} else {
			body.SetComment(&comment)
		}
		err = c.targetUser(target).Messages().ByMessageId(messageID).ReplyAll().Post(ctx, body, nil)
	} else {
		body := users.NewItemMessagesItemReplyPostRequestBody()
		if opts.IsHTML {
			body.SetMessage(htmlMessageBody(comment))
		} else {
			body.SetComment(&comment)
		}
		err = c.targetUser(target).Messages().ByMessageId(messageID).Reply().Post(ctx, body, nil)
	}
	if err != nil {
		if target != "" {
			return sharedMailboxError(action, target, replyGrantHint, err)
		}
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (c *Client) replyThroughDraft(ctx context.Context, target, messageID string, opts *ReplyOptions) error {
	draft, err := c.CreateReplyDraft(ctx, target, messageID, &CreateReplyDraftOptions{
		replaceBody: opts.IsHTML,
		Body:        opts.Body,
		ReplyAll:    opts.ReplyAll,
		IsHTML:      opts.IsHTML,
		Cc:          opts.Cc,
		Bcc:         opts.Bcc,
	})
	if err != nil {
		return err
	}
	if err := c.SendDraft(ctx, target, draft.ID); err != nil {
		return c.cleanupFailedDraft(ctx, target, draft.ID, replyDraftKind, err)
	}
	return nil
}

func htmlMessageBody(content string) models.Messageable {
	message := models.NewMessage()
	body := models.NewItemBody()
	body.SetContent(&content)
	html := models.HTML_BODYTYPE
	body.SetContentType(&html)
	message.SetBody(body)
	return message
}

const moveGrantHint = "Moving messages in another mailbox needs the Mail.ReadWrite.Shared scope " +
	"(sign in again with --scope Mail.ReadWrite.Shared) and Full Access on that mailbox in " +
	"Exchange. The message ID and destination folder must both belong to that mailbox"

// MoveMessage moves a message inside the target mailbox, or inside the
// signed-in user's own mailbox when target is empty. Message and folder IDs are
// mailbox-scoped, so both must have been resolved from the same target.
func (c *Client) MoveMessage(
	ctx context.Context,
	target, messageID, folderID string,
) (*MoveMessageReceipt, error) {
	if err := c.ensureWritable(); err != nil {
		return nil, err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return nil, err
	}
	if err := validateID(folderID, "folder ID"); err != nil {
		return nil, err
	}
	body := users.NewItemMessagesItemMovePostRequestBody()
	body.SetDestinationId(&folderID)

	moved, err := c.targetUser(target).Messages().ByMessageId(messageID).Move().Post(
		ctx,
		body,
		&users.ItemMessagesItemMoveRequestBuilderPostRequestConfiguration{
			Headers: c.messageIDHeaders(nil),
		},
	)
	if err != nil {
		if target != "" {
			return nil, sharedMailboxItemError("moving message", target, moveGrantHint, err)
		}
		return nil, fmt.Errorf("move message: %w", err)
	}
	if moved == nil || moved.GetId() == nil || *moved.GetId() == "" {
		return nil, fmt.Errorf("move message: %w", errNilMessageResponse)
	}
	return &MoveMessageReceipt{
		SourceID: messageID,
		ID:       *moved.GetId(),
		Status:   "succeeded",
		Code:     "move_succeeded",
	}, nil
}

const deleteGrantHint = "Deleting messages in another mailbox needs the Mail.ReadWrite.Shared scope " +
	"(sign in again with --scope Mail.ReadWrite.Shared) and Full Access on that mailbox in " +
	"Exchange. It does not require Mail.Send.Shared, Send As, or Send on Behalf Of. The message " +
	"ID must be one listed from that mailbox"

// DeleteMessage deletes a message from the target mailbox, or from the signed-in
// user's own mailbox when target is empty.
func (c *Client) DeleteMessage(ctx context.Context, target, messageID string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}
	err := c.targetUser(target).Messages().ByMessageId(messageID).Delete(ctx, nil)
	if err != nil {
		if target != "" {
			return sharedMailboxItemError("deleting message", target, deleteGrantHint, err)
		}
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

// MarkMessage sets the read state of a message in the target mailbox, or in the
// signed-in user's own mailbox when target is empty.
func (c *Client) MarkMessage(ctx context.Context, target, messageID string, isRead bool) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}
	msg := models.NewMessage()
	msg.SetIsRead(&isRead)

	_, err := c.targetUser(target).Messages().ByMessageId(messageID).Patch(ctx, msg, nil)
	if err != nil {
		return mailboxError("updating message", target, organiseGrantHint, err)
	}
	return nil
}

// GetWellKnownMailFolder resolves one guarded move destination by its canonical
// Graph identifier. It intentionally does not infer identity from localized or
// user-editable display names.
func (c *Client) GetWellKnownMailFolder(ctx context.Context, target, name string) (*MailFolder, error) {
	if !protectedWellKnownMailFolders[name] {
		return nil, fmt.Errorf("unsupported well-known mail folder %q", name)
	}
	value, err := c.targetUser(target).MailFolders().ByMailFolderId(name).Get(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("getting well-known folder %s: %w", name, err)
	}
	if value == nil {
		return nil, fmt.Errorf("getting well-known folder %s: %w", name, errNilMailFolderResponse)
	}
	folder := convertMailFolder(value)
	if folder.ID == "" {
		return nil, fmt.Errorf("getting well-known folder %s: missing folder ID", name)
	}
	folder.WellKnownName = name
	return &folder, nil
}

const folderGrantHint = "Creating, renaming or deleting folders in another mailbox needs the " +
	"Mail.ReadWrite.Shared scope (sign in again with --scope Mail.ReadWrite.Shared) and Full Access " +
	"on that mailbox in Exchange. A folder ID must be one listed from that mailbox"

// refuseWellKnownMailFolder rejects a rename or delete addressed to one of the
// protected well-known names, without making a request. The check is on the name
// alone: a folder addressed by its opaque ID is not recognised here and is left
// to Graph.
func refuseWellKnownMailFolder(verb, folderID string) error {
	if protectedWellKnownMailFolders[strings.ToLower(folderID)] {
		return fmt.Errorf("refusing to %s the well-known folder %q", verb, folderID)
	}
	return nil
}

// CreateMailFolder creates a mail folder in the target mailbox, or in the
// signed-in user's own mailbox when target is empty. An empty parentID creates
// the folder at the mailbox root; otherwise it becomes a child of that folder,
// which must belong to the same mailbox.
func (c *Client) CreateMailFolder(ctx context.Context, target, parentID, displayName string) (*MailFolder, error) {
	if err := c.ensureWritable(); err != nil {
		return nil, err
	}
	folder := models.NewMailFolder()
	folder.SetDisplayName(&displayName)

	const action = "creating mail folder"
	var created models.MailFolderable
	var err error
	if parentID == "" {
		created, err = c.targetUser(target).MailFolders().Post(ctx, folder, nil)
	} else {
		if err := validateID(parentID, "parent folder ID"); err != nil {
			return nil, err
		}
		created, err = c.targetUser(target).MailFolders().ByMailFolderId(parentID).ChildFolders().Post(ctx, folder, nil)
	}
	if err != nil {
		return nil, mailboxError(action, target, folderGrantHint, err)
	}
	if created == nil {
		return nil, fmt.Errorf("%s: %w", action, errNilMailFolderResponse)
	}
	result := convertMailFolder(created)
	return &result, nil
}

// RenameMailFolder renames a folder in the target mailbox, or in the signed-in
// user's own mailbox when target is empty.
func (c *Client) RenameMailFolder(ctx context.Context, target, folderID, displayName string) (*MailFolder, error) {
	if err := c.ensureWritable(); err != nil {
		return nil, err
	}
	if err := validateID(folderID, "folder ID"); err != nil {
		return nil, err
	}
	if err := refuseWellKnownMailFolder("rename", folderID); err != nil {
		return nil, err
	}

	folder := models.NewMailFolder()
	folder.SetDisplayName(&displayName)

	const action = "renaming mail folder"
	updated, err := c.targetUser(target).MailFolders().ByMailFolderId(folderID).Patch(ctx, folder, nil)
	if err != nil {
		return nil, mailboxError(action, target, folderGrantHint, err)
	}
	if updated == nil {
		return nil, fmt.Errorf("%s: %w", action, errNilMailFolderResponse)
	}
	result := convertMailFolder(updated)
	return &result, nil
}

// DeleteMailFolder deletes a folder from the target mailbox, or from the
// signed-in user's own mailbox when target is empty.
func (c *Client) DeleteMailFolder(ctx context.Context, target, folderID string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(folderID, "folder ID"); err != nil {
		return err
	}
	if err := refuseWellKnownMailFolder("delete", folderID); err != nil {
		return err
	}
	err := c.targetUser(target).MailFolders().ByMailFolderId(folderID).Delete(ctx, nil)
	if err != nil {
		return mailboxError("deleting mail folder", target, folderGrantHint, err)
	}
	return nil
}

// SearchMessages runs a KQL search against the target mailbox, or the signed-in
// user's mailbox when target is empty. See ListMessages for scope requirements.
func (c *Client) SearchMessages(ctx context.Context, target, query string, top int32) ([]MailMessage, error) {
	// The $search parameter value must be wrapped in double quotes per
	// Graph API requirements. KQL property restrictions (from:, subject:, etc.)
	// and boolean operators (AND, OR, NOT) work inside the quoted string.
	// Escape backslashes and quotes to preserve the query inside the wrapper.
	escaped := strings.ReplaceAll(query, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	search := `"` + escaped + `"`
	return c.ListMessages(ctx, target, &ListMessagesOptions{
		Top:    top,
		Search: search,
	})
}

// attachmentContentID returns the MIME Content-ID that an inline image is
// referenced by from the HTML body (src="cid:..."). Graph exposes it only on
// fileAttachment, not on the attachment base type, so the cast is required.
func attachmentContentID(a models.Attachmentable) string {
	fileAtt, ok := a.(models.FileAttachmentable)
	if !ok {
		return ""
	}
	return derefStr(fileAtt.GetContentId())
}

// Attachment represents a mail attachment
type Attachment struct {
	ID          string `json:"id"`
	Name        string `json:"name" untrusted:"true"`
	ContentType string `json:"contentType"`
	Size        int32  `json:"size"`
	IsInline    bool   `json:"isInline"`
	ContentID   string `json:"contentId"`
	Content     []byte `json:"-"`
}

// AttachmentInput represents an attachment to be sent with a message
type AttachmentInput struct {
	Name        string
	ContentType string
	Content     []byte
}

// attachmentMetadataSelect fetches attachment metadata without contentBytes so
// listing attachments and pre-flight size checks avoid pulling file bodies.
var attachmentMetadataSelect = []string{
	"id",
	"name",
	"contentType",
	"size",
	"isInline",
	"microsoft.graph.fileAttachment/contentId",
}

// DownloadAttachment fetches one attachment from the target mailbox, or from
// the signed-in user's mailbox when target is empty.
//
// Metadata is fetched first without contentBytes so oversized attachments of
// any type are rejected before their bytes are downloaded. A file attachment
// then fetches contentBytes in a second request; an item attachment (an Outlook
// message, event or contact attached whole, as Outlook does when mail is
// forwarded as an attachment) fetches its raw MIME from $value and the returned
// name gains the matching extension. A reference attachment is only a link to
// a cloud file and has nothing to download.
func (c *Client) DownloadAttachment(ctx context.Context, target, messageID, attachmentID string) (*Attachment, error) {
	if err := validateID(messageID, "message ID"); err != nil {
		return nil, err
	}
	if err := validateID(attachmentID, "attachment ID"); err != nil {
		return nil, err
	}
	builder := c.targetUser(target).Messages().ByMessageId(messageID).Attachments().ByAttachmentId(attachmentID)
	metaCfg := &users.ItemMessagesItemAttachmentsAttachmentItemRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMessagesItemAttachmentsAttachmentItemRequestBuilderGetQueryParameters{
			Select: attachmentMetadataSelect,
		},
	}
	resp, err := builder.Get(ctx, metaCfg)
	if err != nil {
		return nil, sharedMailboxReadError("downloading attachment", target, err)
	}
	if resp == nil {
		return nil, fmt.Errorf("downloading attachment: graph returned no attachment")
	}

	att := &Attachment{
		Name:        derefStr(resp.GetName()),
		ContentType: derefStr(resp.GetContentType()),
		IsInline:    resp.GetIsInline() != nil && *resp.GetIsInline(),
		ContentID:   attachmentContentID(resp),
	}
	if resp.GetId() != nil {
		att.ID = *resp.GetId()
	}
	if resp.GetSize() != nil {
		att.Size = *resp.GetSize()
	}

	// ReferenceAttachmentable adds no methods to the attachment base interface,
	// so every attachment satisfies it; only the concrete type tells them apart.
	if _, isRef := resp.(*models.ReferenceAttachment); isRef {
		return nil, fmt.Errorf("attachment %q is a link to a cloud file, not attached content; "+
			"open the link from the message to reach the file", att.Name)
	}
	if int64(att.Size) > maxAttachmentBytes {
		return nil, fmt.Errorf("attachment %q is %d bytes, exceeds %d byte limit", att.Name, att.Size, maxAttachmentBytes)
	}

	switch resp.(type) {
	case models.FileAttachmentable:
		contentCfg := &users.ItemMessagesItemAttachmentsAttachmentItemRequestBuilderGetRequestConfiguration{
			QueryParameters: &users.ItemMessagesItemAttachmentsAttachmentItemRequestBuilderGetQueryParameters{
				Select: []string{"microsoft.graph.fileAttachment/contentBytes"},
			},
		}
		fullResp, err := builder.Get(ctx, contentCfg)
		if err != nil {
			return nil, sharedMailboxReadError("downloading attachment", target, err)
		}
		fileAtt, ok := fullResp.(models.FileAttachmentable)
		if !ok {
			return nil, fmt.Errorf("attachment %q: unexpected response type", att.Name)
		}
		att.Content = fileAtt.GetContentBytes()
	default:
		content, err := c.rawAttachmentContent(ctx, builder.PathParameters)
		if err != nil {
			return nil, sharedMailboxReadError("downloading item attachment", target, err)
		}
		att.Content = content
		att.Name = itemAttachmentFilename(att.Name, content)
	}

	if len(att.Content) > maxAttachmentBytes {
		return nil, fmt.Errorf("attachment %q is %d bytes, exceeds %d byte limit", att.Name, len(att.Content), maxAttachmentBytes)
	}

	return att, nil
}

// GetAttachments lists attachments on a message in the target mailbox, or in
// the signed-in user's mailbox when target is empty.
func (c *Client) GetAttachments(ctx context.Context, target, messageID string) ([]Attachment, error) {
	if err := validateID(messageID, "message ID"); err != nil {
		return nil, err
	}
	cfg := &users.ItemMessagesItemAttachmentsRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMessagesItemAttachmentsRequestBuilderGetQueryParameters{
			Select: attachmentMetadataSelect,
		},
	}
	resp, err := c.targetUser(target).Messages().ByMessageId(messageID).Attachments().Get(ctx, cfg)
	if err != nil {
		return nil, sharedMailboxReadError("getting attachments", target, err)
	}
	if resp == nil {
		return []Attachment{}, nil
	}

	attachments := make([]Attachment, 0, len(resp.GetValue()))
	for _, a := range resp.GetValue() {
		att := Attachment{
			Name:        derefStr(a.GetName()),
			ContentType: derefStr(a.GetContentType()),
			IsInline:    a.GetIsInline() != nil && *a.GetIsInline(),
			ContentID:   attachmentContentID(a),
		}
		if a.GetId() != nil {
			att.ID = *a.GetId()
		}
		if a.GetSize() != nil {
			att.Size = *a.GetSize()
		}
		attachments = append(attachments, att)
	}
	return attachments, nil
}

// FlagMessage sets the follow-up flag status on a message in the target mailbox,
// or in the signed-in user's own mailbox when target is empty.
func (c *Client) FlagMessage(ctx context.Context, target, messageID, flagStatus string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}

	flag := models.NewFollowupFlag()
	var status models.FollowupFlagStatus
	switch flagStatus {
	case "flagged":
		status = models.FLAGGED_FOLLOWUPFLAGSTATUS
	case "complete":
		status = models.COMPLETE_FOLLOWUPFLAGSTATUS
	case "notFlagged":
		status = models.NOTFLAGGED_FOLLOWUPFLAGSTATUS
	default:
		return fmt.Errorf("invalid flag status: %q (must be flagged, complete, or notFlagged)", flagStatus)
	}
	flag.SetFlagStatus(&status)

	msg := models.NewMessage()
	msg.SetFlag(flag)

	_, err := c.targetUser(target).Messages().ByMessageId(messageID).Patch(ctx, msg, nil)
	if err != nil {
		return mailboxError("flagging message", target, organiseGrantHint, err)
	}
	return nil
}

// SetImportance sets the importance level on a message in the target mailbox,
// or in the signed-in user's own mailbox when target is empty.
func (c *Client) SetImportance(ctx context.Context, target, messageID, importance string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}

	var imp models.Importance
	switch importance {
	case importanceLow:
		imp = models.LOW_IMPORTANCE
	case importanceNormal:
		imp = models.NORMAL_IMPORTANCE
	case importanceHigh:
		imp = models.HIGH_IMPORTANCE
	default:
		return fmt.Errorf("invalid importance: %q (must be low, normal, or high)", importance)
	}

	msg := models.NewMessage()
	msg.SetImportance(&imp)

	_, err := c.targetUser(target).Messages().ByMessageId(messageID).Patch(ctx, msg, nil)
	if err != nil {
		return mailboxError("setting importance", target, organiseGrantHint, err)
	}
	return nil
}

// CategorizeMessage sets the categories on a message in the target mailbox, or
// in the signed-in user's own mailbox when target is empty.
func (c *Client) CategorizeMessage(ctx context.Context, target, messageID string, categories []string) error {
	if err := c.ensureWritable(); err != nil {
		return err
	}
	if err := validateID(messageID, "message ID"); err != nil {
		return err
	}

	msg := models.NewMessage()
	msg.SetCategories(categories)

	_, err := c.targetUser(target).Messages().ByMessageId(messageID).Patch(ctx, msg, nil)
	if err != nil {
		return mailboxError("categorizing message", target, organiseGrantHint, err)
	}
	return nil
}

func convertMessage(msg models.Messageable) MailMessage {
	m := MailMessage{
		To:      []string{},
		Cc:      []string{},
		Bcc:     []string{},
		ReplyTo: []string{},
	}
	if msg.GetId() != nil {
		m.ID = *msg.GetId()
	}
	if msg.GetParentFolderId() != nil {
		m.ParentFolderID = *msg.GetParentFolderId()
	}
	if msg.GetChangeKey() != nil {
		m.ChangeKey = *msg.GetChangeKey()
	}
	if msg.GetInternetMessageId() != nil {
		m.InternetMessageID = *msg.GetInternetMessageId()
	}
	if msg.GetCreatedDateTime() != nil {
		m.CreatedAt = msg.GetCreatedDateTime().Format(time.RFC3339)
	}
	if msg.GetLastModifiedDateTime() != nil {
		m.ModifiedAt = msg.GetLastModifiedDateTime().Format(time.RFC3339)
	}
	if msg.GetSubject() != nil {
		m.Subject = *msg.GetSubject()
	}
	if msg.GetFrom() != nil && msg.GetFrom().GetEmailAddress() != nil {
		addr := msg.GetFrom().GetEmailAddress()
		if addr.GetAddress() != nil {
			m.From = *addr.GetAddress()
		}
	}
	m.To = recipientAddresses(msg.GetToRecipients())
	m.Cc = recipientAddresses(msg.GetCcRecipients())
	m.Bcc = recipientAddresses(msg.GetBccRecipients())
	m.ReplyTo = recipientAddresses(msg.GetReplyTo())
	if msg.GetReceivedDateTime() != nil {
		m.ReceivedAt = msg.GetReceivedDateTime().Format("2006-01-02T15:04:05Z")
	}
	if msg.GetIsRead() != nil {
		m.IsRead = *msg.GetIsRead()
	}
	if msg.GetHasAttachments() != nil {
		m.HasAttachments = *msg.GetHasAttachments()
	}
	if msg.GetBodyPreview() != nil {
		m.BodyPreview = *msg.GetBodyPreview()
	}
	if cats := msg.GetCategories(); len(cats) > 0 {
		m.Categories = cats
	}
	if msg.GetConversationId() != nil {
		m.ConversationID = *msg.GetConversationId()
	}
	if flag := msg.GetFlag(); flag != nil && flag.GetFlagStatus() != nil {
		m.Flag = &MailFollowupFlag{Status: flag.GetFlagStatus().String()}
	}
	return m
}

func recipientAddresses(recipients []models.Recipientable) []string {
	result := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		if recipient.GetEmailAddress() != nil &&
			recipient.GetEmailAddress().GetAddress() != nil {
			result = append(
				result,
				*recipient.GetEmailAddress().GetAddress(),
			)
		}
	}
	return result
}

func convertMailFolder(value models.MailFolderable) MailFolder {
	folder := MailFolder{
		DisplayName: derefStr(value.GetDisplayName()),
	}
	if value.GetId() != nil {
		folder.ID = *value.GetId()
	}
	if extra := value.GetAdditionalData(); extra != nil {
		if name, ok := extra["wellKnownName"].(string); ok {
			folder.WellKnownName = name
		}
	}
	if value.GetTotalItemCount() != nil {
		folder.TotalCount = *value.GetTotalItemCount()
	}
	if value.GetUnreadItemCount() != nil {
		folder.UnreadCount = *value.GetUnreadItemCount()
	}
	if value.GetChildFolderCount() != nil {
		folder.ChildFolderCount = *value.GetChildFolderCount()
	}
	if value.GetParentFolderId() != nil {
		folder.ParentFolderID = *value.GetParentFolderId()
	}
	return folder
}

// fillBody copies a message's body content and type into m (convertMessage only
// sets the preview, since list responses don't include the full body).
func fillBody(m *MailMessage, msg models.Messageable) {
	if msg.GetBody() == nil {
		return
	}
	if content := msg.GetBody().GetContent(); content != nil {
		m.Body = *content
	}
	if ct := msg.GetBody().GetContentType(); ct != nil {
		m.BodyType = ct.String()
	}
}

func makeRecipients(emails []string) ([]models.Recipientable, error) {
	recipients := make([]models.Recipientable, 0, len(emails))
	for _, email := range emails {
		if err := ValidateEmail(email); err != nil {
			return nil, err
		}
		r := models.NewRecipient()
		addr := models.NewEmailAddress()
		e := email
		addr.SetAddress(&e)
		r.SetEmailAddress(addr)
		recipients = append(recipients, r)
	}
	return recipients, nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
