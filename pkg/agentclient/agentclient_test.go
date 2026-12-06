package agentclient

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func TestNewDialsThroughTheGivenDialer(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var gotAuth string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(StatusResponse{State: StateRunning, PID: 3})
	})}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })
	dials := 0
	c := New(func(ctx context.Context) (net.Conn, error) {
		dials++
		var d net.Dialer
		return d.DialContext(ctx, "tcp", lis.Addr().String())
	}, "tok")
	st, err := c.Status(context.Background())
	if err != nil || st.State != StateRunning || dials != 1 || gotAuth != "Bearer tok" {
		t.Fatalf("status=%+v err=%v dials=%d auth=%q", st, err, dials, gotAuth)
	}
}

func TestForAppMatchesTheBuiltInInjector(t *testing.T) {
	app := &vibedv1.VibedApp{}
	app.Spec.Runtime.Env = []vibedv1.EnvVar{{Name: "A", Value: "1"}}
	req := ForApp(app)
	if len(req.Command) != 1 || req.Command[0] != "/etc/vibed/entrypoint.sh" || req.Env["A"] != "1" {
		t.Fatalf("ForApp = %+v", req)
	}
	app.Spec.Runtime.Entrypoint = "python app.py"
	if req := ForApp(app); len(req.Command) != 3 || req.Command[2] != "python app.py" {
		t.Fatalf("entrypoint: %+v", req.Command)
	}
}
