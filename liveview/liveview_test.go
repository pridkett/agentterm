package liveview

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pridkett/agentterm/term"
)

func getState(t *testing.T, url string) State {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var s State
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLiveView(t *testing.T) {
	var tm *term.Terminal
	srv := httptest.NewServer(Handler(func() *term.Terminal { return tm }))
	defer srv.Close()

	if s := getState(t, srv.URL+"/state?since="); s.Version != "none" || s.Running {
		t.Fatalf("idle state %+v", s)
	}
	if r, _ := http.Get(srv.URL + "/screen.png"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("screen with no program: %d", r.StatusCode)
	}

	var err error
	tm, err = term.Start(term.Options{Argv: []string{"/bin/sh", "-c", "printf first; read x; printf ' second'; read y"}, Cols: 20, Rows: 3, Profile: term.Plain})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	s1 := getState(t, srv.URL+"/state?since=none")
	if !s1.Running || !strings.HasPrefix(s1.Header, "20x3, cell 10x20px") {
		t.Fatalf("running state %+v", s1)
	}
	// Let the first output land, then long-poll for the next change.
	tm.Settle(100*time.Millisecond, 2*time.Second)
	s1 = getState(t, srv.URL+"/state?since=")
	done := make(chan State, 1)
	go func() { done <- getState(t, srv.URL+"/state?since="+s1.Version) }()
	time.Sleep(150 * time.Millisecond)
	select {
	case s := <-done:
		t.Fatalf("long poll returned without a change: %+v", s)
	default:
	}
	tm.Type("go\n", false)
	select {
	case s := <-done:
		if s.Version == s1.Version {
			t.Fatalf("version unchanged: %+v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long poll did not wake on output")
	}

	r, err := http.Get(srv.URL + "/screen.png")
	if err != nil || r.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("screen: %v %v", err, r.Header)
	}
	img, err := png.Decode(r.Body)
	r.Body.Close()
	if err != nil || img.Bounds().Dx() != 200 {
		t.Fatalf("png: %v %v", err, img)
	}
	r, _ = http.Get(srv.URL + "/")
	if r.Header.Get("Content-Security-Policy") == "" || !strings.Contains(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("page headers %v", r.Header)
	}
}

func TestServeStaysOnLoopback(t *testing.T) {
	err := Serve(context.Background(), "0.0.0.0:0", false, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not a loopback address") {
		t.Fatalf("public bind: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan string, 1)
	go Serve(ctx, "127.0.0.1:0", false, func() *term.Terminal { return nil }, func(a string) { got <- a })
	addr := <-got
	if s := getState(t, "http://"+addr+"/state?since="); s.Version != "none" {
		t.Fatalf("served state %+v", s)
	}
	cancel()
}
