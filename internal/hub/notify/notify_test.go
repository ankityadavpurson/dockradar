package notify

import (
	"bufio"
	"encoding/base64"
	"io"
	"log/slog"
	"mime/quotedprintable"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a minimal SMTP server: AUTH PLAIN/LOGIN, MAIL, RCPT, DATA.
type fakeSMTP struct {
	ln        net.Listener
	mechs     string
	user, pw  string
	mu        sync.Mutex
	authUser  string
	authMech  string
	rcpts     []string
	data      string
	rejectAll bool
}

func startSMTP(t *testing.T, mechs string) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, mechs: mechs, user: "me", pw: "secret"}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c)
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) handle(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	read := func() string { l, _ := r.ReadString('\n'); return strings.TrimRight(l, "\r\n") }
	say("220 fake ESMTP")
	for {
		line := read()
		cmd := strings.ToUpper(line)
		switch {
		case line == "":
			return
		case strings.HasPrefix(cmd, "EHLO"):
			say("250-fake")
			say("250 AUTH " + f.mechs)
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			parts := strings.Split(string(raw), "\x00")
			f.auth("PLAIN", parts[1], parts[2], say)
		case cmd == "AUTH LOGIN":
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			u, _ := base64.StdEncoding.DecodeString(read())
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			p, _ := base64.StdEncoding.DecodeString(read())
			f.auth("LOGIN", string(u), string(p), say)
		case strings.HasPrefix(cmd, "MAIL FROM"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO"):
			f.mu.Lock()
			f.rcpts = append(f.rcpts, line[len("RCPT TO:"):])
			f.mu.Unlock()
			say("250 ok")
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l := read()
				if l == "." {
					break
				}
				b.WriteString(l + "\n")
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 unknown")
		}
	}
}

func (f *fakeSMTP) auth(mech, u, p string, say func(string)) {
	if u != f.user || p != f.pw {
		say("535 5.7.8 Authentication credentials invalid")
		return
	}
	f.mu.Lock()
	f.authUser, f.authMech = u, mech
	f.mu.Unlock()
	say("235 ok")
}

func mailer(cfg Config) *Mailer {
	m := New(func() Config { return cfg }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.Timeout = 5 * time.Second
	return m
}

func baseCfg(port int) Config {
	return Config{Host: "127.0.0.1", Port: port, User: "me", Password: "secret",
		From: "dockradar@example.com", To: "a@example.com, b@example.com", AppURL: "https://radar.example.com"}
}

func TestSendTestEmail(t *testing.T) {
	f := startSMTP(t, "PLAIN LOGIN")
	ok, msg := mailer(baseCfg(f.port())).SendTest()
	if !ok || msg != "Test email sent to a@example.com, b@example.com." {
		t.Fatalf("SendTest = %v %q", ok, msg)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authMech != "PLAIN" || len(f.rcpts) != 2 {
		t.Fatalf("auth %q rcpts %v", f.authMech, f.rcpts)
	}
	if !strings.Contains(f.data, "Subject: [DockRadar] Test email") || !strings.Contains(f.data, "multipart/alternative") {
		t.Fatalf("headers:\n%s", f.data)
	}
	body, _ := io.ReadAll(quotedprintable.NewReader(strings.NewReader(f.data)))
	for _, want := range []string{"5 image updates available", "nginx-proxy-manager", "Open DockRadar: https://radar.example.com",
		`href="https://radar.example.com"`, "The table below is sample data."} {
		if !strings.Contains(string(body), want) {
			t.Errorf("body lacks %q", want)
		}
	}
}

func TestLoginOnlyServer(t *testing.T) {
	f := startSMTP(t, "LOGIN")
	if !mailer(baseCfg(f.port())).SendUpdates([]Update{{"web", "nginx", "1.27", "abc"}}) {
		t.Fatal("not sent")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authMech != "LOGIN" || !strings.Contains(f.data, "Subject: [DockRadar] 1 image update available") {
		t.Fatalf("mech %q data:\n%s", f.authMech, f.data)
	}
}

func TestFriendlyErrors(t *testing.T) {
	f := startSMTP(t, "PLAIN")
	cfg := baseCfg(f.port())
	cfg.Password = "wrong"
	if ok, msg := mailer(cfg).SendTest(); ok || !strings.HasPrefix(msg, "Authentication failed - check SMTP_USER / SMTP_PASSWORD") {
		t.Fatalf("auth: %v %q", ok, msg)
	}
	cfg = baseCfg(1)
	if ok, msg := mailer(cfg).SendTest(); ok || !strings.HasPrefix(msg, "Could not connect to 127.0.0.1:1 - ") {
		t.Fatalf("conn: %v %q", ok, msg)
	}
	if ok, msg := mailer(Config{}).SendTest(); ok || msg != "Email is not configured - set SMTP_HOST and EMAIL_TO." {
		t.Fatalf("unconfigured: %v %q", ok, msg)
	}
}

func TestNoAuthWithoutPassword(t *testing.T) {
	f := startSMTP(t, "PLAIN")
	cfg := baseCfg(f.port())
	cfg.Password = ""
	if !mailer(cfg).SendUpdates([]Update{{"a", "b", "c", "d"}, {"e", "f", "g", "h"}}) {
		t.Fatal("not sent")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authUser != "" {
		t.Fatal("authenticated without a password")
	}
}

func TestHTMLEscapes(t *testing.T) {
	h := buildHTML(Config{}, []Update{{"<script>", "a&b", "1", "x"}}, "")
	if strings.Contains(h, "<script>") || !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "a&amp;b") {
		t.Fatal("not escaped")
	}
	if strings.Contains(h, "Open DockRadar") || strings.Contains(h, "%!") {
		t.Fatal("bad template output")
	}
}
