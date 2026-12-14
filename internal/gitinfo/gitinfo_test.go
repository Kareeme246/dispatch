package gitinfo

import "testing"

func TestParseRemoteURL(t *testing.T) {
	cases := []struct {
		raw   string
		host  string
		owner string
		repo  string
	}{
		{"https://github.com/acme/dispatch.git", "github.com", "acme", "dispatch"},
		{"https://github.com/acme/dispatch", "github.com", "acme", "dispatch"},
		{"git@github.com:acme/private-repo.git", "github.com", "acme", "private-repo"},
		{"ssh://git@git.enterprise.internal:2222/team/service.git", "git.enterprise.internal", "team", "service"},
		{"", "", "", ""},
	}
	for _, tc := range cases {
		h, o, r := ParseRemoteURL(tc.raw)
		if h != tc.host || o != tc.owner || r != tc.repo {
			t.Fatalf("ParseRemoteURL(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.raw, h, o, r, tc.host, tc.owner, tc.repo)
		}
	}
}
