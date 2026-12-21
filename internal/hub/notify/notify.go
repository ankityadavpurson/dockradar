// Package notify sends DockRadar's email: update notifications and the
// Settings "send test email" message, as styled HTML with a text part.
package notify

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Config is the SMTP and message settings.
type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	To       string
	UseSSL   bool // implicit TLS (port 465)
	StartTLS bool // upgrade a plain connection when offered
	AppURL   string
}

// Configured reports whether email can be sent.
func (c Config) Configured() bool { return c.Host != "" && c.To != "" }

// Update is one row of a notification.
type Update struct {
	ContainerName string
	Image         string
	Tag           string
	Digest        string
}

// Mailer sends email with the current settings.
type Mailer struct {
	Config  func() Config
	Log     *slog.Logger
	Timeout time.Duration
}

// New returns a Mailer reading its settings from cfg on every send.
func New(cfg func() Config, log *slog.Logger) *Mailer {
	if log == nil {
		log = slog.Default()
	}
	return &Mailer{Config: cfg, Log: log, Timeout: 30 * time.Second}
}

var testSample = []Update{
	{"nginx-proxy-manager", "jc21/nginx-proxy-manager", "latest", "a1b2c3d4e5f6"},
	{"postgresql-db-1", "postgres", "16-alpine", "0f1e2d3c4b5a"},
	{"qbittorrent", "linuxserver/qbittorrent", "latest", "0f1e2d3c4b5a"},
	{"portainer", "portainer/portainer-ce", "latest", "0f1e2d3c4b5a"},
	{"home-assistant", "ghcr.io/home-assistant/home-assistant", "stable", "0f1e2d3c4b5a"},
}

// SendTest sends a sample notification to EMAIL_TO. The message is safe to
// show the user (the real SMTP error on failure).
func (m *Mailer) SendTest() (bool, string) {
	cfg := m.Config()
	if !cfg.Configured() {
		return false, "Email is not configured - set SMTP_HOST and EMAIL_TO."
	}
	note := "This is a test email confirming your SMTP settings are working. The table below is sample data."
	if err := m.send(cfg, "[DockRadar] Test email", testSample, note); err != nil {
		msg := friendly(cfg, err)
		m.Log.Error("test email failed", "error", msg)
		return false, msg
	}
	m.Log.Info("sent test email", "to", cfg.To)
	return true, fmt.Sprintf("Test email sent to %s.", cfg.To)
}

// SendUpdates emails the list of available updates. It reports whether
// the email was sent.
func (m *Mailer) SendUpdates(updates []Update) bool {
	cfg := m.Config()
	if !cfg.Configured() {
		m.Log.Warn("email not configured, skipping notification")
		return false
	}
	if len(updates) == 0 {
		return false
	}
	if err := m.send(cfg, "[DockRadar] "+title(len(updates)), updates, ""); err != nil {
		m.Log.Error("failed to send notification email", "error", friendly(cfg, err))
		return false
	}
	m.Log.Info("sent update notification email", "to", cfg.To, "updates", len(updates))
	return true
}

func title(n int) string {
	s := "s"
	if n == 1 {
		s = ""
	}
	return fmt.Sprintf("%d image update%s available", n, s)
}

// authError marks a rejected login.
type authError struct{ err error }

func (e *authError) Error() string { return e.err.Error() }
func (e *authError) Unwrap() error { return e.err }

// connError marks a failure to connect or set up TLS.
type connError struct{ err error }

func (e *connError) Error() string { return e.err.Error() }
func (e *connError) Unwrap() error { return e.err }

func friendly(cfg Config, err error) string {
	var ae *authError
	var ce *connError
	var te *textproto.Error
	var ne net.Error
	switch {
	case errors.As(err, &ae):
		return "Authentication failed - check SMTP_USER / SMTP_PASSWORD " +
			"(for Gmail, use an App Password, not your account password)."
	case errors.As(err, &ce), errors.As(err, &ne):
		return fmt.Sprintf("Could not connect to %s:%d - %v", cfg.Host, cfg.Port, err)
	case errors.As(err, &te):
		return fmt.Sprintf("SMTP error: %v", err)
	}
	return fmt.Sprintf("Unexpected error: %v", err)
}

func recipients(to string) []string {
	var out []string
	for _, r := range strings.Split(to, ",") {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

func (m *Mailer) send(cfg Config, subject string, updates []Update, note string) error {
	msg, err := buildMessage(cfg, subject, updates, note)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: m.Timeout}
	tlsCfg := &tls.Config{ServerName: cfg.Host}
	var conn net.Conn
	if cfg.UseSSL {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return &connError{err}
	}
	_ = conn.SetDeadline(time.Now().Add(m.Timeout))
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		conn.Close()
		return &connError{err}
	}
	defer c.Close()
	if !cfg.UseSSL && cfg.StartTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return &connError{err}
			}
		}
	}
	if cfg.User != "" && cfg.Password != "" {
		_, mechs := c.Extension("AUTH")
		if err := c.Auth(&loginAuth{user: cfg.User, pass: cfg.Password, mechs: mechs}); err != nil {
			return &authError{err}
		}
	}
	if err := c.Mail(cfg.From); err != nil {
		return err
	}
	for _, r := range recipients(cfg.To) {
		if err := c.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// loginAuth signs in with PLAIN, or LOGIN when that is all the server
// offers. Like v13 it also authenticates on connections without TLS (an
// internal relay), which net/smtp's PlainAuth refuses.
type loginAuth struct {
	user, pass, mechs string
	login             bool
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	offered := strings.Fields(strings.ToUpper(a.mechs))
	has := func(m string) bool {
		for _, o := range offered {
			if o == m {
				return true
			}
		}
		return false
	}
	if !has("PLAIN") && has("LOGIN") {
		a.login = true
		return "LOGIN", nil, nil
	}
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if !a.login {
		return nil, errors.New("unexpected server challenge")
	}
	switch strings.ToLower(strings.TrimSpace(string(fromServer))) {
	case "username:":
		return []byte(a.user), nil
	case "password:":
		return []byte(a.pass), nil
	}
	return nil, fmt.Errorf("unexpected server challenge %q", fromServer)
}

func buildMessage(cfg Config, subject string, updates []Update, note string) ([]byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := "dockradar.local"
	if at := strings.LastIndex(cfg.From, "@"); at >= 0 {
		domain = strings.Trim(cfg.From[at+1:], "> ")
	}
	hdr := []string{
		"From: " + cfg.From,
		"To: " + cfg.To,
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"Message-ID: <" + hex.EncodeToString(id) + "@" + domain + ">",
		"MIME-Version: 1.0",
		`Content-Type: multipart/alternative; boundary="` + mw.Boundary() + `"`,
	}
	var out bytes.Buffer
	out.WriteString(strings.Join(hdr, "\r\n") + "\r\n\r\n")
	for _, part := range []struct{ typ, body string }{
		{"text/plain", buildText(cfg, updates, note)},
		{"text/html", buildHTML(cfg, updates, note)},
	} {
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		qp := quotedprintable.NewWriter(pw)
		if _, err := qp.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	out.Write(buf.Bytes())
	return out.Bytes(), nil
}

func buildText(cfg Config, updates []Update, note string) string {
	lines := []string{"DockRadar - Update Notification", strings.Repeat("=", 40), ""}
	if note != "" {
		lines = append(lines, note, "")
	}
	lines = append(lines, fmt.Sprintf("%d image update(s) available:\n", len(updates)))
	for _, u := range updates {
		lines = append(lines,
			"  Container : "+u.ContainerName,
			"  Image     : "+u.Image,
			"  Tag       : "+u.Tag,
			"")
	}
	if cfg.AppURL != "" {
		lines = append(lines, "Open DockRadar: "+cfg.AppURL, "")
	}
	return strings.Join(lines, "\n")
}

func buildHTML(cfg Config, updates []Update, note string) string {
	// The dashboard's theme: xedonium light palette (primary = "strong" grey,
	// no accent hue), Segoe UI, flat panels, 1 px borders, square corners.
	// Clients that honor prefers-color-scheme get the navy dark theme from
	// index.css via the classes below.
	const (
		bg     = "#efeff0"
		card   = "#ffffff"
		border = "#b5b5b5"
		soft   = "#d8d8d8"
		text   = "#151515"
		strong = "#222222"
		muted  = "#626262"
		sans   = "'Segoe UI Variable Text','Segoe UI',system-ui,-apple-system,BlinkMacSystemFont,Roboto,'Helvetica Neue',Arial,sans-serif"
		mono   = "'Cascadia Mono','Cascadia Code',Consolas,'Courier New',monospace"
	)
	const cell = "padding:9px 12px;border-bottom:1px solid " + soft + ";font-family:" + mono + ";font-size:12px;word-break:break-word;overflow-wrap:anywhere;"
	const nowrapCell = cell + "white-space:nowrap;"
	const badgeCell = "padding:9px 12px;border-bottom:1px solid " + soft + ";white-space:nowrap;"
	const th = "text-align:left;padding:8px 12px;background:" + bg + ";border-bottom:1px solid " + border + ";color:" + muted + ";font-family:" + sans + ";font-size:11px;font-weight:600;letter-spacing:0.06em;text-transform:uppercase;"
	const thNowrap = th + "white-space:nowrap;"
	const badge = "display:inline-block;padding:1px 7px;border:1px solid " + strong + ";color:" + strong + ";font-size:12px;font-family:" + mono + ";"
	esc := html.EscapeString

	var rows strings.Builder
	for _, u := range updates {
		fmt.Fprintf(&rows, `
              <tr>
                <td class="sc sr" style="%scolor:%s;">%s</td>
                <td class="tc sr" style="%scolor:%s;">%s</td>
                <td class="sr" style="%s"><span class="bdg" style="%s">%s</span></td>
              </tr>`, nowrapCell, strong, esc(u.ContainerName), cell, text, esc(u.Image), badgeCell, badge, esc(u.Tag))
	}

	noteBanner := ""
	if note != "" {
		noteBanner = fmt.Sprintf(`
        <div class="bgc bd" style="border:1px solid %s;background:%s;padding:10px 14px;margin:0 0 18px;">
          <span class="tc" style="font-size:13px;line-height:1.5;color:%s;">%s</span>
        </div>`, border, bg, text, esc(note))
	}
	button := ""
	if cfg.AppURL != "" {
		button = fmt.Sprintf(`
        <div style="margin:22px 0 4px;">
          <a class="btn" href="%s" style="display:inline-block;padding:9px 20px;background:%s;border:1px solid %s;color:%s;text-decoration:none;font-size:14px;line-height:1.4;font-weight:600;">Open DockRadar</a>
        </div>`, esc(cfg.AppURL), strong, strong, bg)
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<meta name="color-scheme" content="light dark">
<meta name="supported-color-schemes" content="light dark">
<style>
@media (prefers-color-scheme: dark) {
  .page, .bgc { background:#0a1016 !important; }
  .card { background:#0e161e !important; border-color:#243240 !important; }
  .bd, .tbl { border-color:#243240 !important; }
  .rule { border-top-color:#243240 !important; }
  .st, .sc { color:#e8e8e8 !important; }
  .tc { color:#ffffff !important; }
  .mu { color:#8c9aa6 !important; }
  .sr { border-bottom-color:#243240 !important; }
  .th { background:#0a1016 !important; border-bottom-color:#243240 !important; color:#8c9aa6 !important; }
  .bdg { border-color:#e8e8e8 !important; color:#e8e8e8 !important; }
  .btn { background:#e8e8e8 !important; border-color:#e8e8e8 !important; color:#0a1016 !important; }
}
</style>
</head>
<body style="margin:0;padding:0;background:%[8]s;" class="page">
  <div class="page" style="width:100%%;background:%[8]s;padding:24px 0;">
    <div style="max-width:680px;margin:0 auto;font-family:%[9]s;color:%[10]s;">
      <div class="card bd" style="background:%[11]s;border:1px solid %[12]s;padding:20px 22px;">
        <h1 class="st" style="margin:0 0 2px;font-size:18px;line-height:1.4;font-weight:600;color:%[13]s;">DockRadar</h1>
        <p class="mu" style="margin:0 0 14px;font-size:13px;line-height:1.5;color:%[14]s;">Docker image monitoring and update dashboard</p>
        <hr class="rule" style="border:0;border-top:1px solid %[12]s;margin:0 0 18px;">%[2]s
        <div class="bgc bd" style="border:1px solid %[12]s;background:%[8]s;padding:10px 14px;margin:0 0 18px;">
          <span class="st" style="font-size:14px;line-height:1.4;font-weight:600;color:%[13]s;">%[3]s</span>
        </div>
        <p class="tc" style="margin:0 0 14px;font-size:14px;line-height:1.5;color:%[10]s;">The following container images have newer versions available:</p>
        <div class="tbl" style="width:100%%;overflow-x:auto;-webkit-overflow-scrolling:touch;border:1px solid %[12]s;">
          <table width="100%%" cellpadding="0" cellspacing="0" border="0" style="width:100%%;border-collapse:collapse;font-size:13px;">
            <thead>
              <tr>
                <th class="th" style="%[4]s">Container</th>
                <th class="th" style="%[5]s">Image</th>
                <th class="th" style="%[4]s">Tag</th>
              </tr>
            </thead>
            <tbody>%[6]s</tbody>
          </table>
        </div>%[7]s
        <p class="mu" style="margin:22px 0 0;font-size:12px;line-height:1.5;color:%[14]s;">Sent by DockRadar</p>
      </div>
    </div>
  </div>
</body>
</html>`, "", noteBanner, title(len(updates)), thNowrap, th, rows.String(), button, bg, sans, text, card, border, strong, muted)
}
