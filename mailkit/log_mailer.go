package mailkit

import (
	"context"
	"io/fs"
	"sync"

	"github.com/is-adjekofori/gokit/lkit"
)

// Compile-time check that LogMailer satisfies Mailer.
var _ Mailer = (*LogMailer)(nil)

// LogMailer is a development/testing Mailer that validates messages and writes
// them to an lkit.Logger instead of sending them over SMTP.
type LogMailer struct {
	tmpls map[string]*templateSet
	log   lkit.Logger

	mu     sync.Mutex
	closed bool
}

// NewLogMailer creates a Mailer that logs outgoing emails instead of sending
// them. templateFS is optional (pass nil if you don't use templates). If log
// is nil, a no-op logger is used.
func NewLogMailer(templateFS fs.FS, log lkit.Logger) (*LogMailer, error) {
	tmpls, err := loadTemplates(templateFS)
	if err != nil {
		return nil, err
	}

	if log == nil {
		log = lkit.NewNop()
	}

	return &LogMailer{
		tmpls: tmpls,
		log:   log.With("component", "mailer"),
	}, nil
}

// Send validates msg and logs it.
func (m *LogMailer) Send(ctx context.Context, msg Message) error {
	if err := msg.Validate(); err != nil {
		return err
	}

	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}

	args := []any{
		"to", msg.To,
		"subject", msg.Subject,
	}
	if msg.From != "" {
		args = append(args, "from", msg.From)
	}
	if len(msg.Cc) > 0 {
		args = append(args, "cc", msg.Cc)
	}
	if len(msg.Bcc) > 0 {
		args = append(args, "bcc", msg.Bcc)
	}
	if msg.PlainText != "" {
		args = append(args, "plain_text", msg.PlainText)
	}
	if msg.HTML != "" {
		args = append(args, "html", msg.HTML)
	}
	if len(msg.Attachments) > 0 {
		args = append(args, "attachments", len(msg.Attachments))
	}

	m.log.Info(ctx, "mail logged", args...)
	return nil
}

// SendAsync validates msg and logs it immediately (no network I/O).
func (m *LogMailer) SendAsync(ctx context.Context, msg Message) error {
	return m.Send(ctx, msg)
}

// SendTemplate renders the named template and logs the resulting message.
func (m *LogMailer) SendTemplate(ctx context.Context, to, name string, data any) error {
	msg, err := renderTemplate(m.tmpls, to, name, data)
	if err != nil {
		return err
	}
	return m.Send(ctx, msg)
}

// SendTemplateAsync renders the named template and logs the resulting message.
func (m *LogMailer) SendTemplateAsync(ctx context.Context, to, name string, data any) error {
	return m.SendTemplate(ctx, to, name, data)
}

// Close marks the mailer as closed so subsequent sends return ErrClosed.
// Calling Close more than once is safe.
func (m *LogMailer) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}
