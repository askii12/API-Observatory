package notify

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// fakeSMTP is a minimal SMTP server: it records the envelope and the
// message, and answers RCPT TO with rcptCode.
type fakeSMTP struct {
	listener net.Listener
	rcptCode int

	mu         sync.Mutex
	from       string
	recipients []string
	data       string
	auth       string
}

func newFakeSMTP(t *testing.T, rcptCode int) *fakeSMTP {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSMTP{listener: l, rcptCode: rcptCode}
	t.Cleanup(func() { _ = l.Close() })
	go s.serve()
	return s
}

func (s *fakeSMTP) config() SMTPConfig {
	host, port, _ := net.SplitHostPort(s.listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return SMTPConfig{Host: host, Port: p, From: "alerts@example.com", TLS: SMTPNoTLS}
}

func (s *fakeSMTP) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *fakeSMTP) handle(conn net.Conn) {
	defer conn.Close()
	tp := textproto.NewConn(conn)
	reply := func(line string) { _ = tp.PrintfLine("%s", line) }
	reply("220 fake ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch verb {
		case "EHLO":
			reply("250-fake")
			reply("250 AUTH PLAIN")
		case "HELO":
			reply("250 fake")
		case "AUTH":
			s.mu.Lock()
			s.auth = line
			s.mu.Unlock()
			reply("235 ok")
		case "MAIL":
			s.mu.Lock()
			s.from = line
			s.mu.Unlock()
			reply("250 ok")
		case "RCPT":
			s.mu.Lock()
			s.recipients = append(s.recipients, line)
			s.mu.Unlock()
			reply(strconv.Itoa(s.rcptCode) + " rcpt")
		case "DATA":
			reply("354 go ahead")
			lines, err := tp.ReadDotLines()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.data = strings.Join(lines, "\n")
			s.mu.Unlock()
			reply("250 queued")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 unknown")
		}
	}
}

func emailDelivery() domain.NotificationDelivery {
	d := testDelivery("")
	d.ChannelType, d.ChannelURL, d.ChannelSecret = domain.ChannelTypeEmail, "", ""
	d.Recipients = []string{"ops@example.com", "dev@example.com"}
	d.Incident.Kind = domain.IncidentKindDown
	d.MonitorName = "Платежи\r\nBcc: attacker@example.com"
	return d
}

func TestEmailSender(t *testing.T) {
	server := newFakeSMTP(t, 250)
	config := server.config()
	config.Username, config.Password = "alerts", "secret"
	sender := NewEmailSender(config, 5*time.Second, "https://observatory.example.com")
	sender.now = func() time.Time { return time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) }

	if err := sender.Send(context.Background(), emailDelivery()); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.from != "MAIL FROM:<alerts@example.com>" || len(server.recipients) != 2 || !strings.HasPrefix(server.auth, "AUTH PLAIN") {
		t.Errorf("envelope: from %q, rcpt %q, auth %q", server.from, server.recipients, server.auth)
	}

	headers, body, _ := strings.Cut(server.data, "\n\n")
	for _, want := range []string{
		"To: ops@example.com, dev@example.com",
		"Subject: =?utf-8?q?",
		"Content-Type: text/plain; charset=UTF-8",
		"Auto-Submitted: auto-generated",
	} {
		if !strings.Contains(headers, want) {
			t.Errorf("headers lack %q:\n%s", want, headers)
		}
	}
	// The line break in the monitor name cannot add a header.
	if strings.Contains(headers, "\nBcc:") {
		t.Errorf("header injection:\n%s", headers)
	}
	for _, want := range []string{
		"Down: Платежи  Bcc: attacker@example.com",
		"Failed checks in a row: 3.",
		"Last error: status 503",
		"https://observatory.example.com/monitors/monitor-1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestEmailSenderFailures(t *testing.T) {
	var sendErr *Error

	err := NewEmailSender(SMTPConfig{}, time.Second, "").Send(context.Background(), emailDelivery())
	if !errors.As(err, &sendErr) || !sendErr.Permanent() || err.Error() != "SMTP is not configured" {
		t.Errorf("unconfigured: %v", err)
	}

	rejected := newFakeSMTP(t, 550)
	err = NewEmailSender(rejected.config(), time.Second, "").Send(context.Background(), emailDelivery())
	if !errors.As(err, &sendErr) || !sendErr.Permanent() || sendErr.StatusCode != 0 {
		t.Errorf("550: %v, want permanent", err)
	}

	busy := newFakeSMTP(t, 451)
	err = NewEmailSender(busy.config(), time.Second, "").Send(context.Background(), emailDelivery())
	if !errors.As(err, &sendErr) || sendErr.Permanent() {
		t.Errorf("451: %v, want retried", err)
	}

	// Nothing listens: retried.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	config := SMTPConfig{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, From: "a@example.com", TLS: SMTPNoTLS}
	_ = l.Close()
	err = NewEmailSender(config, time.Second, "").Send(context.Background(), emailDelivery())
	if !errors.As(err, &sendErr) || sendErr.Permanent() {
		t.Errorf("connection refused: %v, want retried", err)
	}
}

// A server that never answers is bounded by the timeout.
func TestEmailSenderTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err == nil {
			_, _ = bufio.NewReader(conn).ReadString('\n') // silent
		}
	}()
	config := SMTPConfig{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, From: "a@example.com", TLS: SMTPNoTLS}

	started := time.Now()
	if err := NewEmailSender(config, 200*time.Millisecond, "").Send(context.Background(), emailDelivery()); err == nil {
		t.Fatal("no error from a silent server")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("took %s, want about the 200 ms timeout", elapsed)
	}
}
