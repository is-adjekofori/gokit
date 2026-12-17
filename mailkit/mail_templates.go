package mailkit

import (
	"bytes"
	"fmt"
	htmltmpl "html/template"
	"io/fs"
	"strings"
	texttmpl "text/template"
)

// A template is named by its files in the template FS root:
//
//	welcome.subject.tmpl   required
//	welcome.txt.tmpl       plain text body (optional if there is an HTML body)
//	welcome.html.tmpl      HTML body (optional if there is a plain text body)
//
// You then call SendTemplate(ctx, to, "welcome", data).
//
// Subject and plain text use text/template so characters like & and ' are not
// HTML-escaped. Only the HTML body uses html/template.
type templateSet struct {
	subject *texttmpl.Template
	text    *texttmpl.Template
	html    *htmltmpl.Template
}

// loadTemplates parses every template once. Any problem is returned so the
// app fails at startup instead of on a user's request.
func loadTemplates(fsys fs.FS) (map[string]*templateSet, error) {
	sets := make(map[string]*templateSet)
	if fsys == nil {
		return sets, nil
	}

	subjects, err := fs.Glob(fsys, "*.subject.tmpl")
	if err != nil {
		return nil, fmt.Errorf("mail: scan templates: %w", err)
	}

	for _, subjectFile := range subjects {
		name := strings.TrimSuffix(subjectFile, ".subject.tmpl")
		set := &templateSet{}

		if set.subject, err = texttmpl.ParseFS(fsys, subjectFile); err != nil {
			return nil, fmt.Errorf("mail: parse %s: %w", subjectFile, err)
		}

		if txtFile := name + ".txt.tmpl"; fileExists(fsys, txtFile) {
			if set.text, err = texttmpl.ParseFS(fsys, txtFile); err != nil {
				return nil, fmt.Errorf("mail: parse %s: %w", txtFile, err)
			}
		}

		if htmlFile := name + ".html.tmpl"; fileExists(fsys, htmlFile) {
			if set.html, err = htmltmpl.ParseFS(fsys, htmlFile); err != nil {
				return nil, fmt.Errorf("mail: parse %s: %w", htmlFile, err)
			}
		}

		if set.text == nil && set.html == nil {
			return nil, fmt.Errorf("mail: template %q needs a .txt.tmpl or .html.tmpl body", name)
		}

		sets[name] = set
	}

	return sets, nil
}

func fileExists(fsys fs.FS, name string) bool {
	_, err := fs.Stat(fsys, name)
	return err == nil
}

func (m *smtpMailer) renderTemplate(to, name string, data any) (Message, error) {
	return renderTemplate(m.tmpls, to, name, data)
}

func renderTemplate(tmpls map[string]*templateSet, to, name string, data any) (Message, error) {
	set, ok := tmpls[name]
	if !ok {
		return Message{}, fmt.Errorf("mail: unknown template %q", name)
	}

	var subjectBuf bytes.Buffer
	if err := set.subject.Execute(&subjectBuf, data); err != nil {
		return Message{}, fmt.Errorf("mail: render %q subject: %w", name, err)
	}

	var textBuf bytes.Buffer
	if set.text != nil {
		if err := set.text.Execute(&textBuf, data); err != nil {
			return Message{}, fmt.Errorf("mail: render %q text body: %w", name, err)
		}
	}

	var htmlBuf bytes.Buffer
	if set.html != nil {
		if err := set.html.Execute(&htmlBuf, data); err != nil {
			return Message{}, fmt.Errorf("mail: render %q html body: %w", name, err)
		}
	}

	return Message{
		To: []string{to},
		// Fields() collapses all whitespace, newlines included, so a subject
		// built from user input can't inject extra headers.
		Subject:   strings.Join(strings.Fields(subjectBuf.String()), " "),
		PlainText: textBuf.String(),
		HTML:      htmlBuf.String(),
	}, nil
}
