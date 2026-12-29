package sandboxboard

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	artifactPathPattern  = regexp.MustCompile(`^/artifact/([^/]+)(?:/.*)?$`)
	exportPathPattern    = regexp.MustCompile(`^/api/([^/]+)/export$`)
	sessionPathPattern   = regexp.MustCompile(`^/session/([^/]+)$`)
	eventsPathPattern    = regexp.MustCompile(`^/events/([^/]+)$`)
	allowedSessionAPI    = regexp.MustCompile(`^/api/[^/]+/(prompts|chrome-loads/begin|artifact-loads/begin|layout-diagnostics|layout-warnings|layout-warnings/queue|layout-warnings/dismiss|artifact-failures|end|export|mermaid-sources|whiteboard/[^/]+|whiteboard-channel|whiteboard/[^/]+/feedback-files|attachments|attachments/[^/]+)$`)
	iframeSandboxPattern = regexp.MustCompile(`(<iframe\b[^>]*\bid="artifact"[^>]*\bsandbox=")[^"]*(")`)
	shareButtonPattern   = regexp.MustCompile(`(<button\b[^>]*\bid="shareArtifact"[^>]*)(>)`)
	safeSessionKey       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

func ArtifactCSP(origin, sessionKey string) string {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" || !safeSessionKey.MatchString(sessionKey) {
		return ExportCSP()
	}
	artPrefix := origin + "/artifact/" + sessionKey + "/"
	return fmt.Sprintf(
		"sandbox allow-scripts allow-forms; "+
			"default-src 'none'; "+
			"script-src %s/sdk.js %s/design/ %s 'unsafe-inline'; "+
			"style-src %s/design/ %s 'unsafe-inline'; "+
			"img-src %s data: blob:; "+
			"font-src %s data:; "+
			"media-src %s data:; "+
			"connect-src 'none'; "+
			"form-action 'none'; "+
			"frame-src 'none'; "+
			"object-src 'none'; "+
			"base-uri 'none'",
		origin, origin, artPrefix,
		origin, artPrefix,
		artPrefix,
		artPrefix,
		artPrefix,
	)
}

func ExportCSP() string {
	return "sandbox allow-scripts allow-forms; " +
		"default-src 'none'; " +
		"script-src 'unsafe-inline'; " +
		"style-src 'unsafe-inline'; " +
		"img-src data: blob:; " +
		"font-src data:; " +
		"media-src data:; " +
		"connect-src 'none'; " +
		"form-action 'none'; " +
		"frame-src 'none'; " +
		"object-src 'none'; " +
		"base-uri 'none'"
}

func TightenChromeHTML(body []byte) []byte {
	out := iframeSandboxPattern.ReplaceAll(body, []byte(`${1}allow-scripts allow-forms${2}`))
	out = shareButtonPattern.ReplaceAllFunc(out, func(match []byte) []byte {
		if bytes.Contains(match, []byte(" hidden")) {
			return match
		}
		return shareButtonPattern.ReplaceAll(match, []byte(`${1} hidden${2}`))
	})
	return out
}

func RouteAllowed(method, reqPath string) bool {
	if strings.Contains(reqPath, "..") {
		return false
	}
	switch {
	case reqPath == "/health":
		return method == http.MethodGet
	case reqPath == "/chrome-client.js", reqPath == "/chrome.css", reqPath == "/sdk.js", reqPath == "/whiteboard-frame", reqPath == "/api/whiteboard-libraries":
		return method == http.MethodGet
	case strings.HasPrefix(reqPath, "/design/"), strings.HasPrefix(reqPath, "/whiteboard-assets/"):
		return method == http.MethodGet
	case sessionPathPattern.MatchString(reqPath):
		return method == http.MethodGet
	case artifactPathPattern.MatchString(reqPath):
		return method == http.MethodGet || method == http.MethodHead
	case eventsPathPattern.MatchString(reqPath):
		return method == http.MethodGet
	case allowedSessionAPI.MatchString(reqPath):
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
			return true
		}
	}
	return false
}

func AllowedHost(hostHeader string, extraHosts []string) bool {
	name := hostWithoutPort(hostHeader)
	if name == "" {
		return false
	}
	switch strings.ToLower(name) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	for _, extra := range extraHosts {
		if extra != "" && strings.EqualFold(name, strings.TrimSpace(extra)) {
			return true
		}
	}
	return false
}

func OriginAllowed(r *http.Request, extraHosts []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !AllowedHost(u.Host, extraHosts) {
			return false
		}
		return strings.EqualFold(u.Host, strings.TrimSpace(r.Host))
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	referer := strings.TrimSpace(r.Header.Get("Referer"))
	if referer == "" {
		return true
	}
	u, err := url.Parse(referer)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !AllowedHost(u.Host, extraHosts) {
		return false
	}
	return strings.EqualFold(u.Host, strings.TrimSpace(r.Host))
}

func hostWithoutPort(authority string) string {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return ""
	}
	if strings.ContainsAny(authority, " \t\r\n/\\@") {
		return ""
	}
	if h, _, err := net.SplitHostPort(authority); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(authority, "[]")
}
