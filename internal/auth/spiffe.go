package auth

// SPIFFE workload identity for the API server (vibeD ADR-0003, A.2): an mTLS
// listener for services that present an X.509-SVID, and JWT-SVIDs as bearer
// tokens. Sandboxes and workerd loaders never get an SVID (ADR-0001, option
// 3): the code they run could read it.

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"github.com/spiffe/go-spiffe/v2/svid/jwtsvid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"

	"github.com/vibed-project/vibeD/internal/config"
)

// SPIFFEUserIDPrefix starts the user ID of a service that authenticated with
// a JWT-SVID: the user ID is its SPIFFE ID. While JWT-SVIDs are accepted, a
// token of another mode whose user ID starts with it is refused.
const SPIFFEUserIDPrefix = "spiffe://"

// spiffeStartTimeout bounds the wait for the first SVID and bundles at
// startup: a configured but unreachable Workload API stops the server.
const spiffeStartTimeout = 30 * time.Second

// SPIFFE holds the server's SVID and trust bundles and decides which peers
// and JWT-SVIDs it accepts.
type SPIFFE struct {
	td      spiffeid.TrustDomain
	svid    x509svid.Source
	bundles x509bundle.Source
	jwt     jwtbundle.Source

	mtlsAllowed []spiffeid.ID
	audience    string
	jwtAllowed  map[spiffeid.ID]string // ID -> role
	closers     []io.Closer
}

// NewSPIFFE connects to the Workload API and waits for the server's
// X.509-SVID (when mTLS is on) and the JWT bundles (when JWT-SVIDs are). The
// sources rotate SVIDs and bundles as the Workload API delivers new ones.
func NewSPIFFE(ctx context.Context, cfg config.SPIFFEConfig, logger *slog.Logger) (*SPIFFE, error) {
	var opts []workloadapi.ClientOption
	if cfg.WorkloadAPIAddr != "" {
		opts = append(opts, workloadapi.WithAddr(cfg.WorkloadAPIAddr))
	}
	start, cancel := context.WithTimeout(ctx, spiffeStartTimeout)
	defer cancel()
	var (
		x509src *workloadapi.X509Source
		jwtsrc  *workloadapi.JWTSource
		closers []io.Closer
		err     error
	)
	fail := func(err error) (*SPIFFE, error) {
		for _, c := range closers {
			_ = c.Close()
		}
		return nil, err
	}
	if cfg.MTLS.Addr != "" {
		if x509src, err = workloadapi.NewX509Source(start, workloadapi.WithClientOptions(opts...)); err != nil {
			return fail(fmt.Errorf("SPIFFE Workload API: X.509-SVID: %w", err))
		}
		closers = append(closers, x509src)
	}
	if cfg.JWT.Audience != "" {
		if jwtsrc, err = workloadapi.NewJWTSource(start, workloadapi.WithClientOptions(opts...)); err != nil {
			return fail(fmt.Errorf("SPIFFE Workload API: JWT bundles: %w", err))
		}
		closers = append(closers, jwtsrc)
	}
	var (
		svid    x509svid.Source
		bundles x509bundle.Source
		jwt     jwtbundle.Source
	)
	if x509src != nil {
		svid, bundles = x509src, x509src
	}
	if jwtsrc != nil {
		jwt = jwtsrc
	}
	s, err := NewSPIFFEFromSources(cfg, svid, bundles, jwt)
	if err != nil {
		return fail(err)
	}
	if svid != nil {
		got, err := svid.GetX509SVID()
		if err != nil {
			return fail(fmt.Errorf("SPIFFE: %w", err))
		}
		if got.ID.TrustDomain() != s.td {
			return fail(fmt.Errorf("SPIFFE: the server's SVID %s is not in trust domain %s", got.ID, s.td))
		}
		logger.Info("SPIFFE workload identity", "id", got.ID.String())
	}
	s.closers = closers
	return s, nil
}

// NewSPIFFEFromSources builds a SPIFFE from sources the caller provides; svid
// and bundles are needed for mTLS, jwt for JWT-SVIDs.
func NewSPIFFEFromSources(cfg config.SPIFFEConfig, svid x509svid.Source, bundles x509bundle.Source, jwt jwtbundle.Source) (*SPIFFE, error) {
	td, err := spiffeid.TrustDomainFromString(cfg.TrustDomain)
	if err != nil {
		return nil, fmt.Errorf("auth.spiffe.trustDomain: %w", err)
	}
	s := &SPIFFE{td: td, svid: svid, bundles: bundles, jwt: jwt, audience: cfg.JWT.Audience, jwtAllowed: map[spiffeid.ID]string{}}
	parse := func(field, raw string) (spiffeid.ID, error) {
		id, err := spiffeid.FromString(raw)
		if err != nil {
			return spiffeid.ID{}, fmt.Errorf("%s: %q: %w", field, raw, err)
		}
		if id.TrustDomain() != td {
			return spiffeid.ID{}, fmt.Errorf("%s: %s is not in trust domain %s", field, id, td)
		}
		return id, nil
	}
	if cfg.MTLS.Addr != "" {
		if svid == nil || bundles == nil {
			return nil, errors.New("auth.spiffe.mtls needs an X.509-SVID source")
		}
		for _, raw := range cfg.MTLS.AllowedIDs {
			id, err := parse("auth.spiffe.mtls.allowedIDs", raw)
			if err != nil {
				return nil, err
			}
			s.mtlsAllowed = append(s.mtlsAllowed, id)
		}
		if len(s.mtlsAllowed) == 0 {
			return nil, errors.New("auth.spiffe.mtls.allowedIDs is empty")
		}
	}
	if cfg.JWT.Audience != "" {
		if jwt == nil {
			return nil, errors.New("auth.spiffe.jwt needs a JWT bundle source")
		}
		for _, p := range cfg.JWT.Allowed {
			id, err := parse("auth.spiffe.jwt.allowed", p.ID)
			if err != nil {
				return nil, err
			}
			role := p.Role
			if role == "" {
				role = "user"
			}
			s.jwtAllowed[id] = role
		}
		if len(s.jwtAllowed) == 0 {
			return nil, errors.New("auth.spiffe.jwt.allowed is empty")
		}
	}
	return s, nil
}

// Close stops watching the Workload API.
func (s *SPIFFE) Close() error {
	var errs []error
	for _, c := range s.closers {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}

// MTLSServerConfig is the TLS config of the mTLS listener: the server's
// current X.509-SVID, and a client certificate that chains to the trust
// bundle and names one of the allowed SPIFFE IDs, or no handshake. Rotation
// needs no restart: every handshake reads the sources.
func (s *SPIFFE) MTLSServerConfig() *tls.Config {
	c := tlsconfig.MTLSServerConfig(s.svid, s.bundles, tlsconfig.AuthorizeOneOf(s.mtlsAllowed...))
	c.MinVersion = tls.VersionTLS12
	return c
}

// PeerSPIFFEID is the SPIFFE ID of the X.509-SVID the request came with over
// the mTLS listener. The handshake has verified it.
func PeerSPIFFEID(r *http.Request) (spiffeid.ID, bool) {
	if r == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return spiffeid.ID{}, false
	}
	id, err := x509svid.IDFromCert(r.TLS.PeerCertificates[0])
	if err != nil {
		return spiffeid.ID{}, false
	}
	return id, true
}

// spiffeExtra is the TokenInfo.Extra key of a verified JWT-SVID; its value is
// of an unexported type, so no other verifier can produce it.
const spiffeExtra = "vibed.spiffeJWT"

type spiffeAuth struct {
	id   spiffeid.ID
	role string
}

// spiffeAuthFromContext returns the JWT-SVID the request was authenticated
// with, if it was.
func spiffeAuthFromContext(ctx context.Context) (spiffeAuth, bool) {
	info := mcpauth.TokenInfoFromContext(ctx)
	if info == nil || info.Extra == nil {
		return spiffeAuth{}, false
	}
	a, ok := info.Extra[spiffeExtra].(spiffeAuth)
	return a, ok
}

// IsJWTSVID reports whether a bearer value is a JWT whose subject is a
// SPIFFE ID. It looks without verifying: it only picks the verifier.
func IsJWTSVID(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var c struct {
		Sub string `json:"sub"`
	}
	return json.Unmarshal(raw, &c) == nil && strings.HasPrefix(c.Sub, SPIFFEUserIDPrefix)
}

// VerifyJWTSVID checks a JWT-SVID: signed by a JWT authority of the trust
// domain's bundle, not expired, with the configured audience, from an
// allowed SPIFFE ID, and, over the mTLS listener, from the same service as
// the X.509-SVID of the connection.
func (s *SPIFFE) VerifyJWTSVID(token string, req *http.Request) (spiffeid.ID, string, time.Time, error) {
	svid, err := jwtsvid.ParseAndValidate(token, s.jwt, []string{s.audience})
	if err != nil {
		return spiffeid.ID{}, "", time.Time{}, err
	}
	role, ok := s.jwtAllowed[svid.ID]
	if !ok {
		return spiffeid.ID{}, "", time.Time{}, fmt.Errorf("%s is not in auth.spiffe.jwt.allowed", svid.ID)
	}
	if peer, ok := PeerSPIFFEID(req); ok && peer != svid.ID {
		return spiffeid.ID{}, "", time.Time{}, fmt.Errorf("JWT-SVID of %s over a connection of %s", svid.ID, peer)
	}
	return svid.ID, role, svid.Expiry, nil
}

// withSPIFFE puts JWT-SVIDs in front of base: a JWT whose subject is a SPIFFE
// ID goes to s, every other token to base. A user ID from base that starts
// with SPIFFEUserIDPrefix is refused, so no other provider can act as a
// service.
func withSPIFFE(s *SPIFFE, base mcpauth.TokenVerifier, logger *slog.Logger) mcpauth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*mcpauth.TokenInfo, error) {
		if IsJWTSVID(token) {
			id, role, exp, err := s.VerifyJWTSVID(token, req)
			if err != nil {
				logger.Info("JWT-SVID refused", "error", err)
				return nil, mcpauth.ErrInvalidToken
			}
			return &mcpauth.TokenInfo{
				UserID:     id.String(),
				Expiration: exp,
				Extra:      map[string]any{spiffeExtra: spiffeAuth{id: id, role: role}},
			}, nil
		}
		info, err := base(ctx, token, req)
		if err != nil {
			return nil, err
		}
		if info != nil && strings.HasPrefix(info.UserID, SPIFFEUserIDPrefix) {
			return nil, mcpauth.ErrInvalidToken
		}
		return info, nil
	}
}
