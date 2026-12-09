package registry

import (
	"regexp"
	"strconv"
	"strings"
)

var versionRE = regexp.MustCompile(`^([vV]?)(\d+(?:\.\d+)*)(.*)$`)

type tagVersion struct {
	prefix, suffix string
	nums           []int
}

func parseVersion(tag string) (tagVersion, bool) {
	m := versionRE.FindStringSubmatch(tag)
	if m == nil {
		return tagVersion{}, false
	}
	v := tagVersion{prefix: m[1], suffix: m[3]}
	for _, p := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return tagVersion{}, false
		}
		v.nums = append(v.nums, n)
	}
	return v, true
}

func (v tagVersion) sameShape(o tagVersion) bool {
	// Date-style versions (2024.05.13) and semver (1.25.3) don't mix, even
	// with the same number of parts.
	return v.prefix == o.prefix && v.suffix == o.suffix && len(v.nums) == len(o.nums) &&
		(v.nums[0] >= 1000) == (o.nums[0] >= 1000)
}

func (v tagVersion) greater(o tagVersion) bool {
	for i := range v.nums {
		if v.nums[i] != o.nums[i] {
			return v.nums[i] > o.nums[i]
		}
	}
	return false
}

// NewerTag picks the tag current should move to: the highest tag of the
// same shape (same prefix and suffix, same number of version parts, so
// 1.25.3 → 1.25.4 or 1.26.0, 16-alpine → 17-alpine, never 1.25 → latest).
// It returns current when nothing newer exists or current isn't a version
// (latest, stable, ...: those are checked by digest), and "unknown" when
// the registry has no tags at all.
func NewerTag(tags []string, current string) string {
	if len(tags) == 0 {
		return "unknown"
	}
	cur, ok := parseVersion(current)
	if !ok {
		return current
	}
	best, bestTag := cur, current
	for _, t := range tags {
		v, ok := parseVersion(t)
		if ok && v.sameShape(cur) && v.greater(best) {
			best, bestTag = v, t
		}
	}
	return bestTag
}
