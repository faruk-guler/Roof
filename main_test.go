package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fantom/internal/api"
	"fantom/internal/auth"
	"fantom/internal/db"
)

func TestShutdownFinishesRequestsAndEndsStreams(t *testing.T) {
	if err := db.Open(filepath.Join(t.TempDir(), "t.sqlite")); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/events", api.Events)
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(700 * time.Millisecond)
		if _, err := db.Exec("INSERT INTO tags (name) VALUES ('late')"); err != nil {
			w.WriteHeader(500)
			return
		}
		io.WriteString(w, "saved")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- run(ctx, srv, func() error { return srv.Serve(ln) }) }()

	rec := httptest.NewRecorder()
	auth.Login(rec, nil, "admin", "root", false)
	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/events", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	bufio.NewReader(stream.Body).ReadString('\n')

	answer := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			answer <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		answer <- string(b)
	}()
	<-started
	begin := time.Now()
	cancel()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(shutdownTimeout):
		t.Fatal("an open stream kept the server from stopping")
	}
	if took := time.Since(begin); took > 4*time.Second {
		t.Errorf("shutdown took %v", took)
	}
	if got := <-answer; got != "saved" {
		t.Errorf("the running request was cut off: %s", got)
	}
	if db.DB.Ping() == nil {
		t.Error("the database must be closed at the end")
	}
}

func TestStaticFilesHaveNoListings(t *testing.T) {
	for path, want := range map[string]int{"/": 200, "/js/main.js": 200, "/js/": 404, "/css/fonts/": 404, "/internal/": 404} {
		rec := httptest.NewRecorder()
		staticFiles().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
		if path == "/" && !strings.Contains(rec.Body.String(), "ROOF") {
			t.Error("index page is missing")
		}
	}
}
