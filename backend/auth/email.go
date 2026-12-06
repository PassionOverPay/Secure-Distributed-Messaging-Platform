package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"
)

var ErrEmailDeliveryUnavailable = errors.New("email delivery unavailable")

const smtpOperationTimeout = 10 * time.Second

type SMTPConfig struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string
}

type SMTPEmailSender struct {
	host     string
	address  string
	username string
	password string
	from     string
	mailFrom string
}

type EmailSender interface {
	// Implementations must not log the OTP or include it in returned errors.
	SendOTP(context.Context, string, string) error
}

func NewSMTPEmailSenderFromEnv() (*SMTPEmailSender, error) {
	return NewSMTPEmailSender(SMTPConfig{
		Host:     os.Getenv("SMTP_HOST"),
		Port:     os.Getenv("SMTP_PORT"),
		Username: os.Getenv("SMTP_USERNAME"),
		Password: os.Getenv("SMTP_PASSWORD"),
		From:     os.Getenv("SMTP_FROM"),
	})
}

func NewSMTPEmailSender(config SMTPConfig) (*SMTPEmailSender, error) {
	config.Host = strings.TrimSpace(config.Host)
	config.Port = strings.TrimSpace(config.Port)
	config.Username = strings.TrimSpace(config.Username)
	config.From = strings.TrimSpace(config.From)
	if config.Host == "" || config.Port == "" || config.Username == "" || config.Password == "" || config.From == "" {
		return nil, errors.New("SMTP configuration is incomplete; set SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD, and SMTP_FROM")
	}

	if !validSMTPHost(config.Host) {
		return nil, errors.New("SMTP_HOST must be a valid hostname or IP address")
	}
	port, err := strconv.Atoi(config.Port)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("SMTP_PORT must be a valid TCP port")
	}
	from, err := mail.ParseAddress(config.From)
	if err != nil || from.Address == "" || strings.ContainsAny(config.From, "\r\n") {
		return nil, errors.New("SMTP_FROM must be a valid email address")
	}

	return &SMTPEmailSender{
		host:     config.Host,
		address:  net.JoinHostPort(config.Host, strconv.Itoa(port)),
		username: config.Username,
		password: config.Password,
		from:     from.String(),
		mailFrom: from.Address,
	}, nil
}

func (s *SMTPEmailSender) SendOTP(ctx context.Context, recipient, code string) error {
	if !isOTPCode(code) {
		return ErrEmailDeliveryUnavailable
	}
	to, err := mail.ParseAddress(recipient)
	if err != nil || to.Address == "" || strings.ContainsAny(recipient, "\r\n") {
		return ErrEmailDeliveryUnavailable
	}
	message, err := buildOTPMessage(s.from, to.String(), code)
	if err != nil {
		return ErrEmailDeliveryUnavailable
	}

	operationContext, cancel := context.WithTimeout(ctx, smtpOperationTimeout)
	defer cancel()
	connection, err := (&net.Dialer{}).DialContext(operationContext, "tcp", s.address)
	if err != nil {
		return ErrEmailDeliveryUnavailable
	}
	defer connection.Close()

	if deadline, ok := operationContext.Deadline(); ok {
		if err := connection.SetDeadline(deadline); err != nil {
			return ErrEmailDeliveryUnavailable
		}
	}
	stopCancellation := context.AfterFunc(operationContext, func() {
		_ = connection.SetDeadline(time.Now())
	})
	defer stopCancellation()

	client, err := smtp.NewClient(connection, s.host)
	if err != nil {
		return ErrEmailDeliveryUnavailable
	}
	defer client.Close()

	if supported, _ := client.Extension("STARTTLS"); !supported {
		return ErrEmailDeliveryUnavailable
	}
	if err := client.StartTLS(&tls.Config{
		ServerName: s.host,
		MinVersion: tls.VersionTLS12,
	}); err != nil {
		return ErrEmailDeliveryUnavailable
	}
	if err := client.Auth(smtp.PlainAuth("", s.username, s.password, s.host)); err != nil {
		return ErrEmailDeliveryUnavailable
	}
	if err := client.Mail(s.mailFrom); err != nil {
		return ErrEmailDeliveryUnavailable
	}
	if err := client.Rcpt(to.Address); err != nil {
		return ErrEmailDeliveryUnavailable
	}
	data, err := client.Data()
	if err != nil {
		return ErrEmailDeliveryUnavailable
	}
	if _, err := data.Write(message); err != nil {
		_ = data.Close()
		return ErrEmailDeliveryUnavailable
	}
	if err := data.Close(); err != nil {
		return ErrEmailDeliveryUnavailable
	}
	return nil
}

func validSMTPHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 || strings.ContainsAny(host, " \t\r\n:/") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') &&
				(character < 'A' || character > 'Z') &&
				(character < '0' || character > '9') &&
				character != '-' {
				return false
			}
		}
	}
	return true
}

func buildOTPMessage(from, to, code string) ([]byte, error) {
	if !isOTPCode(code) {
		return nil, errors.New("invalid one-time code")
	}
	fromAddress, err := mail.ParseAddress(from)
	if err != nil || strings.ContainsAny(from, "\r\n") {
		return nil, errors.New("invalid sender address")
	}
	toAddress, err := mail.ParseAddress(to)
	if err != nil || strings.ContainsAny(to, "\r\n") {
		return nil, errors.New("invalid recipient address")
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.SetBoundary("otp-email-alternative"); err != nil {
		return nil, fmt.Errorf("set email boundary: %w", err)
	}
	headers := make(textproto.MIMEHeader)
	headers.Set("Content-Type", "text/plain; charset=UTF-8")
	plainPart, err := writer.CreatePart(headers)
	if err != nil {
		return nil, fmt.Errorf("create plain-text email part: %w", err)
	}
	if _, err := fmt.Fprintf(plainPart, "Your verification code is %s.\n\nThis code expires in five minutes. If you did not request it, you can ignore this email.\n", code); err != nil {
		return nil, fmt.Errorf("write plain-text email part: %w", err)
	}

	headers = make(textproto.MIMEHeader)
	headers.Set("Content-Type", "text/html; charset=UTF-8")
	htmlPart, err := writer.CreatePart(headers)
	if err != nil {
		return nil, fmt.Errorf("create HTML email part: %w", err)
	}
	if _, err := fmt.Fprintf(htmlPart, "<!doctype html><html><body><h1>Email verification</h1><p>Your verification code is <strong>%s</strong>.</p><p>This code expires in five minutes. If you did not request it, you can ignore this email.</p></body></html>\n", html.EscapeString(code)); err != nil {
		return nil, fmt.Errorf("write HTML email part: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close email body: %w", err)
	}

	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\n", fromAddress.String())
	fmt.Fprintf(&message, "To: %s\r\n", toAddress.String())
	message.WriteString("Subject: Your email verification code\r\n")
	message.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&message, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", writer.Boundary())
	message.Write(body.Bytes())
	return message.Bytes(), nil
}

type UnconfiguredEmailSender struct{}

func (UnconfiguredEmailSender) SendOTP(context.Context, string, string) error {
	return ErrEmailDeliveryUnavailable
}
