package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/tarball"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// s3LikeStore behaves like the s3 backend: Put returns a durable
// s3://<bucket>/<key> reference, and FetchURL (which the API server must never
// need) counts its calls.
type s3LikeStore struct {
	*fakeStore
	fetches atomic.Int32
}

var _ tarball.Store = (*s3LikeStore)(nil)

func (s *s3LikeStore) Put(ctx context.Context, id string, r io.Reader) (string, error) {
	if _, err := s.fakeStore.Put(ctx, id, r); err != nil {
		return "", err
	}
	return "s3://sources/" + id + ".tar.gz", nil
}

func (s *s3LikeStore) FetchURL(_ context.Context, ref string) (string, error) {
	s.fetches.Add(1)
	return ref + "?X-Amz-Signature=x", nil
}

// Deploy and rollback persist the store's durable reference in the spec and
// in every version record, never a pre-signed URL; minting the fetch URL is
// the controller's job at hand-out time.
func TestDeployAndRollbackPersistDurableRef(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	st := &s3LikeStore{fakeStore: newFakeStore()}
	svc := newService(c, st)
	svc.DeployTimeout = 50 * time.Millisecond

	for _, body := range []string{"v1", "v2"} {
		if _, err := svc.Deploy(context.Background(), Request{
			Name: "durable", Owner: "alice@example.com",
			Tarball: bytes.NewReader(gzTarball(t, map[string]string{"index.html": body})),
		}); err != nil {
			t.Fatalf("deploy: %v", err)
		}
	}
	if _, err := svc.Rollback(context.Background(), "alice@example.com", "durable", 1); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	app := &vibedv1.VibedApp{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "durable", Namespace: "vibed-apps"}, app); err != nil {
		t.Fatal(err)
	}
	var recs []VersionRecord
	if err := json.Unmarshal([]byte(app.Annotations[versionsAnnotation]), &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 {
		t.Fatalf("versions = %d, want 3", len(recs))
	}
	for _, r := range recs {
		if r.TarballRef != "s3://sources/"+r.TarballKey+".tar.gz" {
			t.Errorf("v%d tarballRef = %q, want the durable s3:// reference", r.Version, r.TarballRef)
		}
	}
	if app.Spec.Source.TarballRef != recs[0].TarballRef || recs[2].TarballRef != recs[0].TarballRef {
		t.Fatalf("rollback to v1: spec ref %q, v3 ref %q, v1 ref %q", app.Spec.Source.TarballRef, recs[2].TarballRef, recs[0].TarballRef)
	}
	if strings.Contains(app.Spec.Source.TarballRef, "X-Amz-") {
		t.Fatalf("a pre-signed URL was persisted: %q", app.Spec.Source.TarballRef)
	}
	if n := st.fetches.Load(); n != 0 {
		t.Fatalf("API server minted %d fetch URLs; nothing it persists may expire", n)
	}
}

// A version recorded before references were durable holds a pre-signed URL.
// Rolling back to it repoints the spec at that stored reference unchanged; the
// controller re-signs it when it hands the source out.
func TestRollbackToLegacyPresignedVersion(t *testing.T) {
	const legacy = "https://minio.test/sources/old.v1.abc.tar.gz?X-Amz-Expires=900&X-Amz-Signature=expired"
	recs := []VersionRecord{
		{Version: 1, Template: "static", Lane: string(vibedv1.LaneGeneral), TarballKey: "old.v1.abc", TarballRef: legacy},
		{Version: 2, Template: "static", Lane: string(vibedv1.LaneGeneral), TarballKey: "old.v2.def", TarballRef: "s3://sources/old.v2.def.tar.gz"},
	}
	app := ownedApp("old", "vibed-apps", "alice@example.com")
	app.Spec.Source.TarballRef = recs[1].TarballRef
	app.Annotations = map[string]string{versionsAnnotation: marshalVersions(recs)}
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(app).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	svc := newService(c, &s3LikeStore{fakeStore: newFakeStore()})

	if _, err := svc.Rollback(context.Background(), "alice@example.com", "old", 1); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	got := &vibedv1.VibedApp{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "old", Namespace: "vibed-apps"}, got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Source.TarballRef != legacy {
		t.Fatalf("spec ref = %q, want the legacy reference %q", got.Spec.Source.TarballRef, legacy)
	}
}
