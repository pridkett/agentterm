// Package liveview serves a read-only web page that shows an agentterm
// terminal as it changes, so a person can watch what an agent is doing.
// The page long-polls for changes and reloads a rendered PNG; it sends no
// input.
package liveview

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

//go:embed page.html
var page []byte

// Source returns the terminal to show, or nil when none is running.
type Source func() *term.Terminal

// Handler serves the page (/), the screen (/screen.png) and change
// notifications (/state?since=VERSION).
func Handler(src Source) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
		w.Write(page)
	})
	mux.HandleFunc("GET /screen.png", func(w http.ResponseWriter, r *http.Request) {
		t := src()
		if t == nil {
			http.Error(w, "no program is running", http.StatusNotFound)
			return
		}
		s, err := t.Snapshot(term.SnapshotOptions{Image: true, Cursor: true})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(s.PNG)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		since := r.URL.Query().Get("since")
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var st State
		for {
			st = current(src)
			if st.Version != since {
				break
			}
			t := src()
			if t == nil {
				// Nothing to wait on: check again shortly.
				select {
				case <-ctx.Done():
				case <-time.After(250 * time.Millisecond):
					continue
				}
			} else if _, err := t.Wait(ctx, term.Cond{Cond: session.Cond{Changed: true}}); err == nil {
				continue
			}
			break // timed out: report the unchanged state
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(st)
	})
	return mux
}

// State is what the page shows besides the picture.
type State struct {
	Running bool   `json:"running"`
	Version string `json:"version"` // changes whenever the picture may have
	Header  string `json:"header"`
}

// current describes the terminal now. The version folds in the emulator's
// generation, the graphics log length and the exit status, so new images
// and an exit count as changes too.
func current(src Source) State {
	t := src()
	if t == nil {
		return State{Version: "none", Header: "no program is running"}
	}
	s, err := t.Snapshot(term.SnapshotOptions{})
	if err != nil {
		return State{Version: "error", Header: err.Error()}
	}
	events, _ := t.Graphics()
	h := fmt.Sprintf("%dx%d, cell %dx%dpx, cursor %d,%d", s.Cols, s.Rows, s.CellWidth, s.CellHeight, s.Cursor.Col+1, s.Cursor.Row+1)
	if s.AltScreen {
		h += ", alt screen"
	}
	if s.Mouse != "off" {
		h += ", mouse " + s.Mouse
	}
	if n := len(s.Images); n > 0 {
		h += fmt.Sprintf(", %d image(s)", n)
	}
	if s.Title != "" {
		h += fmt.Sprintf(", title %q", s.Title)
	}
	exited := ""
	if s.Exited != nil {
		exited = fmt.Sprintf("x%d%s", s.Exited.Code, s.Exited.Signal)
		h += " — program ended"
	}
	v := fmt.Sprintf("%p-%d-%d-%s", t, s.Generation, len(events), exited)
	return State{Running: s.Exited == nil, Version: v, Header: h}
}

// Serve listens on addr (loopback only unless public is set) and serves
// until ctx ends. It returns the address it listens on through ready.
func Serve(ctx context.Context, addr string, public bool, src Source, ready func(string)) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("liveview: address %q: %w", addr, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("liveview: port %q", port)
	}
	if !public {
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return fmt.Errorf("liveview: %s is not a loopback address; the view shows the whole screen, so it stays on this machine", host)
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: Handler(src), ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	if ready != nil {
		ready(ln.Addr().String())
	}
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}
