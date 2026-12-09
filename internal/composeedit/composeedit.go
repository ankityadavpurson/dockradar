// Package composeedit reads and edits docker compose files without
// reformatting them. Only the bytes of a service's image value change, so
// comments, quoting, indentation and line endings are kept exactly.
package composeedit

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// ErrNoServices is returned for YAML that isn't a compose file.
var ErrNoServices = errors.New("File does not contain a 'services' key - is this a valid compose file?")

func root(content string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	return resolveAlias(doc.Content[0]), nil
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// mapGet returns the value node for key in a mapping node.
func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// Validate checks the content is YAML with a top-level services key, and
// returns the service names in file order.
func Validate(content string) ([]string, error) {
	r, err := root(content)
	if err != nil {
		return nil, fmt.Errorf("Invalid YAML: %v", err)
	}
	if r == nil || r.Kind != yaml.MappingNode || mapGet(r, "services") == nil {
		return nil, ErrNoServices
	}
	return Services(content), nil
}

// Services lists the service names in file order (nil if unparsable).
func Services(content string) []string {
	r, err := root(content)
	if err != nil {
		return nil
	}
	svcs := resolveAlias(mapGet(r, "services"))
	if svcs == nil || svcs.Kind != yaml.MappingNode {
		return nil
	}
	out := []string{}
	for i := 0; i+1 < len(svcs.Content); i += 2 {
		if name := strings.TrimSpace(svcs.Content[i].Value); name != "" {
			out = append(out, svcs.Content[i].Value)
		}
	}
	return out
}

func imageNode(content, service string) *yaml.Node {
	r, err := root(content)
	if err != nil {
		return nil
	}
	svc := resolveAlias(mapGet(resolveAlias(mapGet(r, "services")), service))
	return mapGet(svc, "image")
}

// ServiceImage returns services.<service>.image, or "" if it isn't set.
func ServiceImage(content, service string) string {
	n := resolveAlias(imageNode(content, service))
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

var safePlain = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@+-]*$`)

// SetServiceImage sets services.<service>.image to image. It returns the new
// content and whether anything changed. Nothing changes when the service or
// its image key is missing, the value is already image, or the value can't
// be edited in place (an alias, a block scalar, or a multi-line value).
func SetServiceImage(content, service, image string) (string, bool) {
	n := imageNode(content, service)
	if n == nil || n.Kind != yaml.ScalarNode || n.Value == image || n.Line < 1 || n.Column < 1 {
		return content, false
	}
	start, end, ok := scalarSpan(content, n)
	if !ok {
		return content, false
	}
	var repl string
	switch n.Style {
	case yaml.DoubleQuotedStyle:
		repl = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(image) + `"`
	case yaml.SingleQuotedStyle:
		repl = `'` + strings.ReplaceAll(image, `'`, `''`) + `'`
	case 0, yaml.TaggedStyle:
		if !safePlain.MatchString(image) {
			repl = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(image) + `"`
		} else {
			repl = image
		}
	default: // literal / folded block scalars
		return content, false
	}
	out := content[:start] + repl + content[end:]
	// Make sure the edit landed where we think it did.
	if ServiceImage(out, service) != image {
		return content, false
	}
	return out, true
}

// scalarSpan finds the byte range of a single-line scalar in content.
func scalarSpan(content string, n *yaml.Node) (int, int, bool) {
	// Byte offset of the node's line.
	off := 0
	for line := 1; line < n.Line; line++ {
		i := strings.IndexByte(content[off:], '\n')
		if i < 0 {
			return 0, 0, false
		}
		off += i + 1
	}
	lineEnd := strings.IndexByte(content[off:], '\n')
	if lineEnd < 0 {
		lineEnd = len(content)
	} else {
		lineEnd += off
	}
	line := strings.TrimSuffix(content[off:lineEnd], "\r")
	// yaml.v3 columns count characters, 1-based.
	col := 0
	for i := 1; i < n.Column; i++ {
		_, size := utf8.DecodeRuneInString(line[col:])
		if size == 0 {
			return 0, 0, false
		}
		col += size
	}
	rest := line[col:]
	if n.Tag != "" && strings.HasPrefix(rest, "!") { // explicit tag, e.g. !!str
		sp := strings.IndexByte(rest, ' ')
		if sp < 0 {
			return 0, 0, false
		}
		col += sp + 1
		rest = line[col:]
	}
	var length int
	switch n.Style &^ yaml.TaggedStyle {
	case yaml.DoubleQuotedStyle:
		if !strings.HasPrefix(rest, `"`) {
			return 0, 0, false
		}
		i := 1
		for ; i < len(rest); i++ {
			if rest[i] == '\\' {
				i++
				continue
			}
			if rest[i] == '"' {
				break
			}
		}
		if i >= len(rest) {
			return 0, 0, false // closes on a later line
		}
		length = i + 1
	case yaml.SingleQuotedStyle:
		if !strings.HasPrefix(rest, "'") {
			return 0, 0, false
		}
		i := 1
		for ; i < len(rest); i++ {
			if rest[i] == '\'' {
				if i+1 < len(rest) && rest[i+1] == '\'' {
					i++
					continue
				}
				break
			}
		}
		if i >= len(rest) {
			return 0, 0, false
		}
		length = i + 1
	case 0:
		// A plain scalar ends at a comment, a flow indicator, or the line end.
		end := len(rest)
		if i := strings.Index(rest, " #"); i >= 0 && i < end {
			end = i
		}
		if i := strings.IndexAny(rest, ",}]"); i >= 0 && i < end {
			end = i
		}
		length = len(strings.TrimRight(rest[:end], " \t"))
	default:
		return 0, 0, false
	}
	// The span must hold exactly the parsed value (single-line scalars only).
	if !bytes.Contains([]byte(rest[:length]), []byte(firstLine(n.Value))) {
		return 0, 0, false
	}
	return off + col, off + col + length, true
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
