// Package dotenv loads KEY=VALUE files the way DockRadar v13 did with
// python-dotenv: existing environment variables win, values may be quoted,
// and ${VAR} is expanded unless the file is installer-managed (literal).
package dotenv

import (
	"bufio"
	"os"
	"regexp"
	"strings"
)

var (
	lineRE = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_.]*)\s*=\s*(.*)$`)
	varRE  = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)
)

// Parse reads the file's values. With interpolate, ${VAR} and
// ${VAR:-default} are expanded from the environment, then earlier values.
func Parse(path string, interpolate bool) (map[string]string, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	values := map[string]string{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var pendingKey, pending string
	inQuote := false
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if inQuote { // multi-line double-quoted value
			pending += "\n" + line
			if v, ok := closeDouble(pending); ok {
				set(values, &order, pendingKey, expand(unescape(v), interpolate, values))
				inQuote = false
			}
			continue
		}
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		m := lineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key, raw := m[1], strings.TrimSpace(m[2])
		switch {
		case strings.HasPrefix(raw, "'"):
			v := raw[1:]
			if i := strings.LastIndex(v, "'"); i >= 0 {
				v = v[:i]
			}
			set(values, &order, key, strings.ReplaceAll(v, `\'`, "'"))
		case strings.HasPrefix(raw, `"`):
			if v, ok := closeDouble(raw[1:]); ok {
				set(values, &order, key, expand(unescape(v), interpolate, values))
			} else {
				pendingKey, pending, inQuote = key, raw[1:], true
			}
		default:
			if i := strings.Index(raw, " #"); i >= 0 {
				raw = raw[:i]
			}
			set(values, &order, key, expand(strings.TrimSpace(raw), interpolate, values))
		}
	}
	return values, order, sc.Err()
}

func set(values map[string]string, order *[]string, k, v string) {
	if _, ok := values[k]; !ok {
		*order = append(*order, k)
	}
	values[k] = v
}

// closeDouble finds the closing unescaped double quote.
func closeDouble(s string) (string, bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return s[:i], true
		}
	}
	return "", false
}

func unescape(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\r`, "\r", `\"`, `"`, `\\`, `\`).Replace(s)
}

func expand(s string, interpolate bool, values map[string]string) string {
	if !interpolate {
		return s
	}
	return varRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := varRE.FindStringSubmatch(m)
		if v, ok := os.LookupEnv(sub[1]); ok {
			return v
		}
		if v, ok := values[sub[1]]; ok {
			return v
		}
		return sub[2]
	})
}

// Load sets the file's values that aren't already in the environment.
func Load(path string, interpolate bool) error {
	values, order, err := Parse(path, interpolate)
	if err != nil {
		return err
	}
	for _, k := range order {
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, values[k])
		}
	}
	return nil
}
