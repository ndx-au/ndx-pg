// SPDX-License-Identifier: Apache-2.0

// Package stream shares admission constraints between both ends of the proxy.
package stream

import (
	"crypto/tls"
	"net"
	"regexp"
	"strings"

	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
)

var token = regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$")

func Token(s string) bool { return token.MatchString(s) && !strings.HasSuffix(s, "-") }

func Validate(r service.ServiceRef) error {
	if !Token(string(r.Name)) || !Token(string(r.Action)) || r.Protocol != 6 || r.Port == 0 || r.Class < 1 || r.Class > 3 {
		return w.Fail(w.POLICY, "invalid TCP service")
	}
	return nil
}

func Check(c net.Conn) error {
	if t, ok := c.(*tls.Conn); ok && t != nil {
		s := t.ConnectionState()
		hybrid := s.CurveID == tls.X25519MLKEM768 || s.CurveID == tls.SecP384r1MLKEM1024
		if s.HandshakeComplete && s.Version == tls.VersionTLS13 && hybrid &&
			!s.DidResume && s.NegotiatedProtocol == transport.StreamALPN {
			return nil
		}
	}
	return w.Fail(w.POLICY, "authenticated hybrid TLS 1.3 stream required")
}
