package mkit_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

func TestPromptResolver_ChoicesValidationAndEOF(t *testing.T) {
	t.Run("table rename, column drop via Enter, invalid retry then rename", func(t *testing.T) {
		input := strings.Join([]string{
			"1",    // table users -> accounts
			"",     // column legacy -> default [0] Dropped
			"99",   // invalid choice (re-prompt)
			"abc",  // invalid choice (re-prompt)
			"2",    // column bio -> about
		}, "\n") + "\n"

		var out bytes.Buffer
		r := mkit.NewPromptResolver(strings.NewReader(input), &out)

		tblTarget, tblRenamed, err := r.ResolveTableRename("users", []string{"accounts", "profiles"})
		if err != nil || !tblRenamed || tblTarget != "accounts" {
			t.Fatalf("table rename = (%q, %v, %v), want (accounts, true, nil)", tblTarget, tblRenamed, err)
		}

		colTarget, colRenamed, err := r.ResolveColumnRename("accounts", "legacy", []string{"phone", "about"})
		if err != nil || colRenamed || colTarget != "" {
			t.Fatalf("column drop = (%q, %v, %v), want (\"\", false, nil)", colTarget, colRenamed, err)
		}

		colTarget, colRenamed, err = r.ResolveColumnRename("accounts", "bio", []string{"phone", "about"})
		if err != nil || !colRenamed || colTarget != "about" {
			t.Fatalf("column rename = (%q, %v, %v), want (about, true, nil)", colTarget, colRenamed, err)
		}

		if !strings.Contains(out.String(), `Invalid choice "99"`) || !strings.Contains(out.String(), `Invalid choice "abc"`) {
			t.Errorf("expected invalid choice messages in prompt output:\n%s", out.String())
		}
	})

	t.Run("EOF cancels prompt with error", func(t *testing.T) {
		var out bytes.Buffer
		r := mkit.NewPromptResolver(strings.NewReader(""), &out)
		if _, _, err := r.ResolveColumnRename("users", "bio", []string{"about"}); err == nil || !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("expected EOF cancellation error, got %v", err)
		}
	})
}
