# Command reference

All commands accept the global flags shown below. Run `olk <command> --help`
for the exact generated schema.

## Global flags

```text
--json --plain --results-only --select FIELDS --concise
--account EMAIL --mailbox EMAIL --tz IANA_ZONE --timeout SECONDS
--immutable-ids --dry-run --force --verbose
--no-write --no-send --no-input --wrap-untrusted
--enable-commands CSV --enable-commands-exact CSV --disable-commands CSV
```

### Timeouts and retries

A timeout means the outcome is unknown: the request may have reached Microsoft
Graph and the message may have been sent. Before retrying a send, reply, or
forward, verify Sent Items, Drafts, or the recipient mailbox. Blindly retrying
can create duplicate mail.

## Authentication and profile

```bash
olk auth login [--enterprise] [--browser] [--scope SCOPE]
olk auth logout [EMAIL]
olk auth status
olk auth accounts
olk whoami
```

## Mail

```bash
olk mail list [-n N] [--folder ID_OR_PATH] [--from EMAIL] [--unread] [--focused|--other]
olk mail get <ID> [--format full|text|html]
olk mail get <ID> --format eml [--out FILE]
olk mail search <KQL>
olk mail batch <ID> [--id ID ...]
olk mail thread <CONVERSATION_ID>
olk mail delta [--token TOKEN]
olk mail send --to EMAIL --subject SUBJECT --body BODY [--html]
olk mail reply <ID> --body BODY [--reply-all] [--html] [--draft] [--cc EMAIL ...] [--bcc EMAIL ...] [--inline CID=PATH ...]
olk mail reply <ID> --body "Thanks" --draft
olk mail reply <ID> --body '<p>Thanks</p>' --html --draft
olk mail reply <ID> --body '<p>Thanks all</p>' --reply-all --html --draft
olk mail reply <ID> --body '<p><img src="cid:steps"></p>' --html --draft --inline steps=steps.png
olk mail forward <ID> --to EMAIL [--cc EMAIL] [--bcc EMAIL] [--comment COMMENT] [--html] [--draft]
olk mail mark <ID> read|unread
olk mail move <ID> ID_OR_PATH [--mailbox EMAIL]
olk mail delete <ID> --force [--mailbox EMAIL]
olk mail attachments <ID> [--save] [--out DIR] [--attachment-id ID]
olk mail folders list                       # traverses visible child folders
olk mail folders create --name NAME [--parent ID_OR_PATH] [--mailbox EMAIL]
olk mail folders rename ID_OR_PATH --name NAME [--mailbox EMAIL]
olk mail folders delete ID_OR_PATH --force [--mailbox EMAIL]
olk mail drafts list|create|send|delete|attach|update
olk mail drafts create --to EMAIL --subject SUBJECT --body '<img src="cid:logo">' --html --inline logo=logo.png
olk mail flag <ID> flagged|complete|notFlagged
olk mail categorize <ID> --categories NAME [-c NAME ...]
olk mail importance <ID> low|normal|high
olk mail ooo get|set|off
olk mail rules list|create|delete
```

`mail list` defaults to the Inbox when `--folder` is omitted. The `olk inbox`
and `olk ls` shortcuts use the same default; pass `--folder` to list another
folder.

`mail folders create`, `rename` and `delete` act in the `--mailbox` mailbox when
one is given, which needs `Mail.ReadWrite.Shared` and Full Access there. Create
makes a top-level folder unless `--parent` names the containing folder:

```bash
olk mail folders create --mailbox shared@example.com --name "11 Nov" --parent "Inbox/2026"
olk mail folders rename "Inbox/2026/11 Nov" --name "11 November" --mailbox shared@example.com
olk mail folders delete "Inbox/2026/11 November" --force --mailbox shared@example.com
```

`--parent` and the folder argument of rename and delete take a folder ID, a
well-known name such as `inbox`, or a slash-separated display-name path, resolved
in the target mailbox the way `mail move` resolves its destination. A single
display name is not a path; use the folder's ID or its full path. A folder name
cannot contain `/`, because such a folder could not be addressed by path
afterwards. Rename and delete refuse the well-known names `inbox`, `archive`,
`deleteditems` and `junkemail`; a folder addressed by its ID is not checked
against them and is left to Graph. `--dry-run` prints the mailbox and the parent
as typed without contacting Graph, so it does not confirm that the parent exists.

`--mailbox EMAIL` applies to every mailbox-scoped command, not only the ones
shown with it above: `mail mark`, `flag`, `categorize`, `importance`, `rules`,
`categories` and `ooo`, the calendar and contact writes, event attachments, and
all of `todo`. Each sends every request to that mailbox, and a dry run names it.
`people search`, `calendar availability` and `calendar find-times` are the
exceptions; they ask on behalf of the signed-in user. Earlier releases ignored
the flag for most of these commands, so if `OLK_MAILBOX` is exported in your
shell, commands such as `olk todo list` or `olk calendar create` that used to
act on your own mailbox now act on that one. Unset it, or pass `--mailbox ""`,
to work in your own mailbox. See
[authentication](authentication.md) for the scope each family needs, and for the
families Microsoft does not document for another mailbox.

`--dry-run` previews every write in these families and sends no write request.
Earlier releases ignored it for `mail mark`, `mail rules delete`, `mail ooo off`,
`calendar update`, `calendar delete`, `calendar respond`, `contacts update` and
`contacts delete`, and performed the write. `olk version --json` lists
`mailbox.dry-run-all-writes-v1` when the installed build previews all of them.

To edit an existing draft without sending it:

```bash
olk mail drafts attach <DRAFT_ID> report.pdf --mailbox shared@example.com --json
olk mail drafts update <DRAFT_ID> --cc colleague@example.com --mailbox shared@example.com --json
olk mail drafts update <DRAFT_ID> --bcc= --dry-run --json
olk mail drafts update <DRAFT_ID> --subject "Corrected subject" --mailbox shared@example.com --json
```

`attach` uploads one regular file under 3 MB. `update` replaces only the supplied
To, CC or BCC lists; omit a flag to leave that list unchanged, or pass an empty
string to clear it. `--subject` replaces the subject. `--body` (with `--html` for
HTML) replaces the whole body, which on a reply or forward draft includes the
quoted original Outlook generated. To change only the wording above that history
in a reply draft, create a new one from the original message with
`mail reply --draft`, check it, and then delete the old draft. Without `--body`,
the body and reply history are left unchanged.
Both commands honour `--mailbox`, `--no-write`, `--no-send`, `--dry-run`, `--json`
and `--plain`. They check that the message is a draft before editing. Shared
mailbox edits need `Mail.ReadWrite.Shared` and Full Access. JSON receipts include
`id`, `mailbox` (empty for the signed-in user), and `dryRun`, plus `attachment`
or `recipients`, `subject` and `bodyReplaced`. In update receipts, null means
unchanged and [] means clear.
The new commands are CLI-only; the MCP tool allowlist is unchanged.

`mail drafts send` makes the same check before sending, so passing the ID of a
received or sent message fails with "is not a draft" rather than a Graph
not-found error that reads like a missing send permission.

`mail reply --draft` creates a true threaded Outlook reply or reply-all draft,
including Outlook's quoted history, and returns its draft ID and subject. For
HTML drafts, `olk` inserts the supplied HTML ahead of that generated history
instead of replacing it. Graph writes the quoted `Sent:` line in UTC with a
weekday and seconds; HTML drafts rewrite it in the display time zone (`--tz`,
`OLK_TIMEZONE`, config, or the local zone) in Outlook on the web's
`14 September 2026 08:45` layout. That costs one extra read of the original
message's `sentDateTime`. A `Sent:` line in any other layout is left as Graph
wrote it. It does not send; without `--draft`, replies retain their
immediate-send behavior. Use `--json` for a structured draft response, which
reports the `to`, `cc` and `bcc` lists Outlook returned for the draft.
`mail drafts list --json` reports the same three lists; its table shows To and
CC.

A plain (non-`--html`) reply or forward comment keeps its line breaks. Graph
interprets comments as HTML even when the original message is plain text, so
`olk` escapes the text and writes each line as a `<div>`, each blank line as
`<div><br></div>`, and leading or repeated spaces as `&nbsp;`. This preserves
literal angle brackets and indentation without an extra read of the original.

`--cc` and `--bcc` on `mail reply` add recipients to those Outlook generates for
the reply or reply-all; they do not replace them, and an address already
present is not repeated. A reply that is sent at once with added recipients is
created as a draft, extended, and then sent, so it also needs write access to
the mailbox and is refused under `--no-write`. Immediate HTML replies accept
complete HTML documents with or without added recipients; explicit `--draft`
HTML bodies must still be fragments to insert ahead of the quoted history.

`mail forward --draft` does the same for a forward: Outlook generates the
forwarded original, an HTML comment is inserted ahead of it, and the draft is
left unsent. `--cc` and `--bcc` add recipients to a forward, sent or drafted.

`--inline CID=PATH` is repeatable on `mail reply --html --draft` and
`mail drafts create --html`. Reference every supplied CID in the HTML as
`cid:CID`; CIDs must be unique, files must be images, and each file must be
under 3 MB. Immediate replies, sends, and forwards do not accept `--inline`.

`mail attachments --json` includes `isInline` and `contentId`. Use the content ID
to match an attachment to a `cid:` reference in the HTML body; attachment names
can repeat. Missing content IDs are empty strings. Query attachments directly
when inspecting inline images, even if the message reports `hasAttachments: false`.

An attached email, event or contact (what Outlook creates when a message is
forwarded as an attachment) downloads as its raw MIME: `.eml` for a message,
`.ics` for an event, `.vcf` for a contact. An attachment that is only a link to
a OneDrive or SharePoint file cannot be downloaded. With `--save`, an
attachment that fails is reported on stderr, the rest are still saved, and the
command exits non-zero. With `--json` or `--wrap-untrusted`, `--save` instead
prints one JSON result per attachment (`id`, `name`, and `path` or `error`) and
still exits non-zero after a failure. Under `--wrap-untrusted`, which `olk mcp`
always sets, the sender-chosen name, path and error are marked as untrusted.

`mail get --format eml` writes the whole message as RFC 5322 MIME, unaltered,
to stdout or to `--out FILE`, which is never overwritten. Under
`--wrap-untrusted` (and so under `olk mcp`) or `--json` it requires `--out`,
because raw MIME cannot carry the markers; with `--json` it prints the message
`id` and the saved `path`.

## Calendar

`calendar events` and `calendar view` follow Graph continuation links up to
`--top` events in total. A failed continuation returns an error instead of a
partial list.

```bash
olk calendar events [-d DAYS] [--after DATE] [--before DATE] [--calendar ID]
  [--body-format text|html]
olk calendar view [-d DAYS] [--after DATE] [--before DATE] [--calendar ID]
  [--body-format text|html]
olk calendar get <ID> [--body-format text|html]
olk calendar delta [--token TOKEN]
olk calendar create --subject SUBJECT --start TIME --end TIME
  [--calendar ID] [--location LOCATION] [--attendees EMAIL]
  [--all-day] [--event-timezone IANA_ZONE] [--online-meeting] [--transaction-id ID] [--no-reminder|--reminder-minutes N]
  [--body BODY] [--html]
  [-r daily|weekdays|weekly|monthly|yearly] [--recurrence-end YYYY-MM-DD]
olk calendar update <ID> [--subject SUBJECT] [--start TIME] [--end TIME]
  [--location LOCATION|none] [--all-day|--timed] [--event-timezone IANA_ZONE] [--no-reminder|--reminder-minutes N]
  [--body BODY] [--html] [--clear-body]
olk calendar update <MASTER_ID> --recurrence-end YYYY-MM-DD --expected-change-key KEY
olk calendar attachments list <EVENT_ID>
olk calendar attachments add <EVENT_ID> <FILE>
olk calendar attachments download <EVENT_ID> <ATTACHMENT_ID> [--out DIR]
olk calendar attachments delete <EVENT_ID> <ATTACHMENT_ID> --force
olk calendar delete <ID> --force
olk calendar respond <ID> accept|decline|tentative
olk calendar calendars
olk calendar availability --emails EMAIL
olk calendar find-times --attendees EMAIL
```

Calendar JSON includes provider synchronization metadata, lifecycle/series
state, structured attendee responses, and structured recurrence when Graph
returns those fields. `createdDateTime` and `lastModifiedDateTime` may be
unavailable on calendar-view endpoints because Graph does not support selecting
them there.

For weekly appointments with `--recurrence-end`, both `--start` and `--end`
must be RFC3339 timestamps with an explicit offset or `Z`. The first occurrence
is converted to `--event-timezone`, which sets the local weekday and time
across daylight saving changes. Use `--dry-run` to check the local times.
The end date is inclusive.
Omitting `--recurrence-end` keeps the existing open-ended schedule.

```bash
olk calendar create --subject "Practice" --recurrence weekly \
  --start 2030-01-15T18:00:00-05:00 --end 2030-01-15T19:00:00-05:00 \
  --event-timezone America/New_York --recurrence-end 2030-04-30
```

This form requires a timed event without attendees. To shorten a series,
read the master with `olk calendar get <MASTER_ID> --json` and supply its
`changeKey` with `--expected-change-key`. Use a separate command for other
edits. The master must have no attendees and an open or date-based range.
The update uses the provider ETag to reject concurrent changes.

`--dry-run` on a series update reads and validates the master. With `--json`
it returns the current event. It sends no update. Individual occurrences can
have attendees, so a live series change may notify people and is refused
under `--no-send` or `--no-write`.

All-day event boundaries must be midnight, with the end date exclusive. Use
`--event-timezone IANA_ZONE` on create or when updating with `--all-day` to send
both boundaries at midnight in that zone. JSON event output includes
`startTimeZone` and `endTimeZone` when Graph returns timezone metadata; these
describe the returned start and end values, which Graph normally returns in UTC
on reads. `originalStartTimeZone` and `originalEndTimeZone` preserve Graph's
original timezone properties when present, including Windows or custom zone
identifiers. Graph describes these as the zones set at creation; do not rely on
them alone to verify a later timezone update. A create response can echo the
requested zone even when a subsequent read differs. In a personal-account test,
Graph returned UTC for both original zones after creating and updating an
all-day event with a named zone. Enterprise behavior may differ.

`--reminder-minutes N` enables a reminder N minutes before the event (0 means
at the start). It cannot be combined with `--no-reminder`, and N must be
nonnegative. Omitting both flags preserves the default on create or the existing
reminder on update. JSON includes `reminderMinutesBeforeStart` when Graph returns it.

`calendar create --body` and `calendar update --body` accept plain text by
default; add `--html` for HTML content. `calendar update --clear-body` removes
caller-authored content. Updates to online meetings preserve the provider's
meeting section and fail if it cannot be identified safely.

Event attachments use separate commands because Graph adds them after the event
exists. Simple uploads must be under 3 MB. Adding an attachment does not itself
send a new invitation; use the normal meeting-update flow when attendees must
receive the attachment.

## Contacts, tasks, and OneDrive

```bash
olk contacts list|search|get|create|update|delete
olk contacts delta [--token TOKEN]
olk todo lists list|create|delete
olk todo list <LIST_ID>
olk todo get <LIST_ID> <TASK_ID>
olk todo create|update|complete|delete
olk todo checklist list|create|toggle|update|delete
olk todo attach list|upload|download|delete
olk todo links list|create|delete
olk drive ls [PATH]
olk drive get <ID>
olk drive search <QUERY>
olk drive upload|download|mkdir|cp|mv|rm|share|versions|info
olk people search <QUERY>
```

Use `olk drive get <ID> --plain --select id,name` for a single tab-separated row.
Without `--select`, `--plain` uses these columns in order. Missing details leave an empty cell.

- `drive get` uses `ID, NAME, TYPE, SIZE, MIME, CHILDREN, CREATED, MODIFIED, CREATED BY, MODIFIED BY, PARENT, URL`.
- `drive info` uses `ID, NAME, TYPE, OWNER, EMAIL, USED, TOTAL, REMAINING, STATE, URL`.

## Sync and configuration

```bash
olk changes [--mail-token TOKEN] [--calendar-token TOKEN] [--contacts-token TOKEN]
olk config show|set|reset
olk version --json
```

See [scripting and synchronization](scripting.md) for cursor handling and
safe JSON consumption.
