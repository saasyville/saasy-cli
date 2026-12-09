package broker

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"time"
)

// Host is the one host the broker serves Codex as and reaches OpenAI at: the
// API's, where Codex sends its requests on an API key.
const Host = "api.openai.com"

// CAFile is the run's CA certificate in the run directory, which the launch
// names in CODEX_CA_CERTIFICATE; no key is written anywhere.
const CAFile = "broker-ca.pem"

// caSkew is how long before its making the CA and its leaf are valid from,
// for a clock a little behind the broker's.
const caSkew = 5 * time.Minute

// authority is the run's CA and the leaf it signed for Host. Start
// keeps the leaf alone, in its TLS config: the CA's key is dropped with
// this, and nothing more is ever signed by it.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	leaf tls.Certificate
}

// newCA makes the run's CA: ECDSA P-256; valid from a little before now for
// the run's bound and an hour; name constraints marked critical that permit
// the names under Host, which a DNS constraint reads as Host and its
// subdomains, and exclude every IPv4 and IPv6 address; a CA whose path length
// is 0, so it signs leaves alone. Its one leaf names Host alone.
// Codex's TLS enforces the constraint.
func newCA(now time.Time, bound time.Duration) (*authority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	from, until := now.Add(-caSkew), now.Add(bound+time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber:                serial(),
		Subject:                     pkix.Name{Organization: []string{"saasy"}, CommonName: "saasy broker CA"},
		NotBefore:                   from,
		NotAfter:                    until,
		IsCA:                        true,
		BasicConstraintsValid:       true,
		MaxPathLen:                  0,
		MaxPathLenZero:              true,
		KeyUsage:                    x509.KeyUsageCertSign,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{Host},
		ExcludedIPRanges: []*net.IPNet{
			{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 32)},
			{IP: net.IPv6zero, Mask: net.CIDRMask(0, 128)},
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	leaf, err := signLeaf(cert, key, from, until, []string{Host}, nil)
	if err != nil {
		return nil, err
	}
	return &authority{cert: cert, key: key, leaf: leaf}, nil
}

// signLeaf makes a server's leaf for names and ips, signed by the CA.
func signLeaf(ca *x509.Certificate, caKey *ecdsa.PrivateKey, from, until time.Time, names []string, ips []net.IP) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		NotBefore:    from,
		NotAfter:     until,
		DNSNames:     names,
		IPAddresses:  ips,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// serial is a certificate's random 128-bit serial number.
func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	return n
}

// serverTLS is the broker's side of TLS: the leaf for Host, to a ClientHello
// that names Host and no other server or none, HTTP/1.1
// alone, so h2 is never offered. No session ticket is issued, since a resumed
// session's handshake does not call GetCertificate: every handshake is a whole
// one, its name checked.
func serverTLS(leaf tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS12,
		NextProtos:             []string{"http/1.1"},
		SessionTicketsDisabled: true,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello.ServerName != Host {
				return nil, fmt.Errorf("the broker serves %s alone, and the ClientHello names another server or none", Host)
			}
			return &leaf, nil
		},
	}
}
