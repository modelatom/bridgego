package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadOutputsSkipsInputs(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength <= 0 {
			http.Error(w, "chunked_not_supported", http.StatusBadRequest)
			return
		}
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	dir := t.TempDir()
	inDir := filepath.Join(dir, "inputs", "m1")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "in.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out.txt"), []byte("result"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		MIO:   MIOConfig{BaseURL: srv.URL, Token: "tok"},
		Files: FilesConfig{MaxFileMB: 10, MaxTotalMB: 10},
	}
	outs, errs := uploadOutputs(cfg, dir, time.Now().Add(-time.Second), "m1")
	if len(outs) != 1 || asString(outs[0]["name"]) != "out.txt" {
		t.Fatalf("outputs=%v", outs)
	}
	if len(errs) != 0 {
		t.Fatalf("upload errors=%v", errs)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("uploads=%d, want 1 (inputs must be skipped)", got)
	}
}
