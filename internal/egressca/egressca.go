// Package egressca is the egress gateway's certificate authority. When a
// sandbox's request to a declared host must be inspected (egress credential
// injection), the gateway terminates the sandbox's TLS with a short-lived
// leaf certificate for that host, signed by this CA; sandboxes trust the CA
// through their template's trust bundle.
//
// The CA key lives only in a Kubernetes Secret that vibed-egress-authz reads
// (created on first start, or supplied by the operator). Leaves are minted in
// memory, only for hosts the caller asks for, and expire after a day.
package egressca

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// CAValidity is how long a generated CA is valid. Rotation is manual for
	// now: delete the Secret (or supply a new one) and roll the templates.
	CAValidity = 5 * 365 * 24 * time.Hour
	// LeafValidity is how long a minted leaf certificate is valid.
	LeafValidity = 24 * time.Hour
	// clockSkew backdates NotBefore so clients with a slightly slow clock
	// don't reject a fresh certificate.
	clockSkew = 5 * time.Minute
)

// CA signs leaf certificates.
type CA struct {
	cert    *x509.Certificate
	key     crypto.Signer
	certPEM []byte
}

// CertPEM is the CA certificate, the trust bundle sandboxes need.
func (c *CA) CertPEM() []byte { return append([]byte(nil), c.certPEM...) }

// Generate creates a new self-signed CA (ECDSA P-256, the widest-supported
// choice for TLS clients).
func Generate(now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randSerial()
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "vibeD egress CA", Organization: []string{"vibeD"}},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              now.Add(CAValidity),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true, // signs leaves only, never another CA
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SubjectKeyId:          skid(&key.PublicKey),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// Parse loads a CA from PEM. The certificate must be a CA that may sign
// leaves, and the key must match it.
func Parse(certPEM, keyPEM []byte) (*CA, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("egress CA: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("egress CA: %w", err)
	}
	if !cert.IsCA || cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, errors.New("egress CA: certificate is not a signing CA")
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, errors.New("egress CA: private key cannot sign")
	}
	return &CA{cert: cert, key: signer, certPEM: certPEM}, nil
}

// LoadOrCreate reads the CA from the kubernetes.io/tls Secret ns/name,
// creating it with a fresh CA if it doesn't exist. Concurrent replicas race
// safely: the loser of the Create re-reads the winner's Secret. Reads go
// through r, which should be an uncached API reader: a cached client would
// start a cluster-wide Secret watch.
func LoadOrCreate(ctx context.Context, c client.Writer, r client.Reader, ns, name string, now time.Time) (*CA, error) {
	var s corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s)
	if apierrors.IsNotFound(err) {
		certPEM, keyPEM, gerr := Generate(now)
		if gerr != nil {
			return nil, gerr
		}
		s = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{
				"app.kubernetes.io/component": "egress-ca",
			}},
			Type: corev1.SecretTypeTLS,
			Data: map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
		}
		err = c.Create(ctx, &s)
		if apierrors.IsAlreadyExists(err) {
			err = r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("egress CA secret %s/%s: %w", ns, name, err)
	}
	return Parse(s.Data[corev1.TLSCertKey], s.Data[corev1.TLSPrivateKeyKey])
}

// Leaf is a minted server certificate.
type Leaf struct {
	CertPEM  []byte // leaf followed by the CA, as servers should send it
	KeyPEM   []byte
	NotAfter time.Time
}

// Mint signs a leaf for host (a DNS name or IP literal).
func (c *CA) Mint(host string, now time.Time) (*Leaf, error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	// No wildcards, paths or ports. ':' is fine only as part of an IPv6 literal.
	if host == "" || (strings.ContainsAny(host, "*/ :") && net.ParseIP(host) == nil) {
		return nil, fmt.Errorf("egress CA: refusing to mint for %q", host)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := randSerial()
	if err != nil {
		return nil, err
	}
	notAfter := now.Add(LeafValidity)
	if notAfter.After(c.cert.NotAfter) {
		notAfter = c.cert.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber:   serial,
		Subject:        pkix.Name{CommonName: host},
		NotBefore:      now.Add(-clockSkew),
		NotAfter:       notAfter,
		KeyUsage:       x509.KeyUsageDigitalSignature,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		AuthorityKeyId: c.cert.SubjectKeyId,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), c.certPEM...)
	return &Leaf{
		CertPEM:  chain,
		KeyPEM:   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		NotAfter: notAfter,
	}, nil
}

// Issuer caches leaves per host and re-mints one once less than half its
// lifetime is left, so a cert handed to Envoy is always good for >12h.
type Issuer struct {
	CA  *CA
	Now func() time.Time

	mu     sync.Mutex
	leaves map[string]*Leaf
}

// Get returns a valid leaf for host, minting or renewing as needed. The bool
// reports whether the leaf is new (the caller should republish it).
func (i *Issuer) Get(host string) (*Leaf, bool, error) {
	now := time.Now()
	if i.Now != nil {
		now = i.Now()
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if l, ok := i.leaves[host]; ok && l.NotAfter.Sub(now) > LeafValidity/2 {
		return l, false, nil
	}
	l, err := i.CA.Mint(host, now)
	if err != nil {
		return nil, false, err
	}
	if i.leaves == nil {
		i.leaves = map[string]*Leaf{}
	}
	i.leaves[host] = l
	return l, true, nil
}

func randSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
}

func skid(pub *ecdsa.PublicKey) []byte {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	sum := sha256.Sum256(der)
	return sum[:20]
}
