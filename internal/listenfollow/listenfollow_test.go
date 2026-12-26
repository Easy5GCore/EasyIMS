package listenfollow

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSetListen(t *testing.T) {
	conf := "http:\n  # a comment with listen: inside\n  listen: 192.0.2.10:8443\n  tls_cert: x\nother:\n  listen: nope\n"
	got, err := SetListen(conf, "192.0.2.20:8443")
	if err != nil {
		t.Fatal(err)
	}
	want := "http:\n  # a comment with listen: inside\n  listen: 192.0.2.20:8443\n  tls_cert: x\nother:\n  listen: nope\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if ListenOf(got) != "192.0.2.20:8443" {
		t.Errorf("ListenOf = %q", ListenOf(got))
	}
	if _, err := SetListen("a: b\n", "x"); err == nil {
		t.Errorf("a file without listen: was accepted")
	}
}

func TestWanted(t *testing.T) {
	dir := t.TempDir()
	if got := Wanted(dir, "127.0.0.1:1"); len(got) != 1 || got[0] != "127.0.0.1:1" {
		t.Fatalf("no file: %v", got)
	}
	_ = Write(dir, State{Addresses: []string{"127.0.0.1:1", "127.0.0.2:1"}, Tx: "t"})
	if got := Wanted(dir, "x:1"); len(got) != 2 {
		t.Fatalf("file: %v", got)
	}
	_ = os.WriteFile(Path(dir), []byte("{bad"), 0o644)
	if got := Wanted(dir, "x:1"); got[0] != "x:1" {
		t.Fatalf("a broken file must fall back to the configuration: %v", got)
	}
}

// The listener follows: old and new during the window, only the new one after
// the confirm, only the old one after a revert; an open connection survives.
func TestRunFollowsTheStateFile(t *testing.T) {
	dir := t.TempDir()
	port := freePort(t)
	a1, a2 := "127.0.0.1:"+port, "127.0.0.2:"+port
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, slog.New(slog.DiscardHandler), dir, a1, func(ln net.Listener) error { return srv.Serve(ln) }, 20*time.Millisecond)
	}()
	waitUp(t, a1, true)
	waitUp(t, a2, false)

	// The change is applied, not confirmed: both.
	_ = Write(dir, State{Addresses: []string{a1, a2}, Tx: "tx1"})
	waitUp(t, a2, true)
	waitUp(t, a1, true)

	// A connection on the old address stays open when that listener closes.
	conn, err := net.Dial("tcp", a1)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Confirmed on the new address: only the new one.
	_ = Write(dir, State{Addresses: []string{a2}, Tx: "tx1"})
	waitUp(t, a1, false)
	waitUp(t, a2, true)
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.WriteString(conn, "GET / HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatalf("the open connection was cut: %v", err)
	}
	b, _ := io.ReadAll(conn)
	if !strings.Contains(string(b), "ok") {
		t.Fatalf("the open connection got %q", b)
	}

	// A later revert (another change): back to the old one.
	_ = Write(dir, State{Addresses: []string{a1}, Tx: "tx2"})
	waitUp(t, a1, true)
	waitUp(t, a2, false)

	cancel()
	_ = srv.Close()
	select {
	case err := <-done:
		if err != http.ErrServerClosed {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRunFailsWhenTheConfiguredAddressCannotBeBound(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	err = Run(context.Background(), slog.New(slog.DiscardHandler), t.TempDir(), ln.Addr().String(), func(net.Listener) error { return nil }, time.Millisecond)
	if err == nil {
		t.Fatal("binding a busy address succeeded")
	}
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}

func waitUp(t *testing.T, addr string, up bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
		}
		if (err == nil) == up {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: up=%v, wanted %v", addr, err == nil, up)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
