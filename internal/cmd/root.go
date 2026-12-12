package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/alecthomas/kong"

	"github.com/rlrghb/olkcli/internal/config"
	"github.com/rlrghb/olkcli/internal/graphapi"
	"github.com/rlrghb/olkcli/internal/msauth"
	"github.com/rlrghb/olkcli/internal/outfmt"
	"github.com/rlrghb/olkcli/internal/secrets"
)

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

type RootFlags struct {
	JSON         bool         `help:"Output as JSON" env:"OLK_JSON"`
	Plain        bool         `help:"Output as plain TSV" env:"OLK_PLAIN"`
	Account      string       `help:"Account email to use" env:"OLK_ACCOUNT"`
	Mailbox      string       `help:"Run mailbox-scoped commands (mail, folders, calendar, contacts, To Do, rules, categories, automatic replies) against a different user's mailbox via delegated access (needs the matching .Shared scope at login where Microsoft provides one, and access to the mailbox in Exchange; sending also requires Mail.Send.Shared, Send As or Send on Behalf Of, and Full Access)" env:"OLK_MAILBOX"`
	Verbose      bool         `help:"Verbose output" short:"v" env:"OLK_VERBOSE"`
	DryRun       bool         `help:"Dry run mode" env:"OLK_DRY_RUN"`
	Force        bool         `help:"Force operation" env:"OLK_FORCE"`
	Color        string       `help:"Color mode: auto|never|always" default:"auto" env:"OLK_COLOR" enum:"auto,never,always"`
	Select       SelectFields `help:"Comma-separated fields to output" env:"OLK_SELECT"`
	ResultsOnly  bool         `help:"Output only the results array (no envelope)" env:"OLK_RESULTS_ONLY"`
	Concise      bool         `help:"Drop large free-text fields (message/event/task bodies, previews, attendee lists) from JSON output to reduce size" env:"OLK_CONCISE"`
	Timeout      int          `help:"Request timeout in seconds" default:"60" env:"OLK_TIMEOUT"`
	TimeZone     string       `help:"IANA time zone for display (e.g. America/New_York, Local, UTC)" name:"tz" env:"OLK_TIMEZONE"`
	ImmutableIDs bool         `help:"Use Outlook IDs that remain stable across moves within one mailbox" name:"immutable-ids" env:"OLK_IMMUTABLE_IDS"`

	// Capability guards (enforced for CLI, MCP, scripts, and --mailbox alike).
	// Named --no-write rather than --read-only because `auth login --read-only`
	// already exists (it requests read-only OAuth scopes).
	NoWrite       bool `help:"Refuse any mutating operation" env:"OLK_NO_WRITE"`
	NoSend        bool `help:"Refuse sending mail or meeting invites" env:"OLK_NO_SEND"`
	NoInput       bool `help:"Fail instead of prompting (headless/agent safety)" env:"OLK_NO_INPUT"`
	WrapUntrusted bool `help:"Wrap external free-text in untrusted-content markers (JSON/plain output)" env:"OLK_WRAP_UNTRUSTED"`

	// Command-scoping allow/deny lists (comma-separated dotted paths).
	EnableCommands      string `help:"Allow only these command prefixes (csv; e.g. mail,calendar)" env:"OLK_ENABLE_COMMANDS"`
	EnableCommandsExact string `help:"Allow only these exact command paths (csv; e.g. mail.list,mail.get)" env:"OLK_ENABLE_COMMANDS_EXACT"`
	DisableCommands     string `help:"Block these command paths (csv; overrides allows)" env:"OLK_DISABLE_COMMANDS"`
}

// SelectFields records whether --select was supplied so an explicit empty
// value can be rejected instead of being confused with an absent selection.
type SelectFields struct {
	Value string
	Set   bool
}

func (s *SelectFields) UnmarshalText(value []byte) error {
	s.Value = string(value)
	s.Set = true
	return nil
}

type clientKey struct {
	email        string
	clientID     string
	tenantID     string
	verbose      bool
	noWrite      bool
	noSend       bool
	immutableIDs bool
}

// mcpCache holds long-lived dependencies shared across MCP tool calls in a
// single server instance so each call does not reopen the keyring, reload
// unchanged config from disk, or rebuild the Graph client and its HTTP transport.
type mcpCache struct {
	mu        sync.Mutex
	store     secrets.Store
	cfg       *config.Config
	cfgExists bool
	cfgHash   [32]byte
	client    *graphapi.Client
	clientKey clientKey
}

func (c *mcpCache) getClient(key clientKey) *graphapi.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && c.clientKey == key {
		return c.client
	}
	return nil
}

func (c *mcpCache) setClient(key clientKey, client *graphapi.Client) *graphapi.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && c.clientKey == key {
		return c.client
	}
	c.client = client
	c.clientKey = key
	return client
}

// transferTimeout bounds large OneDrive file transfers (up to 2 GB) when the
// command is using only the default request timeout.
const transferTimeout = 2 * time.Hour

type RunContext struct {
	Ctx   context.Context
	Flags *RootFlags
	// transferCtx, when non-nil, carries cancellation/signals without the
	// default 60s API request deadline so large file transfers are not aborted
	// by the default timeout. Nil when --timeout was explicitly requested.
	transferCtx context.Context
	// signalCtx, when non-nil, carries OS signal cancellation (SIGINT/SIGTERM)
	// without the per-command request timeout.
	signalCtx context.Context
	client    *graphapi.Client
	store     secrets.Store
	cfg       *config.Config
	cache     *mcpCache  // non-nil for MCP tool calls; caches store, cfg, client across calls
	saves     *saveScope // set for MCP tool calls; nil for the CLI
	// stdinIsProtocol marks an MCP tool call, whose stdin is the client's
	// connection rather than input for the command.
	stdinIsProtocol bool
}

// LongContext returns a context for a long-running operation bounded by
// timeout. When the command is using only the default request timeout, it
// detaches from that short API deadline while retaining parent cancellation and
// signals. When --timeout was explicitly set, both the explicit deadline and
// cancellation are preserved.
func (r *RunContext) LongContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	base := r.Ctx
	if r.transferCtx != nil {
		base = r.transferCtx
	}
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, timeout)
}

// TransferContext returns a context for a long-running file transfer bounded by
// transferTimeout.
func (r *RunContext) TransferContext() (context.Context, context.CancelFunc) {
	return r.LongContext(transferTimeout)
}

// bodyOrStdin returns body, or when it is empty a body piped on stdin. An MCP
// call never reads stdin: doing so would consume the client's next messages
// as the body.
func (r *RunContext) bodyOrStdin(body string) (string, error) {
	if body != "" {
		return body, nil
	}
	if r.stdinIsProtocol {
		return "", fmt.Errorf("body is required")
	}
	stdin := os.Stdin
	stat, err := stdin.Stat()
	if err != nil {
		return "", fmt.Errorf("checking stdin for a body: %w", err)
	}
	if stat.Mode()&os.ModeCharDevice != 0 {
		return "", nil
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("reading stdin: %w", err)
	}

	stop := context.AfterFunc(ctx, func() {
		_ = stdin.SetReadDeadline(time.Now())
	})
	defer stop()

	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(stdin, 4<<20)) // 4 MB limit
		ch <- readResult{data: data, err: err}
	}()

	select {
	case <-ctx.Done():
		return "", fmt.Errorf("reading stdin: %w", ctx.Err())
	case res := <-ch:
		if res.err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("reading stdin: %w", ctx.Err())
			}
			return "", fmt.Errorf("reading stdin: %w", res.err)
		}
		return strings.TrimSpace(string(res.data)), nil
	}
}

var newKeyringStore = func(ctx context.Context) (secrets.Store, error) {
	return secrets.NewKeyringStoreContext(ctx)
}

// Store returns the keyring store, initializing if needed
func (r *RunContext) Store() (secrets.Store, error) {
	if r.store != nil {
		return r.store, nil
	}
	if r.cache != nil {
		r.cache.mu.Lock()
		defer r.cache.mu.Unlock()
		if r.cache.store != nil {
			r.store = r.cache.store
			return r.store, nil
		}
	}
	storeCtx := r.signalCtx
	if storeCtx == nil && r.cache == nil {
		storeCtx = r.Ctx
	}
	if storeCtx == nil {
		storeCtx = context.Background()
	}
	store, err := newKeyringStore(storeCtx)
	if err != nil {
		return nil, fmt.Errorf("initializing keyring: %w", err)
	}
	r.store = store
	if r.cache != nil {
		r.cache.store = store
	}
	return store, nil
}

// Config returns the config, loading if needed
func (r *RunContext) Config() (*config.Config, error) {
	if r.cfg != nil {
		return r.cfg, nil
	}
	if r.cache != nil {
		r.cache.mu.Lock()
		defer r.cache.mu.Unlock()

		path := config.ConfigFilePath()
		info, statErr := os.Lstat(path)
		if os.IsNotExist(statErr) && r.cache.cfg != nil && !r.cache.cfgExists {
			r.cfg = r.cache.cfg
			return r.cfg, nil
		}

		var (
			sum    [32]byte
			hasSum bool
		)
		if statErr == nil && info.Mode()&os.ModeSymlink == 0 {
			if data, readErr := os.ReadFile(path); readErr == nil {
				sum = sha256.Sum256(data)
				hasSum = true
				if r.cache.cfg != nil && r.cache.cfgExists && sum == r.cache.cfgHash {
					r.cfg = r.cache.cfg
					return r.cfg, nil
				}
			}
		}

		cfg, err := config.Load()
		if err != nil {
			return nil, fmt.Errorf("loading config: %w", err)
		}
		r.cfg = cfg
		r.cache.cfg = cfg
		if hasSum {
			r.cache.cfgExists = true
			r.cache.cfgHash = sum
		} else {
			r.cache.cfgExists = false
			r.cache.cfgHash = [32]byte{}
		}
		return cfg, nil
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("loading config: %w", err)
	}
	r.cfg = cfg
	return cfg, nil
}

// Authenticator returns the auth manager
func (r *RunContext) Authenticator(clientID, tenantID string) (*msauth.Authenticator, error) {
	store, err := r.Store()
	if err != nil {
		return nil, err
	}
	if clientID == "" {
		clientID = config.DefaultClientID
	}
	if tenantID == "" {
		tenantID = config.DefaultTenantID
	}
	return msauth.NewAuthenticator(store, clientID, tenantID), nil
}

// GraphClient returns the Graph API client for the active account
func (r *RunContext) GraphClient() (*graphapi.Client, error) {
	if r.client != nil {
		return r.client, nil
	}

	cfg, err := r.Config()
	if err != nil {
		return nil, err
	}

	// Determine account
	email := r.Flags.Account
	if email == "" {
		email = cfg.GetDefaultAccount()
	}
	if email == "" {
		return nil, fmt.Errorf("no account configured. Run 'olk auth login' first")
	}

	// Get client config for this account
	clientCfg := cfg.GetClient(email)
	key := clientKey{
		email:        strings.ToLower(email),
		clientID:     clientCfg.ClientID,
		tenantID:     clientCfg.TenantID,
		verbose:      r.Flags.Verbose,
		noWrite:      r.Flags.NoWrite,
		noSend:       r.Flags.NoSend,
		immutableIDs: r.Flags.ImmutableIDs,
	}

	if r.cache != nil {
		if client := r.cache.getClient(key); client != nil {
			r.client = client
			return client, nil
		}
	}

	store, err := r.Store()
	if err != nil {
		return nil, err
	}

	auth := msauth.NewAuthenticator(store, clientCfg.ClientID, clientCfg.TenantID)
	getCred := auth.GetCredential
	if r.cache != nil {
		getCred = auth.GetCachedCredential
	}
	cred, err := getCred(r.Ctx, email)
	if err != nil {
		return nil, fmt.Errorf("getting credentials: %w", err)
	}

	var client *graphapi.Client
	if r.Flags.Verbose {
		client, err = graphapi.NewClientVerbose(cred)
	} else {
		client, err = graphapi.NewClient(cred)
	}
	if err != nil {
		return nil, fmt.Errorf("creating Graph client: %w", err)
	}

	// Capability guards apply at the client layer, so they cover every command
	// path uniformly (CLI, MCP, scripts, delegated --mailbox).
	client.SetGuards(r.Flags.NoWrite, r.Flags.NoSend)
	client.SetImmutableIDs(r.Flags.ImmutableIDs)

	if r.cache != nil {
		client = r.cache.setClient(key, client)
	}
	r.client = client
	return client, nil
}

// Timezone returns the resolved time.Location for display.
// Precedence: --tz flag > OLK_TIMEZONE env > config file > Local.
func (r *RunContext) Timezone() (*time.Location, error) {
	tz := r.Flags.TimeZone
	if tz == "" {
		if cfg, err := r.Config(); err == nil {
			tz = cfg.GetTimezone()
		}
	}
	if tz == "" {
		tz = "Local"
	}
	return time.LoadLocation(tz)
}

// Printer returns an output printer based on flags
func (r *RunContext) Printer() *outfmt.Printer {
	tzName := "Local"
	if loc, err := r.Timezone(); err == nil {
		tzName = loc.String()
	}
	return outfmt.NewPrinter(r.Flags.JSON, r.Flags.Plain, r.Flags.ResultsOnly, r.Flags.Select.Value, tzName, r.Flags.WrapUntrusted, r.Flags.Concise)
}

type CLI struct {
	RootFlags

	Auth     AuthCmd     `cmd:"" help:"Authentication commands"`
	Mail     MailCmd     `cmd:"" help:"Mail commands"`
	Calendar CalendarCmd `cmd:"" help:"Calendar commands"`
	Contacts ContactsCmd `cmd:"" help:"Contacts commands"`
	Todo     TodoCmd     `cmd:"" help:"Microsoft To Do tasks"`
	People   PeopleCmd   `cmd:"" help:"People directory search"`
	Drive    DriveCmd    `cmd:"" help:"OneDrive file operations"`
	Config   ConfigCmd   `cmd:"" help:"Configuration management"`
	MCP      MCPCmd      `cmd:"" name:"mcp" help:"Run an MCP server exposing olk as tools (stdio)"`
	Version  VersionCmd  `cmd:"" help:"Show version information"`
	Whoami   WhoamiCmd   `cmd:"" help:"Show current user profile"`
	Changes  ChangesCmd  `cmd:"" help:"Unified delta digest across mail, calendar, and contacts"`

	// Desire path shortcuts
	Send   SendCmd   `cmd:"" help:"Send an email (shortcut for mail send)" hidden:""`
	Ls     LsCmd     `cmd:"" help:"List inbox (shortcut for mail list)" hidden:""`
	Inbox  InboxCmd  `cmd:"" help:"List inbox (shortcut for mail list)" hidden:""`
	Search SearchCmd `cmd:"" help:"Search mail (shortcut for mail search)" hidden:""`
	Today  TodayCmd  `cmd:"" help:"Today's events (shortcut for calendar events --days 1)" hidden:""`
	Week   WeekCmd   `cmd:"" help:"This week's events (shortcut for calendar events --days 7)" hidden:""`
}

func Execute() int {
	cli := &CLI{}
	ctx := kong.Parse(cli,
		kong.Name("olk"),
		kong.Description("Microsoft Outlook CLI - Access email, calendar, and contacts from the command line"),
		kong.UsageOnError(),
		kong.ConfigureHelp(kong.HelpOptions{
			Compact: true,
		}),
		kong.Vars{
			"version": Version,
		},
	)

	baseCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	timeout := cli.Timeout
	if timeout <= 0 {
		timeout = 60
	}
	if timeout > 600 {
		fmt.Fprintf(os.Stderr, "warning: --timeout %d exceeds maximum, clamping to 600s\n", timeout)
		timeout = 600
	}
	var cancel context.CancelFunc
	ctx_bg, cancel := context.WithTimeout(baseCtx, time.Duration(timeout)*time.Second)
	defer cancel()

	var transferCtx context.Context
	if !timeoutExplicit(os.Args[1:], os.Getenv) {
		transferCtx = baseCtx
	}
	runCtx := &RunContext{
		Ctx:         ctx_bg,
		Flags:       &cli.RootFlags,
		transferCtx: transferCtx,
		signalCtx:   baseCtx,
	}

	// Command allow/deny lists gate dispatch. Applies to the bare CLI; the MCP
	// server reuses the same predicate to filter its tool registry.
	if path := selectedCommandPath(ctx); !commandAllowed(&cli.RootFlags, path) {
		writeCommandError(
			cli.JSON,
			cli.WrapUntrusted,
			fmt.Errorf(
				"command %q is not allowed by --enable-commands/--disable-commands",
				strings.Join(path, " "),
			),
			os.Stdout,
			os.Stderr,
		)
		return 1
	}

	err := ctx.Run(runCtx)
	if err != nil {
		writeCommandError(cli.JSON, cli.WrapUntrusted, err, os.Stdout, os.Stderr)
		return 1
	}
	return 0
}

// reportedInOutputError marks a failure whose details the command already
// printed as its JSON result, such as one attachment of several that could not
// be saved. The command still exits non-zero, but in JSON mode no second
// document follows the first, so the output stays one parseable value.
type reportedInOutputError struct{ err error }

func (e *reportedInOutputError) Error() string { return e.err.Error() }
func (e *reportedInOutputError) Unwrap() error { return e.err }

func writeCommandError(
	jsonMode bool,
	wrapUntrusted bool,
	err error,
	stdout io.Writer,
	stderr io.Writer,
) {
	if jsonMode {
		var reported *reportedInOutputError
		if errors.As(err, &reported) {
			return
		}
		code, status := graphapi.ErrorMetadata(err)
		msg := outfmt.SanitizeMultiline(err.Error())
		var notice string
		if wrapUntrusted {
			notice, msg = outfmt.WrapUntrustedText(msg)
		}
		value := struct {
			UntrustedNotice string `json:"untrustedNotice,omitempty"`
			Error           struct {
				Code    string `json:"code"`
				Status  int    `json:"status"`
				Message string `json:"message,omitempty"`
			} `json:"error"`
		}{}
		value.UntrustedNotice = notice
		value.Error.Code = code
		value.Error.Status = status
		value.Error.Message = msg
		if encodeErr := json.NewEncoder(stdout).Encode(value); encodeErr != nil {
			fmt.Fprintln(stderr, "Error: JSON error output failed")
		}
		return
	}
	fmt.Fprintf(
		stderr,
		"Error: %s\n",
		outfmt.SanitizeMultiline(err.Error()),
	)
}

func timeoutExplicit(args []string, getenv func(string) string) bool {
	if getenv != nil && getenv("OLK_TIMEOUT") != "" {
		return true
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--timeout" || strings.HasPrefix(arg, "--timeout=") {
			return true
		}
	}
	return false
}
