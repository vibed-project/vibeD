package egressca

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func newCA(t *testing.T) *CA {
	t.Helper()
	c, k, err := Generate(t0)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := Parse(c, k)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func pool(ca *CA) *x509.CertPool {
	p := x509.NewCertPool()
	p.AppendCertsFromPEM(ca.CertPEM())
	return p
}

func leafCert(t *testing.T, l *Leaf) *x509.Certificate {
	t.Helper()
	b, _ := pem.Decode(l.CertPEM)
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMintVerifiesForHostOnly(t *testing.T) {
	ca := newCA(t)
	l, err := ca.Mint("API.OpenAI.com.", t0)
	if err != nil {
		t.Fatal(err)
	}
	cert := leafCert(t, l)
	opts := x509.VerifyOptions{Roots: pool(ca), CurrentTime: t0.Add(time.Hour), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}

	opts.DNSName = "api.openai.com"
	if _, err := cert.Verify(opts); err != nil {
		t.Fatalf("leaf should verify for its host: %v", err)
	}
	opts.DNSName = "evil.example.com"
	if _, err := cert.Verify(opts); err == nil {
		t.Fatal("leaf must not verify for another host")
	}
	opts.DNSName = "api.openai.com"
	opts.CurrentTime = t0.Add(LeafValidity + time.Minute)
	if _, err := cert.Verify(opts); err == nil {
		t.Fatal("leaf must expire after LeafValidity")
	}
	if cert.IsCA {
		t.Fatal("leaf must not be a CA")
	}
	// The chain and key form a usable TLS pair.
	if _, err := tls.X509KeyPair(l.CertPEM, l.KeyPEM); err != nil {
		t.Fatalf("leaf pair: %v", err)
	}
}

func TestMintIPLiteral(t *testing.T) {
	ca := newCA(t)
	l, err := ca.Mint("2606:2800:220:1::1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if c := leafCert(t, l); len(c.IPAddresses) != 1 || len(c.DNSNames) != 0 {
		t.Fatalf("IP leaf SANs: dns=%v ip=%v", c.DNSNames, c.IPAddresses)
	}
}

func TestMintRefusesWildcardsAndJunk(t *testing.T) {
	ca := newCA(t)
	for _, h := range []string{"", "*.example.com", "a.example.com:443", "a/b", "a b"} {
		if _, err := ca.Mint(h, t0); err == nil {
			t.Errorf("Mint(%q) should fail", h)
		}
	}
}

func TestCACannotSignSubCAs(t *testing.T) {
	ca := newCA(t)
	if !ca.cert.MaxPathLenZero || ca.cert.MaxPathLen != 0 {
		t.Fatal("CA must be pathlen:0")
	}
}

func TestParseRejectsNonCA(t *testing.T) {
	ca := newCA(t)
	l, _ := ca.Mint("a.example.com", t0)
	leafOnly, _ := pem.Decode(l.CertPEM)
	if _, err := Parse(pem.EncodeToMemory(leafOnly), l.KeyPEM); err == nil {
		t.Fatal("a leaf must not load as the CA")
	}
	_, otherKey, _ := Generate(t0)
	if _, err := Parse(ca.CertPEM(), otherKey); err == nil {
		t.Fatal("mismatched key must be rejected")
	}
}

func TestIssuerCachesAndRenewsAtHalfLife(t *testing.T) {
	now := t0
	iss := &Issuer{CA: newCA(t), Now: func() time.Time { return now }}
	a, fresh, err := iss.Get("a.example.com")
	if err != nil || !fresh {
		t.Fatalf("first Get: fresh=%v err=%v", fresh, err)
	}
	now = t0.Add(LeafValidity/2 - time.Minute)
	b, fresh, _ := iss.Get("a.example.com")
	if fresh || string(a.CertPEM) != string(b.CertPEM) {
		t.Fatal("leaf with >half life left must be reused")
	}
	now = t0.Add(LeafValidity/2 + time.Minute)
	c, fresh, _ := iss.Get("a.example.com")
	if !fresh || string(c.CertPEM) == string(a.CertPEM) {
		t.Fatal("leaf past half life must be re-minted")
	}
}

func fakeClient(objs ...client.Object) client.Client {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

func TestLoadOrCreate(t *testing.T) {
	ctx := context.Background()
	c := fakeClient()
	first, err := LoadOrCreate(ctx, c, c, "vibed-system", "egress-ca", t0)
	if err != nil {
		t.Fatal(err)
	}
	var s corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: "vibed-system", Name: "egress-ca"}, &s); err != nil {
		t.Fatal(err)
	}
	if s.Type != corev1.SecretTypeTLS {
		t.Fatalf("secret type = %s", s.Type)
	}
	second, err := LoadOrCreate(ctx, c, c, "vibed-system", "egress-ca", t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if string(first.CertPEM()) != string(second.CertPEM()) {
		t.Fatal("second start must reuse the stored CA, not generate a new one")
	}
}

func TestLoadOperatorSuppliedCA(t *testing.T) {
	certPEM, keyPEM, _ := Generate(t0)
	c := fakeClient(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "my-ca"},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
	})
	ca, err := LoadOrCreate(context.Background(), c, c, "ns", "my-ca", t0)
	if err != nil {
		t.Fatal(err)
	}
	if string(ca.CertPEM()) != string(certPEM) {
		t.Fatal("operator CA not used")
	}
}

func TestLoadRejectsBrokenSecret(t *testing.T) {
	c := fakeClient(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "bad"},
		Data:       map[string][]byte{corev1.TLSCertKey: []byte("junk")},
	})
	if _, err := LoadOrCreate(context.Background(), c, c, "ns", "bad", t0); err == nil {
		t.Fatal("broken secret must not load")
	}
}

func TestPublishBundle(t *testing.T) {
	ctx := context.Background()
	ca := newCA(t)
	c := fakeClient()
	roots := []byte("-----BEGIN CERTIFICATE-----\nSYSTEM\n-----END CERTIFICATE-----\n")
	if err := PublishBundle(ctx, c, c, "apps", "vibed-egress-ca", ca, roots); err != nil {
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: "apps", Name: "vibed-egress-ca"}, &cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data[BundleCAKey] != string(ca.CertPEM()) {
		t.Fatal("ca.crt must be exactly the egress CA")
	}
	if want := string(roots) + string(ca.CertPEM()); cm.Data[BundleFullKey] != want {
		t.Fatalf("bundle.crt = %q", cm.Data[BundleFullKey])
	}
	if p := x509.NewCertPool(); !p.AppendCertsFromPEM([]byte(cm.Data[BundleFullKey])) {
		t.Fatal("bundle must contain a parseable cert")
	}
	// A new CA (operator rotation) replaces the published bundle.
	ca2 := newCA(t)
	if err := PublishBundle(ctx, c, c, "apps", "vibed-egress-ca", ca2, roots); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKey{Namespace: "apps", Name: "vibed-egress-ca"}, &cm)
	if cm.Data[BundleCAKey] != string(ca2.CertPEM()) {
		t.Fatal("bundle not updated after CA change")
	}
	// The bundle never contains key material.
	if strings.Contains(cm.Data[BundleFullKey], "PRIVATE KEY") || strings.Contains(cm.Data[BundleCAKey], "PRIVATE KEY") {
		t.Fatal("private key leaked into the public bundle")
	}
}
