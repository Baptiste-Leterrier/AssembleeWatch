package main

import (
	"net/http"
	"testing"
)

func TestCharChangeAndCosmetic(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"Substituer aux mots « trois ans » les mots « cinq ans ».", 5},
		{"À l'alinéa 2, remplacer le mot « décret » par le mot « décrets ».", 1},
		{"Après l'alinéa 2, insérer l'alinéa suivant : « Un décret fixe les modalités. »", 29},
		{"Supprimer cet article.", -1},
		{"Après le mot « public », insérer une virgule.", 1},
	}
	for _, c := range cases {
		if got := CharChange(c.text); got != c.want {
			t.Errorf("CharChange(%q) = %d, want %d", c.text, got, c.want)
		}
	}
	full := AnalyzeDispositif("Supprimer cet article.", false)
	if IsCosmetic("", -1, full) {
		t.Error("deleting an article is not cosmetic")
	}
	if !IsCosmetic("Amendement rédactionnel.", 40, DispositifDiff{}) || !IsCosmetic("Correction d'une erreur matérielle.", -1, DispositifDiff{}) || !IsCosmetic("", 2, DispositifDiff{}) {
		t.Error("cosmetic amendments not detected")
	}
	if IsCosmetic("Cet amendement renforce les sanctions.", 25, DispositifDiff{}) || IsCosmetic("Coordination des politiques de santé.", 25, DispositifDiff{}) {
		t.Error("substantive amendment flagged as cosmetic")
	}
	if amendmentWeight("substitution", 0, 0, false, true, false) != 0 || amendmentWeight("rapport", 50, 0, false, false, false) != .25 ||
		amendmentWeight("suppression", 0, 0, true, false, false) != 1.5 || amendmentWeight("insertion", 1e6, 0, false, false, true) != 1 {
		t.Error("amendment weights")
	}
}

func TestScoresAndAPIv1(t *testing.T) {
	srv, ts := newLegisFixture(t)
	if srv.store.ScoresStale() {
		t.Fatal("scores must be computed by the import")
	}
	var list struct {
		ScoreVersion string     `json:"score_version"`
		Deputes      []DeputeV1 `json:"deputes"`
	}
	getJSON(t, ts.URL+"/api/v1/deputes", &list)
	if list.ScoreVersion != ScoreVersion || len(list.Deputes) != 3 {
		t.Fatalf("deputes: %+v", list)
	}
	by := map[string]DeputeV1{}
	for _, d := range list.Deputes {
		by[d.ID] = d
		if len(d.Composantes) != 4 || d.IVP < 0 || d.IVP > 100 || !d.Evaluable || d.Rang < 1 {
			t.Fatalf("%s: %+v", d.ID, d)
		}
	}
	a, b, c := by["PA10"].Stats, by["PA20"].Stats, by["PA30"].Stats
	// Amendments: PA10 A1 adopted (5 characters, substantive) + A2 rejected.
	if a.Amendements != 2 || a.Adoptes != 1 || a.AdoptesSubstantiels != 1 || a.Signes != 5 || a.Mesures != 1 {
		t.Fatalf("PA10 amendments: %+v", a)
	}
	// Bill: PA20 first-signed DLR5L17N2 (not adopted).
	if b.PPLDeposees != 1 || b.PPLAdoptees != 0 || by["PA20"].Composantes[1].Valeur != 0 {
		t.Fatalf("PA20 bills: %+v", b)
	}
	// Votes: motion of censure ignored, delegation is not presence, presiding is.
	if a.Scrutins != 2 || a.VotesPersonnels != 2 || a.Semaines != 2 || a.SemainesPresentes != 2 {
		t.Fatalf("PA10 votes: %+v", a)
	}
	if b.Scrutins != 2 || b.VotesDelegues != 1 || b.SemainesPresentes != 0 {
		t.Fatalf("PA20 votes: %+v", b)
	}
	if c.Scrutins != 1 || c.Semaines != 2 || c.SemainesPresentes != 1 {
		t.Fatalf("PA30 votes: %+v", c)
	}
	// Topics: the "Lois" committee in charge of DLR5L17N1.
	if a.Themes != 1 || len(a.ThemesDetail) != 1 || a.ThemesDetail[0].Key != "Lois" || a.Dossiers != 1 {
		t.Fatalf("PA10 topics: %+v", a)
	}
	if by["PA10"].Commission != "Lois" || by["PA10"].Rang != 1 {
		t.Fatalf("PA10 identity/rank: %+v", by["PA10"])
	}

	var one DeputeV1
	getJSON(t, ts.URL+"/api/v1/deputes/PA10", &one)
	if one.ID != "PA10" || len(one.Mandats) != 1 || one.Mandats[0].Debut != "2024-07-18" {
		t.Fatalf("depute detail: %+v", one)
	}
	var rec struct{ Amendements []AmendementV1 }
	getJSON(t, ts.URL+"/api/v1/amendements/recents?limit=2", &rec)
	if len(rec.Amendements) != 2 || rec.Amendements[0].Date < rec.Amendements[1].Date || rec.Amendements[0].DeputeID == "" {
		t.Fatalf("recents: %+v", rec)
	}
	var meth map[string]any
	getJSON(t, ts.URL+"/api/v1/score/methode", &meth)
	if meth["version"] != ScoreVersion {
		t.Fatalf("methode: %v", meth)
	}

	// Conditional GET.
	resp, err := http.Get(ts.URL + "/api/v1/deputes")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/deputes", nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp.Header.Get("ETag") == "" || resp2.StatusCode != http.StatusNotModified {
		t.Fatalf("ETag %q → %d", resp.Header.Get("ETag"), resp2.StatusCode)
	}
	if r, _ := http.Get(ts.URL + "/api/v1/deputes/PA999"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown deputy: %d", r.StatusCode)
	}
}
