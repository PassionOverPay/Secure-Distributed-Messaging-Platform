package auth

import (
	"strings"
	"testing"
)

func TestNewSMTPEmailSenderValidatesConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		config SMTPConfig
		want   string
	}{
		{
			name: "missing configuration",
			want: "SMTP configuration is incomplete; set SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD, and SMTP_FROM",
		},
		{
			name: "invalid host",
			config: SMTPConfig{
				Host: "smtp.example.com/path", Port: "587", Username: "user", Password: "password",
				From: "no-reply@example.com",
			},
			want: "SMTP_HOST must be a valid hostname or IP address",
		},
		{
			name: "invalid port",
			config: SMTPConfig{
				Host: "smtp.example.com", Port: "70000", Username: "user", Password: "password",
				From: "no-reply@example.com",
			},
			want: "SMTP_PORT must be a valid TCP port",
		},
		{
			name: "invalid sender",
			config: SMTPConfig{
				Host: "smtp.example.com", Port: "587", Username: "user", Password: "password",
				From: "not-an-email",
			},
			want: "SMTP_FROM must be a valid email address",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewSMTPEmailSender(test.config)
			if err == nil || err.Error() != test.want {
				t.Fatalf("NewSMTPEmailSender() error = %v, want %q", err, test.want)
			}
		})
	}

	sender, err := NewSMTPEmailSender(SMTPConfig{
		Host: "smtp.example.com", Port: "587", Username: "user", Password: "password",
		From: "Secure Messaging <no-reply@example.com>",
	})
	if err != nil {
		t.Fatalf("NewSMTPEmailSender() rejected valid configuration: %v", err)
	}
	if sender.address != "smtp.example.com:587" || sender.mailFrom != "no-reply@example.com" {
		t.Fatal("SMTP sender did not retain the validated connection settings")
	}
}

func TestNewSMTPEmailSenderFromEnvRequiresConfiguration(t *testing.T) {
	for _, name := range []string{"SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_FROM"} {
		t.Setenv(name, "")
	}
	t.Setenv("SMTP_PASSWORD", "sensitive-password")

	_, err := NewSMTPEmailSenderFromEnv()
	if err == nil || err.Error() != "SMTP configuration is incomplete; set SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD, and SMTP_FROM" {
		t.Fatalf("NewSMTPEmailSenderFromEnv() error = %v, want sanitized configuration error", err)
	}
	if strings.Contains(err.Error(), "sensitive-password") {
		t.Fatal("SMTP configuration error disclosed a credential")
	}
}

func TestBuildOTPMessageContainsPlainTextAndHTMLAlternatives(t *testing.T) {
	message, err := buildOTPMessage("no-reply@example.com", "alice@example.com", "012345")
	if err != nil {
		t.Fatalf("buildOTPMessage() failed: %v", err)
	}
	for _, expected := range []string{
		"From: <no-reply@example.com>\r\n",
		"To: <alice@example.com>\r\n",
		"Subject: Your email verification code\r\n",
		"Content-Type: multipart/alternative;",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Type: text/html; charset=UTF-8",
		"Your verification code is 012345.",
		"<strong>012345</strong>",
		"This code expires in five minutes.",
	} {
		if !strings.Contains(string(message), expected) {
			t.Errorf("email message does not contain %q", expected)
		}
	}
}

func TestBuildOTPMessageRejectsInvalidCodeAndAddresses(t *testing.T) {
	for _, test := range []struct {
		name, from, to, code string
	}{
		{name: "invalid code", from: "sender@example.com", to: "recipient@example.com", code: "12345"},
		{name: "invalid sender", from: "bad\r\nBcc: victim@example.com", to: "recipient@example.com", code: "123456"},
		{name: "invalid recipient", from: "sender@example.com", to: "bad\r\nBcc: victim@example.com", code: "123456"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := buildOTPMessage(test.from, test.to, test.code); err == nil {
				t.Fatal("buildOTPMessage() accepted invalid input")
			}
		})
	}
}
