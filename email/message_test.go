package email

import (
	"strings"
	"testing"
)

// The checks that keep a caller's text off a header line: To and Subject are
// written into headers, so a control character in either must be refused
// before anything is attempted.

func TestMessageValidate_RejectsHeaderInjection(t *testing.T) {
	base := Message{
		To:       "guest@example.com",
		Subject:  "Welcome",
		TextBody: "hello",
	}
	cases := map[string]Message{
		"CRLF in To": func() Message {
			m := base
			m.To = "guest@example.com\r\nBcc: victim@example.com"
			return m
		}(),
		"LF in To": func() Message {
			m := base
			m.To = "guest@example.com\nBcc: victim@example.com"
			return m
		}(),
		"CR in Subject": func() Message {
			m := base
			m.Subject = "Welcome\rX-Injected: 1"
			return m
		}(),
		"LF in Subject": func() Message {
			m := base
			m.Subject = "Welcome\nX-Injected: 1"
			return m
		}(),
		"NUL in To": func() Message {
			m := base
			m.To = "guest@example.com\x00"
			return m
		}(),
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			if err := m.Validate(); err == nil {
				t.Fatalf("Validate accepted a header-injection payload: %q / %q", m.To, m.Subject)
			}
		})
	}
}

func TestMessageValidate_AllowsNewlinesInBodies(t *testing.T) {
	// Bodies live after the header/body boundary and legitimately span
	// multiple lines; the barrier must not touch them.
	m := Message{
		To:       "guest@example.com",
		Subject:  "Welcome",
		TextBody: "line one\r\nline two\nline three",
		HTMLBody: "<p>one</p>\n<p>two</p>",
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate rejected legitimate multi-line bodies: %v", err)
	}
}

func TestValidateRefusesInjectionAndReservedNames(t *testing.T) {
	base := Message{To: "person@example.test", Subject: "Hi", TextBody: "body"}

	base.Headers = map[string]string{"X-Thing": "value\r\nBcc: someone@evil.test"}
	if err := base.Validate(); err == nil {
		t.Error("a CRLF in a header value was accepted; that injects a Bcc")
	}

	base.Headers = map[string]string{"Bad:Name": "value"}
	if err := base.Validate(); err == nil {
		t.Error("a colon in a header NAME was accepted")
	}

	for _, reserved := range []string{"From", "to", "Subject", "Content-Type", "MIME-Version"} {
		base.Headers = map[string]string{reserved: "x"}
		if err := base.Validate(); err == nil {
			t.Errorf("caller-supplied %q was accepted; overriding From breaks SPF/DKIM alignment and a second To is a second recipient", reserved)
		}
	}
}

func TestValidateRejectsBadHeadersUpFront(t *testing.T) {
	msg := Message{
		To: "person@example.test", Subject: "Hi", TextBody: "body",
		Headers: map[string]string{"From": "spoofed@evil.test"},
	}
	if err := msg.Validate(); err == nil {
		t.Error("Validate accepted a reserved header; the caller only finds out at the wire boundary, where the only report is a failed send")
	}
}

func TestSendAsRefusesWhatCannotGoOnAHeader(t *testing.T) {
	for name, as := range map[string]SendAs{
		"a display name with a line break": {FromName: "Example\r\nBcc: victim@example.test"},
		"an address with a line break":     {Address: "a@b.test\nBcc: c@d.test"},
	} {
		err := as.Validate()
		if err == nil || !strings.Contains(err.Error(), "header injection") {
			t.Errorf("%s: want a header-injection refusal, got %v", name, err)
		}
	}
	if err := (SendAs{Address: "no-at-sign"}).Validate(); err == nil {
		t.Error("an address with no @ was accepted")
	}
	if err := (SendAs{Address: "news@client.test", FromName: "News"}).Validate(); err != nil {
		t.Errorf("a plain identity was refused: %v", err)
	}
}
