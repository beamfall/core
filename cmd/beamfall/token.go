package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
)

func tokenCommand(ctx context.Context, args []string, stdout io.Writer) error {
	if helpArg(args) {
		_, err := fmt.Fprint(stdout, tokenHelp)
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("token subcommand is required\n\n%s", tokenHelp)
	}
	sub, rest := args[0], args[1:] // #nosec G602 -- len(args) == 0 returns above, so args[0] and args[1:] are in range
	switch sub {
	case "create":
		return tokenCreate(ctx, rest, stdout)
	case "list":
		return tokenList(ctx, rest, stdout)
	case "revoke":
		return tokenRevoke(ctx, rest, stdout)
	default:
		return fmt.Errorf("unknown token subcommand %q", sub)
	}
}

// #nosec G101 -- CLI help text, not a credential
const tokenHelp = `Usage: beamfall token <command>

Commands:
  create   create a local API token while the server is stopped
           (--access cli|diagnostics|agent, --expires 30d|720h|2027-03-01)
  list     list API tokens through the running server
  revoke   revoke an API token through the running server

An agent token needs --expires, at most 90 days ahead; other tiers may omit it
and never expire. The server accepts diagnostics and agent tokens only when its
agent access setting allows them: BEAMFALL_AGENT_ACCESS=off|diagnostics|agent
(or --agent-access). The default, off, accepts cli tokens only.
`

func tokenCreate(ctx context.Context, args []string, stdout io.Writer) error {
	cfg := config.Default()
	if value := os.Getenv("BEAMFALL_DATA_DIR"); value != "" {
		cfg.DataDir = value
	}
	var name, accessFlag, expiresFlag string
	fs := commandFlagSet("beamfall token create", stdout)
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "data directory")
	fs.StringVar(&name, "name", "", "token name")
	fs.StringVar(&accessFlag, "access", string(store.APITokenAccessCLI), "token tier: cli (operator CLI commands), diagnostics (also every admin read) or agent (also admin mutations, except minting credentials)")
	fs.StringVar(&expiresFlag, "expires", "", "when the token stops working: a duration (720h, 30d) or a date (2027-03-01 or RFC 3339); required for agent, at most 90 days")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	access, err := store.ParseAPITokenAccess(accessFlag)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	expiresAt, err := parseTokenExpiry(expiresFlag, now)
	if err != nil {
		return err
	}
	if access != store.APITokenAccessCLI && !auth.AgentAPICompiled {
		return fmt.Errorf("--access %s: this build has no agent API, so only cli tokens can authenticate", access)
	}
	if access == store.APITokenAccessAgent && expiresAt.IsZero() {
		return fmt.Errorf("--expires is required for an agent token (at most 90 days, for example --expires 30d)")
	}
	st, closeStore, err := openOfflineStore(ctx, cfg.DataDir, store.Options{})
	if err != nil {
		return err
	}
	defer closeStore()
	_, fullToken, err := st.CreateAPITokenWithAccess(ctx, name, access, expiresAt, now)
	if err != nil {
		return err
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "%s\n", fullToken)
	}
	return nil
}

func tokenList(ctx context.Context, args []string, stdout io.Writer) error {
	var opts cliHTTPOptions
	fs := commandFlagSet("beamfall token list", stdout)
	addHTTPFlags(fs, &opts)
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	var resp struct {
		APITokens []cliAPITokenInfo `json:"apiTokens"`
	}
	if err := cliGraphQL(ctx, opts,
		"query APITokens { apiTokens { id name createdAt lastUsedAt revoked access expiresAt } }",
		map[string]any{},
		&resp,
	); err != nil {
		return err
	}
	for _, token := range resp.APITokens {
		if stdout != nil {
			expires := token.ExpiresAt
			if expires == "" {
				expires = "never"
			}
			_, _ = fmt.Fprintf(stdout, "id=%s name=%q access=%s created=%s last_used=%s expires=%s revoked=%t\n", token.ID, token.Name, token.Access, token.CreatedAt, token.LastUsedAt, expires, token.Revoked)
		}
	}
	return nil
}

func tokenRevoke(ctx context.Context, args []string, stdout io.Writer) error {
	var opts cliHTTPOptions
	var id string
	fs := commandFlagSet("beamfall token revoke", stdout)
	addHTTPFlags(fs, &opts)
	fs.StringVar(&id, "id", "", "token id")
	if helped, err := parseCommandFlags(fs, args); err != nil || helped {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if id == "" {
		return fmt.Errorf("--id is required")
	}
	var resp struct {
		RevokeAPIToken cliAPITokenInfo `json:"revokeApiToken"`
	}
	if err := cliGraphQL(ctx, opts,
		"mutation RevokeAPIToken($id: String!) { revokeApiToken(id: $id) { id name createdAt lastUsedAt revoked } }",
		map[string]any{"id": id},
		&resp,
	); err != nil {
		return err
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "id=%s revoked=%t\n", resp.RevokeAPIToken.ID, resp.RevokeAPIToken.Revoked)
	}
	return nil
}

type cliAPITokenInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt"`
	Revoked    bool   `json:"revoked"`
	Access     string `json:"access"`
	ExpiresAt  string `json:"expiresAt"`
}

// parseTokenExpiry reads --expires (CORE-4044): empty for no expiry, a Go
// duration (720h), a whole number of days (30d), a date (2027-03-01, midnight
// UTC) or an RFC 3339 time.
func parseTokenExpiry(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > 3650 {
			return time.Time{}, fmt.Errorf("--expires %q: days must be a whole number from 1 to 3650", value)
		}
		return now.Add(time.Duration(n) * 24 * time.Hour), nil
	}
	if d, err := time.ParseDuration(value); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("--expires %q: duration must be positive", value)
		}
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.DateOnly, value); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("--expires %q: use a duration (720h, 30d) or a date (2027-03-01 or RFC 3339)", value)
}
