package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	res, err := Probe(strings.TrimPrefix(srv.URL, "http://"), time.Second)
	if err != nil || res.Status != 404 {
		t.Fatalf("got %+v, %v; want 404", res, err)
	}

	// Nothing listening
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if _, err := Probe(addr, time.Second); err == nil {
		t.Error("a closed port answered")
	}
	if _, err := Probe("no-port", time.Second); err == nil {
		t.Error("an address without a port was probed")
	}
}
