package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// flakyArchive serves an archive with Range support; the first full GET is
// cut after half the body (as the AN server sometimes does on the 370 Mo file).
type flakyArchive struct {
	body    []byte
	mod     time.Time
	mu      sync.Mutex
	cuts    int
	ranges  []string
	corrupt bool
}

func (f *flakyArchive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.ranges = append(f.ranges, r.Header.Get("Range"))
	cut := f.cuts > 0 && r.Header.Get("Range") == ""
	if cut {
		f.cuts--
	}
	body := f.body
	if f.corrupt {
		body = bytes.Repeat([]byte("x"), len(f.body))
	}
	f.mu.Unlock()
	if cut {
		w.Header().Set("Last-Modified", f.mod.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		w.Write(body[:len(body)/2])
		w.(http.Flusher).Flush()
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close() // unexpected EOF on the client side
		return
	}
	http.ServeContent(w, r, "a.zip", f.mod, bytes.NewReader(body))
}

func rebuildZip(t *testing.T, n int) []byte {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.zip")
	files := map[string]string{}
	for i := range n {
		files["json/f"+strconv.Itoa(i)+".json"] = string(bytes.Repeat([]byte(strconv.Itoa(i)), 500))
	}
	writeZip(t, src, files)
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func newDownloadFixture(t *testing.T) (*Importer, *flakyArchive, string) {
	t.Helper()
	body := rebuildZip(t, 200)
	fa := &flakyArchive{body: body, mod: time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)}
	ts := httptest.NewServer(fa)
	t.Cleanup(ts.Close)
	store, err := OpenStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dir := t.TempDir()
	im := NewImporter(store, dir)
	im.BaseURL = ts.URL
	oldB := downloadBackoff
	downloadBackoff = time.Millisecond
	t.Cleanup(func() { downloadBackoff = oldB })
	return im, fa, dir
}

func TestDownloadResumesAfterCut(t *testing.T) {
	im, fa, dir := newDownloadFixture(t)
	fa.cuts = 1
	p, changed, err := im.download(context.Background(), "amendements", "/a.zip")
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !changed {
		t.Fatal("expected changed")
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, fa.body) {
		t.Fatalf("archive differs: %d vs %d bytes", len(got), len(fa.body))
	}
	if len(fa.ranges) != 2 || fa.ranges[1] != "bytes="+strconv.Itoa(len(fa.body)/2)+"-" {
		t.Fatalf("expected a resumed Range request, got %q", fa.ranges)
	}
	if _, err := os.Stat(filepath.Join(dir, "amendements.zip.part")); !os.IsNotExist(err) {
		t.Fatal(".part should be gone")
	}
	// Next run: If-Modified-Since → 304, nothing changes.
	if _, changed, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil || changed {
		t.Fatalf("second download: changed=%v err=%v", changed, err)
	}
	// Another CDN node reports a newer Last-Modified for the same bytes:
	// downloaded again, but not reported as changed (no re-import).
	fa.mu.Lock()
	fa.mod = fa.mod.Add(2 * time.Hour)
	fa.mu.Unlock()
	if _, changed, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil || changed {
		t.Fatalf("same content from another node: changed=%v err=%v", changed, err)
	}
}

func TestDownloadRestartsWhenSizeChanges(t *testing.T) {
	im, fa, dir := newDownloadFixture(t)
	fa.cuts = 1
	downloadAttempts, downloadMaxTries = 1, 1
	t.Cleanup(func() { downloadAttempts, downloadMaxTries = 6, 40 })
	if _, _, err := im.download(context.Background(), "amendements", "/a.zip"); err == nil {
		t.Fatal("expected the cut to fail with a single try")
	}
	if fi, err := os.Stat(filepath.Join(dir, "amendements.zip.part")); err != nil || fi.Size() == 0 {
		t.Fatal("partial file should be kept")
	}
	// The archive is republished with another size before the resume.
	fa.mu.Lock()
	fa.body = rebuildZip(t, 300)
	fa.mod = fa.mod.Add(time.Hour)
	fa.mu.Unlock()
	downloadAttempts, downloadMaxTries = 3, 3
	p, changed, err := im.download(context.Background(), "amendements", "/a.zip")
	if err != nil || !changed {
		t.Fatalf("download: changed=%v err=%v", changed, err)
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, fa.body) {
		t.Fatal("mixed archive versions")
	}
}

func TestImportLockBetweenProcesses(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockDir(filepath.Join(dir, ".import.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	store, err := OpenStore(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	im := NewImporter(store, dir)
	im.Offline = true
	if err := im.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "autre processus") {
		t.Fatalf("want lock error, got %v", err)
	}
}

func TestDownloadRejectsCorruptArchiveKeepsCache(t *testing.T) {
	im, fa, dir := newDownloadFixture(t)
	if _, _, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil {
		t.Fatal(err)
	}
	// A newer but corrupt archive: the cached one must stay in place.
	fa.mu.Lock()
	fa.corrupt, fa.mod = true, fa.mod.Add(time.Hour)
	fa.mu.Unlock()
	old := downloadAttempts
	downloadAttempts = 2
	t.Cleanup(func() { downloadAttempts = old })
	p, changed, err := im.download(context.Background(), "amendements", "/a.zip")
	if err != nil || changed {
		t.Fatalf("want cached archive, got changed=%v err=%v", changed, err)
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, fa.body) {
		t.Fatal("cached archive was overwritten")
	}
	if _, err := os.Stat(filepath.Join(dir, "amendements.zip.part")); !os.IsNotExist(err) {
		t.Fatal("corrupt .part should be removed")
	}
}
