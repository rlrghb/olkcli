package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBuildArgv_AlwaysAppendsJSON(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "list")
	argv, err := buildArgv(b, map[string]any{})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	if !contains(argv, "--json") {
		t.Errorf("argv %v missing --json", argv)
	}
	if argv[0] != "mail" || argv[1] != "list" {
		t.Errorf("argv should start with command path, got %v", argv)
	}
}

func TestBuildArgv_Scalars(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "list")
	// JSON numbers decode to float64.
	argv, err := buildArgv(b, map[string]any{"top": float64(10), "from": "a@b.com", "unread": true})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	for _, tok := range []string{"--top=10", "--from=a@b.com", "--unread=true"} {
		if !contains(argv, tok) {
			t.Errorf("argv %v missing %s", argv, tok)
		}
	}
}

// A plain boolean is a switch: false leaves it off, so flags in an either-or
// group, like mail mark's read and unread, can still be sent together.
func TestBuildArgv_PlainBoolFalseOmitted(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "mark")
	argv, err := buildArgv(b, map[string]any{"id": "M", "read": true, "unread": false})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	for _, tok := range argv {
		if strings.HasPrefix(tok, "--unread") {
			t.Errorf("argv %v passes %s", argv, tok)
		}
	}
	if _, _, err := prepareCall(argv, &b.env); err != nil {
		t.Errorf("read with unread false: %v", err)
	}
}

// Values reach the command as given: one beginning with "--" is text, not a
// flag, and false clears a pointer flag instead of vanishing.
func TestBuildArgv_ValuesSurviveParsing(t *testing.T) {
	t.Parallel()
	send := testBinding(t, "mail", "drafts", "create")
	argv, err := buildArgv(send, map[string]any{"to": []any{"a@b.com"}, "subject": "--no-write is great", "body": "--force"})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	_, kctx, err := prepareCall(argv, &send.env)
	if err != nil {
		t.Fatalf("parse %v: %v", argv, err)
	}
	draft := kctx.Selected().Target
	if got := draft.FieldByName("Subject").String(); got != "--no-write is great" {
		t.Errorf("subject = %q", got)
	}
	if got := draft.FieldByName("Body").String(); got != "--force" {
		t.Errorf("body = %q", got)
	}

	update := testBinding(t, "calendar", "update")
	argv, err = buildArgv(update, map[string]any{"id": "E", "all-day": false})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	_, kctx, err = prepareCall(argv, &update.env)
	if err != nil {
		t.Fatalf("parse %v: %v", argv, err)
	}
	allDay := kctx.Selected().Target.FieldByName("AllDay")
	if allDay.IsNil() || allDay.Elem().Bool() {
		t.Errorf("all-day = %v, want an explicit false", allDay)
	}
}

func TestBuildArgv_SliceRepeats(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "send")
	argv, err := buildArgv(b, map[string]any{
		"to":      []any{"a@b.com", "c@d.com"},
		"subject": "Hi",
	})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	if !contains(argv, "--to=a@b.com") || !contains(argv, "--to=c@d.com") {
		t.Errorf("expected --to repeated for each address in %v", argv)
	}
}

func TestBuildArgv_PositionalsAfterSeparator(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "get")
	argv, err := buildArgv(b, map[string]any{"id": "AAMkABC"})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	sep := indexOf(argv, "--")
	if sep < 0 {
		t.Fatalf("expected -- separator in %v", argv)
	}
	// --json must come before the separator.
	if j := indexOf(argv, "--json"); j < 0 || j > sep {
		t.Errorf("--json (%d) must precede -- (%d) in %v", j, sep, argv)
	}
	// the positional value must come after the separator.
	if v := indexOf(argv, "AAMkABC"); v < sep {
		t.Errorf("positional should follow --, got %v", argv)
	}
}

func TestBuildArgv_MissingRequiredPositional(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "get")
	if _, err := buildArgv(b, map[string]any{}); err == nil {
		t.Error("expected error for missing required positional, got nil")
	}
}

func TestSprintArg(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   any
		want string
	}{
		{float64(25), "25"},
		{float64(1000000), "1000000"},
		{float64(1.5), "1.5"},
		{true, "true"},
		{false, "false"},
		{"hello", "hello"},
	}
	for _, tc := range cases {
		if got := sprintArg(tc.in); got != tc.want {
			t.Errorf("sprintArg(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func indexOf(ss []string, s string) int {
	for i, v := range ss {
		if v == s {
			return i
		}
	}
	return -1
}

func TestRejectUnknownArgs(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "list")
	// A declared flag is accepted.
	if err := rejectUnknownArgs(b, map[string]any{"top": float64(5)}); err != nil {
		t.Errorf("declared flag rejected: %v", err)
	}
	// An undeclared key is rejected (fixed-schema contract).
	if err := rejectUnknownArgs(b, map[string]any{"bogus": "x"}); err == nil {
		t.Error("expected error for unknown argument, got nil")
	}
	// A declared positional is accepted.
	get := testBinding(t, "mail", "get")
	if err := rejectUnknownArgs(get, map[string]any{"id": "AAA"}); err != nil {
		t.Errorf("declared positional rejected: %v", err)
	}
}

func TestClassifyError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		msg      string
		wantCode string
	}{
		{"no account configured", codeUnauthenticated},
		{"error: InsufficientScope: Read.Shared required", codeForbidden},
		{"ErrorItemNotFound", codeNotFound},
		{"TooManyRequests", codeRateLimited},
		{"unknown argument \"x\"", codeInvalidInput},
		{"some other failure", codeUnclassified},
		// A refused delegated send is a Graph failure with its own code, and
		// classifying it as a bare error leaves an agent nothing to act on.
		{"sending message from team@example.com: ErrorSendAsDenied", codeForbidden},
	}
	for _, tc := range cases {
		if code, _ := classifyError(tc.msg); code != tc.wantCode {
			t.Errorf("classifyError(%q) code = %q, want %q", tc.msg, code, tc.wantCode)
		}
	}
	_, action := classifyError("ErrorItemNotFound: The specified object was not found")
	if !strings.Contains(action, "verify Full Access") || !strings.Contains(action, "ID was listed") {
		t.Errorf("not-found action should distinguish mailbox access from stale IDs: %s", action)
	}
}

// A missing Exchange delegation is not a missing scope, and no re-login supplies
// it. The action must not send an agent round that loop.
func TestClassifyError_SendAsDeniedNamesTheExchangeGrants(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{
		// Graph naming the refusal outright.
		"sending message from team@example.com: ErrorSendAsDenied",
		// Graph saying only "Access is denied", with the hint the graphapi layer
		// attaches supplying the scope name that identifies the failure.
		"sending message from team@example.com: Access is denied.\n\nSending as another " +
			"mailbox needs three separate grants: the Mail.Send.Shared scope",
	} {
		code, action := classifyError(msg)
		if code != codeForbidden {
			t.Errorf("classifyError(%q) code = %q, want forbidden", msg, code)
		}
		for _, want := range []string{"Send As", "Full Access", "Mail.Send.Shared"} {
			if !strings.Contains(action, want) {
				t.Errorf("action for %q does not mention %q: %s", msg, want, action)
			}
		}
	}

	// A scope Graph names outright is fixable by signing in again, and must not
	// be swallowed by the branch above just because the advice there also names
	// scopes.
	_, action := classifyError("InsufficientScope: Mail.Send.Shared required")
	if !strings.Contains(action, "auth login") {
		t.Errorf("a named missing scope should still point at re-login: %s", action)
	}
}

// Every failed delegated send is decorated with the grant hint, which names the
// scope. Reading that name as evidence of a refusal turns a stale ID and a
// throttle into permission problems, and sends an agent to an administrator
// instead of re-listing or backing off.
func TestClassifyError_TheGrantHintAloneIsNotARefusal(t *testing.T) {
	t.Parallel()
	// The shape sharedMailboxError produces: the Graph failure, then a blank line,
	// then the hint. Only the ordering and the literals matter to classification,
	// so the wrapper prefix and the tail of the hint are abbreviated.
	// TestSharedMailboxErrorCarriesTheGraphCode in the graphapi package covers the
	// other half — that a real ODataError reaches this string with its code
	// intact, which is what makes the refusal recognisable at all.
	decorate := func(graphErr string) string {
		return "sending message from team@example.com: " + graphErr +
			"\n\nSending as another mailbox needs three separate grants: the " +
			"Mail.Send.Shared scope (sign in again with --scope Mail.Send.Shared), " +
			"Send As or Send on Behalf Of on that mailbox in Exchange, and Full Access on it"
	}

	cases := []struct {
		graphErr    string
		wantCode    string
		wantGrants  bool
		explanation string
	}{
		{"ErrorItemNotFound", codeNotFound, true, "a not-found result needs neutral mailbox-access and ID guidance"},
		{"TooManyRequests", codeRateLimited, false, "a throttle is not a permission problem"},
		{"ErrorSendAsDenied", codeForbidden, true, "Graph naming the refusal outright"},
		{"Access is denied.", codeForbidden, true, "Graph refusing without naming a code"},
		{"Forbidden", codeForbidden, true, "a refusal phrased as Forbidden is still a refusal"},
		// Graph also answers 403 for licensing and conditional access, so a bare
		// one does not establish a missing grant. It is still forbidden, but the
		// three-grant diagnosis would be a guess.
		{"403", codeForbidden, false, "a bare 403 does not name its cause"},
	}
	for _, tc := range cases {
		code, action := classifyError(decorate(tc.graphErr))
		if code != tc.wantCode {
			t.Errorf("a delegated send failing with %s classified as %q, want %q (%s)",
				tc.graphErr, code, tc.wantCode, tc.explanation)
		}
		if got := strings.Contains(action, "Full Access"); got != tc.wantGrants {
			t.Errorf("a delegated send failing with %s gave grant advice = %v, want %v (%s)\n%s",
				tc.graphErr, got, tc.wantGrants, tc.explanation, action)
		}
	}
}

func TestErrorResult_StructuredEnvelope(t *testing.T) {
	t.Parallel()
	res := errorResult("no account configured")
	if !res.IsError {
		t.Fatal("expected IsError")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(tc.Text), &env); err != nil {
		t.Fatalf("error body is not JSON: %v\n%s", err, tc.Text)
	}
	if env["code"] != "unauthenticated" {
		t.Errorf("code = %q, want unauthenticated", env["code"])
	}
	if env["action"] == "" {
		t.Error("expected a non-empty action")
	}
}

func TestCapText(t *testing.T) {
	t.Parallel()
	if got := capText("short", 100); got != "short" {
		t.Errorf("under-cap text mutated: %q", got)
	}
	long := strings.Repeat("a", 500)
	got := capText(long, 100)
	if len(got) <= 100 || !strings.Contains(got, "truncated") {
		t.Errorf("expected truncation notice; len=%d", len(got))
	}
}

func TestBuildArgv_ConciseReadTool(t *testing.T) {
	t.Parallel()
	b := testBinding(t, "mail", "list") // testBinding sets readOnly:true
	argv, err := buildArgv(b, map[string]any{"concise": true})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	if !contains(argv, "--concise") {
		t.Errorf("expected --concise in argv for read tool, got %v", argv)
	}
	// concise:false must not emit the flag.
	argv, _ = buildArgv(b, map[string]any{"concise": false})
	if contains(argv, "--concise") {
		t.Errorf("concise=false should omit --concise, got %v", argv)
	}
}

func TestRejectUnknownArgs_ConciseAllowedForReadOnly(t *testing.T) {
	t.Parallel()
	read := testBinding(t, "mail", "list") // readOnly:true
	if err := rejectUnknownArgs(read, map[string]any{"concise": true}); err != nil {
		t.Errorf("concise should be accepted on a read tool: %v", err)
	}
	write := &toolBinding{name: "mail_drafts_create", path: []string{"mail", "drafts", "create"}, node: leafByPath(t, "mail", "drafts", "create"), tier: tierSafeWrite}
	if err := rejectUnknownArgs(write, map[string]any{"concise": true}); err == nil {
		t.Error("concise should be rejected on a write tool")
	}
}

func TestToolSelectorPredicate(t *testing.T) {
	t.Parallel()
	// nil when empty → caller treats as allow-all.
	if toolSelectorPredicate(nil) != nil {
		t.Error("no selectors should yield a nil predicate")
	}
	cases := []struct {
		sels     []string
		name     string
		readOnly bool
		want     bool
	}{
		{[]string{"all"}, "mail_list", true, true},
		{[]string{"*"}, "todo_create", false, true},
		{[]string{"read"}, "mail_list", true, true},
		{[]string{"read"}, "todo_create", false, false},
		{[]string{"write"}, "todo_create", false, true},
		{[]string{"write"}, "mail_list", true, false},
		{[]string{"mail_*"}, "mail_get", true, true},
		{[]string{"mail.*"}, "mail_get", true, true}, // dot normalized to underscore
		{[]string{"mail_*"}, "calendar_get", true, false},
		{[]string{"mail_list"}, "mail_list", true, true},
		{[]string{"mail_list"}, "mail_get", true, false},
		{[]string{"calendar_*", "todo_get"}, "todo_get", true, true}, // any-match
	}
	for _, tc := range cases {
		pred := toolSelectorPredicate(tc.sels)
		if got := pred(tc.name, tc.readOnly); got != tc.want {
			t.Errorf("selectors %v on (%q,ro=%v) = %v, want %v", tc.sels, tc.name, tc.readOnly, got, tc.want)
		}
	}
}

func TestBuildMCPServer_AllowToolNarrows(t *testing.T) {
	t.Parallel()
	_, bindings, err := buildMCPServer(&mcpConfig{allowTool: toolSelectorPredicate([]string{"mail_*"})})
	if err != nil {
		t.Fatalf("buildMCPServer: %v", err)
	}
	if len(bindings) == 0 {
		t.Fatal("expected some mail_* tools")
	}
	for _, b := range bindings {
		if !strings.HasPrefix(b.name, "mail_") {
			t.Errorf("allow-tool mail_* leaked non-mail tool %q", b.name)
		}
	}
}

func TestBuildArgv_DestructiveForcesConfirmation(t *testing.T) {
	t.Parallel()
	del := &toolBinding{name: "mail_delete", path: []string{"mail", "delete"}, node: leafByPath(t, "mail", "delete"), tier: tierDestructive}
	argv, err := buildArgv(del, map[string]any{"id": "AAA"})
	if err != nil {
		t.Fatalf("buildArgv: %v", err)
	}
	if !contains(argv, "--force") {
		t.Errorf("destructive tool argv must include --force, got %v", argv)
	}
	// A send tool must NOT get --force auto-injected.
	send := &toolBinding{name: "mail_reply", path: []string{"mail", "reply"}, node: leafByPath(t, "mail", "reply"), tier: tierSend}
	argv2, _ := buildArgv(send, map[string]any{"id": "AAA"})
	if contains(argv2, "--force") {
		t.Errorf("send tool argv must not include --force, got %v", argv2)
	}
}

// The codes are the tool contract: an agent branches on them, so renaming one is
// a breaking change and has to be a deliberate edit here as well.
func TestClassificationCodesAreStable(t *testing.T) {
	t.Parallel()
	for got, want := range map[string]string{
		codeUnauthenticated: "unauthenticated",
		codeForbidden:       "forbidden",
		codeNotFound:        "not_found",
		codeRateLimited:     "rate_limited",
		codeInvalidInput:    "invalid_input",
		codeUnclassified:    "error",
	} {
		if got != want {
			t.Errorf("classification code = %q, want %q", got, want)
		}
	}
}

func TestPrepareCall_ReusesCachedParserWithoutLeakingState(t *testing.T) {
	_, bindings, err := buildMCPServer(&mcpConfig{allowTool: toolSelectorPredicate([]string{"mail_*"})})
	if err != nil {
		t.Fatalf("buildMCPServer: %v", err)
	}
	if len(bindings) == 0 {
		t.Fatal("expected mail_* bindings")
	}
	env := &bindings[0].env
	if env.parser == nil {
		t.Fatal("expected buildMCPServer to initialize env.parser")
	}
	firstParser := env.parser.k

	// First call sets --concise and --unread.
	cli1, _, err := prepareCall([]string{"mail", "list", "--concise", "--unread", "--json"}, env)
	if err != nil {
		t.Fatalf("first prepareCall: %v", err)
	}
	if !cli1.Concise || !cli1.Mail.List.Unread {
		t.Fatalf("first call flags not parsed: concise=%v unread=%v", cli1.Concise, cli1.Mail.List.Unread)
	}

	// Second call omits both; cached parser must reset CLI state before parsing.
	cli2, _, err := prepareCall([]string{"mail", "list", "--json"}, env)
	if err != nil {
		t.Fatalf("second prepareCall: %v", err)
	}
	if env.parser.k != firstParser {
		t.Error("expected prepareCall to reuse the cached parser instance")
	}
	if cli2.Concise || cli2.Mail.List.Unread {
		t.Errorf("stale flags leaked across cached parse: concise=%v unread=%v", cli2.Concise, cli2.Mail.List.Unread)
	}
}
