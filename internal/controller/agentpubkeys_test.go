package controller

import (
	"context"
	"crypto/ed25519"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

func TestAgentPubKeyPublisher(t *testing.T) {
	ctx := context.Background()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).Build()
	cur, next := credsSigner(t), credsSigner(t)
	p := &AgentPubKeyPublisher{Client: c, Reader: c, Namespaces: []string{credsNS}, Keys: []ed25519.PublicKey{cur.PublicKey(), next.PublicKey()}}

	get := func() corev1.ConfigMap {
		t.Helper()
		var cm corev1.ConfigMap
		if err := c.Get(ctx, types.NamespacedName{Namespace: credsNS, Name: AgentPubKeysConfigMap}, &cm); err != nil {
			t.Fatal(err)
		}
		return cm
	}

	if err := p.Publish(ctx, credsNS); err != nil {
		t.Fatalf("create: %v", err)
	}
	cm := get()
	if len(cm.Data) != 2 {
		t.Fatalf("published %d keys, want 2", len(cm.Data))
	}
	for _, k := range []ed25519.PublicKey{cur.PublicKey(), next.PublicKey()} {
		entry, ok := cm.Data[sandboxauth.KeyID(k)+".pem"]
		if !ok {
			t.Fatalf("key %s missing", sandboxauth.KeyID(k))
		}
		got, err := sandboxauth.ParsePublicKeysPEM([]byte(entry))
		if err != nil || len(got) != 1 || !got[0].Equal(k) {
			t.Fatalf("entry for %s does not round-trip: %v", sandboxauth.KeyID(k), err)
		}
	}

	// Unchanged: no write.
	rv := cm.ResourceVersion
	if err := p.Publish(ctx, credsNS); err != nil {
		t.Fatal(err)
	}
	if get().ResourceVersion != rv {
		t.Error("ConfigMap rewritten although nothing changed")
	}

	// Tampered (a key swapped in by hand): restored.
	cm.Data = map[string]string{"evil.pem": "x"}
	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(ctx, credsNS); err != nil {
		t.Fatal(err)
	}
	if got := get().Data; len(got) != 2 || got["evil.pem"] != "" {
		t.Fatalf("tampered ConfigMap not restored: %v", got)
	}

	// Rotation finished: only the new key remains.
	p.Keys = []ed25519.PublicKey{next.PublicKey()}
	if err := p.Publish(ctx, credsNS); err != nil {
		t.Fatal(err)
	}
	if got := get().Data; len(got) != 1 {
		t.Fatalf("retired key still published: %v", got)
	}

	if err := (&AgentPubKeyPublisher{Client: c, Reader: c}).Publish(ctx, credsNS); err == nil {
		t.Error("publishing an empty key set succeeded")
	}
}
