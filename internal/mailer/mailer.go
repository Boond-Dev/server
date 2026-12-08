package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// Mailer sends plain-text transactional email through SMTP. An unconfigured
// Mailer is a no-op so local/self-hosted installs still work without a relay.
type Mailer struct {
	Host        string
	Port        int
	Username    string
	Password    string
	From        string
	ImplicitTLS bool
	StartTLS    bool
	Timeout     time.Duration
}

func New(host string, port int, username, password, from string, implicitTLS, startTLS bool) *Mailer {
	if port == 0 {
		if implicitTLS {
			port = 465
		} else {
			port = 587
		}
	}
	if strings.TrimSpace(from) == "" {
		from = "Boond <no-reply@localhost>"
	}
	return &Mailer{
		Host: host, Port: port, Username: username, Password: password,
		From: from, ImplicitTLS: implicitTLS, StartTLS: startTLS,
		Timeout: 20 * time.Second,
	}
}

func (m *Mailer) Configured() bool { return m != nil && m.Host != "" }

func (m *Mailer) Send(ctx context.Context, to, subject, body string) error {
	if !m.Configured() {
		return errors.New("smtp is not configured")
	}
	if strings.TrimSpace(to) == "" {
		return errors.New("recipient is empty")
	}
	addr := net.JoinHostPort(m.Host, fmt.Sprintf("%d", m.Port))
	dialer := &net.Dialer{Timeout: m.Timeout}
	var conn net.Conn
	var err error
	if m.ImplicitTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	// Bound the whole SMTP conversation, not just the dial: a server that accepts
	// the connection and then stalls used to hold the goroutine forever.
	if err := conn.SetDeadline(time.Now().Add(m.Timeout)); err != nil {
		_ = conn.Close()
		return err
	}
	client, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer client.Close()
	if !m.ImplicitTLS && m.StartTLS {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			// BOOND_SMTP_STARTTLS=true promises an encrypted channel; silently
			// continuing in plaintext would leak the password and the message.
			return errors.New("smtp server does not offer STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if m.Username != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			auth := smtp.PlainAuth("", m.Username, m.Password, m.Host)
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
	}
	if err := client.Mail(parseAddress(m.From)); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	msg := buildMessage(m.From, to, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func parseAddress(raw string) string {
	if i := strings.LastIndex(raw, "<"); i >= 0 {
		if j := strings.Index(raw[i:], ">"); j >= 0 {
			return strings.TrimSpace(raw[i+1 : i+j])
		}
	}
	return strings.TrimSpace(raw)
}

func buildMessage(from, to, subject, body string) string {
	headers := []string{
		"From: " + from,
		"To: " + to,
		"Subject: " + sanitizeHeader(subject),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
	}
	return strings.Join(headers, "\r\n") + "\r\n\r\n" + strings.ReplaceAll(body, "\n", "\r\n")
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}
