package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// SMTP TLS modes (ADR-0014).
const (
	SMTPStartTLS = "starttls"
	SMTPTLS      = "tls"
	// SMTPNoTLS is for a local test server only: credentials and messages
	// travel in clear text.
	SMTPNoTLS = "none"
)

// SMTPConfig is the one SMTP server email channels send through; Host empty
// means email is not configured.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	TLS      string
}

// EmailSender sends notifications as plain-text email (ADR-0014).
type EmailSender struct {
	config       SMTPConfig
	timeout      time.Duration
	dashboardURL string
	now          func() time.Time
	// tlsConfig is nil in production; tests trust their own server.
	tlsConfig *tls.Config
}

func NewEmailSender(config SMTPConfig, timeout time.Duration, dashboardURL string) *EmailSender {
	return &EmailSender{config: config, timeout: timeout, dashboardURL: dashboardURL, now: time.Now}
}

func (s *EmailSender) Send(ctx context.Context, d domain.NotificationDelivery) error {
	if s.config.Host == "" {
		return &Error{msg: "SMTP is not configured", permanent: true}
	}
	if len(d.Recipients) == 0 {
		return &Error{msg: "email channel has no recipients", permanent: true}
	}
	msg := s.compose(newMessage(d, s.dashboardURL), d)

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := s.deliver(ctx, d.Recipients, msg); err != nil {
		return smtpError(err)
	}
	return nil
}

// deliver runs one SMTP conversation; the context deadline bounds all of it.
func (s *EmailSender) deliver(ctx context.Context, recipients []string, msg []byte) error {
	address := net.JoinHostPort(s.config.Host, strconv.Itoa(s.config.Port))
	tlsConfig := s.tlsConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{ServerName: s.config.Host, MinVersion: tls.VersionTLS12}
	}

	dialer := &net.Dialer{}
	var conn net.Conn
	var err error
	if s.config.TLS == SMTPTLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("connect to SMTP server: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	client, err := smtp.NewClient(conn, s.config.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("SMTP greeting: %w", err)
	}
	defer client.Close()

	if err := client.Hello("api-observatory"); err != nil {
		return fmt.Errorf("SMTP HELO: %w", err)
	}
	if s.config.TLS == SMTPStartTLS {
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("SMTP STARTTLS: %w", err)
		}
	}
	if s.config.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.config.Username, s.config.Password, s.config.Host)); err != nil {
			return fmt.Errorf("SMTP authentication: %w", err)
		}
	}
	if err := client.Mail(s.config.From); err != nil {
		return fmt.Errorf("SMTP MAIL FROM: %w", err)
	}
	for _, r := range recipients {
		if err := client.Rcpt(r); err != nil {
			return fmt.Errorf("SMTP RCPT TO: %w", err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	return client.Quit()
}

// compose builds the message: plain text, UTF-8, CRLF line endings. Header
// values are single lines, so untrusted text cannot add headers.
func (s *EmailSender) compose(m message, d domain.NotificationDelivery) []byte {
	from := mail.Address{Name: "API Observatory", Address: s.config.From}
	subject := mimeHeader("[API Observatory] " + oneLine(m.Summary()))

	var b strings.Builder
	header := func(name, value string) { b.WriteString(name + ": " + value + "\r\n") }
	header("From", from.String())
	header("To", strings.Join(d.Recipients, ", "))
	header("Subject", subject)
	header("Date", s.now().UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+rand.Text()+"@api-observatory>")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	header("Content-Transfer-Encoding", "8bit")
	header("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")

	// net/smtp's DATA writer dot-stuffs lines that start with a dot.
	line := func(s string) { b.WriteString(s + "\r\n") }
	if m.Monitor != "" {
		line(m.Title + ": " + oneLine(m.Monitor))
	} else {
		line(m.Title)
	}
	line("")
	for _, l := range m.Lines {
		line(l)
	}
	if m.Error != "" {
		line("Last error: " + m.Error)
	}
	if m.Link != "" {
		line("")
		line(m.Link)
	}
	line("")
	line("-- ")
	line("Sent by API Observatory. The monitored URL is never included.")
	return []byte(b.String())
}

// mimeHeader encodes a header value as RFC 2047 when it is not ASCII.
func mimeHeader(s string) string {
	for _, r := range s {
		if r > 127 {
			return mime.QEncoding.Encode("utf-8", s)
		}
	}
	return s
}

// smtpError maps an SMTP failure: 5xx replies and refused credentials are
// permanent, everything else (4xx, network) is retried.
func smtpError(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return &Error{msg: oneLine(err.Error()), permanent: reply.Code >= 500}
	}
	return &Error{msg: oneLine(err.Error())}
}
