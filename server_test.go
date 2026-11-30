package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	store, err := OpenStore(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := NewServer(store, NewFetcher())
	// seed data directly
	d := DossierLegislatif{ID: "d1", UID: "17-001", Title: "T1", Stage: StageSeancePublique, ActiveInSeance: true, AmendmentsTotal: 10, AmendmentsExamined: 5, AmendmentsAdopted: 3, AmendmentsRejected: 1, WhatsBlocking: []string{"blocage"}, UpdatedAt: time.Now().UTC()}
	d.RecomputeRemaining()
	d2 := DossierLegislatif{ID: "d2", UID: "17-002", Title: "T2", Stage: StageCommission, AmendmentsTotal: 4, AmendmentsExamined: 4, AmendmentsAdopted: 2, AmendmentsRejected: 1, UpdatedAt: time.Now().UTC()}
	d2.RecomputeRemaining()
	if err := store.SaveDossiers([]DossierLegislatif{d, d2}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveActivity([]ActivityEvent{{Timestamp: time.Now().UTC(), DossierID: "d1", DossierTitle: "T1", Kind: EventAdopted, Summary: "ok"}}); err != nil {
		t.Fatal(err)
	}
	srv.source = SourceLive
	srv.lastSync = time.Now().UTC()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

func TestStatusEndpoint(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["source"] != SourceLive {
		t.Errorf("source = %v", body["source"])
	}
	if body["blocked_count"].(float64) != 1 {
		t.Errorf("blocked_count = %v", body["blocked_count"])
	}
	if body["amendments_remaining"].(float64) != 7 {
		t.Errorf("remaining = %v", body["amendments_remaining"])
	}
	if body["active_dossier"] == nil {
		t.Error("expected active dossier")
	}
}

func TestDossiersFilterSort(t *testing.T) {
	_, ts := newTestServer(t)

	resp, _ := http.Get(ts.URL + "/api/dossiers?status=seance")
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if len(body["dossiers"].([]any)) != 1 {
		t.Errorf("seance filter: %v", body)
	}

	resp, _ = http.Get(ts.URL + "/api/dossiers?status=blocked&sort=remaining")
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if len(body["dossiers"].([]any)) != 1 {
		t.Errorf("blocked filter: %v", body)
	}

	resp, _ = http.Get(ts.URL + "/api/dossiers?stage=commission")
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if len(body["dossiers"].([]any)) != 1 {
		t.Errorf("stage filter: %v", body)
	}

	resp, _ = http.Get(ts.URL + "/api/dossiers?sort=bogus")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad sort status = %d", resp.StatusCode)
	}
}

func TestActivityEndpoint(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/api/activity?limit=10")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if len(body["events"].([]any)) != 1 {
		t.Errorf("events = %v", body)
	}
}

func TestRefreshEndpoint(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Post(ts.URL+"/api/refresh", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("refresh status = %d", resp.StatusCode)
	}
}

func TestSSEHeaders(t *testing.T) {
	_, ts := newTestServer(t)
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("content-type = %s", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("cache-control = %s", cc)
	}
}

func TestIndexServed(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("content-type = %s", ct)
	}
}

func TestAmendmentsEndpoint(t *testing.T) {
	srv, ts := newTestServer(t)
	defer ts.Close()

	if err := srv.store.SaveAmendments([]Amendment{
		{ID: "d1-am-1", DossierID: "d1", Number: 1, Article: "Article 7", Author: "Mme Dupont", Group: "Renaissance", Status: AmendmentAdopted, Summary: "s", BeforeText: "before", AfterText: "after", UpdatedAt: time.Now().UTC()},
	}); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(ts.URL + "/api/dossiers/d1/amendments")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		Amendments []Amendment `json:"amendments"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Amendments) != 1 {
		t.Fatalf("got %d amendments, want 1", len(body.Amendments))
	}
	a := body.Amendments[0]
	if a.Number != 1 || a.Author != "Mme Dupont" || a.BeforeText != "before" || a.AfterText != "after" {
		t.Errorf("unexpected amendment: %+v", a)
	}
}

func TestStatusAggregates(t *testing.T) {
	srv, ts := newTestServer(t)
	// second dossier in séance, more recent than d1
	d3 := DossierLegislatif{ID: "d3", UID: "17-003", Title: "T3", Stage: StageSeancePublique, ActiveInSeance: true, UpdatedAt: time.Now().UTC().Add(time.Hour)}
	if err := srv.store.SaveDossiers([]DossierLegislatif{d3}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Active      *DossierLegislatif `json:"active_dossier"`
		ActiveCount int                `json:"active_seance_count"`
		Total       int                `json:"amendments_total"`
		Adopted     int                `json:"amendments_adopted"`
		StageCounts map[string]int     `json:"stage_counts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.ActiveCount != 2 {
		t.Errorf("active_seance_count = %d, want 2", body.ActiveCount)
	}
	if body.Active == nil || body.Active.ID != "d3" {
		t.Errorf("active dossier should be the most recent (d3), got %+v", body.Active)
	}
	if body.Total != 14 || body.Adopted != 5 {
		t.Errorf("totals = %d/%d, want 14/5", body.Total, body.Adopted)
	}
	if body.StageCounts[StageSeancePublique] != 2 || body.StageCounts[StageCommission] != 1 {
		t.Errorf("stage_counts = %v", body.StageCounts)
	}
}

func TestErrorsAreJSON(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/api/activity?limit=abc")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Errorf("status=%d ct=%s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// A slow SSE client must be dropped without panicking or spinning.
func TestSSESlowClientDropped(t *testing.T) {
	srv, ts := newTestServer(t)
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// Wait for registration, then overflow the client's buffer without reading.
	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.mu.Lock()
		n := len(srv.clients)
		srv.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i := 0; i < 10000; i++ {
		srv.broadcast("sync", strings.Repeat("x", 1024))
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		srv.mu.Lock()
		n := len(srv.clients)
		srv.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slow client still registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	srv.broadcast("sync", "{}") // no clients: must not panic
}

func TestSSEDeliversEvent(t *testing.T) {
	srv, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 256)
	n, _ := resp.Body.Read(buf) // "connected"
	if !strings.Contains(string(buf[:n]), "connected") {
		t.Fatalf("got %q", buf[:n])
	}
	srv.broadcast("sync", `{"source":"live"}`)
	n, _ = resp.Body.Read(buf)
	if got := string(buf[:n]); !strings.Contains(got, "event: sync") || !strings.Contains(got, `"source":"live"`) {
		t.Errorf("got %q", got)
	}
	srv.Shutdown()
}

// A failed live fetch must not overwrite a live snapshot with demo data.
func TestPollKeepsLiveDataWhenSourceDown(t *testing.T) {
	srv, _ := newTestServer(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer down.Close()
	srv.fetcher = &Fetcher{Client: down.Client(), BaseURL: down.URL}
	srv.store.SetMeta("source", SourceLive)
	if err := srv.Poll(context.Background()); err == nil {
		t.Error("expected poll error")
	}
	ds, _ := srv.store.ListDossiers()
	for _, d := range ds {
		if strings.HasPrefix(d.ID, "demo-") {
			t.Fatalf("demo dossier injected into live store: %s", d.ID)
		}
	}
	if len(ds) != 2 {
		t.Errorf("live dossiers lost: %d", len(ds))
	}
}

// cached → live must purge demo-* dossiers.
func TestPollPrunesDemoOnLive(t *testing.T) {
	srv, _ := newTestServer(t)
	d, ev, am := demoData()
	srv.store.SaveDossiers(d)
	srv.store.SaveActivity(ev)
	srv.store.SaveAmendments(am)
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dyn/17/dossiers") {
			w.Write([]byte(`<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N1 / x"><a class="link _big" href="/dyn/17/dossiers/a">A</a><span class="_colored-primary _bold">En cours : Séance publique</span></div>`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer live.Close()
	srv.fetcher = &Fetcher{Client: live.Client(), BaseURL: live.URL}
	if err := srv.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	ds, _ := srv.store.ListDossiers()
	if len(ds) != 1 || ds[0].ID != "DLR5L17N1" {
		t.Fatalf("dossiers after live poll = %+v", ds)
	}
	ams, _ := srv.store.ListAmendments("demo-1")
	if len(ams) != 0 {
		t.Errorf("demo amendments not purged: %d", len(ams))
	}
	evs, _ := srv.store.ListActivity(100)
	for _, e := range evs {
		if e.DossierTitle == "" || strings.HasPrefix(e.DossierID, "demo-") {
			t.Errorf("bad event after prune: %+v", e)
		}
	}
}

// Same source, fluctuating list: real dossiers that drop off are kept, demo-* are purged.
func TestPollLiveKeepsFluctuatingDossiers(t *testing.T) {
	srv, _ := newTestServer(t) // d1, d2 seeded
	srv.store.SetMeta("source", SourceLive)
	srv.store.SaveDossiers([]DossierLegislatif{{ID: "demo-9", UpdatedAt: time.Now().UTC()}})
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dyn/17/dossiers") {
			w.Write([]byte(`<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N1 / x"><a class="link _big" href="/a">A</a></div>`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer live.Close()
	srv.fetcher = &Fetcher{Client: live.Client(), BaseURL: live.URL}
	if err := srv.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	ds, _ := srv.store.ListDossiers()
	ids := map[string]bool{}
	for _, d := range ds {
		ids[d.ID] = true
	}
	if !ids["d1"] || !ids["d2"] || !ids["DLR5L17N1"] || ids["demo-9"] {
		t.Errorf("ids = %v", ids)
	}
}
