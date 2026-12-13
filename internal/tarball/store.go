// Package tarball stores the gzipped source tarball uploaded to
// POST /v1/deploy and turns the stored reference into a URL that vibed-agent
// (or the workerd loader) can pull from.
//
// Two backends, selected by config.storage.tarball.backend:
//
//   - "served": writes the blob to a directory on vibeD's own volume and
//     returns an in-cluster URL (GET /internal/sources/<id>.tar.gz served by
//     vibeD itself). No extra infrastructure — the dev default.
//   - "s3": streams the blob to S3 (or an S3-compatible store) and returns a stable
//     s3://<bucket>/<key> reference. A pre-signed GET URL is minted from it
//     each time the source is handed out (Resolver.FetchURL), so the stored
//     reference never expires. The production path.
//
// Both satisfy Store; the deploy handler is agnostic to which is wired.
package tarball

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/vibed-project/vibeD/internal/config"
)

// Resolver turns a stored source reference into a URL the in-cluster agent
// can fetch right now. The controller calls it every time it hands a source
// out (inject, re-inject, fast-lane deploy), never persisting the result.
type Resolver interface {
	// FetchURL returns a fetch URL for ref, a value previously returned by
	// Store.Put. A reference the resolver does not own (for example an
	// in-cluster served URL) is returned unchanged.
	FetchURL(ctx context.Context, ref string) (string, error)
}

// Store persists a source tarball under an app id and returns a durable
// reference to it.
type Store interface {
	Resolver
	// Put writes the tarball bytes for id and returns a durable reference
	// (persisted in spec.source.tarballRef and the version history): it must
	// stay valid for as long as the blob exists, so it must not be a
	// time-limited credential. Resolve it with FetchURL before handing it to
	// an agent. Implementations overwrite any existing blob for the same id
	// (redeploys reuse the id).
	//
	// When r is an *os.File positioned at the start, an implementation may
	// store it by hard-linking the file's inode instead of copying, so callers
	// passing a file must treat its contents as immutable once Put returns.
	Put(ctx context.Context, id string, r io.Reader) (refURL string, err error)
	// Delete removes the stored tarball for id. A missing blob is not an error.
	Delete(ctx context.Context, id string) error
}

// New constructs the Store selected by cfg. Defaults to the served backend
// when cfg.Backend is empty.
func New(cfg config.TarballConfig) (Store, error) {
	switch cfg.Backend {
	case "", "served":
		return newServedStore(cfg.Served)
	case "s3":
		return newS3Store(cfg.S3)
	default:
		return nil, fmt.Errorf("tarball: unknown backend %q (want served|s3)", cfg.Backend)
	}
}

// NewResolver constructs a Resolver for cfg without the side effects of New
// (the served backend does not create its directory): the controller only
// resolves references and never writes blobs. Defaults to the served
// backend, whose references are passed through unchanged.
func NewResolver(cfg config.TarballConfig) (Resolver, error) {
	switch cfg.Backend {
	case "", "served":
		return PassthroughResolver{}, nil
	case "s3":
		return newS3Store(cfg.S3)
	default:
		return nil, fmt.Errorf("tarball: unknown backend %q (want served|s3)", cfg.Backend)
	}
}

// PassthroughResolver returns http(s) references unchanged and rejects s3://
// references, which need an S3-configured resolver to be signed.
type PassthroughResolver struct{}

func (PassthroughResolver) FetchURL(_ context.Context, ref string) (string, error) {
	if strings.HasPrefix(ref, s3Scheme) {
		return "", fmt.Errorf("tarball: %s needs the s3 tarball backend configured to resolve (storage.tarball.backend=s3)", ref)
	}
	return ref, nil
}

// objectName is the canonical blob name for an app id. Centralized so the
// served HTTP handler and the stores agree.
func objectName(id string) string {
	return id + ".tar.gz"
}
