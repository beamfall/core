package updatecheck

import (
	"strconv"
	"strings"
)

// version is a parsed release number: dot-separated numeric components plus
// optional semver pre-release identifiers ("1.6.0-beta.2" -> [1 6 0], [beta 2]).
type version struct {
	nums []int
	pre  []string
}

// isNewer reports whether latest is a strictly newer release than current.
//
// Versions are compared as dot-separated numeric components (major.minor.patch
// …), tolerant of a leading "v" and of a "+build" suffix (ignored). A
// pre-release suffix follows semver precedence: "1.6.0-beta.1" < "1.6.0-beta.2"
// < "1.6.0", so a stable release is newer than its same-base beta.
//
// If EITHER version is not parseable as a numeric version (notably the running
// "development" build, which has no release number), isNewer returns false: a
// non-release build is never nagged to "update", since there is nothing to
// compare it against.
func isNewer(latest, current string) bool {
	lv, ok := parseVersion(latest)
	if !ok {
		return false
	}
	cv, ok := parseVersion(current)
	if !ok {
		return false
	}
	return compareVersions(lv, cv) > 0
}

// parseVersion splits a version string into its numeric components and
// pre-release identifiers, dropping a leading "v" and any "+" build suffix. It
// returns ok=false when there is no numeric component at all (e.g.
// "development") or a pre-release identifier is empty.
func parseVersion(v string) (version, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	var out version
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre := v[i+1:]
		v = v[:i]
		for _, id := range strings.Split(pre, ".") {
			if id == "" {
				return version{}, false
			}
			out.pre = append(out.pre, id)
		}
	}
	if v == "" {
		return version{}, false
	}
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return version{}, false
		}
		out.nums = append(out.nums, n)
	}
	return out, true
}

// compareVersions returns >0 if a is a higher version than b, <0 if lower, 0 if
// equal. Missing trailing components compare as zero ("1.6" == "1.6.0"); a
// version without a pre-release outranks the same core with one.
func compareVersions(a, b version) int {
	if c := compare(a.nums, b.nums); c != 0 {
		return c
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if c := comparePreIdentifier(a.pre[i], b.pre[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(a.pre) > len(b.pre):
		return 1
	case len(a.pre) < len(b.pre):
		return -1
	}
	return 0
}

// comparePreIdentifier orders pre-release identifiers per semver: numeric ones
// numerically and below alphanumeric ones, alphanumeric ones lexically.
func comparePreIdentifier(a, b string) int {
	an, aerr := strconv.Atoi(a)
	bn, berr := strconv.Atoi(b)
	switch {
	case aerr == nil && berr == nil:
		if an != bn {
			if an > bn {
				return 1
			}
			return -1
		}
		return 0
	case aerr == nil:
		return -1
	case berr == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// compare returns >0 if a is a higher version than b, <0 if lower, 0 if equal.
// Missing trailing components compare as zero ("1.6" == "1.6.0").
func compare(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av != bv {
			if av > bv {
				return 1
			}
			return -1
		}
	}
	return 0
}
