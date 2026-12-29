package sandboxboard

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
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
		return originURLAllowed(origin, r.Host, extraHosts, false)
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	referer := strings.TrimSpace(r.Header.Get("Referer"))
	if referer == "" {
		return false
	}
	return originURLAllowed(referer, r.Host, extraHosts, true)
}

func originURLAllowed(raw, reqHost string, extraHosts []string, allowPath bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if !allowPath && (u.Path != "" || u.RawQuery != "" || u.Fragment != "") {
		return false
	}
	if !AllowedHost(u.Host, extraHosts) {
		return false
	}
	return strings.EqualFold(u.Host, strings.TrimSpace(reqHost))
}

func hostWithoutPort(authority string) string {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return ""
	}
	for i := 0; i < len(authority); i++ {
		c := authority[i]
		valid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == ':' || c == '[' || c == ']'
		if !valid {
			return ""
		}
	}
	if strings.HasPrefix(authority, "[") {
		if strings.HasSuffix(authority, "]") {
			inner := authority[1 : len(authority)-1]
			if !isIPv6Literal(inner) {
				return ""
			}
			return inner
		}
		h, p, err := net.SplitHostPort(authority)
		if err != nil || !validPort(p) || !isIPv6Literal(h) {
			return ""
		}
		return h
	}
	if strings.ContainsAny(authority, "[]") {
		return ""
	}
	if strings.Contains(authority, ":") {
		h, p, err := net.SplitHostPort(authority)
		if err != nil || h == "" || !validPort(p) {
			return ""
		}
		return h
	}
	return authority
}

func isIPv6Literal(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6() && !addr.Is4In6() && addr.Zone() == ""
}

func validPort(port string) bool {
	if port == "" || port[0] == '0' {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}
