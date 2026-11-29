package controller

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"maps"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

// AgentPubKeysConfigMap is the ConfigMap the chart mounts into jwt sandbox
// pods (at VIBED_AGENT_PUBKEYS_DIR). It holds public keys only.
const AgentPubKeysConfigMap = "vibed-agent-pubkeys"

// AgentPubKeyPublisher keeps AgentPubKeysConfigMap in Namespace holding
// exactly Keys (current signing key first, then an optional next key during
// rotation), one PEM entry per key named "<kid>.pem".
//
// The controller derives these from its private key(s) instead of Helm
// rendering them because Helm can't derive a public key, and because the
// private key may come from an external secret store.
type AgentPubKeyPublisher struct {
	// Client writes the ConfigMap. Reader reads it uncached (the manager's
	// ConfigMap cache is scoped to another name).
	Client    client.Client
	Reader    client.Reader
	Namespace string
	Keys      []ed25519.PublicKey
	// Interval re-asserts the ConfigMap (someone may delete or edit it).
	// Zero means 5 minutes.
	Interval time.Duration
	Logger   *slog.Logger
}

// Start implements manager.Runnable.
func (p *AgentPubKeyPublisher) Start(ctx context.Context) error {
	interval := p.Interval
	if interval == 0 {
		interval = 5 * time.Minute
	}
	logger := p.Logger
	if logger == nil {
		logger = slog.Default()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := p.Publish(ctx); err != nil {
			logger.Error("publishing agent public keys failed; jwt sandboxes reject calls until it succeeds", "namespace", p.Namespace, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Publish creates or updates the ConfigMap once.
func (p *AgentPubKeyPublisher) Publish(ctx context.Context) error {
	if len(p.Keys) == 0 {
		return fmt.Errorf("no public keys to publish")
	}
	data := make(map[string]string, len(p.Keys))
	for _, k := range p.Keys {
		pemBytes, err := sandboxauth.MarshalPublicKeyPEM(k)
		if err != nil {
			return err
		}
		data[sandboxauth.KeyID(k)+".pem"] = string(pemBytes)
	}

	var cm corev1.ConfigMap
	err := p.Reader.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: AgentPubKeysConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: p.Namespace,
				Name:      AgentPubKeysConfigMap,
				Labels:    map[string]string{"app.kubernetes.io/managed-by": "vibed-controller"},
			},
			Data: data,
		}
		return p.Client.Create(ctx, &cm)
	}
	if err != nil {
		return err
	}
	if maps.Equal(cm.Data, data) && len(cm.BinaryData) == 0 {
		return nil
	}
	cm.Data = data
	cm.BinaryData = nil
	return p.Client.Update(ctx, &cm)
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: one writer.
func (p *AgentPubKeyPublisher) NeedLeaderElection() bool { return true }
