package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
)

func TestConnectorAuthStatusLoginAndLogoutBoilerplate(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	t.Setenv(config.LinearOAuthClientIDEnv, "")
	baseDir, runner := setupSourcesProject(t, "")
	if err := os.WriteFile(filepath.Join(baseDir, "config.yaml"), []byte("onboarding_completed: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "connector", "auth", "status", "--json")
	if code != 0 {
		t.Fatalf("auth status failed (%d): %s", code, out)
	}
	var st linearAuthStatus
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if st.AuthMode != "none" || st.Ready || st.OAuthConfigured {
		t.Fatalf("unexpected initial auth status: %+v", st)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "auth", "login")
	if code == 0 || !strings.Contains(out, "oauth client ID is not configured") {
		t.Fatalf("expected unconfigured oauth login error (%d):\n%s", code, out)
	}

	if err := os.WriteFile(filepath.Join(baseDir, "config.yaml"), []byte("onboarding_completed: true\nlinear:\n  oauth_client_id: cid-cli-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "auth", "login", "--json")
	if code != 0 {
		t.Fatalf("auth login with client_id failed (%d): %s", code, out)
	}
	var loginRes map[string]string
	if err := json.Unmarshal([]byte(out), &loginRes); err != nil {
		t.Fatalf("invalid login json: %v\n%s", err, out)
	}
	if !strings.Contains(loginRes["authorize_url"], "client_id=cid-cli-1") || !strings.Contains(loginRes["authorize_url"], "code_challenge_method=S256") {
		t.Fatalf("unexpected authorize_url: %+v", loginRes)
	}

	tokenPath := filepath.Join(baseDir, "linear-oauth.json")
	if err := issues.SaveLinearOAuthToken(tokenPath, &issues.LinearOAuthToken{
		AccessToken: "lin_oauth_secret_val",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "auth", "status", "--json")
	if code != 0 || strings.Contains(out, "lin_oauth_secret_val") {
		t.Fatalf("auth status failed or leaked token (%d): %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if st.AuthMode != "oauth" || !st.Ready || st.OAuthTokenState != "valid" {
		t.Fatalf("expected valid oauth status, got %+v", st)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "auth", "logout", "--local")
	if code != 0 {
		t.Fatalf("auth logout failed (%d): %s", code, out)
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatalf("expected token file deleted, err=%v", err)
	}
}
