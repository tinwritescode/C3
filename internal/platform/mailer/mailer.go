// Package mailer defines a narrow transactional email seam (Sender) for
// Passwordless OTP / Magic Link delivery, with three built-in adapters:
//   - LogSender    (default in dev/demo: logs messages via Uber Zap)
//   - ResendSender (HTTPS API adapter for Resend)
//   - SMTPSender   (standard net/smtp adapter for any SMTP relay)
package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
)

const defaultResendEndpoint = "https://api.resend.com/emails"

// Message represents an outbound transactional email.
type Message struct {
	To       string
	Subject  string
	TextBody string
	HTMLBody string
}

// Sender is the narrow consumer-owned seam for delivering transactional emails.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// NewFromConfig constructs the configured Sender implementation once in the Composition Root.
func NewFromConfig(cfg config.Config, log *zap.Logger) (Sender, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.MailerProvider)) {
	case "", "log":
		return NewLogSender(log), nil
	case "resend":
		return NewResendSender(cfg.ResendAPIKey, cfg.MailerFrom, nil)
	case "smtp":
		return NewSMTPSender(SMTPConfig{
			Host:     cfg.SMTPHost,
			Port:     cfg.SMTPPort,
			Username: cfg.SMTPUsername,
			Password: cfg.SMTPPassword,
			From:     cfg.MailerFrom,
		})
	default:
		return nil, fmt.Errorf("unsupported MAILER_PROVIDER %q (expected log, resend, or smtp)", cfg.MailerProvider)
	}
}

// LogSender writes outbound messages to Uber Zap so local development and staging
// work out-of-the-box with zero external email credentials.
type LogSender struct {
	log *zap.Logger
}

// NewLogSender constructs a LogSender.
func NewLogSender(log *zap.Logger) *LogSender {
	if log == nil {
		log = zap.NewNop()
	}
	return &LogSender{log: log}
}

// Send emits the message contents to structured logs.
func (s *LogSender) Send(_ context.Context, msg Message) error {
	if strings.TrimSpace(msg.To) == "" {
		return errors.New("recipient email must not be empty")
	}
	s.log.Info("dev mailer dispatched message",
		zap.String("to", msg.To),
		zap.String("subject", msg.Subject),
		zap.String("text_body", msg.TextBody),
	)
	return nil
}

// ResendSender delivers emails via Resend's HTTPS API (https://resend.com/docs/api-reference/emails/send-email).
type ResendSender struct {
	apiKey   string
	from     string
	endpoint string
	client   *http.Client
}

// NewResendSender constructs a Resend HTTP API adapter.
func NewResendSender(apiKey, from string, client *http.Client) (*ResendSender, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("RESEND_API_KEY is required when MAILER_PROVIDER=resend")
	}
	if strings.TrimSpace(from) == "" {
		return nil, errors.New("MAILER_FROM is required when MAILER_PROVIDER=resend")
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &ResendSender{
		apiKey:   apiKey,
		from:     from,
		endpoint: defaultResendEndpoint,
		client:   client,
	}, nil
}

// WithEndpoint overrides the Resend API URL (useful for testing against httptest.Server).
func (s *ResendSender) WithEndpoint(endpoint string) *ResendSender {
	if endpoint != "" {
		s.endpoint = endpoint
	}
	return s
}

// Send dispatches msg via Resend's /emails endpoint.
func (s *ResendSender) Send(ctx context.Context, msg Message) error {
	if strings.TrimSpace(msg.To) == "" {
		return errors.New("recipient email must not be empty")
	}
	payload := struct {
		From    string   `json:"from"`
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Text    string   `json:"text"`
		HTML    string   `json:"html,omitempty"`
	}{
		From:    s.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Text:    msg.TextBody,
		HTML:    msg.HTMLBody,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal resend payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build resend request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("send resend request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("resend api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// SMTPConfig configures an SMTPSender.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

// SMTPSender delivers plain-text emails through any standard SMTP relay.
type SMTPSender struct {
	cfg      SMTPConfig
	fromAddr string
}

// NewSMTPSender constructs a validated SMTPSender.
func NewSMTPSender(cfg SMTPConfig) (*SMTPSender, error) {
	if strings.TrimSpace(cfg.Host) == "" {
		return nil, errors.New("SMTP_HOST is required when MAILER_PROVIDER=smtp")
	}
	if cfg.Port <= 0 {
		cfg.Port = 587
	}
	parsedFrom, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, fmt.Errorf("invalid MAILER_FROM address: %w", err)
	}
	return &SMTPSender{cfg: cfg, fromAddr: parsedFrom.Address}, nil
}

// Send dispatches msg via net/smtp using PLAIN auth when credentials are provided.
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	recipient, err := mail.ParseAddress(msg.To)
	if err != nil {
		return fmt.Errorf("invalid recipient address: %w", err)
	}

	// Reject CR/LF in headers to prevent SMTP header injection.
	if strings.ContainsAny(msg.Subject, "\r\n") || strings.ContainsAny(s.cfg.From, "\r\n") {
		return errors.New("email headers must not contain CR or LF characters")
	}

	addr := s.cfg.Host + ":" + strconv.Itoa(s.cfg.Port)
	var auth smtp.Auth
	if s.cfg.Username != "" {
		auth = smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
	}

	raw := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		s.cfg.From, recipient.Address, msg.Subject, msg.TextBody)
	if err := smtp.SendMail(addr, auth, s.fromAddr, []string{recipient.Address}, []byte(raw)); err != nil {
		return fmt.Errorf("smtp send mail: %w", err)
	}
	return nil
}
