package client

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ParsePin accepts "sha256:AB:CD:…" or plain hex, with or without colons.
func ParsePin(pin string) ([]byte, error) {
	s := strings.TrimSpace(pin)
	if len(s) > 7 && strings.EqualFold(s[:7], "sha256:") {
		s = s[7:]
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, ":", ""))
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("tls pin must be a SHA-256 certificate fingerprint (64 hex digits)")
	}
	return b, nil
}

// FormatPin renders a fingerprint the way ParsePin and openssl write it.
func FormatPin(sum []byte) string {
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return "sha256:" + strings.Join(parts, ":")
}

// pinnedTLS trusts exactly one leaf certificate. Chain and host name checks are
// replaced, not skipped: any other certificate fails the handshake, and no
// request bytes (including the API key) are sent.
func pinnedTLS(pin []byte) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // verification happens in VerifyConnection
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("server sent no certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if string(sum[:]) != string(pin) {
				return fmt.Errorf("certificate does not match the pin: server has %s", FormatPin(sum[:]))
			}
			return nil
		},
	}
}

// Certificate describes the leaf certificate a server presents.
type Certificate struct {
	Pin, Subject, NotAfter string
}

// FetchCertificate connects, reads the leaf certificate and hangs up. It sends
// no HTTP request.
func FetchCertificate(ctx context.Context, rawURL string) (Certificate, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return Certificate{}, errors.New("need an https:// URL")
	}
	addr := u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(u.Hostname(), "443")
	}
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} // only reading the certificate
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Certificate{}, err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return Certificate{}, errors.New("server sent no certificate")
	}
	sum := sha256.Sum256(certs[0].Raw)
	return Certificate{
		Pin:      FormatPin(sum[:]),
		Subject:  certs[0].Subject.String(),
		NotAfter: certs[0].NotAfter.Format("2006-01-02"),
	}, nil
}
