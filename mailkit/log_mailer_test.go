package mailkit

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/is-adjekofori/gokit/lkit"
)

func newTestLogBuffer() (*bytes.Buffer, lkit.Logger) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{
		Level:  "debug",
		Format: "text",
		Output: &buf,
	})
	return &buf, log
}

func TestLogMailer_SendAndSendAsync(t *testing.T) {
	buf, log := newTestLogBuffer()

	m, err := NewLogMailer(nil, log)
	if err != nil {
		t.Fatalf("NewLogMailer: %v", err)
	}

	msg := NewMessage("Verify Email", "alice@example.com")
	msg.PlainText = "123456"

	if err := m.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := m.SendAsync(context.Background(), msg); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"mail logged", "alice@example.com", "Verify Email", "123456"} {
		if !strings.Contains(out, want) {
			t.Errorf("log output missing %q:\n%s", want, out)
		}
	}
}

func TestLogMailer_ValidationErrors(t *testing.T) {
	m, err := NewLogMailer(nil, nil)
	if err != nil {
		t.Fatalf("NewLogMailer: %v", err)
	}

	if err := m.Send(context.Background(), Message{}); !errors.Is(err, ErrNoRecipients) {
		t.Fatalf("want ErrNoRecipients, got %v", err)
	}
	if err := m.Send(context.Background(), Message{To: []string{"a@b.com"}}); !errors.Is(err, ErrNoSubject) {
		t.Fatalf("want ErrNoSubject, got %v", err)
	}
	if err := m.Send(context.Background(), NewMessage("Hi", "a@b.com")); !errors.Is(err, ErrNoBody) {
		t.Fatalf("want ErrNoBody, got %v", err)
	}
}

func TestLogMailer_Templates(t *testing.T) {
	fsys := fstest.MapFS{
		"welcome.subject.tmpl": &fstest.MapFile{Data: []byte("Welcome {{.Name}}")},
		"welcome.txt.tmpl":     &fstest.MapFile{Data: []byte("Code: {{.Code}}")},
	}
	buf, log := newTestLogBuffer()

	m, err := NewLogMailer(fsys, log)
	if err != nil {
		t.Fatalf("NewLogMailer: %v", err)
	}

	data := map[string]string{"Name": "Alice", "Code": "987654"}
	if err := m.SendTemplate(context.Background(), "alice@example.com", "welcome", data); err != nil {
		t.Fatalf("SendTemplate: %v", err)
	}
	if err := m.SendTemplateAsync(context.Background(), "alice@example.com", "welcome", data); err != nil {
		t.Fatalf("SendTemplateAsync: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"Welcome Alice", "Code: 987654", "alice@example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("log output missing %q:\n%s", want, out)
		}
	}

	if err := m.SendTemplate(context.Background(), "alice@example.com", "missing", nil); err == nil {
		t.Fatal("expected error for unknown template, got nil")
	}
}

func TestLogMailer_Close(t *testing.T) {
	m, err := NewLogMailer(nil, nil)
	if err != nil {
		t.Fatalf("NewLogMailer: %v", err)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	msg := NewMessage("Test", "a@b.com")
	msg.PlainText = "body"
	if err := m.Send(context.Background(), msg); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after Close: want ErrClosed, got %v", err)
	}
}
