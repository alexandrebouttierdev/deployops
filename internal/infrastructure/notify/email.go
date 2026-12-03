package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/notification"
)

// smtpTimeout bounds a whole SMTP exchange.
const smtpTimeout = 30 * time.Second

func (d *Dispatcher) email(ctx context.Context, m notification.Message) error {
	s := d.opts.SMTP
	if s.Host == "" {
		return fmt.Errorf("%w: email: no SMTP server configured", notification.ErrRejected)
	}
	from, err := mail.ParseAddress(s.From)
	if err != nil {
		return fmt.Errorf("%w: email: invalid sender address", notification.ErrRejected)
	}
	msg, err := d.buildEmail(from, m)
	if err != nil {
		return err
	}
	err = d.smtpSend(ctx, from.Address, m.Channel.Settings.Recipients, msg)
	if err == nil {
		return nil
	}
	var tp *textproto.Error
	if errors.As(err, &tp) {
		e := fmt.Errorf("email: SMTP %d: %s", tp.Code, truncate(tp.Msg, 200))
		if tp.Code >= 500 {
			return fmt.Errorf("%w: %w", notification.ErrRejected, e)
		}
		return e
	}
	return err
}

func (d *Dispatcher) smtpSend(ctx context.Context, from string, to []string, msg []byte) error {
	s := d.opts.SMTP
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	tlsConfig := &tls.Config{ServerName: s.Host, RootCAs: s.RootCAs, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if s.TLS == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("email: %s", networkError(err))
	}
	deadline := time.Now().Add(smtpTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return smtpError(err)
	}
	defer c.Close()
	if s.TLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%w: email: the server does not offer STARTTLS", notification.ErrRejected)
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return smtpError(err)
		}
	}
	if s.Username != "" {
		// PlainAuth refuses to send the password without TLS.
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return smtpError(err)
		}
	}
	if err := c.Mail(from); err != nil {
		return smtpError(err)
	}
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			return smtpError(err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return smtpError(err)
	}
	if _, err := w.Write(msg); err != nil {
		return smtpError(err)
	}
	if err := w.Close(); err != nil {
		return smtpError(err)
	}
	_ = c.Quit()
	return nil
}

func smtpError(err error) error {
	var tp *textproto.Error
	if errors.As(err, &tp) {
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) || strings.Contains(err.Error(), "tls") || strings.Contains(err.Error(), "certificate") {
		return fmt.Errorf("email: %s", networkError(err))
	}
	return fmt.Errorf("email: %s", truncate(err.Error(), 200))
}

// headerSafe removes line breaks: no header can be injected.
func headerSafe(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(s)), " ")
}

func (d *Dispatcher) buildEmail(from *mail.Address, m notification.Message) ([]byte, error) {
	var b bytes.Buffer
	to := make([]string, 0, len(m.Channel.Settings.Recipients))
	for _, r := range m.Channel.Settings.Recipients {
		a, err := mail.ParseAddress(r)
		if err != nil {
			return nil, fmt.Errorf("%w: email: invalid recipient", notification.ErrRejected)
		}
		to = append(to, a.String())
	}
	domain := "deployops"
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		domain = from.Address[i+1:]
	}
	headers := [][2]string{
		{"From", from.String()},
		{"To", strings.Join(to, ", ")},
		{"Subject", mime.QEncoding.Encode("utf-8", headerSafe("[DeployOps] "+m.Event.Title))},
		{"Date", d.opts.Now().UTC().Format(time.RFC1123Z)},
		{"Message-ID", "<" + m.DeliveryID.String() + "@" + headerSafe(domain) + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"},
		{"X-DeployOps-Event", string(m.Event.Type)},
	}
	for _, h := range headers {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	body := strings.ReplaceAll(plainText(m.Event)+"\n\n-- \nDeployOps\n", "\n", "\r\n")
	if _, err := qp.Write([]byte(body)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
