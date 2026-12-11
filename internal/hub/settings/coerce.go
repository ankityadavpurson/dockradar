package settings

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var urlRE = regexp.MustCompile(`^https?://[^\s/]+`)

func hasSpace(s string) bool { return strings.IndexFunc(s, unicode.IsSpace) >= 0 }

// validEmail matches v13's ^[^@\s]+@[^@\s]+$ (with Unicode whitespace).
func validEmail(s string) bool {
	local, domain, ok := strings.Cut(s, "@")
	return ok && local != "" && domain != "" && !strings.Contains(domain, "@") && !hasSpace(s)
}

var errWholeNumber = fmt.Errorf("Must be a whole number.")

func toInt(value any) (int, error) {
	switch v := value.(type) {
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) || math.Abs(v) > 1<<53 {
			return 0, errWholeNumber
		}
		return int(v), nil
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i), nil
		}
		f, err := v.Float64()
		if err != nil {
			return 0, errWholeNumber
		}
		return toInt(f)
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, errWholeNumber
		}
		return i, nil
	default: // bool, nil, objects
		return 0, errWholeNumber
	}
}

// Coerce validates and normalises one submitted value. The error message is
// shown next to the field in the UI.
func Coerce(s *Setting, value any) (any, error) {
	switch s.Kind {
	case KindInt:
		n, err := toInt(value)
		if err != nil {
			return nil, err
		}
		if s.Min != nil && n < *s.Min {
			return nil, fmt.Errorf("Must be at least %d.", *s.Min)
		}
		if s.Max != nil && n > *s.Max {
			return nil, fmt.Errorf("Must be at most %d.", *s.Max)
		}
		return n, nil
	case KindBool:
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("Must be true or false.")
		}
		return b, nil
	}

	str, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("Must be text.")
	}

	if s.Kind == KindSecret {
		// Kept verbatim (passwords may start or end with spaces), but a
		// newline would corrupt SMTP auth / the header compare.
		if strings.ContainsAny(str, "\r\n") {
			return nil, fmt.Errorf("Must be a single line.")
		}
		if s.Key == "API_KEY" && str != "" && (utf8.RuneCountInString(str) < 8 || hasSpace(str)) {
			return nil, fmt.Errorf("Use at least 8 characters, without spaces.")
		}
		return str, nil
	}

	str = strings.TrimSpace(str)
	switch s.Kind {
	case KindList:
		var parts []string
		for _, p := range splitList(str) {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, ", "), nil
	case KindEmail:
		if str != "" && !validEmail(str) {
			return nil, fmt.Errorf("Enter a single email address, like name@example.com.")
		}
		if str == "" && s.Key == "EMAIL_FROM" {
			return nil, fmt.Errorf("A sender address is required.")
		}
		return str, nil
	case KindURL:
		if str != "" && !urlRE.MatchString(str) {
			return nil, fmt.Errorf("Must start with http:// or https://.")
		}
		return strings.TrimRight(str, "/"), nil
	}
	if hasSpace(str) {
		return nil, fmt.Errorf("Must not contain spaces.")
	}
	return str, nil
}

// splitList splits a list setting on commas and line breaks (the UI edits
// it one name per line; the env file uses commas).
func splitList(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' })
}

// ParseHidden turns HIDDEN_REPOSITORY into a set of lower-cased names.
func ParseHidden(raw string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, p := range splitList(raw) {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out[p] = struct{}{}
		}
	}
	return out
}
