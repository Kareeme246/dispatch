package tools

import (
	"regexp"
	"strconv"
	"strings"
)

type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

var (
	releaseTagPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	gitDescribeSuffix = regexp.MustCompile(`-[0-9]+-g[0-9a-fA-F]+(-dirty)?$`)
)

func IsValidReleaseTag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" || strings.Contains(tag, "..") || strings.HasSuffix(tag, "-") || strings.HasSuffix(tag, ".") {
		return false
	}
	if !releaseTagPattern.MatchString(tag) {
		return false
	}
	_, ok := ParseSemver(tag)
	return ok
}

func ParseSemver(raw string) (Semver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return Semver{}, false
	}
	if core, _, ok := strings.Cut(s, "+"); ok {
		s = core
	}
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Semver{}, false
	}
	major, ok := parseNonNegDecimal(parts[0])
	if !ok {
		return Semver{}, false
	}
	minor, ok := parseNonNegDecimal(parts[1])
	if !ok {
		return Semver{}, false
	}
	patch, ok := parseNonNegDecimal(parts[2])
	if !ok {
		return Semver{}, false
	}
	return Semver{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: pre,
	}, true
}

func parseNonNegDecimal(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func IsDevVersion(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch lower {
	case "", "dev", "(devel)", "none", "unknown":
		return true
	}
	if strings.HasSuffix(lower, "-dev") || strings.HasSuffix(lower, "-dirty") || gitDescribeSuffix.MatchString(lower) {
		return true
	}
	_, ok := ParseSemver(raw)
	return !ok
}

func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	return comparePrerelease(a.Prerelease, b.Prerelease)
}

func comparePrerelease(a, b string) int {
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	n := len(ap)
	if len(bp) < n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		if ap[i] == bp[i] {
			continue
		}
		ai, aNum := parseNonNegDecimal(ap[i])
		bi, bNum := parseNonNegDecimal(bp[i])
		switch {
		case aNum && bNum:
			return cmpInt(ai, bi)
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			return strings.Compare(ap[i], bp[i])
		}
	}
	return cmpInt(len(ap), len(bp))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func IsNewerVersion(current, latest string) bool {
	latestV, ok := ParseSemver(latest)
	if !ok {
		return false
	}
	curTrim := strings.TrimSpace(current)
	if gitDescribeSuffix.MatchString(curTrim) {
		baseStr := gitDescribeSuffix.ReplaceAllString(curTrim, "")
		if baseV, baseOK := ParseSemver(baseStr); baseOK {
			return CompareSemver(latestV, baseV) > 0
		}
		return false
	}
	curV, ok := ParseSemver(curTrim)
	if !ok {
		return false
	}
	return CompareSemver(latestV, curV) > 0
}
