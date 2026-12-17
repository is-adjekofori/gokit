package mailkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/is-adjekofori/gokit/lkit"
	"io/fs"
	"sync"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// SMTPConfig holds SMTP connection, TLS, and default sender settings for
// [NewSMTPMailer].
type SMTPConfig struct {
	Host     string // SMTP server hostname (required).
	Port     int    // SMTP server port, e.g. 587 or 465 (required).
	TLSMode  string // TLS mode: "starttls" (default when empty), "ssl", or "none".
	Username string // Optional SMTP authentication username.
	Password string // Optional SMTP authentication password.
	FromName string // Optional display name for the From header.
	FromAddr string // Default sender email address (required).
}

var retryDelay = 2 * time.Second

const (
	// maxConcurrentSends caps simultaneous SMTP connections, so an SMTP outage
	// cannot turn into thousands of goroutines all dialing at once.
	maxConcurrentSends = 10

	dialTimeout  = 15 * time.Second
	asyncTimeout = 60 * time.Second // total budget for one SendAsync, retry included
	closeTimeout = 15 * time.Second
)

type smtpMailer struct {
	cfg   SMTPConfig
	tmpls map[string]*templateSet
	log   lkit.Logger
	sem   chan struct{}

	mu     sync.Mutex // guards closed, and orders wg.Add against Close
	closed bool
	wg     sync.WaitGroup
}

// NewSMTPMailer creates a Mailer backed by go-mail over SMTP.
// templateFS is optional (pass nil if you don't use templates). Templates are
// parsed here, once, so a broken template fails at startup.
func NewSMTPMailer(cfg SMTPConfig, templateFS fs.FS, log lkit.Logger) (*smtpMailer, error) {
	if cfg.Host == "" {
		return nil, errors.New("mail: smtp host is required")
	}
	if cfg.Port <= 0 {
		return nil, errors.New("mail: invalid smtp port")
	}
	if cfg.FromAddr == "" {
		return nil, errors.New("mail: from address is required")
	}
	switch cfg.TLSMode {
	case "", "starttls", "ssl", "none":
	default:
		return nil, fmt.Errorf("mail: unknown tls mode %q (want starttls, ssl or none)", cfg.TLSMode)
	}

	tmpls, err := loadTemplates(templateFS)
	if err != nil {
		return nil, err
	}

	if log == nil {
		log = lkit.NewNop()
	}

	return &smtpMailer{
		cfg:   cfg,
		tmpls: tmpls,
		log:   log.With("component", "mailer"),
		sem:   make(chan struct{}, maxConcurrentSends),
	}, nil
}

// Send delivers msg and blocks until it is sent or fails. The caller's ctx
// controls cancellation. Failures are logged and also returned.
func (m *smtpMailer) Send(ctx context.Context, msg Message) error {
	if err := m.prepare(msg); err != nil {
		return err
	}
	if err := m.begin(); err != nil {
		return err
	}
	defer m.wg.Done()

	return m.deliver(ctx, msg)
}

// SendAsync validates msg, then delivers it in a background goroutine and
// returns immediately. The send uses a context detached from ctx (so it
// survives the request ending) with its own timeout. Values on ctx, such as
// request log fields, are kept. Delivery failures are logged, not returned.
func (m *smtpMailer) SendAsync(ctx context.Context, msg Message) error {
	if err := m.prepare(msg); err != nil {
		return err
	}
	if err := m.begin(); err != nil {
		return err
	}

	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), asyncTimeout)
	go func() {
		defer m.wg.Done()
		defer cancel()
		_ = m.deliver(bg, msg) // already logged inside deliver
	}()

	return nil
}

// SendTemplate renders the named template and sends it synchronously.
func (m *smtpMailer) SendTemplate(ctx context.Context, to, name string, data any) error {
	msg, err := m.renderTemplate(to, name, data)
	if err != nil {
		return err
	}
	return m.Send(ctx, msg)
}

// SendTemplateAsync renders the named template now (so template errors come
// back to the caller) and sends it in the background.
func (m *smtpMailer) SendTemplateAsync(ctx context.Context, to, name string, data any) error {
	msg, err := m.renderTemplate(to, name, data)
	if err != nil {
		return err
	}
	return m.SendAsync(ctx, msg)
}

// Close stops accepting new sends and waits for in-flight ones to finish,
// up to closeTimeout.
func (m *smtpMailer) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-time.After(closeTimeout):
		return errors.New("mail: timed out waiting for pending sends")
	}
}

// begin registers an in-flight send. It fails once Close has been called.
func (m *smtpMailer) begin() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return ErrClosed
	}
	m.wg.Add(1)
	return nil
}

// prepare checks msg up front so bad input is reported to the caller instead
// of failing later in a background goroutine.
func (m *smtpMailer) prepare(msg Message) error {
	if err := msg.Validate(); err != nil {
		return err
	}
	_, err := m.toGoMailMsg(msg)
	return err
}

// deliver sends msg with bounded concurrency and one retry for transient
// failures. It logs the final failure.
func (m *smtpMailer) deliver(ctx context.Context, msg Message) error {
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	err := m.dialAndSend(ctx, msg)
	if err != nil && retryable(ctx, err) {
		m.log.Warn(ctx, "mail send failed, retrying once", "error", err)
		if sleep(ctx, retryDelay) {
			err = m.dialAndSend(ctx, msg)
		}
	}

	if err != nil {
		m.log.Error(ctx, "mail send failed", "to_count", len(msg.To), "subject", msg.Subject, "error", err)
		return fmt.Errorf("mail: send: %w", err)
	}

	m.log.Debug(ctx, "mail sent", "to_count", len(msg.To), "subject", msg.Subject)
	return nil
}

// dialAndSend opens a fresh connection, sends one message and closes it.
// The message is rebuilt each attempt so attachments are never half-consumed.
func (m *smtpMailer) dialAndSend(ctx context.Context, msg Message) error {
	mailMsg, err := m.toGoMailMsg(msg)
	if err != nil {
		return err
	}

	client, err := m.newClient()
	if err != nil {
		return err
	}

	return client.DialAndSendWithContext(ctx, mailMsg)
}

// retryable reports whether another attempt could succeed. Permanent SMTP
// rejections (bad mailbox, auth failure) are not retried.
func retryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var sendErr *gomail.SendError
	if errors.As(err, &sendErr) {
		return sendErr.IsTemp()
	}
	return true // connection-level failure
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *smtpMailer) newClient() (*gomail.Client, error) {
	opts := []gomail.Option{
		gomail.WithPort(m.cfg.Port),
		gomail.WithTimeout(dialTimeout),
	}

	switch m.cfg.TLSMode {
	case "ssl":
		opts = append(opts, gomail.WithSSL())
	case "none":
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	default: // "" or "starttls"
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	}

	if m.cfg.Username != "" {
		opts = append(opts,
			gomail.WithUsername(m.cfg.Username),
			gomail.WithPassword(m.cfg.Password),
			gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
		)
	}

	client, err := gomail.NewClient(m.cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("mail: init go-mail client: %w", err)
	}
	return client, nil
}

func (m *smtpMailer) toGoMailMsg(msg Message) (*gomail.Msg, error) {
	mailMsg := gomail.NewMsg()

	fromAddr := msg.From
	if fromAddr == "" {
		fromAddr = m.cfg.FromAddr
	}

	if m.cfg.FromName != "" {
		if err := mailMsg.FromFormat(m.cfg.FromName, fromAddr); err != nil {
			return nil, fmt.Errorf("mail: format From header: %w", err)
		}
	} else {
		if err := mailMsg.From(fromAddr); err != nil {
			return nil, fmt.Errorf("mail: set From header: %w", err)
		}
	}

	if err := mailMsg.To(msg.To...); err != nil {
		return nil, fmt.Errorf("mail: set To recipients: %w", err)
	}
	if len(msg.Cc) > 0 {
		if err := mailMsg.Cc(msg.Cc...); err != nil {
			return nil, fmt.Errorf("mail: set Cc recipients: %w", err)
		}
	}
	if len(msg.Bcc) > 0 {
		if err := mailMsg.Bcc(msg.Bcc...); err != nil {
			return nil, fmt.Errorf("mail: set Bcc recipients: %w", err)
		}
	}

	mailMsg.Subject(msg.Subject)

	for k, v := range msg.Headers {
		mailMsg.SetGenHeader(gomail.Header(k), v)
	}

	switch {
	case msg.PlainText != "" && msg.HTML != "":
		mailMsg.SetBodyString(gomail.TypeTextPlain, msg.PlainText)
		mailMsg.AddAlternativeString(gomail.TypeTextHTML, msg.HTML)
	case msg.HTML != "":
		mailMsg.SetBodyString(gomail.TypeTextHTML, msg.HTML)
	case msg.PlainText != "":
		mailMsg.SetBodyString(gomail.TypeTextPlain, msg.PlainText)
	}

	for _, att := range msg.Attachments {
		opts := []gomail.FileOption{gomail.WithFileName(att.Filename)}
		if att.ContentType != "" {
			opts = append(opts, gomail.WithFileContentType(gomail.ContentType(att.ContentType)))
		}
		if err := mailMsg.AttachReader(att.Filename, bytes.NewReader(att.Data), opts...); err != nil {
			return nil, fmt.Errorf("mail: attach %q: %w", att.Filename, err)
		}
	}

	return mailMsg, nil
}
