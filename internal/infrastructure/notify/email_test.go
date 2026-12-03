package notify

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/notification"
)

// fakeSMTP is a minimal SMTP server: EHLO, STARTTLS, AUTH PLAIN, MAIL,
// RCPT, DATA, QUIT.
type fakeSMTP struct {
	addr     string
	tls      *tls.Config
	implicit bool
	rejectTo string

	mu       sync.Mutex
	auth     string
	from     string
	to       []string
	data     string
	startTLS bool
}

func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "smtp.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func startSMTP(t *testing.T, s *fakeSMTP) {
	t.Helper()
	var l net.Listener
	var err error
	if s.implicit {
		l, err = tls.Listen("tcp", "127.0.0.1:0", s.tls)
	} else {
		l, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s.addr = l.Addr().String()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
}

func (s *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r, w := bufio.NewReader(c), c
	reply := func(l string) { _, _ = io.WriteString(w, l+"\r\n") }
	reply("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch cmd {
		case "EHLO", "HELO":
			_, isTLS := c.(*tls.Conn)
			if s.tls != nil && !isTLS {
				reply("250-fake")
				reply("250-STARTTLS")
				reply("250 AUTH PLAIN")
			} else {
				reply("250-fake")
				reply("250 AUTH PLAIN")
			}
		case "STARTTLS":
			reply("220 go ahead")
			tc := tls.Server(c, s.tls)
			if tc.Handshake() != nil {
				return
			}
			s.mu.Lock()
			s.startTLS = true
			s.mu.Unlock()
			c, r, w = tc, bufio.NewReader(tc), tc
		case "AUTH":
			parts := strings.Fields(line)
			raw, _ := base64.StdEncoding.DecodeString(parts[len(parts)-1])
			s.mu.Lock()
			s.auth = string(raw)
			s.mu.Unlock()
			reply("235 ok")
		case "MAIL":
			s.mu.Lock()
			s.from = line
			s.mu.Unlock()
			reply("250 ok")
		case "RCPT":
			if s.rejectTo != "" && strings.Contains(line, s.rejectTo) {
				reply("550 no such user")
				continue
			}
			s.mu.Lock()
			s.to = append(s.to, line)
			s.mu.Unlock()
			reply("250 ok")
		case "DATA":
			reply("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			s.mu.Lock()
			s.data = b.String()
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

func emailMessage() notification.Message {
	return notification.Message{
		DeliveryID: uuid.MustParse("6f1c2a5e-8d3b-4e2a-9c1f-0a1b2c3d4e5f"),
		Channel:    notification.Channel{Kind: notification.Email, Settings: notification.Settings{Recipients: []string{"ops@example.com", "dev@example.com"}}},
		Event:      testEvent,
	}
}

func smtpOptions(s *fakeSMTP, mode string, pool *x509.CertPool) SMTPOptions {
	host, port, _ := net.SplitHostPort(s.addr)
	p, _ := strconv.Atoi(port)
	return SMTPOptions{Host: host, Port: p, Username: "deployops", Password: "smtp-pass", From: "DeployOps <deployops@example.com>", TLS: mode, RootCAs: pool}
}

func TestEmailStartTLS(t *testing.T) {
	cert, pool := testCert(t)
	s := &fakeSMTP{tls: &tls.Config{Certificates: []tls.Certificate{cert}}}
	startSMTP(t, s)
	d := New(Options{SMTP: smtpOptions(s, "starttls", pool), Now: func() time.Time { return testNow }})
	if err := d.Send(context.Background(), emailMessage()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.startTLS || s.auth != "\x00deployops\x00smtp-pass" || s.from != "MAIL FROM:<deployops@example.com>" || len(s.to) != 2 {
		t.Fatalf("session tls=%v auth=%q from=%q to=%v", s.startTLS, s.auth, s.from, s.to)
	}
	msg, err := mail.ReadMessage(strings.NewReader(s.data))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	body, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if subject != "[DeployOps] "+testEvent.Title || msg.Header.Get("To") != "<ops@example.com>, <dev@example.com>" ||
		msg.Header.Get("Message-ID") != "<6f1c2a5e-8d3b-4e2a-9c1f-0a1b2c3d4e5f@example.com>" ||
		!strings.Contains(string(body), "Le health check a échoué.") || !strings.Contains(string(body), testEvent.Link) {
		t.Fatalf("message %v\n%s", msg.Header, body)
	}
}

func TestEmailImplicitTLSAndErrors(t *testing.T) {
	cert, pool := testCert(t)
	s := &fakeSMTP{tls: &tls.Config{Certificates: []tls.Certificate{cert}}, implicit: true, rejectTo: "dev@"}
	startSMTP(t, s)
	d := New(Options{SMTP: smtpOptions(s, "tls", pool)})
	err := d.Send(context.Background(), emailMessage())
	if !errors.Is(err, notification.ErrRejected) || !strings.Contains(err.Error(), "550") || strings.Contains(err.Error(), "smtp-pass") {
		t.Fatalf("rejected recipient: %v", err)
	}
	m := emailMessage()
	m.Channel.Settings.Recipients = []string{"ops@example.com"}
	if err := d.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}

	// An untrusted certificate stops the exchange before authentication.
	d = New(Options{SMTP: smtpOptions(s, "tls", nil)})
	if err := d.Send(context.Background(), m); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("untrusted certificate: %v", err)
	}
	// STARTTLS required but not offered.
	plain := &fakeSMTP{}
	startSMTP(t, plain)
	d = New(Options{SMTP: smtpOptions(plain, "starttls", pool)})
	if err := d.Send(context.Background(), m); !errors.Is(err, notification.ErrRejected) {
		t.Fatalf("no STARTTLS: %v", err)
	}
	if plain.auth != "" {
		t.Fatal("password sent without TLS")
	}
	// No SMTP server.
	if err := New(Options{}).Send(context.Background(), m); !errors.Is(err, notification.ErrRejected) {
		t.Fatalf("no smtp: %v", err)
	}
}

func TestEmailHeaderInjection(t *testing.T) {
	m := emailMessage()
	m.Event.Title = "x\r\nBcc: victim@example.com"
	msg, err := New(Options{Now: func() time.Time { return testNow }}).buildEmail(&mail.Address{Address: "deployops@example.com"}, m)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.SplitN(string(msg), "\r\n\r\n", 2)[0]
	if strings.Contains(head, "\r\nBcc:") {
		t.Fatalf("header injected:\n%s", head)
	}
}
