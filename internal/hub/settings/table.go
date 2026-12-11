package settings

// Kind is how a setting's value is validated and shown.
type Kind string

const (
	KindInt    Kind = "int"
	KindStr    Kind = "str"
	KindBool   Kind = "bool"
	KindSecret Kind = "secret"
	KindList   Kind = "list"
	KindURL    Kind = "url"
	KindEmail  Kind = "email"
)

// Setting describes one setting shown on the Settings page.
type Setting struct {
	Key         string
	Label       string
	Group       string // scanning | email | security | server
	Kind        Kind
	Default     any // int, bool, string, or nil
	Help        string
	Editable    bool
	Min, Max    *int
	Placeholder string
}

func ptr(i int) *int { return &i }

// All lists every setting in display order. Server settings are read-only:
// they apply at startup and belong in the env file, where a wrong value
// can't lock the UI out of the server.
var All = []Setting{
	// ── Scanning ──
	{Key: "SCAN_INTERVAL_HOURS", Label: "Scan interval (hours)", Group: "scanning", Kind: KindInt, Default: 6,
		Help:     "How often the automatic scan runs. Changing it restarts the countdown to the next scan.",
		Editable: true, Min: ptr(1), Max: ptr(720)},
	{Key: "REGISTRY_CACHE_TTL", Label: "Registry cache (seconds)", Group: "scanning", Kind: KindInt, Default: 300,
		Help:     "How long registry lookups are reused before asking the registry again. 0 turns the cache off.",
		Editable: true, Min: ptr(0), Max: ptr(86400)},
	{Key: "COMPOSE_TIMEOUT", Label: "Compose command timeout (seconds)", Group: "scanning", Kind: KindInt, Default: 300,
		Help: "Maximum time a single `docker compose pull` / `up` may run before it is stopped. " +
			"Raise it for very large images on slow connections.",
		Editable: true, Min: ptr(10), Max: ptr(7200)},
	{Key: "HIDDEN_REPOSITORY", Label: "Hidden containers", Group: "scanning", Kind: KindList, Default: "",
		Help: "Container or repository names to hide, one per line or comma-separated (not case-sensitive). " +
			"Hidden containers are not listed, scanned or auto-updated.",
		Editable: true, Placeholder: "my-critical-db, portainer"},

	// ── Email ──
	{Key: "EMAIL_TO", Label: "Send notifications to", Group: "email", Kind: KindEmail, Default: "",
		Help:     "Recipient address. Leave blank to turn email notifications off.",
		Editable: true, Placeholder: "admin@example.com"},
	{Key: "EMAIL_FROM", Label: "From address", Group: "email", Kind: KindEmail, Default: "dockradar@example.com",
		Editable: true},
	{Key: "SMTP_HOST", Label: "SMTP server", Group: "email", Kind: KindStr, Default: "smtp.gmail.com",
		Editable: true, Placeholder: "smtp.example.com"},
	{Key: "SMTP_PORT", Label: "SMTP port", Group: "email", Kind: KindInt, Default: 587,
		Help: "587 uses STARTTLS, 465 uses SSL.", Editable: true, Min: ptr(1), Max: ptr(65535)},
	{Key: "SMTP_USER", Label: "SMTP username", Group: "email", Kind: KindStr, Default: "",
		Help: "Leave blank for relays that don't need a login.", Editable: true},
	{Key: "SMTP_PASSWORD", Label: "SMTP password", Group: "email", Kind: KindSecret, Default: "",
		Help: "For Gmail, use an App Password.", Editable: true},
	{Key: "SMTP_USE_SSL", Label: "Use SSL (implicit TLS)", Group: "email", Kind: KindBool, Default: nil,
		Help: "On by default when the port is 465.", Editable: true},
	{Key: "SMTP_STARTTLS", Label: "Use STARTTLS", Group: "email", Kind: KindBool, Default: true,
		Help: "Upgrade the connection with STARTTLS when the server offers it.", Editable: true},
	{Key: "APP_URL", Label: "DockRadar URL", Group: "email", Kind: KindURL, Default: "",
		Help: "Public address of this UI. Adds an \"Open DockRadar\" link to notification emails, " +
			"and is the hub address agents connect to.",
		Editable: true, Placeholder: "http://192.168.1.10:8086"},

	// ── Security ──
	{Key: "API_KEY", Label: "API key", Group: "security", Kind: KindSecret, Default: "",
		Help: "When set, every /api request except /api/health needs the X-Api-Key header. " +
			"Saving a new key here also stores it in this browser.",
		Editable: true},

	// ── Server (read-only: applied at startup) ──
	{Key: "HOST", Label: "Listen address", Group: "server", Kind: KindStr, Default: "0.0.0.0"},
	{Key: "PORT", Label: "Port", Group: "server", Kind: KindInt, Default: 8086},
	{Key: "LOG_FILE", Label: "Log file", Group: "server", Kind: KindStr, Default: "dockradar.log"},
	{Key: "DATA_DIR", Label: "Data folder", Group: "server", Kind: KindStr, Default: nil,
		Help: "Where the database, encryption key and logs are stored."},
	{Key: "DOCKER_HOST", Label: "Docker host", Group: "server", Kind: KindStr, Default: nil,
		Help: "Docker daemon address used by the hub's local agent. Blank means the Docker default (the local socket)."},
}

var byKey = func() map[string]*Setting {
	m := make(map[string]*Setting, len(All))
	for i := range All {
		m[All[i].Key] = &All[i]
	}
	return m
}()

// Lookup returns the setting with this key.
func Lookup(key string) (*Setting, bool) {
	s, ok := byKey[key]
	return s, ok
}
