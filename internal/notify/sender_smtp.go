package notify

import (
	"context"
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
)

type smtpSender struct {
	id         string
	name       string
	cfg        config.SMTPChannelConfig
	fromAddr   string
	recipients []string
}

func buildSMTPSender(ch config.NotifyChannel) (Sender, error) {
	cfg := ch.Config.SMTP
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.To = strings.TrimSpace(cfg.To)
	if cfg.Host == "" {
		return nil, fmt.Errorf("host is required")
	}
	if cfg.Port <= 0 {
		cfg.Port = 587
	}
	if cfg.Port > 65535 {
		return nil, fmt.Errorf("port must be between 1 and 65535")
	}
	if cfg.From == "" {
		return nil, fmt.Errorf("from is required")
	}
	parsedFrom, err := mail.ParseAddress(cfg.From)
	if err != nil || parsedFrom.Address == "" {
		return nil, fmt.Errorf("from must be a valid email address")
	}
	rawRcpts := splitRecipients(cfg.To)
	if len(rawRcpts) == 0 {
		return nil, fmt.Errorf("to is required")
	}
	rcptAddrs := make([]string, 0, len(rawRcpts))
	for _, r := range rawRcpts {
		parsed, err := mail.ParseAddress(r)
		if err != nil || parsed.Address == "" {
			return nil, fmt.Errorf("invalid recipient email %q", r)
		}
		rcptAddrs = append(rcptAddrs, parsed.Address)
	}
	id, name := channelIdentity(ch, "smtp")
	return &smtpSender{
		id:         id,
		name:       name,
		cfg:        cfg,
		fromAddr:   parsedFrom.Address,
		recipients: rcptAddrs,
	}, nil
}

func (s *smtpSender) ChannelID() string   { return s.id }
func (s *smtpSender) ChannelType() string { return "smtp" }

func (s *smtpSender) Send(ctx context.Context, msg Message) error {
	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprintf("%d", s.cfg.Port))
	recipients := s.recipients
	if len(recipients) == 0 {
		recipients = splitRecipients(s.cfg.To)
	}
	fromAddr := s.fromAddr
	if fromAddr == "" {
		fromAddr = sanitizeHeaderValue(s.cfg.From)
	}
	rawSubject := sanitizeHeaderValue(fmt.Sprintf("[%s] %s", msg.Status, msg.Title))
	subject := mime.QEncoding.Encode("utf-8", rawSubject)
	fromHeader := sanitizeHeaderValue(s.cfg.From)
	toHeader := sanitizeHeaderValue(strings.Join(recipients, ", "))
	crlfBody := strings.ReplaceAll(strings.ReplaceAll(msg.Body, "\r\n", "\n"), "\n", "\r\n")
	body := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n\r\nTime: %s\r\n",
		fromHeader,
		toHeader,
		subject,
		time.Now().UTC().Format(time.RFC1123Z),
		crlfBody,
		msg.OccurredAt.UTC().Format(time.RFC3339),
	)

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	tlsCfg := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	if s.cfg.UseTLS && s.cfg.Port == 465 {
		rawConn, dialErr := dialer.DialContext(ctx, "tcp", addr)
		if dialErr != nil {
			return sanitizedError(dialErr)
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if hsErr := tlsConn.HandshakeContext(ctx); hsErr != nil {
			_ = rawConn.Close()
			return sanitizedError(hsErr)
		}
		conn = tlsConn
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return sanitizedError(err)
		}
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return sanitizedError(err)
	}
	defer client.Close()

	if s.cfg.UseTLS && s.cfg.Port != 465 {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return fmt.Errorf("smtp server does not support STARTTLS")
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return sanitizedError(err)
		}
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return sanitizedError(err)
		}
	}
	if err := client.Mail(fromAddr); err != nil {
		return sanitizedError(err)
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return sanitizedError(err)
		}
	}
	wc, err := client.Data()
	if err != nil {
		return sanitizedError(err)
	}
	if _, err := wc.Write([]byte(body)); err != nil {
		_ = wc.Close()
		return sanitizedError(err)
	}
	if err := wc.Close(); err != nil {
		return sanitizedError(err)
	}
	_ = client.Quit()
	return nil
}

func splitRecipients(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func sanitizeHeaderValue(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}
