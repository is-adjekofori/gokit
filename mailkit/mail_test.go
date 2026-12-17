package mailkit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/is-adjekofori/gokit/lkit"
)

// ---------------------------------------------------------------------------
// Fake SMTP server
// ---------------------------------------------------------------------------

type fakeOpts struct {
	// dataDelay slows down the end of the DATA phase, to simulate a slow server.
	dataDelay time.Duration
	// rcptReply decides the reply to each RCPT command. attempt starts at 1 and
	// counts across connections. Return "" to accept, or a full SMTP reply
	// line such as "550 no such user" to reject.
	rcptReply func(attempt int) string
}

type fakeSMTP struct {
	ln   net.Listener
	opts fakeOpts

	mu           sync.Mutex
	messages     []string // raw DATA payloads of accepted messages
	rcpts        []string // accepted recipient addresses
	rcptAttempts int
	conns        int
	active       int
	maxActive    int
}

func startFakeSMTP(t *testing.T, opts fakeOpts) *fakeSMTP {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	s := &fakeSMTP{ln: ln, opts: opts}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()

	return s
}

func (s *fakeSMTP) port() int {
	return s.ln.Addr().(*net.TCPAddr).Port
}

func (s *fakeSMTP) serve(c net.Conn) {
	defer c.Close()

	s.mu.Lock()
	s.conns++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()

	r := bufio.NewReader(c)
	reply := func(line string) { fmt.Fprintf(c, "%s\r\n", line) }

	reply("220 localhost ESMTP fake")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))

		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			reply("250 localhost")

		case strings.HasPrefix(cmd, "MAIL FROM:"):
			reply("250 OK")

		case strings.HasPrefix(cmd, "RCPT TO:"):
			s.mu.Lock()
			s.rcptAttempts++
			attempt := s.rcptAttempts
			s.mu.Unlock()

			if s.opts.rcptReply != nil {
				if rej := s.opts.rcptReply(attempt); rej != "" {
					reply(rej)
					continue
				}
			}

			s.mu.Lock()
			s.rcpts = append(s.rcpts, extractAddr(line))
			s.mu.Unlock()
			reply("250 OK")

		case cmd == "DATA":
			reply("354 go ahead")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(l)
			}
			if s.opts.dataDelay > 0 {
				time.Sleep(s.opts.dataDelay)
			}
			s.mu.Lock()
			s.messages = append(s.messages, data.String())
			s.mu.Unlock()
			reply("250 OK queued")

		case cmd == "RSET", cmd == "NOOP":
			reply("250 OK")

		case cmd == "QUIT":
			reply("221 bye")
			return

		default:
			reply("502 command not supported")
		}
	}
}

func extractAddr(line string) string {
	i, j := strings.Index(line, "<"), strings.Index(line, ">")
	if i < 0 || j < i {
		return ""
	}
	return line[i+1 : j]
}

func (s *fakeSMTP) messageCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *fakeSMTP) firstMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return ""
	}
	return s.messages[0]
}

func (s *fakeSMTP) recipients() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.rcpts...)
}

func (s *fakeSMTP) rcptAttemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rcptAttempts
}

func (s *fakeSMTP) connCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

func (s *fakeSMTP) peakConns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testCfg(port int) SMTPConfig {
	return SMTPConfig{
		Host:     "127.0.0.1",
		Port:     port,
		FromAddr: "noreply@example.test",
		FromName: "Go Jobbers",
		TLSMode:  "none",
	}
}

func newMailer(t *testing.T, cfg SMTPConfig, tmpl fs.FS, log lkit.Logger) *smtpMailer {
	t.Helper()

	m, err := NewSMTPMailer(cfg, tmpl, log)
	if err != nil {
		t.Fatalf("NewSMTPMailer: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	return m
}

func testMessage() Message {
	return Message{
		To:        []string{"user@example.com"},
		Subject:   "Hello",
		PlainText: "Test body",
	}
}

func welcomeFS() fstest.MapFS {
	return fstest.MapFS{
		"welcome.subject.tmpl": {Data: []byte("Hi {{ .Name }} & friends")},
		"welcome.txt.tmpl":     {Data: []byte("Hello {{ .Name }}, it's good to see you.")},
		"welcome.html.tmpl":    {Data: []byte("<p>Hello {{ .Name }}</p>")},
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

func TestNewSMTPMailer_Validation(t *testing.T) {
	base := testCfg(2525)

	tests := []struct {
		name   string
		mutate func(*SMTPConfig)
		tmpl   fs.FS
	}{
		{name: "missing host", mutate: func(c *SMTPConfig) { c.Host = "" }},
		{name: "zero port", mutate: func(c *SMTPConfig) { c.Port = 0 }},
		{name: "negative port", mutate: func(c *SMTPConfig) { c.Port = -1 }},
		{name: "missing from address", mutate: func(c *SMTPConfig) { c.FromAddr = "" }},
		{name: "unknown tls mode", mutate: func(c *SMTPConfig) { c.TLSMode = "magic" }},
		{
			name: "template with syntax error",
			tmpl: fstest.MapFS{
				"bad.subject.tmpl": {Data: []byte("{{ .Name }")},
				"bad.txt.tmpl":     {Data: []byte("body")},
			},
		},
		{
			name: "template with subject but no body",
			tmpl: fstest.MapFS{
				"lonely.subject.tmpl": {Data: []byte("Subject only")},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			if tt.mutate != nil {
				tt.mutate(&cfg)
			}
			if _, err := NewSMTPMailer(cfg, tt.tmpl, nil); err == nil {
				t.Fatal("expected an error, got nil")
			}
		})
	}
}

func TestNewSMTPMailer_AcceptsValidConfig(t *testing.T) {
	for _, mode := range []string{"", "starttls", "ssl", "none"} {
		cfg := testCfg(2525)
		cfg.TLSMode = mode
		if _, err := NewSMTPMailer(cfg, nil, nil); err != nil {
			t.Errorf("tls mode %q: unexpected error: %v", mode, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Templates
// ---------------------------------------------------------------------------

func TestRenderTemplate_NoHTMLEscapingInSubjectOrText(t *testing.T) {
	m := newMailer(t, testCfg(2525), welcomeFS(), nil)

	msg, err := m.renderTemplate("user@example.com", "welcome", map[string]any{"Name": "O'Brien"})
	if err != nil {
		t.Fatalf("renderTemplate: %v", err)
	}

	if want := "Hi O'Brien & friends"; msg.Subject != want {
		t.Errorf("subject = %q, want %q", msg.Subject, want)
	}
	if strings.Contains(msg.PlainText, "&#39;") || !strings.Contains(msg.PlainText, "O'Brien") {
		t.Errorf("plain text was escaped or missing the name: %q", msg.PlainText)
	}
}

func TestRenderTemplate_EscapesHTMLBody(t *testing.T) {
	m := newMailer(t, testCfg(2525), welcomeFS(), nil)

	msg, err := m.renderTemplate("user@example.com", "welcome", map[string]any{"Name": "<b>x</b>"})
	if err != nil {
		t.Fatalf("renderTemplate: %v", err)
	}

	if strings.Contains(msg.HTML, "<b>x</b>") || !strings.Contains(msg.HTML, "&lt;b&gt;") {
		t.Errorf("html body was not escaped: %q", msg.HTML)
	}
}

func TestRenderTemplate_SubjectCannotInjectHeaders(t *testing.T) {
	m := newMailer(t, testCfg(2525), welcomeFS(), nil)

	msg, err := m.renderTemplate("user@example.com", "welcome", map[string]any{
		"Name": "a\r\nBcc: evil@example.com",
	})
	if err != nil {
		t.Fatalf("renderTemplate: %v", err)
	}

	if strings.ContainsAny(msg.Subject, "\r\n") {
		t.Errorf("subject contains a line break: %q", msg.Subject)
	}
}

func TestRenderTemplate_UnknownTemplate(t *testing.T) {
	m := newMailer(t, testCfg(2525), welcomeFS(), nil)

	if _, err := m.renderTemplate("user@example.com", "nope", nil); err == nil {
		t.Fatal("expected an error for an unknown template")
	}
}

func TestRenderTemplate_OptionalParts(t *testing.T) {
	m := newMailer(t, testCfg(2525), fstest.MapFS{
		"htmlonly.subject.tmpl": {Data: []byte("Subject")},
		"htmlonly.html.tmpl":    {Data: []byte("<p>hi</p>")},
	}, nil)

	msg, err := m.renderTemplate("user@example.com", "htmlonly", nil)
	if err != nil {
		t.Fatalf("renderTemplate: %v", err)
	}
	if msg.PlainText != "" || msg.HTML == "" {
		t.Errorf("want only an HTML body, got plain=%q html=%q", msg.PlainText, msg.HTML)
	}
}

func TestSendTemplate_EndToEnd(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), welcomeFS(), nil)

	err := m.SendTemplate(context.Background(), "user@example.com", "welcome", map[string]any{"Name": "O'Brien"})
	if err != nil {
		t.Fatalf("SendTemplate: %v", err)
	}

	got := srv.firstMessage()
	if !strings.Contains(got, "Subject: Hi O'Brien & friends") {
		t.Errorf("server did not receive the expected subject:\n%s", got)
	}
}

// ---------------------------------------------------------------------------
// Send (synchronous)
// ---------------------------------------------------------------------------

func TestSend_DeliversMessage(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	msg := testMessage()
	msg.Cc = []string{"cc@example.com"}
	msg.Bcc = []string{"bcc@example.com"}

	if err := m.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if srv.messageCount() != 1 {
		t.Fatalf("server got %d messages, want 1", srv.messageCount())
	}
	body := srv.firstMessage()
	if !strings.Contains(body, "Subject: Hello") || !strings.Contains(body, "Test body") {
		t.Errorf("unexpected message content:\n%s", body)
	}

	got := strings.Join(srv.recipients(), ",")
	for _, want := range []string{"user@example.com", "cc@example.com", "bcc@example.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("recipient %s missing from %q", want, got)
		}
	}
}

func TestSend_InvalidMessage(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.Send(context.Background(), Message{}); err == nil {
		t.Fatal("expected a validation error for an empty message")
	}
	if srv.connCount() != 0 {
		t.Errorf("an invalid message should never reach the server, got %d connections", srv.connCount())
	}
}

func TestSend_PermanentFailureIsNotRetried(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{
		rcptReply: func(int) string { return "550 5.1.1 mailbox not found" },
	})

	logs := &lockedBuffer{}
	cfg := lkit.LogConfig{Level: "debug", Format: "json", Output: logs}
	log := lkit.New(&cfg)
	m := newMailer(t, testCfg(srv.port()), nil, log)

	if err := m.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("expected an error for a permanent rejection")
	}

	if got := srv.rcptAttemptCount(); got != 1 {
		t.Errorf("recipient attempted %d times, want 1 (no retry for 5xx)", got)
	}
	if srv.messageCount() != 0 {
		t.Errorf("no message should have been accepted, got %d", srv.messageCount())
	}
	if !strings.Contains(logs.String(), "mail send failed") {
		t.Errorf("expected a failure log line, got:\n%s", logs.String())
	}
}

func TestSend_TemporaryFailureIsRetriedOnce(t *testing.T) {
	old := retryDelay
	retryDelay = 10 * time.Millisecond
	t.Cleanup(func() { retryDelay = old })

	srv := startFakeSMTP(t, fakeOpts{
		rcptReply: func(attempt int) string {
			if attempt == 1 {
				return "451 4.3.0 try again later"
			}
			return ""
		},
	})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.Send(context.Background(), testMessage()); err != nil {
		t.Fatalf("Send should succeed after one retry: %v", err)
	}

	if got := srv.rcptAttemptCount(); got != 2 {
		t.Errorf("recipient attempted %d times, want 2", got)
	}
	if srv.messageCount() != 1 {
		t.Errorf("server got %d messages, want exactly 1 (no duplicates)", srv.messageCount())
	}
}

func TestSend_TemporaryFailureGivesUpAfterOneRetry(t *testing.T) {
	old := retryDelay
	retryDelay = 10 * time.Millisecond
	t.Cleanup(func() { retryDelay = old })

	srv := startFakeSMTP(t, fakeOpts{
		rcptReply: func(int) string { return "451 4.3.0 still busy" },
	})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("expected an error when every attempt fails")
	}
	if got := srv.rcptAttemptCount(); got != 2 {
		t.Errorf("recipient attempted %d times, want 2 (initial try plus one retry)", got)
	}
}

func TestSend_CancelledContext(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := m.Send(ctx, testMessage()); err == nil {
		t.Fatal("expected an error with a cancelled context")
	}
	if srv.messageCount() != 0 {
		t.Errorf("no message should be delivered, got %d", srv.messageCount())
	}
}

func TestSend_ServerDown(t *testing.T) {
	old := retryDelay
	retryDelay = 10 * time.Millisecond
	t.Cleanup(func() { retryDelay = old })

	// Grab a free port, then close the listener so nothing is listening on it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	m := newMailer(t, testCfg(port), nil, nil)

	if err := m.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("expected a connection error")
	}
}

// ---------------------------------------------------------------------------
// SendAsync
// ---------------------------------------------------------------------------

func TestSendAsync_ReturnsImmediatelyAndDelivers(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{dataDelay: 300 * time.Millisecond})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	start := time.Now()
	if err := m.SendAsync(context.Background(), testMessage()); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Errorf("SendAsync blocked for %v, expected it to return immediately", elapsed)
	}

	waitFor(t, 5*time.Second, func() bool { return srv.messageCount() == 1 })
}

func TestSendAsync_SurvivesCallerContextCancellation(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{dataDelay: 200 * time.Millisecond})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	// Simulates an HTTP handler: the request context is cancelled as soon as
	// the response is written, while the email is still being sent.
	ctx, cancel := context.WithCancel(context.Background())
	if err := m.SendAsync(ctx, testMessage()); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	cancel()

	waitFor(t, 5*time.Second, func() bool { return srv.messageCount() == 1 })
}

func TestSendAsync_InvalidMessageFailsSynchronously(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.SendAsync(context.Background(), Message{}); err == nil {
		t.Fatal("expected a validation error to be returned to the caller")
	}

	time.Sleep(50 * time.Millisecond)
	if srv.connCount() != 0 {
		t.Errorf("an invalid message should never reach the server, got %d connections", srv.connCount())
	}
}

func TestSendAsync_FailureIsLogged(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{
		rcptReply: func(int) string { return "550 5.1.1 mailbox not found" },
	})

	logs := &lockedBuffer{}
	cfg := lkit.LogConfig{Level: "debug", Format: "json", Output: logs}
	log := lkit.New(&cfg)
	m := newMailer(t, testCfg(srv.port()), nil, log)

	// The caller gets nil because delivery happens in the background.
	if err := m.SendAsync(context.Background(), testMessage()); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		return strings.Contains(logs.String(), "mail send failed")
	})
}

func TestSendAsync_KeepsContextLogFields(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{
		rcptReply: func(int) string { return "550 5.1.1 mailbox not found" },
	})

	logs := &lockedBuffer{}
	cfg := lkit.LogConfig{Level: "debug", Format: "json", Output: logs}
	log := lkit.New(&cfg)
	m := newMailer(t, testCfg(srv.port()), nil, log)

	ctx := lkit.WithFields(context.Background(), "request_id", "req-123")
	if err := m.SendAsync(ctx, testMessage()); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		return strings.Contains(logs.String(), "mail send failed")
	})
	if !strings.Contains(logs.String(), "req-123") {
		t.Errorf("request_id from the caller's context is missing from the log:\n%s", logs.String())
	}
}

func TestSendTemplateAsync_RenderErrorFailsSynchronously(t *testing.T) {
	m := newMailer(t, testCfg(2525), welcomeFS(), nil)

	if err := m.SendTemplateAsync(context.Background(), "user@example.com", "nope", nil); err == nil {
		t.Fatal("expected an error for an unknown template")
	}
}

func TestSendTemplateAsync_Delivers(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), welcomeFS(), nil)

	err := m.SendTemplateAsync(context.Background(), "user@example.com", "welcome", map[string]any{"Name": "Ada"})
	if err != nil {
		t.Fatalf("SendTemplateAsync: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool { return srv.messageCount() == 1 })
	if !strings.Contains(srv.firstMessage(), "Subject: Hi Ada & friends") {
		t.Errorf("unexpected message:\n%s", srv.firstMessage())
	}
}

// ---------------------------------------------------------------------------
// Concurrency and shutdown
// ---------------------------------------------------------------------------

func TestSendAsync_ConcurrencyIsCapped(t *testing.T) {
	const total = 30

	srv := startFakeSMTP(t, fakeOpts{dataDelay: 50 * time.Millisecond})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	for i := 0; i < total; i++ {
		if err := m.SendAsync(context.Background(), testMessage()); err != nil {
			t.Fatalf("SendAsync #%d: %v", i, err)
		}
	}

	waitFor(t, 15*time.Second, func() bool { return srv.messageCount() == total })

	if peak := srv.peakConns(); peak > maxConcurrentSends {
		t.Errorf("peak concurrent connections = %d, want <= %d", peak, maxConcurrentSends)
	}
}

func TestClose_WaitsForPendingSends(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{dataDelay: 300 * time.Millisecond})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.SendAsync(context.Background(), testMessage()); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if srv.messageCount() != 1 {
		t.Errorf("Close returned before the pending message was delivered (got %d)", srv.messageCount())
	}
}

func TestClose_RejectsNewSends(t *testing.T) {
	srv := startFakeSMTP(t, fakeOpts{})
	m := newMailer(t, testCfg(srv.port()), nil, nil)

	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := m.Send(context.Background(), testMessage()); !errors.Is(err, ErrClosed) {
		t.Errorf("Send after Close: got %v, want ErrClosed", err)
	}
	if err := m.SendAsync(context.Background(), testMessage()); !errors.Is(err, ErrClosed) {
		t.Errorf("SendAsync after Close: got %v, want ErrClosed", err)
	}
	if err := m.SendTemplateAsync(context.Background(), "user@example.com", "x", nil); err == nil {
		t.Error("SendTemplateAsync after Close should fail")
	}
}

func TestClose_IsIdempotent(t *testing.T) {
	m := newMailer(t, testCfg(2525), nil, nil)

	for i := 0; i < 3; i++ {
		if err := m.Close(); err != nil {
			t.Fatalf("Close call %d: %v", i+1, err)
		}
	}
}

// ---------------------------------------------------------------------------
// retryable
// ---------------------------------------------------------------------------

func TestRetryable(t *testing.T) {
	t.Run("connection level error is retried", func(t *testing.T) {
		if !retryable(context.Background(), errors.New("connection reset")) {
			t.Error("expected a plain connection error to be retryable")
		}
	})

	t.Run("cancelled context is never retried", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if retryable(ctx, errors.New("connection reset")) {
			t.Error("expected no retry once the context is done")
		}
	})
}
