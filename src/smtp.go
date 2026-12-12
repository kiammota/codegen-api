package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wneessen/go-mail"
)

const (
	smtpSecurityStartTLS = "starttls"
	smtpSecurityTLS      = "tls"
	smtpSecurityNone     = "none"
)

type smtpConfig struct {
	Host        string
	Port        int
	Security    string
	Username    string
	Password    string
	FromAddress string
	Timeout     time.Duration
}

func loadSMTPConfigFromEnv() (*smtpConfig, error) {
	host := strings.TrimSpace(os.Getenv("CODEGEN_SMTP_HOST"))
	if host == "" {
		return nil, nil
	}

	port := 587
	if rawPort := strings.TrimSpace(os.Getenv("CODEGEN_SMTP_PORT")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("CODEGEN_SMTP_PORT must be between 1 and 65535")
		}
		port = p
	}

	security := strings.ToLower(strings.TrimSpace(os.Getenv("CODEGEN_SMTP_SECURITY")))
	if security == "" {
		security = smtpSecurityStartTLS
	}
	switch security {
	case smtpSecurityStartTLS, smtpSecurityTLS, smtpSecurityNone:
	default:
		return nil, fmt.Errorf("CODEGEN_SMTP_SECURITY must be starttls, tls, or none")
	}

	username := os.Getenv("CODEGEN_SMTP_USERNAME")
	password := os.Getenv("CODEGEN_SMTP_PASSWORD")
	if (username != "" || password != "") && security == smtpSecurityNone {
		return nil, errors.New("CODEGEN_SMTP_USERNAME and CODEGEN_SMTP_PASSWORD cannot be used with CODEGEN_SMTP_SECURITY=none")
	}
	if (username == "") != (password == "") {
		return nil, errors.New("CODEGEN_SMTP_USERNAME and CODEGEN_SMTP_PASSWORD must both be set when authenticating")
	}

	fromRaw := strings.TrimSpace(os.Getenv("CODEGEN_SMTP_FROM_ADDRESS"))
	if fromRaw == "" {
		return nil, errors.New("CODEGEN_SMTP_FROM_ADDRESS is required when CODEGEN_SMTP_HOST is set")
	}
	fromAddr, err := validateEmailAddress(fromRaw)
	if err != nil {
		return nil, fmt.Errorf("CODEGEN_SMTP_FROM_ADDRESS: %w", err)
	}

	timeoutSec := 5
	if rawTimeout := strings.TrimSpace(os.Getenv("CODEGEN_SMTP_TIMEOUT_SECONDS")); rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil || t < 1 || t > 8 {
			return nil, errors.New("CODEGEN_SMTP_TIMEOUT_SECONDS must be between 1 and 8")
		}
		timeoutSec = t
	}

	return &smtpConfig{
		Host:        host,
		Port:        port,
		Security:    security,
		Username:    username,
		Password:    password,
		FromAddress: fromAddr,
		Timeout:     time.Duration(timeoutSec) * time.Second,
	}, nil
}

type smtpSender struct {
	client      *mail.Client
	fromAddress string
	timeout     time.Duration
}

func newSMTPSender(cfg *smtpConfig) (*smtpSender, error) {
	if cfg == nil {
		return nil, errors.New("smtp config is nil")
	}
	opts := []mail.Option{
		mail.WithPort(cfg.Port),
		mail.WithTimeout(cfg.Timeout),
	}
	switch cfg.Security {
	case smtpSecurityStartTLS:
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	case smtpSecurityTLS:
		opts = append(opts, mail.WithSSL(), mail.WithTLSPolicy(mail.TLSMandatory))
	case smtpSecurityNone:
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default:
		return nil, fmt.Errorf("unsupported SMTP security mode %q", cfg.Security)
	}
	if cfg.Username != "" {
		opts = append(opts,
			mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover),
			mail.WithUsername(cfg.Username),
			mail.WithPassword(cfg.Password),
		)
	}

	client, err := mail.NewClient(cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("create SMTP client: %w", err)
	}
	return &smtpSender{
		client:      client,
		fromAddress: cfg.FromAddress,
		timeout:     cfg.Timeout,
	}, nil
}

func (s *smtpSender) Send(ctx context.Context, m Message) error {
	sendCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	msg := mail.NewMsg()
	if m.FromName != "" {
		if err := msg.FromFormat(m.FromName, s.fromAddress); err != nil {
			return fmt.Errorf("set From header: %w", err)
		}
	} else {
		if err := msg.From(s.fromAddress); err != nil {
			return fmt.Errorf("set From header: %w", err)
		}
	}
	if err := msg.To(m.To); err != nil {
		return fmt.Errorf("set To header: %w", err)
	}
	msg.Subject(m.Subject)
	msg.SetGenHeader("Auto-Submitted", "auto-generated")
	msg.SetBodyString(mail.TypeTextPlain, m.Text)

	if err := s.client.DialAndSendWithContext(sendCtx, msg); err != nil {
		return fmt.Errorf("send SMTP message: %w", err)
	}
	return nil
}
