// Package mailkit provides an email delivery abstraction ([Mailer]) with an SMTP
// implementation ([NewSMTPMailer]) and a development logger implementation
// ([NewLogMailer]).
//
// Both mailers support Go templates loaded from an [io/fs.FS] at startup.
// A template named "welcome" is discovered from files in the FS root:
//
//	welcome.subject.tmpl  // required (rendered with text/template)
//	welcome.txt.tmpl      // optional plain-text body (text/template)
//	welcome.html.tmpl     // optional HTML body (html/template)
//
// At least one of the .txt.tmpl or .html.tmpl body templates must exist.
package mailkit

import (
	"context"
	"errors"
)

var (
	// ErrNoRecipients is returned when an email has no To, Cc, or Bcc addresses.
	ErrNoRecipients = errors.New("mail: message has no recipients")

	// ErrNoSubject is returned when an email subject is empty.
	ErrNoSubject = errors.New("mail: message has no subject")

	// ErrNoBody is returned when both PlainText and HTML bodies are empty.
	ErrNoBody = errors.New("mail: message must contain either plain text or HTML body")

	// ErrClosed is returned by any send method called after Close.
	ErrClosed = errors.New("mail: mailer is closed")
)

// Mailer sends email. The rest of the app should depend on this interface
type Mailer interface {
	// Send delivers msg and blocks until it is sent or fails. ctx controls
	// cancellation. Temporary failures are retried once; permanent
	// rejections are not.
	Send(ctx context.Context, msg Message) error

	// SendAsync validates msg and sends it in the background. A nil return
	// means the message was accepted, not delivered. The send ignores ctx
	// cancellation, so passing a request context is safe, but keeps its
	// values (such as log fields).
	SendAsync(ctx context.Context, msg Message) error

	// SendTemplate renders the named template with data and sends it to the
	// given address like Send. "welcome" refers to welcome.subject.tmpl
	// (required) plus welcome.txt.tmpl and/or welcome.html.tmpl.
	SendTemplate(ctx context.Context, to, name string, data any) error

	// SendTemplateAsync renders the template immediately, then sends it like
	// SendAsync.
	SendTemplateAsync(ctx context.Context, to, name string, data any) error

	// Close rejects new sends and waits, up to a time limit, for in-flight
	// ones to finish. Call it once on shutdown. Calling it again is safe.
	Close() error
}

// Compile-time check that the SMTP implementation satisfies Mailer.
var _ Mailer = (*smtpMailer)(nil)

// Attachment represents an email attachment.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Message represents an email message to be sent.
type Message struct {
	From        string            // Optional sender address (falls back to default configured sender if empty)
	To          []string          // Primary recipient email addresses
	Cc          []string          // Carbon copy recipient email addresses
	Bcc         []string          // Blind carbon copy recipient email addresses
	Subject     string            // Subject line
	PlainText   string            // Plain-text version of the email body
	HTML        string            // HTML version of the email body
	Attachments []Attachment      // Optional file attachments
	Headers     map[string]string // Custom headers (e.g., Reply-To, X-Priority)
}

// NewMessage creates a Message with the specified subject and recipients.
func NewMessage(subject string, to ...string) Message {
	return Message{
		To:      to,
		Subject: subject,
		Headers: make(map[string]string),
	}
}

// Validate ensures the message satisfies the minimum requirements before transmission.
func (m *Message) Validate() error {
	if len(m.To) == 0 && len(m.Cc) == 0 && len(m.Bcc) == 0 {
		return ErrNoRecipients
	}
	if m.Subject == "" {
		return ErrNoSubject
	}
	if m.PlainText == "" && m.HTML == "" {
		return ErrNoBody
	}
	return nil
}

