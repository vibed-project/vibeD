package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

func TestBackendAgentAuthIsBoundToTheBackend(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := sandboxauth.NewSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemKey, _ := sandboxauth.MarshalPublicKeyPEM(priv.Public().(ed25519.PublicKey))
	var minted []string
	shared := NewBackendAgentAuth("", func(aud, act string) (string, error) {
		minted = append(minted, aud)
		return signer.Mint(aud, act, sandboxauth.MaxTTL)
	}, pemKey)

	name := "agentauth-" + strings.ReplaceAll(t.Name(), "/", "-")
	var got *BackendAgentAuth
	RegisterBackend(name, func(d BackendDeps) (Backend, error) {
		got = d.AgentAuth
		return &fakeBackend{}, nil
	})
	t.Cleanup(func() {
		backendMu.Lock()
		delete(backendFactories, name)
		backendMu.Unlock()
	})
	if _, err := BuildBackends(BackendDeps{AgentAuth: shared}); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Audience("vibed-apps/hello") != "backend/"+name+"/vibed-apps/hello" {
		t.Fatalf("backend got audience %q", got.Audience("vibed-apps/hello"))
	}

	// The agent of THIS sandbox (keys from env, audience = Audience(id))
	// accepts the token...
	tok, err := got.Mint("vibed-apps/hello", sandboxauth.ActInject)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := runneragent.NewJWTAuthPEM(got.Audience("vibed-apps/hello"), got.PublicKeysPEM, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Verify(tok, sandboxauth.ActInject); err != nil {
		t.Fatalf("own sandbox rejected its token: %v", err)
	}
	// ...for that action only...
	if err := agent.Verify(tok, sandboxauth.ActStop); err == nil {
		t.Fatal("token accepted for another action")
	}
	// ...and no other sandbox does: not another app, not a pod (UID
	// audience), not another backend's sandbox with the same id.
	for _, aud := range []string{"backend/" + name + "/vibed-apps/other", "0b7d5f2e-1c1a-4b9e-9c51-2f7b1f9c0a11", "backend/other/vibed-apps/hello"} {
		a, _ := runneragent.NewJWTAuthPEM(aud, got.PublicKeysPEM, nil)
		if err := a.Verify(tok, sandboxauth.ActInject); err == nil {
			t.Fatalf("token for vibed-apps/hello accepted by %q", aud)
		}
	}
	for _, aud := range minted {
		if !strings.HasPrefix(aud, "backend/"+name+"/") {
			t.Fatalf("backend minted outside its namespace: %q", aud)
		}
	}
	if _, err := got.Mint("", sandboxauth.ActInject); err == nil {
		t.Fatal("empty id must be refused")
	}
}

func TestNewJWTAuthPEMRejectsBadInput(t *testing.T) {
	if _, err := runneragent.NewJWTAuthPEM("", []byte("x"), nil); err == nil {
		t.Fatal("empty identity accepted")
	}
	if _, err := runneragent.NewJWTAuthPEM("id", []byte("not pem"), nil); err == nil {
		t.Fatal("no keys accepted")
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if _, err := runneragent.NewJWTAuthPEM("id", privPEM, nil); err == nil {
		t.Fatal("a private key in VIBED_AGENT_PUBKEYS must be refused")
	}
}
