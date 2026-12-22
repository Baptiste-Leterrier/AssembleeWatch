package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// siteBlock mirrors the markup of /dyn/17/dossiers.
func siteBlock(uid, logo, chemin, titre, typ, depot, num, statut, texte string) string {
	link := ""
	if texte != "" {
		link = `<a class="button" href="https://www.assemblee-nationale.fr/dyn/17/textes/` + texte + `">Voir le texte associé</a>`
	}
	return fmt.Sprintf(`<div class="an-bloc _style-dossier-legislatif
      " data-id="%s / Bloc de style 'dossier-legislatif'">
      <img src="/assets/images/logos/logo_%s.webp" alt=""><a class="link _big" href="/dyn/17/dossiers/%s">%s</a>
      <div><span class="_bold">%s</span></div>
      <div><span>Dépôt à l'Assemblée nationale le %s (%s <span class="_bold">n°%s</span>)</span></div>
      <div><span class="_colored-primary _bold">%s</span></div>%s</div>`, uid, logo, chemin, titre, typ, depot, typ, num, statut, link)
}

func TestParseSiteDossiers(t *testing.T) {
	page := siteBlock("DLR5L17N100", "an", "a", "L&#039;eau", "Proposition de loi", "mardi 1er décembre 2026", "3674", "En cours : 1ère lecture (1ère assemblée saisie), Renvoi en commission au fond", "l17b3674_proposition-loi") +
		siteBlock("DLR5L17N101", "sn", "b", "Sénat", "Proposition de loi organique", "lundi 17 août 2026", "66", "Loi promulguée", "") +
		siteBlock("DLR5L16N5", "an", "c", "Ancien", "Proposition de loi", "lundi 17 août 2026", "1", "En cours : x", "")
	l := parseSiteDossiers(page, "https://an.example")
	if len(l) != 2 {
		t.Fatalf("got %+v", l)
	}
	a, b := l[0], l[1]
	if a.Titre != "L'eau" || a.URL != "https://an.example/dyn/17/dossiers/a" || a.Procedure != "Proposition de loi ordinaire" || a.Type != "PPL" ||
		a.DateDepot != "2026-12-01" || a.Numero != "3674" || a.Statut != "en_cours" || a.Etape != StageCommission {
		t.Errorf("a = %+v", a)
	}
	// 66 is the Senate's number, not an Assemblée one.
	if b.Numero != "" || b.DateDepot != "2026-08-17" || b.Statut != "promulgue" || b.Procedure != "Projet ou proposition de loi organique" {
		t.Errorf("b = %+v", b)
	}
}

func TestFillFromSite(t *testing.T) {
	srv, ts := newLegisFixture(t)
	im := srv.importer
	old := siteDelay
	siteDelay = time.Millisecond
	t.Cleanup(func() { siteDelay = old })
	stage, pages, broken := "En cours : 1ère lecture, Renvoi en commission au fond", 0, false
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		if broken {
			fmt.Fprint(w, "<html>refonte</html>")
			return
		}
		if r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, siteBlock("DLR5L17N900", "an", "neuf", "Texte neuf", "Proposition de loi", "vendredi 18 décembre 2026", "3674", stage, ""))
		}
		fmt.Fprint(w, siteBlock("DLR5L17N2", "an", "autre", "Titre du site", "Proposition de loi", "samedi 1 février 2025", "3305", stage, ""))
	}))
	t.Cleanup(site.Close)
	im.SiteURL = site.URL
	im.OnImported = func() {
		srv.InvalidateLegisCache()
		if pages > 0 && srv.store.SourceStatus().Site.Verifie == "" {
			t.Error("browsers reload the status before the check is recorded")
		}
	}
	fill := func() int {
		t.Helper()
		im.Offline = false
		defer func() { im.Offline = true }()
		n, err := im.FillFromSite(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	search := func(q string) []map[string]any {
		t.Helper()
		var tx struct {
			Textes []map[string]any `json:"textes"`
		}
		getJSON(t, ts.URL+"/api/legis/textes?q="+q, &tx)
		return tx.Textes
	}

	if n := fill(); n != 1 || pages != 2 {
		t.Fatalf("first fill: %d rows, %d pages", n, pages)
	}
	if l := search("3674"); len(l) != 1 || l[0]["id"] != "DLR5L17N900" || l[0]["source"] != "site" {
		t.Errorf("site text not found: %+v", l)
	}
	if l := search("3305"); len(l) != 1 || l[0]["titre"] != "Autre texte" || l[0]["source"] != "" {
		t.Errorf("archive row overwritten: %+v", l)
	}
	if n := fill(); n != 0 {
		t.Errorf("unchanged list: %d rows", n)
	}
	stage = "En cours : 1ère lecture, Discussion en séance publique"
	if n := fill(); n != 1 || search("3674")[0]["etape"] != StageSeancePublique {
		t.Errorf("stage change not saved (%d)", n)
	}

	// Site rows survive a re-import of the same, older archives…
	if err := im.Run(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(search("3674")) != 1 {
		t.Error("site text lost by the import")
	}
	// …and give way to the archive's record once it is published.
	w, err := srv.store.beginLegisImport()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.texte(odTexte{ID: "DLR5L17N900", Titre: "Texte neuf officiel", DateDepot: "2026-12-18", Numeros: []string{"3674"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	var titre, source string
	srv.store.db.QueryRow(`SELECT titre, source FROM od_textes WHERE id = 'DLR5L17N900'`).Scan(&titre, &source)
	if titre != "Texte neuf officiel" || source != "" || srv.store.SourceStatus().Site.Textes != 0 {
		t.Errorf("site row not replaced: %q %q", titre, source)
	}

	// A redesigned page is reported, without losing anything.
	broken = true
	im.Offline = false
	if _, err := im.FillFromSite(context.Background()); err == nil || !strings.Contains(srv.store.SourceStatus().Site.Erreur, "aucun dossier") {
		t.Errorf("err = %v, status = %+v", err, srv.store.SourceStatus())
	}
}

// A failed check must not look like a successful one: that is what tells an
// app problem from a frozen source.
func TestSourceStatusChecked(t *testing.T) {
	im, fa, _ := newDownloadFixture(t)
	if _, _, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil {
		t.Fatal(err)
	}
	f := im.Store.SourceStatus().Fichiers["amendements"]
	if f.Date != fa.mod.UTC().Format(time.RFC3339) || f.Verifie == "" {
		t.Fatalf("after download: %+v", f)
	}
	im.Store.SetMeta("od_checked_amendements", "old")
	if _, _, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil { // 304
		t.Fatal(err)
	}
	if v := im.Store.SourceStatus().Fichiers["amendements"].Verifie; v == "old" {
		t.Error("a 304 is a successful check")
	}
	im.Store.SetMeta("od_checked_amendements", "old")
	im.BaseURL = "http://127.0.0.1:1"
	if _, _, err := im.download(context.Background(), "amendements", "/a.zip"); err != nil { // cached copy kept
		t.Fatal(err)
	}
	if v := im.Store.SourceStatus().Fichiers["amendements"].Verifie; v != "old" {
		t.Error("an unreachable server is not a successful check")
	}
}
