package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/rlrghb/olkcli/internal/config"
	"github.com/rlrghb/olkcli/internal/msauth"
	"github.com/rlrghb/olkcli/internal/outfmt"
	"github.com/rlrghb/olkcli/internal/secrets"
)

// loginTimeout bounds `olk auth login`. Microsoft device codes also last 900
// seconds, and this budget starts before the code is requested, so it is
// usually the timer that ends a device-code login nobody completes.
const loginTimeout = 15 * time.Minute

// errLoginTimedOut replaces a bare "context deadline exceeded" when the login
// command's own time budget runs out before sign-in completes.
var errLoginTimedOut = errors.New("sign-in was not completed within 15 minutes; run 'olk auth login' again")

// explainLoginTimeout reports the device login budget running out in plain words.
// Browser errors already include recovery advice and pass through unchanged,
// as do code-expiry errors and deadlines unrelated to the command's budget.
func explainLoginTimeout(loginCtx context.Context, err error, browser bool) error {
	if browser {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(loginCtx.Err(), context.DeadlineExceeded) {
		return errLoginTimedOut
	}
	return err
}

type AuthCmd struct {
	Login  AuthLoginCmd  `cmd:"" help:"Login to a Microsoft account"`
	Logout AuthLogoutCmd `cmd:"" help:"Logout from an account"`
	Clean  AuthCleanCmd  `cmd:"" help:"Remove all stored accounts and tokens"`
	List   AuthListCmd   `cmd:"" help:"List authenticated accounts"`
	Status AuthStatusCmd `cmd:"" help:"Show authentication status"`
}

type AuthLoginCmd struct {
	ClientID   string   `help:"OAuth2 client ID" env:"OLK_CLIENT_ID"`
	TenantID   string   `help:"Azure AD tenant ID" env:"OLK_TENANT_ID" default:"common"`
	ReadOnly   bool     `help:"Request read-only permissions"`
	Enterprise bool     `help:"Request enterprise scopes (work/school accounts)" env:"OLK_ENTERPRISE"`
	Browser    bool     `help:"Sign in via the system browser (auth-code + PKCE) instead of device code" env:"OLK_BROWSER"`
	Scope      []string `help:"Additional OAuth scopes to request (repeatable, e.g. --scope Mail.Read.Shared)" name:"scope"`
}

func (c *AuthLoginCmd) Run(ctx *RunContext) error {
	clientID := c.ClientID
	if clientID == "" {
		clientID = config.DefaultClientID
	}

	auth, err := ctx.Authenticator(clientID, c.TenantID)
	if err != nil {
		return err
	}

	// Personal accounts cannot consent to enterprise-only scopes
	// (User.ReadBasic.All, MailboxSettings.ReadWrite) — requesting them
	// causes the device code flow to fail with a misleading "code expired" error.
	// Use --enterprise for work/school accounts that need these scopes.
	scopes := msauth.DefaultScopes()
	if c.Enterprise {
		scopes = msauth.EnterpriseScopes()
	}
	if c.ReadOnly {
		if c.Enterprise {
			scopes = msauth.EnterpriseReadOnlyScopes()
		} else {
			scopes = msauth.ReadOnlyScopes()
		}
	}
	// Merge --scope additions (e.g. Mail.Read.Shared for delegated mailbox access).
	// Dedup is case-insensitive so callers can't accidentally request a duplicate
	// that Graph would reject.
	if len(c.Scope) > 0 {
		scopes = msauth.MergeScopes(scopes, c.Scope)
	}
	// Use a dedicated context for login — the global --timeout (default 60s)
	// is too short for device-code flow which needs minutes for the user to
	// open a browser and enter the code — while still honouring signals and
	// explicit --timeout values.
	loginCtx, cancel := ctx.LongContext(loginTimeout)
	defer cancel()
	var info *msauth.AccountInfo
	if c.Browser {
		info, err = auth.LoginAuthCode(loginCtx, scopes, ctx.Flags.Verbose)
	} else {
		info, err = auth.LoginDeviceCode(loginCtx, scopes, ctx.Flags.Verbose)
	}
	if err != nil {
		return explainLoginTimeout(loginCtx, err, c.Browser)
	}

	// Save client config and decide whether to set default atomically inside
	// the locked config update so concurrent logouts cannot leave the account
	// without a default.
	if err := saveLoginConfig(info.Email, clientID, c.TenantID); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	ctx.cfg = nil

	fmt.Printf("Logged in as %s (%s)\n", outfmt.Sanitize(info.DisplayName), outfmt.Sanitize(info.Email))
	return nil
}

func saveLoginConfig(email, clientID, tenantID string) error {
	return config.Update(func(cfg *config.Config) error {
		cfg.SetClient(email, config.Client{
			ClientID: clientID,
			TenantID: tenantID,
		})

		// Set as default if no default exists
		if cfg.GetDefaultAccount() == "" {
			cfg.SetDefaultAccount(email)
		}
		return nil
	})
}

type AuthLogoutCmd struct {
	Email string `arg:"" optional:"" help:"Account email to logout (default: current account)"`
}

func (c *AuthLogoutCmd) Run(ctx *RunContext) error {
	cfg, err := ctx.Config()
	if err != nil {
		return err
	}

	email := c.Email
	if email == "" {
		email = ctx.Flags.Account
	}
	if email == "" {
		email = cfg.GetDefaultAccount()
	}
	if email == "" {
		return fmt.Errorf("no account specified. Use --account or pass an email argument")
	}

	clientCfg := cfg.GetClient(email)
	auth, err := ctx.Authenticator(clientCfg.ClientID, clientCfg.TenantID)
	if err != nil {
		return err
	}

	if err := auth.Logout(email); err != nil {
		return err
	}

	cfg.RemoveAccount(email)
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}

	fmt.Printf("Logged out %s\n", outfmt.Sanitize(email))
	return nil
}

type AuthCleanCmd struct{}

func (c *AuthCleanCmd) Run(ctx *RunContext) error {
	if !ctx.Flags.Force {
		return fmt.Errorf("this will remove ALL stored accounts and tokens; use --force to confirm")
	}

	cfg, err := ctx.Config()
	if err != nil {
		return err
	}

	// Use a temporary authenticator to list and remove accounts
	auth, err := ctx.Authenticator("", "")
	if err != nil {
		return err
	}

	accounts, err := auth.ListAccounts()
	if err != nil {
		return err
	}

	var errs []error
	var removed int
	for _, acct := range accounts {
		clientCfg := cfg.GetClient(acct.Email)
		a, err := ctx.Authenticator(clientCfg.ClientID, clientCfg.TenantID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %s\n", outfmt.Sanitize(acct.Email), outfmt.Sanitize(err.Error()))
			errs = append(errs, fmt.Errorf("creating authenticator for %s: %w", acct.Email, err))
			continue
		}
		if err := a.Logout(acct.Email); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not remove %s: %s\n", outfmt.Sanitize(acct.Email), outfmt.Sanitize(err.Error()))
			errs = append(errs, err)
			continue
		}
		cfg.RemoveAccount(acct.Email)
		removed++
	}

	// Clean up orphaned keyring tokens that no longer have account files.
	// This catches tokens left behind if an account file was deleted manually
	// or if a previous logout partially failed.
	orphaned := 0
	if keys, err := auth.Store.Keys(); err == nil {
		for _, key := range keys {
			if secrets.IsTokenKey(key) {
				email := strings.TrimPrefix(key, "olk:token:")
				if err := auth.CleanOrphanedToken(email); err != nil {
					fmt.Fprintf(os.Stderr, "warning: could not clean orphaned token %s: %s\n", outfmt.Sanitize(key), outfmt.Sanitize(err.Error()))
					errs = append(errs, err)
				} else {
					orphaned++
				}
			}
		}
	}

	if err := cfg.Save(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}

	if len(errs) > 0 {
		if removed > 0 || orphaned > 0 {
			msg := fmt.Sprintf("Removed %d account(s) and their tokens.", removed)
			if orphaned > 0 {
				msg += fmt.Sprintf(" Cleaned up %d orphaned token(s).", orphaned)
			}
			fmt.Println(msg)
		}
		return errors.Join(errs...)
	}

	msg := fmt.Sprintf("Removed %d account(s) and their tokens.", removed)
	if orphaned > 0 {
		msg += fmt.Sprintf(" Cleaned up %d orphaned token(s).", orphaned)
	}
	fmt.Println(msg)
	return nil
}

type AuthListCmd struct{}

func (c *AuthListCmd) Run(ctx *RunContext) error {
	cfg, err := ctx.Config()
	if err != nil {
		return err
	}

	// Use a temporary authenticator just to list accounts
	auth, err := ctx.Authenticator("", "")
	if err != nil {
		return err
	}

	accounts, err := auth.ListAccounts()
	if err != nil {
		return err
	}

	if len(accounts) == 0 {
		if ctx.Flags.JSON {
			return ctx.Printer().PrintJSON([]msauth.AccountInfo{}, 0, "")
		}
		fmt.Println("No accounts configured. Run 'olk auth login' to get started.")
		return nil
	}

	defaultAccount := cfg.GetDefaultAccount()
	printer := ctx.Printer()

	if ctx.Flags.JSON {
		return printer.PrintJSON(accounts, len(accounts), "")
	}

	headers := []string{"EMAIL", "NAME", "DEFAULT"}
	rows := make([][]string, 0, len(accounts))
	for _, a := range accounts {
		def := ""
		if strings.EqualFold(a.Email, defaultAccount) {
			def = "*"
		}
		rows = append(rows, []string{a.Email, a.DisplayName, def})
	}

	return printer.PrintTable(headers, rows)
}

type AuthStatusCmd struct{}

func (c *AuthStatusCmd) Run(ctx *RunContext) error {
	cfg, err := ctx.Config()
	if err != nil {
		return err
	}

	email := ctx.Flags.Account
	if email == "" {
		email = cfg.GetDefaultAccount()
	}
	if email == "" {
		if ctx.Flags.JSON {
			return ctx.Printer().PrintJSON(struct {
				Account       string `json:"account,omitempty"`
				Authenticated bool   `json:"authenticated"`
				Status        string `json:"status"`
			}{
				Status: "unconfigured",
			}, 0, "")
		}
		fmt.Println("No account configured. Run 'olk auth login' to get started.")
		return nil
	}

	// Try to get a credential to verify token is valid
	_, err = ctx.GraphClient()
	if err != nil {
		if !ctx.Flags.JSON {
			fmt.Printf("Account: %s\nStatus: Invalid (token expired or revoked)\n", outfmt.Sanitize(email))
			fmt.Println("Run 'olk auth login' to re-authenticate.")
		}
		return fmt.Errorf("graph client: %w", err)
	}

	if ctx.Flags.JSON {
		return ctx.Printer().PrintJSON(struct {
			Account       string `json:"account,omitempty"`
			Authenticated bool   `json:"authenticated"`
			Status        string `json:"status"`
		}{
			Account:       email,
			Authenticated: true,
			Status:        "authenticated",
		}, 1, "")
	}

	fmt.Printf("Account: %s\nStatus: Authenticated\n", outfmt.Sanitize(email))
	return nil
}
