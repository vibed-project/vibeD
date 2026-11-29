package egressca

import (
	"bytes"
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ConfigMap keys of the published trust bundle.
const (
	// BundleCAKey holds only the egress CA (for runtimes that ADD a CA, e.g.
	// NODE_EXTRA_CA_CERTS).
	BundleCAKey = "ca.crt"
	// BundleFullKey holds the system roots plus the egress CA (for runtimes
	// whose setting REPLACES the trust store, e.g. SSL_CERT_FILE,
	// REQUESTS_CA_BUNDLE).
	BundleFullKey = "bundle.crt"
)

// PublishBundle writes the CA's public certificate (and the combined bundle)
// to the ConfigMap ns/name that warm-pool sandboxes mount. It is public data;
// the CA key never leaves the Secret. Reads go through r (an uncached API
// reader, so no cluster-wide ConfigMap watch is needed).
func PublishBundle(ctx context.Context, c client.Client, r client.Reader, ns, name string, ca *CA, systemRoots []byte) error {
	full := bytes.TrimRight(systemRoots, "\n")
	if len(full) > 0 {
		full = append(full, '\n')
	}
	full = append(full, ca.CertPEM()...)
	want := map[string]string{BundleCAKey: string(ca.CertPEM()), BundleFullKey: string(full)}

	var cm corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cm)
	switch {
	case apierrors.IsNotFound(err):
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{
				"app.kubernetes.io/component": "egress-ca",
			}},
			Data: want,
		}
		if err := c.Create(ctx, &cm); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("egress CA bundle %s/%s: %w", ns, name, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("egress CA bundle %s/%s: %w", ns, name, err)
	}
	if cm.Data[BundleCAKey] == want[BundleCAKey] && cm.Data[BundleFullKey] == want[BundleFullKey] {
		return nil
	}
	cm.Data = want
	if err := c.Update(ctx, &cm); err != nil {
		return fmt.Errorf("egress CA bundle %s/%s: %w", ns, name, err)
	}
	return nil
}
