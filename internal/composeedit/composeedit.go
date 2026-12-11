// Package composeedit reads and edits docker compose files without
// reformatting them. Only the bytes of a service's image value change, so
// comments, quoting, indentation and line endings are kept exactly.
package composeedit

import (
	"bytes"
	"errors"
	"fmt"
	"path"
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

func serviceNode(content, service string) *yaml.Node {
	r, err := root(content)
	if err != nil {
		return nil
	}
	return resolveAlias(mapGet(resolveAlias(mapGet(r, "services")), service))
}

func scalar(n *yaml.Node) string {
	n = resolveAlias(n)
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// ServiceContainerName returns services.<service>.container_name, or "".
func ServiceContainerName(content, service string) string {
	return scalar(mapGet(serviceNode(content, service), "container_name"))
}

// Reference kinds: files a compose file needs next to it.
const (
	RefDotEnv    = "dotenv"     // .env in the project folder (variable interpolation)
	RefEnvFile   = "env_file"   // services.*.env_file
	RefBindMount = "bind_mount" // services.*.volumes with a host path
	RefConfig    = "config"     // configs.*.file
	RefSecret    = "secret"     // secrets.*.file
	RefExtends   = "extends"    // services.*.extends.file
	RefInclude   = "include"    // include
)

// Reference is a file or folder a compose file refers to.
type Reference struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Service  string `json:"service,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// IsRelative reports whether the path resolves against the project folder.
func (r Reference) IsRelative() bool { return IsRelativePath(r.Path) }

var winAbs = regexp.MustCompile(`^([A-Za-z]:[\\/]|\\\\)`)

// IsRelativePath reports whether a compose path is relative to the project
// folder (not absolute, not ~/, not an interpolated variable at the start).
func IsRelativePath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") &&
		!strings.HasPrefix(p, "$") && !winAbs.MatchString(p)
}

// interpolation matches $VAR and ${VAR...}, but not the $$ escape.
var interpolation = regexp.MustCompile(`(^|[^$])\$(\{)?([A-Za-z_][A-Za-z0-9_]*)`)

// Variables lists the variables the file interpolates, in first-use order.
func Variables(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "#") {
			continue
		}
		for _, m := range interpolation.FindAllStringSubmatch(line, -1) {
			if !seen[m[3]] {
				seen[m[3]] = true
				out = append(out, m[3])
			}
		}
	}
	return out
}

// References lists the files and folders the compose file needs, in file
// order. A .env is listed (as optional) when the file interpolates variables.
func References(content string) []Reference {
	r, err := root(content)
	if err != nil || r == nil {
		return nil
	}
	var out []Reference
	add := func(ref Reference) {
		if ref.Path != "" {
			out = append(out, ref)
		}
	}
	if len(Variables(content)) > 0 {
		add(Reference{Kind: RefDotEnv, Path: ".env", Optional: true})
	}
	// include: a string, or a mapping whose path is a string or a list.
	if inc := resolveAlias(mapGet(r, "include")); inc != nil && inc.Kind == yaml.SequenceNode {
		for _, item := range inc.Content {
			item = resolveAlias(item)
			if item.Kind == yaml.ScalarNode {
				add(Reference{Kind: RefInclude, Path: item.Value})
				continue
			}
			p := resolveAlias(mapGet(item, "path"))
			if p != nil && p.Kind == yaml.SequenceNode {
				for _, x := range p.Content {
					add(Reference{Kind: RefInclude, Path: scalar(x)})
				}
			} else {
				add(Reference{Kind: RefInclude, Path: scalar(p)})
			}
		}
	}
	if svcs := resolveAlias(mapGet(r, "services")); svcs != nil && svcs.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(svcs.Content); i += 2 {
			name, svc := svcs.Content[i].Value, resolveAlias(svcs.Content[i+1])
			// env_file: a string, or a list of strings / {path, required}.
			if ef := resolveAlias(mapGet(svc, "env_file")); ef != nil {
				items := []*yaml.Node{ef}
				if ef.Kind == yaml.SequenceNode {
					items = ef.Content
				}
				for _, it := range items {
					it = resolveAlias(it)
					if it.Kind == yaml.MappingNode {
						add(Reference{Kind: RefEnvFile, Path: scalar(mapGet(it, "path")), Service: name,
							Optional: scalar(mapGet(it, "required")) == "false"})
					} else {
						add(Reference{Kind: RefEnvFile, Path: scalar(it), Service: name})
					}
				}
			}
			if ext := resolveAlias(mapGet(svc, "extends")); ext != nil && ext.Kind == yaml.MappingNode {
				add(Reference{Kind: RefExtends, Path: scalar(mapGet(ext, "file")), Service: name})
			}
			if vols := resolveAlias(mapGet(svc, "volumes")); vols != nil && vols.Kind == yaml.SequenceNode {
				for _, v := range vols.Content {
					v = resolveAlias(v)
					var src string
					if v.Kind == yaml.MappingNode {
						if t := scalar(mapGet(v, "type")); t != "" && t != "bind" {
							continue
						}
						src = scalar(mapGet(v, "source"))
					} else {
						src = bindSource(v.Value)
					}
					// Only host paths: named volumes have no '.', '/' or '~' prefix.
					if src != "" && (strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") ||
						strings.HasPrefix(src, "~") || winAbs.MatchString(src)) {
						add(Reference{Kind: RefBindMount, Path: src, Service: name})
					}
				}
			}
		}
	}
	for _, top := range []struct{ key, kind string }{{"configs", RefConfig}, {"secrets", RefSecret}} {
		if m := resolveAlias(mapGet(r, top.key)); m != nil && m.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(m.Content); i += 2 {
				add(Reference{Kind: top.kind, Path: scalar(mapGet(resolveAlias(m.Content[i+1]), "file"))})
			}
		}
	}
	return out
}

// bindSource is the host part of a short-syntax volume ("./data:/data:ro").
// A Windows drive letter ("C:\x:/data") is kept with its path.
func bindSource(spec string) string {
	if winAbs.MatchString(spec) {
		if i := strings.IndexByte(spec[2:], ':'); i >= 0 {
			return spec[:i+2]
		}
		return ""
	}
	src, _, ok := strings.Cut(spec, ":")
	if !ok {
		return "" // anonymous volume: container path only
	}
	return src
}

// StoredFileName is the name a stored compose file gets in its stack folder
// on the agent, so a companion file can't take it.
const StoredFileName = ".dockradar-compose.yml"

// CleanRelPath checks a companion file path is relative and stays inside
// the project folder, and returns it cleaned and slash-separated.
func CleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	clean := path.Clean(p)
	switch {
	case p == "" || clean == "." || clean == "/":
		return "", errors.New("A file path is required, e.g. .env or config/app.env.")
	case !IsRelativePath(p) || path.IsAbs(clean):
		return "", errors.New("Use a path relative to the project folder, e.g. .env or config/app.env.")
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return "", errors.New("The path must stay inside the project folder.")
	case strings.EqualFold(clean, StoredFileName) || strings.EqualFold(clean, ".dockradar-files"):
		return "", fmt.Errorf("%s is reserved.", clean)
	}
	return clean, nil
}
