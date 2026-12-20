package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/spf13/cobra"
)

type linearAuthStatus struct {
	Connector       string `json:"connector"`
	AuthMode        string `json:"auth_mode"`
	Ready           bool   `json:"ready"`
	KeyOrigin       string `json:"key_origin,omitempty"`
	OAuthConfigured bool   `json:"oauth_configured"`
	OAuthClientFrom string `json:"oauth_client_origin,omitempty"`
	OAuthRedirect   string `json:"oauth_redirect_uri"`
	OAuthTokenState string `json:"oauth_token_state"`
	OAuthExpiresAt  string `json:"oauth_expires_at,omitempty"`
}

func (a *app) buildLinearAuthStatus() linearAuthStatus {
	oauth := issues.NewLinearOAuthClient(a.cfg)
	st := linearAuthStatus{
		Connector:       "linear",
		AuthMode:        "none",
		OAuthConfigured: oauth.Configured(),
		OAuthClientFrom: oauth.ClientIDOrigin,
		OAuthRedirect:   oauth.RedirectURI,
		OAuthTokenState: "absent",
	}
	if key, origin := a.cfg.LinearAPIKey(); key != "" {
		st.AuthMode = "api_key"
		st.KeyOrigin = origin
		st.Ready = true
	}
	if tok, err := issues.LoadLinearOAuthToken(a.cfg.LinearOAuthTokenPath()); err == nil {
		now := time.Now()
		if !tok.ExpiresAt.IsZero() {
			st.OAuthExpiresAt = tok.ExpiresAt.UTC().Format(time.RFC3339)
		}
		switch {
		case tok.Valid(now):
			st.OAuthTokenState = "valid"
			if st.AuthMode == "none" {
				st.AuthMode = "oauth"
				st.Ready = true
			}
		case tok.CanRefresh() && oauth.Configured():
			st.OAuthTokenState = "refreshable"
			if st.AuthMode == "none" {
				st.AuthMode = "oauth"
				st.Ready = true
			}
		default:
			st.OAuthTokenState = "expired"
		}
	}
	return st
}

func (a *app) newConnectorAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "auth",
		Short:   "Inspect or manage Linear connector authentication",
		Example: "dispatch connector auth status\ndispatch connector auth login\ndispatch connector auth logout",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}
	cmd.AddCommand(
		a.newConnectorAuthStatusCmd(),
		a.newConnectorAuthLoginCmd(),
		a.newConnectorAuthLogoutCmd(),
	)
	return cmd
}

func (a *app) newConnectorAuthStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Show Linear connector API key and OAuth status",
		Example: "dispatch connector auth status\ndispatch connector auth status --json",
		Args:    exactArgs(0, "dispatch connector auth status accepts no arguments", "Run 'dispatch connector auth status'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			st := a.buildLinearAuthStatus()
			doc := axi.NewDoc().
				KV("connector", st.Connector).
				KV("auth_mode", st.AuthMode).
				KV("ready", fmt.Sprintf("%t", st.Ready)).
				KV("oauth_configured", fmt.Sprintf("%t", st.OAuthConfigured)).
				KV("oauth_redirect_uri", st.OAuthRedirect).
				KV("oauth_token_state", st.OAuthTokenState)
			if st.KeyOrigin != "" {
				doc.KV("key_origin", st.KeyOrigin)
			}
			if st.OAuthClientFrom != "" {
				doc.KV("oauth_client_origin", st.OAuthClientFrom)
			}
			if st.OAuthExpiresAt != "" {
				doc.KV("oauth_expires_at", st.OAuthExpiresAt)
			}
			doc.Help(
				"Set LINEAR_API_KEY or linear.api_key in ~/.dispatch/config.yaml to use a Personal API key",
				"Set LINEAR_OAUTH_CLIENT_ID or linear.oauth_client_id to configure Linear OAuth",
			)
			return a.writeOutput(st, doc)
		},
	}
}

func (a *app) newConnectorAuthLoginCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "login",
		Short:   "Prepare a Linear OAuth PKCE authorization request",
		Example: "dispatch connector auth login",
		Args:    exactArgs(0, "dispatch connector auth login accepts no arguments", "Run 'dispatch connector auth login'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			oauth := issues.NewLinearOAuthClient(a.cfg)
			if !oauth.Configured() {
				return runtimeError(issues.ErrLinearOAuthNotConfigured,
					fmt.Sprintf("Create a Public (PKCE) OAuth app in Linear with callback URL %s", oauth.RedirectURI),
					fmt.Sprintf("Set %s or linear.oauth_client_id in ~/.dispatch/config.yaml", config.LinearOAuthClientIDEnv),
					"Or set LINEAR_API_KEY with a Personal API key from Linear -> Settings -> Account -> Security & Access",
				)
			}
			pair, err := issues.NewPKCEPair()
			if err != nil {
				return runtimeError(err)
			}
			state, err := issues.NewOAuthState()
			if err != nil {
				return runtimeError(err)
			}
			authURL, err := oauth.AuthorizeURL(state, pair.Challenge)
			if err != nil {
				return runtimeError(err)
			}
			out := map[string]any{
				"connector":     "linear",
				"status":        "boilerplate",
				"redirect_uri":  oauth.RedirectURI,
				"authorize_url": authURL,
			}
			doc := axi.NewDoc().
				KV("connector", "linear").
				KV("status", "boilerplate").
				KV("redirect_uri", oauth.RedirectURI).
				KV("authorize_url", authURL).
				Help(
					"Linear OAuth PKCE boilerplate is ready; local callback listener wiring is pending full OAuth enablement",
					"Run 'dispatch connector auth status' to check Linear credentials",
				)
			return a.writeOutput(out, doc)
		},
	}
}

func (a *app) newConnectorAuthLogoutCmd() *cobra.Command {
	var localOnly bool
	cmd := &cobra.Command{
		Use:     "logout",
		Short:   "Remove stored Linear OAuth credentials",
		Example: "dispatch connector auth logout\ndispatch connector auth logout --local",
		Args:    exactArgs(0, "dispatch connector auth logout accepts no arguments", "Run 'dispatch connector auth logout'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			oauth := issues.NewLinearOAuthClient(a.cfg)
			var token string
			if tok, err := issues.LoadLinearOAuthToken(a.cfg.LinearOAuthTokenPath()); err == nil {
				token = strings.TrimSpace(tok.AccessToken)
			}
			revokeNote := "removed local token"
			if token != "" && !localOnly {
				if err := oauth.Revoke(ctx, token); err != nil {
					if delErr := issues.DeleteLinearOAuthToken(a.cfg.LinearOAuthTokenPath()); delErr != nil {
						return runtimeError(delErr)
					}
					revokeNote = fmt.Sprintf("removed local token (remote revoke failed: %v)", err)
				} else {
					revokeNote = "revoked and removed local token"
				}
			} else if err := issues.DeleteLinearOAuthToken(a.cfg.LinearOAuthTokenPath()); err != nil {
				return runtimeError(err)
			}
			out := map[string]any{
				"connector": "linear",
				"status":    "logged_out",
				"note":      revokeNote,
			}
			doc := axi.NewDoc().
				KV("connector", "linear").
				KV("status", "logged_out").
				KV("note", revokeNote).
				Help("Run 'dispatch connector auth status' to verify")
			return a.writeOutput(out, doc)
		},
	}
	cmd.Flags().BoolVar(&localOnly, "local", false, "Delete the local OAuth token without calling Linear's revoke endpoint")
	return cmd
}
