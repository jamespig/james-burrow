package maildev

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestLocalSMTP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	defer listener.Close()
	message := make(chan string, 1)
	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = io.WriteString(conn, s) }
		write("220 localhost test\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				serverErr <- err
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO") || strings.HasPrefix(cmd, "HELO"):
				write("250 localhost\r\n")
			case strings.HasPrefix(cmd, "MAIL FROM:") || strings.HasPrefix(cmd, "RCPT TO:"):
				write("250 OK\r\n")
			case cmd == "DATA":
				write("354 end data\r\n")
				var body strings.Builder
				for {
					l, e := r.ReadString('\n')
					if e != nil {
						serverErr <- e
						return
					}
					if l == ".\r\n" {
						break
					}
					body.WriteString(l)
				}
				message <- body.String()
				write("250 queued\r\n")
			case cmd == "QUIT":
				write("221 goodbye\r\n")
				return
			default:
				serverErr <- fmt.Errorf("unexpected SMTP command")
				return
			}
		}
	}()
	m := Mailer{Addr: listener.Addr().String(), VerifyURL: "http://localhost:3000/verify-email"}
	if err := m.SendVerification(context.Background(), "tester@example.com", "test-token"); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-message:
		if !strings.Contains(body, "http://localhost:3000/verify-email#token=test-token") {
			t.Fatal("missing expected verification link")
		}
	case err := <-serverErr:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("missing message")
	}
}
func TestRejectNonLocalSMTP(t *testing.T) {
	m := Mailer{Addr: "192.0.2.1:1025", VerifyURL: "http://localhost:3000/verify-email"}
	if err := m.SendVerification(context.Background(), "a@example.com", "token"); err == nil {
		t.Fatal("expected remote SMTP to be rejected")
	}
}
