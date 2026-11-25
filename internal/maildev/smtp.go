// Package maildev provides a loopback-only SMTP sender for local development.
package maildev

import (
	"context"
	"fmt"
	"net"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

type Mailer struct {
	Addr      string
	VerifyURL string
}

func (m Mailer) SendVerification(ctx context.Context, email, token string) error {
	host, _, err := net.SplitHostPort(m.Addr)
	if err != nil {
		return fmt.Errorf("invalid local SMTP address")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("development SMTP must use a loopback IP address")
	}
	u, err := url.Parse(m.VerifyURL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "localhost" {
		return fmt.Errorf("development verification URL must use http://localhost")
	}
	u.RawQuery = ""
	u.Fragment = url.Values{"token": []string{token}}.Encode()
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", m.Addr)
	if err != nil {
		return fmt.Errorf("local test mail service unavailable")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	client, err := smtp.NewClient(conn, "localhost")
	if err != nil {
		return fmt.Errorf("local test mail service unavailable")
	}
	defer client.Close()
	if err = client.Mail("noreply@localhost"); err != nil {
		return fmt.Errorf("test mail delivery failed")
	}
	if err = client.Rcpt(email); err != nil {
		return fmt.Errorf("test mail delivery failed")
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("test mail delivery failed")
	}
	message := fmt.Sprintf("From: noreply@localhost\r\nTo: %s\r\nSubject: Verify your James Burrow email\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nOpen this link to verify your email:\r\n%s\r\n", email, u.String())
	if _, err = w.Write([]byte(message)); err != nil {
		return fmt.Errorf("test mail delivery failed")
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("test mail delivery failed")
	}
	if err = client.Quit(); err != nil && !strings.Contains(err.Error(), "closed") {
		return fmt.Errorf("test mail delivery failed")
	}
	return nil
}
