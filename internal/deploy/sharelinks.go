package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"k8s.io/apimachinery/pkg/types"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/pkg/api"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// ParseShareLinkExpiry parses a share-link lifetime as accepted by every
// surface that mints links (the /v1 HTTP API and the MCP tool). It accepts any
// Go duration (e.g. "24h") plus the "d"-suffixed day shorthand (e.g. "7d"),
// which time.ParseDuration itself does not understand. An empty string means
// "never expires" and returns 0. Anything else that does not parse to a
// positive duration is an error: silently minting a permanent link when the
// caller asked for a time-limited one would be a fail-open on a security
// control.
func ParseShareLinkExpiry(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	invalid := fmt.Errorf("invalid expires_in %q (use a positive duration, e.g. \"24h\" or \"7d\")", s)
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		h, err := time.ParseDuration(days + "h")
		if err != nil || h > math.MaxInt64/24 || h < math.MinInt64/24 {
			return 0, invalid
		}
		d = h * 24
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, invalid
		}
	}
	if d <= 0 {
		return 0, invalid
	}
	return d, nil
}

// CreateShareLink mints a public, optionally password-protected link to an app
// the owner owns. The token is the credential; a link resolves to the app's URL.
func (s *Service) CreateShareLink(ctx context.Context, owner, appID, password string, expiresIn time.Duration) (*api.ShareLink, error) {
	if s.ShareLinks == nil {
		return nil, fmt.Errorf("share links require the sqlite store backend")
	}
	// 0 means "never expires"; a negative lifetime is a caller bug that must
	// not be read as "never expires" (expiresIn > 0 gates ExpiresAt below).
	if expiresIn < 0 {
		return nil, fmt.Errorf("share link lifetime must not be negative")
	}
	app, err := s.Get(ctx, owner, appID) // ownership-checked
	if err != nil {
		return nil, err
	}
	if aerr := s.authorize(ctx, authz.ActionAppShare, app, owner); aerr != nil {
		_ = s.record(ctx, "share.create", appID, "denied", aerr.Error())
		return nil, aerr
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	var passwordHash string
	if password != "" {
		h, herr := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if herr != nil {
			return nil, fmt.Errorf("hash password: %w", herr)
		}
		passwordHash = string(h)
	}

	now := time.Now()
	link := &api.ShareLink{
		Token:       token,
		ArtifactID:  appID,
		CreatedBy:   owner,
		HasPassword: password != "",
		CreatedAt:   now,
	}
	if expiresIn > 0 {
		exp := now.Add(expiresIn)
		link.ExpiresAt = &exp
	}
	if s.BaseURL != "" {
		link.URL = s.BaseURL + "/share/" + token
	}
	if err := s.ShareLinks.CreateShareLink(ctx, link, passwordHash); err != nil {
		return nil, err
	}
	return link, nil
}

// ListShareLinks returns the app's share links if owner owns it. limit<=0
// returns all; limit>0 pages with offset.
func (s *Service) ListShareLinks(ctx context.Context, owner, appID string, limit, offset int) ([]api.ShareLink, error) {
	if s.ShareLinks == nil {
		return nil, fmt.Errorf("share links require the sqlite store backend")
	}
	app, err := s.Get(ctx, owner, appID)
	if err != nil {
		return nil, err
	}
	if aerr := s.authorize(ctx, authz.ActionAppShare, app, owner); aerr != nil {
		return nil, aerr
	}
	links, err := s.ShareLinks.ListShareLinks(ctx, appID, limit, offset)
	if err != nil {
		return nil, err
	}
	// Rows are keyed by app NAME, so links minted for an earlier app that used
	// this name (and its creator's identity) would otherwise show up for the
	// new owner. Hide anything older than the current app.
	out := links[:0]
	for _, l := range links {
		if !linkPredatesApp(&l, app) {
			out = append(out, l)
		}
	}
	return out, nil
}

// linkPredatesApp reports whether a share link was minted before the current
// app of that name existed, i.e. for a previous, deleted app. Deleting an app
// revokes its links, but only best-effort; this makes a missed revoke harmless
// instead of re-binding the old link to someone else's new app
// (GHSA-ffr3-5qfr-3h2v).
func linkPredatesApp(link *api.ShareLink, app *vibedv1.VibedApp) bool {
	return !app.CreationTimestamp.IsZero() && link.CreatedAt.Before(app.CreationTimestamp.Time)
}

// RevokeShareLink revokes a token if owner owns the app it points at.
func (s *Service) RevokeShareLink(ctx context.Context, owner, token string) error {
	if s.ShareLinks == nil {
		return fmt.Errorf("share links require the sqlite store backend")
	}
	link, _, err := s.ShareLinks.GetShareLink(ctx, token)
	if err != nil {
		return err
	}
	app, err := s.Get(ctx, owner, link.ArtifactID)
	if err != nil {
		return err
	}
	if aerr := s.authorize(ctx, authz.ActionAppShare, app, owner); aerr != nil {
		_ = s.record(ctx, "share.revoke", link.ArtifactID, "denied", aerr.Error())
		return aerr
	}
	return s.ShareLinks.RevokeShareLink(ctx, token)
}

// ResolveShareLink validates a public token (and optional password) and returns
// the target app. Unauthenticated — the token is the credential. Revoked,
// expired, and unknown tokens all return ErrShareLinkNotFound (no leakage); a
// missing/wrong password returns ErrPasswordRequired.
func (s *Service) ResolveShareLink(ctx context.Context, token, password string) (*vibedv1.VibedApp, error) {
	if s.ShareLinks == nil {
		return nil, fmt.Errorf("share links require the sqlite store backend")
	}
	s.defaults()
	link, passwordHash, err := s.ShareLinks.GetShareLink(ctx, token)
	if err != nil {
		return nil, err
	}
	if link.Revoked || (link.ExpiresAt != nil && time.Now().After(*link.ExpiresAt)) {
		return nil, &api.ErrShareLinkNotFound{Token: token}
	}
	if passwordHash != "" {
		if password == "" || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil {
			return nil, &api.ErrPasswordRequired{}
		}
	}

	app := &vibedv1.VibedApp{}
	if gerr := s.Client.Get(ctx, types.NamespacedName{Name: link.ArtifactID, Namespace: s.Namespace}, app); gerr != nil {
		return nil, &api.ErrShareLinkNotFound{Token: token}
	}
	if linkPredatesApp(link, app) {
		return nil, &api.ErrShareLinkNotFound{Token: token}
	}
	return app, nil
}
