package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseDossiersMath(t *testing.T) {
	// Recompute math via RecomputeRemaining on a parsed dossier.
	d := DossierLegislatif{
		ID: "x1", UID: "17-001", Title: "T", Stage: StageSeancePublique,
		AmendmentsTotal: 10, AmendmentsExamined: 6, AmendmentsAdopted: 4, AmendmentsRejected: 1,
	}
	d.RecomputeRemaining()
	if d.AmendmentsRemaining != 5 {
		t.Errorf("remaining = %d, want 5", d.AmendmentsRemaining)
	}
	if d.Stage != StageSeancePublique {
		t.Errorf("stage = %s, want %s", d.Stage, StageSeancePublique)
	}
	if d.ProgressPct != 60 {
		t.Errorf("progress = %v, want 60", d.ProgressPct)
	}
}

func TestParseSeanceHTML(t *testing.T) {
	title, ok := ParseSeanceHTML(`<html><head><title>Séance publique — 17e législature</title></head></html>`)
	if !ok || !strings.Contains(title, "Séance publique") {
		t.Errorf("got %q ok=%v", title, ok)
	}
	if _, ok := ParseSeanceHTML(`<html><body>no title</body></html>`); ok {
		t.Error("expected ok=false for missing title")
	}
}

func TestFetchFallbackOnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client(), BaseURL: srv.URL}
	res := f.Fetch(context.Background())
	if res.Source != SourceCached {
		t.Errorf("source = %s, want cached", res.Source)
	}
	if len(res.Dossiers) == 0 {
		t.Error("expected demo dossiers on fallback")
	}
}

func TestFetchLiveParsesHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><body>
<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N55291 / Bloc de style 'dossier-legislatif'">
  <a class="link _big" href="/dyn/17/dossiers/test_dossier_17e">Test dossier</a>
  <span class="_bold">Proposition de loi</span>
  <span class="_colored-primary _bold">En cours : 1ère lecture, Renvoi en commission au fond</span>
</div>
</body></html>`))
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client(), BaseURL: srv.URL}
	res := f.Fetch(context.Background())
	if res.Source != SourceLive {
		t.Errorf("source = %s, want live", res.Source)
	}
	if len(res.Dossiers) != 1 {
		t.Fatalf("expected 1 dossier, got %d", len(res.Dossiers))
	}
	d := res.Dossiers[0]
	if d.UID != "DLR5L17N55291" || d.Title != "Test dossier" {
		t.Errorf("unexpected dossier: %+v", d)
	}
	if d.Stage != StageCommission {
		t.Errorf("stage = %s, want %s", d.Stage, StageCommission)
	}
}

func TestDemoDataIncludesAmendments(t *testing.T) {
	_, _, ams := demoData()
	if len(ams) == 0 {
		t.Fatal("demoData returned no amendments")
	}
	for _, a := range ams {
		if a.BeforeText == "" || a.AfterText == "" {
			t.Errorf("amendment %s missing before/after text", a.ID)
		}
		if a.DossierID == "" || a.Number == 0 {
			t.Errorf("amendment %s missing dossier/number", a.ID)
		}
	}
}

func TestFetchLiveParsesRealFixture(t *testing.T) {
	// Mirrors the real Assemblée nationale 17e dossiers page structure.
	const dossiersHTML = `<html><body>
<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N55291 / Bloc de style 'dossier-legislatif'">
  <a class="link _big" href="/dyn/17/dossiers/autoriser_utilisation_lanceurs_ADN_synthetique_force_ordre_17e">Autoriser l’utilisation de lanceurs de marquage à ADN synthétique par les forces de l’ordre</a>
  <span class="_bold">Proposition de loi</span>
  <span class="_colored-primary _bold">En cours : 1ère lecture (1ère assemblée saisie), Renvoi en commission au fond</span>
</div>
<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N55292 / Bloc de style 'dossier-legislatif'">
  <a class="link _big" href="/dyn/17/dossiers/autre_dossier_17e">Autre dossier de test</a>
  <span class="_bold">Projet de loi</span>
  <span class="_colored-primary _bold">En cours : 2ème lecture, Séance publique</span>
</div>
</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dyn/17/dossiers") {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(dossiersHTML))
			return
		}
		if strings.Contains(r.URL.Path, "/amendements") {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[{"number":12,"article":"Article 7","author":"Mme Dupont","group":"Renaissance","status":"adopté","summary":"Suppression de la clause de sauvegarde","before_text":"Article 7. — Le texte initial prévoit une clause de sauvegarde.","after_text":"Article 7. — Le texte est modifié : la clause de sauvegarde est supprimée."}]`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client(), BaseURL: srv.URL}
	res := f.Fetch(context.Background())
	if res.Source != SourceLive {
		t.Errorf("source = %s, want live", res.Source)
	}
	if len(res.Dossiers) != 2 {
		t.Fatalf("expected 2 dossiers, got %d", len(res.Dossiers))
	}
	if res.Dossiers[0].UID != "DLR5L17N55291" || res.Dossiers[1].UID != "DLR5L17N55292" {
		t.Errorf("unexpected UIDs: %+v", res.Dossiers)
	}
	if res.Dossiers[0].Stage != StageCommission {
		t.Errorf("dossier 0 stage = %s, want %s", res.Dossiers[0].Stage, StageCommission)
	}
	if res.Dossiers[1].Stage != StageSeancePublique {
		t.Errorf("dossier 1 stage = %s, want %s", res.Dossiers[1].Stage, StageSeancePublique)
	}
	if len(res.Amendments) == 0 {
		t.Fatal("expected amendments")
	}
	a := res.Amendments[0]
	if a.BeforeText == "" || a.AfterText == "" {
		t.Errorf("amendment missing before/after text: %+v", a)
	}
	if a.Status != AmendmentAdopted {
		t.Errorf("amendment status = %s, want adopted", a.Status)
	}
	if len(res.Events) == 0 {
		t.Error("expected activity events from amendment statuses")
	}
	// Counts recomputed from amendments.
	if res.Dossiers[0].AmendmentsTotal == 0 {
		t.Error("expected recomputed amendments_total for dossier 0")
	}
}

func TestFetchFallbackOnTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()
	f := &Fetcher{Client: &http.Client{Timeout: 100 * time.Millisecond}, BaseURL: srv.URL}
	res := f.Fetch(context.Background())
	if res.Source != SourceCached {
		t.Errorf("source = %s, want cached", res.Source)
	}
	if len(res.Dossiers) == 0 {
		t.Error("expected demo dossiers on timeout fallback")
	}
}

func TestStageFromStatusLine(t *testing.T) {
	cases := map[string]string{
		"En cours : 1ère lecture, Renvoi en commission au fond": StageCommission,
		"En cours : 2ème lecture, Séance publique":              StageSeancePublique,
		"En cours : Navette au Sénat":                           StageNavetteSenat,
		"En cours : Commission mixte paritaire":                 StageCMP,
		"En cours : Promulgation":                               StagePromugue,
		"En cours : Dépôt":                                      StageDepot,
	}
	for line, want := range cases {
		if got := stageFromStatusLine(line); got != want {
			t.Errorf("stageFromStatusLine(%q) = %s, want %s", line, got, want)
		}
	}
}

// In live mode with no amendment JSON, no demo amendment may leak in and real
// metadata must be preserved.
func TestFetchLiveWithoutAmendmentsHasNoDemoData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dyn/17/dossiers") {
			w.Write([]byte(`<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N1 / x">
<a class="link _big" href="/dyn/17/dossiers/a">Texte A</a><span class="_bold">Projet de loi</span>
<span class="_colored-primary _bold">En cours : 1ère lecture (1ère assemblée saisie, AN), Séance publique</span></div>
<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N2 / x">
<a class="link _big" href="/dyn/17/dossiers/b">Texte B</a>
<span class="_colored-primary _bold">En cours : Renvoi en commission au fond</span></div>`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client(), BaseURL: srv.URL}
	res := f.Fetch(context.Background())
	if res.Source != SourceLive {
		t.Fatalf("source = %s", res.Source)
	}
	if len(res.Amendments) != 0 {
		t.Errorf("expected no amendments, got %d", len(res.Amendments))
	}
	for _, d := range res.Dossiers {
		if d.AmendmentsTotal != 0 {
			t.Errorf("%s: fake amendment counts %d", d.ID, d.AmendmentsTotal)
		}
		if d.ProgressPct != StageProgressPct(d.Stage) || d.ProgressPct == 0 {
			t.Errorf("%s: progress %v not derived from stage %s", d.ID, d.ProgressPct, d.Stage)
		}
	}
	if got := res.Dossiers[0].WhatsAdvancing; len(got) != 2 || got[0] != "1ère lecture (1ère assemblée saisie, AN)" {
		t.Errorf("steps = %q", got)
	}
	if len(res.Events) != 2 {
		t.Fatalf("expected 2 stage events, got %d", len(res.Events))
	}
	for _, e := range res.Events {
		if e.DossierTitle == "" || strings.HasPrefix(e.DossierID, "demo-") {
			t.Errorf("bad event %+v", e)
		}
	}
	if res.Events[0].Kind != EventSeance || res.Events[1].Kind != EventStage {
		t.Errorf("event kinds = %s, %s", res.Events[0].Kind, res.Events[1].Kind)
	}
}

func TestParseMultilineAndEntities(t *testing.T) {
	page := `<div class="an-bloc _style-dossier-legislatif" data-id="DLR5L17N9 / x">
  <a class="link _big" href="/dyn/17/dossiers/x">
    Protéger l&#8217;enfance &amp; renforcer l&rsquo;accès
    aux&nbsp;soins
  </a>
  <span class="_colored-primary _bold">En cours :
    Séance publique</span>
</div>`
	ds := parseDossiersHTML(page, "https://example.test")
	if len(ds) != 1 {
		t.Fatalf("got %d dossiers", len(ds))
	}
	if want := "Protéger l’enfance & renforcer l’accès aux soins"; ds[0].Title != want {
		t.Errorf("title = %q, want %q", ds[0].Title, want)
	}
	if ds[0].Stage != StageSeancePublique || !ds[0].ActiveInSeance {
		t.Errorf("stage = %s active=%v", ds[0].Stage, ds[0].ActiveInSeance)
	}
	if ds[0].DossierURL != "https://example.test/dyn/17/dossiers/x" {
		t.Errorf("url = %s", ds[0].DossierURL)
	}
}

func TestAmendmentProbesStopOnOfficial404(t *testing.T) {
	var hits int
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hits++
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
	})
	f := &Fetcher{Client: &http.Client{Transport: tr}, BaseURL: "https://www.assemblee-nationale.fr"}
	ds := []DossierLegislatif{{ID: "a", UID: "a"}, {ID: "b", UID: "b"}, {ID: "c", UID: "c"}}
	if am := f.fetchAmendments(context.Background(), ds); len(am) != 0 {
		t.Errorf("unexpected amendments")
	}
	if hits != 1 {
		t.Errorf("probes = %d, want 1", hits)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
