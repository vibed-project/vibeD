package runneragent

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// Most tests here start processes that never listen; don't make each
	// inject wait for a port. The tests below set ListenWait themselves.
	defaultListenWait = -1
	listenProbeInterval = 20 * time.Millisecond
	os.Exit(m.Run())
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return p
}

func injectJSON(t *testing.T, a *Agent, req InjectRequest) (StatusResponse, time.Duration) {
	body, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	start := time.Now()
	a.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inject", bytes.NewReader(body)))
	took := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("inject: %d %s", rec.Code, rec.Body)
	}
	var st StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st, took
}

func TestInjectWaitsUntilTheAppListens(t *testing.T) {
	port := freePort(t)
	a := New(Config{Workdir: t.TempDir(), AppPort: port, StopGrace: 200 * time.Millisecond, ListenWait: 10 * time.Second})
	t.Cleanup(a.stopProcess)
	// Opens its port after ~1s, like an app that loads before serving.
	script := "import socket,time\ntime.sleep(1)\ns=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)\ns.bind(('127.0.0.1'," + strconv.Itoa(port) + ")); s.listen(); time.sleep(30)\n"
	st, took := injectJSON(t, a, InjectRequest{Files: map[string]string{"app.py": script}, Command: []string{"python3", "app.py"}})
	if st.State != StateRunning || st.Listening == nil || !*st.Listening {
		t.Fatalf("status = %+v", st)
	}
	if took < 900*time.Millisecond {
		t.Fatalf("inject answered after %v, before the app could listen", took)
	}
}

func TestInjectGivesUpOnAnAppThatNeverListens(t *testing.T) {
	a := New(Config{Workdir: t.TempDir(), AppPort: freePort(t), StopGrace: 200 * time.Millisecond, ListenWait: 500 * time.Millisecond})
	t.Cleanup(a.stopProcess)
	st, took := injectJSON(t, a, InjectRequest{Files: map[string]string{"x": "y"}, Command: []string{"sleep", "30"}})
	if st.State != StateRunning || st.Listening == nil || *st.Listening {
		t.Fatalf("status = %+v", st)
	}
	if took < 500*time.Millisecond || took > 5*time.Second {
		t.Fatalf("waited %v, want about ListenWait", took)
	}
	// An exiting process ends the wait early.
	a2 := New(Config{Workdir: t.TempDir(), AppPort: freePort(t), StopGrace: 200 * time.Millisecond, ListenWait: 10 * time.Second})
	_, took = injectJSON(t, a2, InjectRequest{Files: map[string]string{"x": "y"}, Command: []string{"true"}})
	if took > 5*time.Second {
		t.Fatalf("a process that exited kept inject waiting %v", took)
	}
}

func TestInjectBinaryFiles(t *testing.T) {
	dir := t.TempDir()
	a := New(Config{Workdir: dir, AppPort: freePort(t), StopGrace: 200 * time.Millisecond})
	t.Cleanup(a.stopProcess)
	png := []byte{0x89, 'P', 'N', 'G', 0, 0xff, 0xfe}
	injectJSON(t, a, InjectRequest{
		Files:       map[string]string{"app.py": "x"},
		BinaryFiles: map[string][]byte{"static/logo.png": png},
		Command:     []string{"sleep", "30"},
	})
	got, err := os.ReadFile(dir + "/static/logo.png")
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("binary file = %v %v", got, err)
	}
	// Escapes and duplicates are refused.
	for _, req := range []InjectRequest{
		{BinaryFiles: map[string][]byte{"../evil": png}, Command: []string{"true"}},
		{Files: map[string]string{"a": "x"}, BinaryFiles: map[string][]byte{"a": png}, Command: []string{"true"}},
	} {
		body, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		a.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inject", bytes.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%+v: %d", req, rec.Code)
		}
	}
}
