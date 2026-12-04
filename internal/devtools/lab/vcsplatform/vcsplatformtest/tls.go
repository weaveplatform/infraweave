package vcsplatformtest

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// TLS reserves a loopback port. Start serves the supplied certificate on it
// after the provider issues its fixture.
func TLS(t *testing.T, handler http.Handler) (port uint16, start func(certificate, key string) error) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	t.Cleanup(server.Close)
	_, address, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.ParseUint(address, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	return uint16(number), func(certificate, key string) error {
		cert, err := tls.LoadX509KeyPair(certificate, key)
		if err != nil {
			return fmt.Errorf("read fixture TLS certificate: %w", err)
		}
		server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		server.StartTLS()
		return nil
	}
}
