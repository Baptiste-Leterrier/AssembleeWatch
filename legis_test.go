package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nilMarker = `{"@xmlns:xsi":"http://www.w3.org/2001/XMLSchema-instance","@xsi:nil":"true"}`

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func organeJSON(id, abrev, couleur, debut string) string {
	return fmt.Sprintf(`{"organe":{"uid":%q,"codeType":"GP","libelle":"Groupe %s","libelleAbrege":%q,"couleurAssociee":%q,"viMoDe":{"dateDebut":%q,"dateFin":%s}}}`, id, abrev, abrev, couleur, debut, nilMarker)
}

func acteurJSON(uid, prenom, nom, gp string) string {
	return fmt.Sprintf(`{"acteur":{"uid":%q,"etatCivil":{"ident":{"civ":"Mme","prenom":%q,"nom":%q}},"mandats":{"mandat":[
		{"legislature":"17","typeOrgane":"ASSEMBLEE","dateDebut":"2024-07-18","dateFin":%s,"organes":{"organeRef":"PO838901"},"election":{"lieu":{"departement":"Paris","numCirco":"3"}}},
		{"legislature":"17","typeOrgane":"GP","dateDebut":"2024-07-19","dateFin":%s,"organes":{"organeRef":%q}},
		{"legislature":"17","typeOrgane":"COMPER","dateDebut":"2024-07-20","dateFin":%s,"organes":{"organeRef":"PO59051"}}]}}}`, uid, prenom, nom, nilMarker, nilMarker, gp, nilMarker)
}

func amdtJSON(uid, num, auteur, gp, cosign, date, sort, dispositif string) string {
	sortField := nilMarker
	etat := `{"etat":{"code":"AD","libelle":"A discuter"},"sousEtat":` + nilMarker + `}`
	if sort != "" {
		sortField = fmt.Sprintf("%q", sort)
		etat = fmt.Sprintf(`{"etat":{"code":"DI","libelle":"Discuté"},"sousEtat":{"code":"DI","libelle":%q}}`, sort)
	}
	if sort == "Irrecevable" {
		sortField = nilMarker
		etat = `{"etat":{"code":"IR","libelle":"Irrecevable 40"},"sousEtat":{"code":"C","libelle":"Charge"}}`
	}
	return fmt.Sprintf(`{"amendement":{"uid":%q,"identification":{"numeroLong":%q,"numeroOrdreDepot":%q},"examenRef":"EXANR5L17PO838901BTC1P0D1","texteLegislatifRef":"PRJLANR5L17B0001",
		"signataires":{"auteur":{"typeAuteur":"Député","acteurRef":%q,"groupePolitiqueRef":%q},"cosignataires":%s},
		"pointeurFragmentTexte":{"division":{"titre":"Article 3","articleAdditionnel":"false"}},
		"corps":{"contenuAuteur":{"dispositif":%q,"exposeSommaire":"<p>Expos&#233; sur la s&#233;curit&#233; routi&#232;re.</p>"}},
		"cycleDeVie":{"dateDepot":%q,"dateSort":"%sT21:15:00+01:00","sort":%s,"etatDesTraitements":%s}}}`,
		uid, num, num, auteur, gp, cosign, dispositif, date, date, sortField, etat)
}

// newLegisFixture builds three small archives in the real open-data layout
// and imports them offline.
func newLegisFixture(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	writeZip(t, filepath.Join(dir, "amo.zip"), map[string]string{
		"json/organe/PO1.json":     organeJSON("PO1", "AAA", "#C00D0D", "2024-07-18"),
		"json/organe/PO2.json":     organeJSON("PO2", "BBB", "#313567", "2024-07-18"),
		"json/organe/PO3.json":     organeJSON("PO3", "BBB", "#3367A7", "2025-10-01"), // same acronym, re-created
		"json/organe/PO59051.json": `{"organe":{"uid":"PO59051","codeType":"COMPER","libelle":"Commission des lois","libelleAbrege":"Lois","viMoDe":{"dateDebut":"1958-12-09","dateFin":null}}}`,
		"json/acteur/PA10.json":    acteurJSON("PA10", "Alice", "Martin", "PO1"),
		"json/acteur/PA20.json":    acteurJSON("PA20", "Bruno", "Lefèvre", "PO2"),
		"json/acteur/PA30.json":    acteurJSON("PA30", "Chloé", "Durand", "PO3"),
	})
	docJSON := func(uid, dossier string) string {
		return fmt.Sprintf(`{"document":{"uid":%q,"legislature":"17","dossierRef":%q}}`, uid, dossier)
	}
	writeZip(t, filepath.Join(dir, "dossiers.zip"), map[string]string{
		"json/document/PIONANR5L17B3305.json":   docJSON("PIONANR5L17B3305", "DLR5L17N2"),
		"json/document/RAPPANR5L17B3410.json":   docJSON("RAPPANR5L17B3410", "DLR5L17N2"),
		"json/document/PIONANR5L17BTC3410.json": docJSON("PIONANR5L17BTC3410", "DLR5L17N2"),
		"json/document/PRJLANR5L17B0033.json":   docJSON("PRJLANR5L17B0033", "DLR5L17N1"),
		"json/document/PRJLANR5L17BTA0500.json": docJSON("PRJLANR5L17BTA0500", "DLR5L17N1"), // adopted text: other numbering
		"json/document/PRJLSNR5S479B0600.json":  docJSON("PRJLSNR5S479B0600", "DLR5L17N1"),  // Senate
		"json/document/PIONANR5L17BTC2806.json": `{"document":{"uid":"PIONANR5L17BTC2806","dossierRef":null}}`,
		"json/dossierParlementaire/DLR5L17N1.json": `{"dossierParlementaire":{"uid":"DLR5L17N1","legislature":"17","titreDossier":{"titre":"Sécurité routière","titreChemin":"securite_routiere"},
			"procedureParlementaire":{"libelle":"Projet de loi ordinaire"},
			"actesLegislatifs":{"acteLegislatif":[{"codeActe":"AN1","actesLegislatifs":{"acteLegislatif":[
				{"codeActe":"AN1-DEPOT","dateActe":"2025-01-10T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Dépôt"}},
				{"codeActe":"AN1-COM","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-COM-FOND","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-COM-FOND-SAISIE","organeRef":"PO59051","dateActe":"2025-01-11T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Renvoi"}}}}}},
				{"codeActe":"AN1-DEBATS-DEC","dateActe":"2025-03-01T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Décision"},"statutConclusion":{"libelle":"adopté"}}]}},
			{"codeActe":"CMP","actesLegislatifs":{"acteLegislatif":[{"codeActe":"CMP-DEC","dateActe":"2025-04-01T00:00:00.000+02:00","libelleActe":{"nomCanonique":"Décision CMP"},"statutConclusion":{"libelle":"Accord"}}]}},
			{"codeActe":"PROM","actesLegislatifs":{"acteLegislatif":[{"codeActe":"PROM-PUB","dateActe":"2025-05-02T00:00:00.000+02:00","libelleActe":{"nomCanonique":"Promulgation"},"codeLoi":"2025-1","infoJO":{"urlLegifrance":"https://legifrance.example/1"}}]}}]}}}`,
		"json/dossierParlementaire/DLR5L17N2.json": `{"dossierParlementaire":{"uid":"DLR5L17N2","legislature":"17","titreDossier":{"titre":"Autre texte","titreChemin":"autre"},
			"procedureParlementaire":{"libelle":"Proposition de loi ordinaire"},
			"initiateur":{"acteurs":{"acteur":{"acteurRef":"PA20","mandatRef":"PM1"}}},
			"actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-DEPOT","dateActe":"2025-02-01T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Dépôt"}}}}}}}`,
		"json/dossierParlementaire/DLR5L16N9.json": `{"dossierParlementaire":{"uid":"DLR5L16N9","legislature":"16","titreDossier":{"titre":"Ancien"},"procedureParlementaire":{"libelle":"x"}}}`,
		// Motion of censure under article 49.2, rejected.
		"json/dossierParlementaire/DLR5L17N3.json": `{"dossierParlementaire":{"uid":"DLR5L17N3","legislature":"17","titreDossier":{"titre":"Motion de censure déposée en application de l'article 49, alinéa 2, de la Constitution par Mme Alice Martin et 57 de ses collègues"},
			"procedureParlementaire":{"libelle":"Engagement de la responsabilité gouvernementale"},
			"actesLegislatifs":{"acteLegislatif":{"codeActe":"AN21","actesLegislatifs":{"acteLegislatif":[
				{"codeActe":"AN21-MOTION","dateActe":"2025-02-02T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Motion de censure"},"actesLegislatifs":{"acteLegislatif":
					{"codeActe":"AN21-MOTION-VOTE","dateActe":"2025-02-04T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Décision sur une motion de censure"},"voteRefs":{"voteRef":"VTANR5L17V4"},"decision":{"fam_code":"TSORTMOT02","libelle":"Motion rejetée"}}}},
				{"codeActe":"AN21-DEBATS","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN21-DEBATS-SEANCE","dateActe":"2025-02-04T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Discussion en séance publique"}}}}]}}}}}`,
		// Discussed in the chamber, never voted (sitting ended): interrupted.
		"json/dossierParlementaire/DLR5L17N4.json": `{"dossierParlementaire":{"uid":"DLR5L17N4","legislature":"17","titreDossier":{"titre":"Abrogation"},
			"procedureParlementaire":{"libelle":"Proposition de loi ordinaire"},
			"actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1","actesLegislatifs":{"acteLegislatif":[
				{"codeActe":"AN1-DEPOT","dateActe":"2025-01-05T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Dépôt"}},
				{"codeActe":"AN1-COM","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-COM-FOND","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-COM-FOND-RAPPORT","dateActe":"2025-01-20T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Dépôt de rapport"}}}}}},
				{"codeActe":"AN1-DEBATS","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN1-DEBATS-SEANCE","dateActe":"2025-01-28T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Discussion en séance publique"}}}}]}}}}}`,
		// Motion dossier without its vote act: linked to the censure vote by date and author.
		"json/dossierParlementaire/DLR5L17N6.json": `{"dossierParlementaire":{"uid":"DLR5L17N6","legislature":"17","titreDossier":{"titre":"Motion de censure déposée en application de l'article 49, alinéa 2, de la Constitution par Mme Chloé Durand, M. Bruno Lefèvre et 40 de leurs collègues"},
			"procedureParlementaire":{"libelle":"Engagement de la responsabilité gouvernementale"},
			"actesLegislatifs":{"acteLegislatif":{"codeActe":"AN21","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN21-DEBATS","actesLegislatifs":{"acteLegislatif":{"codeActe":"AN21-DEBATS-SEANCE","dateActe":"2025-03-09T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Discussion en séance publique"}}}}}}}}}`,
		// Bill passed under article 49.3: the motion is rejected, the text is considered adopted.
		"json/dossierParlementaire/DLR5L17N5.json": `{"dossierParlementaire":{"uid":"DLR5L17N5","legislature":"17","titreDossier":{"titre":"Budget"},
			"procedureParlementaire":{"libelle":"Projet de loi de finances de l'année"},
			"actesLegislatifs":{"acteLegislatif":{"codeActe":"ANNLEC","actesLegislatifs":{"acteLegislatif":[
				{"codeActe":"ANNLEC-DEPOT","dateActe":"2025-03-01T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Dépôt"}},
				{"codeActe":"ANNLEC-DGVT","dateActe":"2025-03-07T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Engagement"},"actesLegislatifs":{"acteLegislatif":
					{"codeActe":"ANNLEC-MOTION","dateActe":"2025-03-08T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Motion de censure"},"actesLegislatifs":{"acteLegislatif":
						{"codeActe":"ANNLEC-MOTION-VOTE","dateActe":"2025-03-10T00:00:00.000+01:00","libelleActe":{"nomCanonique":"Décision sur une motion de censure"},"voteRefs":{"voteRef":"VTANR5L17V5"},"decision":{"libelle":"Motion rejetée"}}}}}}]}}}}}`,
	})
	cos := func(ids ...string) string {
		b, _ := json.Marshal(map[string]any{"acteurRef": ids})
		return string(b)
	}
	writeZip(t, filepath.Join(dir, "amendements.zip"), map[string]string{
		"json/DLR5L17N1/PRJ/A1.json": amdtJSON("A1", "1", "PA10", "PO1", cos("PA20", "PA30"), "2025-02-03", "Adopté", "Substituer aux mots « trois ans » les mots « cinq ans »."),
		"json/DLR5L17N1/PRJ/A2.json": amdtJSON("A2", "2", "PA10", "PO1", nilMarker, "2025-02-03", "Rejeté", "Supprimer cet article."),
		"json/DLR5L17N1/PRJ/A3.json": amdtJSON("A3", "3", "PA20", "PO2", cos("PA10"), "2025-02-04", "Rejeté", "Après l’alinéa 2, insérer l’alinéa suivant : « Un décret fixe les modalités. »"),
		"json/DLR5L17N1/PRJ/A4.json": amdtJSON("A4", "4", "PA30", "PO3", nilMarker, "2025-03-05", "Irrecevable", ""),
		"json/DLR5L17N1/PRJ/A5.json": amdtJSON("A5", "5", "PA30", "PO3", nilMarker, "2025-03-06", "", "Le Gouvernement remet au Parlement un rapport sur la sécurité routière."),
	})

	vote := func(ref, deleg string) string {
		return fmt.Sprintf(`{"acteurRef":%q,"mandatRef":"PM","parDelegation":%q}`, ref, deleg)
	}
	scrutin := func(num, date, typ, pours, contres, abst, nonVot string) string {
		list := func(v string) string {
			if v == "" {
				return "null"
			}
			return `{"votant":[` + v + `]}`
		}
		return fmt.Sprintf(`{"scrutin":{"uid":"VTANR5L17V%s","numero":%q,"dateScrutin":%q,"typeVote":{"codeTypeVote":%q},"sort":{"code":"adopté"},"titre":"t","objet":{"dossierLegislatif":{"dossierRef":"DLR5L17N1"}},
			"ventilationVotes":{"organe":{"groupes":{"groupe":[{"organeRef":"PO1","vote":{"decompteNominatif":{"pours":%s,"contres":%s,"abstentions":%s,"nonVotants":%s}}}]}}}}}`,
			num, num, date, typ, list(pours), list(contres), list(abst), list(nonVot))
	}
	writeZip(t, filepath.Join(dir, "scrutins.zip"), map[string]string{
		// week 2025-W06: PA10 votes, PA20 by delegation, PA30 presides
		"json/VTANR5L17V1.json": scrutin("1", "2025-02-03", "SPO", vote("PA10", "false"), vote("PA20", "true"), "", vote("PA30", "false")),
		// motion of censure: ignored
		"json/VTANR5L17V2.json": scrutin("2", "2025-02-04", "MOC", vote("PA10", "false")+","+vote("PA30", "false"), "", "", ""),
		// week 2025-W11: PA10 abstains, nobody else votes
		"json/VTANR5L17V3.json": scrutin("3", "2025-03-10", "SPO", "", "", vote("PA10", "false"), ""),
		// censure votes linked from the dossiers above
		"json/VTANR5L17V4.json": `{"scrutin":{"uid":"VTANR5L17V4","numero":"4","dateScrutin":"2025-02-04","typeVote":{"codeTypeVote":"MOC"},"sort":{"code":"rejeté"},
			"titre":"la motion de censure déposée en application de l'article 49, alinéa 2, de la Constitution, par Mme Alice Martin et 57 députés.","objet":{"dossierLegislatif":null},
			"syntheseVote":{"nombreVotants":"190","nbrSuffragesRequis":"289","decompte":{"pour":"190","contre":"0","abstentions":"0"}},
			"ventilationVotes":{"organe":{"groupes":{"groupe":{"organeRef":"PO1","vote":{"decompteNominatif":{"pours":{"votant":` + vote("PA10", "false") + `},"contres":null,"abstentions":null,"nonVotants":null}}}}}}}}`,
		"json/VTANR5L17V6.json": `{"scrutin":{"uid":"VTANR5L17V6","numero":"6","dateScrutin":"2025-03-10","typeVote":{"codeTypeVote":"MOC"},"sort":{"code":"rejeté"},
			"titre":"la motion de censure déposée en application de l'article 49, alinéa 2, de la Constitution, par Mme Chloé Durand, M. Bruno Lefèvre et 40 députés.","objet":{"dossierLegislatif":null},
			"syntheseVote":{"nombreVotants":"100","nbrSuffragesRequis":"289","decompte":{"pour":"100","contre":"0","abstentions":"0"}}}}`,
		"json/VTANR5L17V5.json": `{"scrutin":{"uid":"VTANR5L17V5","numero":"5","dateScrutin":"2025-03-10","typeVote":{"codeTypeVote":"MOC"},"sort":{"code":"rejeté"},
			"titre":"la motion de censure déposée en application de l'article 49, alinéa 3, de la Constitution, par M. Bruno Lefèvre et 60 députés.","objet":{"dossierLegislatif":null},
			"syntheseVote":{"nombreVotants":"250","nbrSuffragesRequis":"289","decompte":{"pour":"250","contre":"0","abstentions":"0"}}}}`,
	})

	store, err := OpenStore(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	im := NewImporter(store, dir)
	im.Offline = true
	if err := im.Run(context.Background(), true); err != nil {
		t.Fatalf("import: %v", err)
	}
	srv := NewServer(store, NewFetcher())
	srv.importer = im
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: HTTP %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func TestLegisImportAndOverview(t *testing.T) {
	srv, ts := newLegisFixture(t)
	counts, _ := srv.store.LegisCounts()
	// The 16e-legislature dossier is kept (continued dossiers are referenced by 17e amendments).
	if counts["amdts"] != 5 || counts["textes"] != 7 || counts["acteurs"] != 3 {
		t.Fatalf("counts = %v", counts)
	}
	var ov struct {
		Metrics Metrics        `json:"metrics"`
		Textes  map[string]int `json:"textes"`
	}
	getJSON(t, ts.URL+"/api/legis/overview", &ov)
	m := ov.Metrics
	if m.N != 5 || m.Adoptes != 1 || m.Rejetes != 2 || m.Irrecevables != 1 || m.EnCours != 1 {
		t.Errorf("metrics = %+v", m)
	}
	if m.TauxSucces < 33.3 || m.TauxSucces > 33.4 {
		t.Errorf("taux succès = %v, want 33.3", m.TauxSucces)
	}
	if m.MotsAjoutesAdo != 2 || m.MotsSupprimesAdo != 2 || m.SupprTotales != 1 || m.Rapports != 1 {
		t.Errorf("diff metrics = %+v", m)
	}
	// N16N9 has no act (en cours); N2 never examined; N4 interrupted; N5 adopted
	// under 49.3; N3 is a censure dossier, not counted among texts voted.
	if ov.Textes["promulgue"] != 1 || ov.Textes["en_cours"] != 1 || ov.Textes["non_examine"] != 1 || ov.Textes["interrompu"] != 1 ||
		ov.Textes["adopte"] != 1 || ov.Textes["censure_rejetee"] != 2 || ov.Textes["votes_an"] != 2 {
		t.Errorf("textes = %v", ov.Textes)
	}
}

func TestLegisGroupesMergeAcronyms(t *testing.T) {
	_, ts := newLegisFixture(t)
	var g struct {
		Groupes []GroupRow                `json:"groupes"`
		Cross   map[string]map[string]int `json:"cosignatures_croisees"`
	}
	getJSON(t, ts.URL+"/api/legis/groupes", &g)
	if len(g.Groupes) != 2 {
		t.Fatalf("groups = %+v (BBB must be merged across organ ids)", g.Groupes)
	}
	by := map[string]GroupRow{}
	for _, x := range g.Groupes {
		by[x.Abrev] = x
	}
	if by["BBB"].N != 3 || by["BBB"].Auteurs != 2 || by["BBB"].Couleur != "#3367A7" {
		t.Errorf("BBB = %+v (latest colour expected)", by["BBB"])
	}
	if by["AAA"].N != 2 || by["AAA"].TauxSucces != 50 {
		t.Errorf("AAA = %+v", by["AAA"])
	}
	// A1 (AAA) cosigned by PA20 and PA30 (both BBB); A3 (BBB) cosigned by PA10 (AAA).
	if g.Cross["AAA"]["BBB"] != 2 || g.Cross["BBB"]["AAA"] != 1 {
		t.Errorf("cross = %v", g.Cross)
	}
}

func TestLegisDeputesAndProfile(t *testing.T) {
	_, ts := newLegisFixture(t)
	var d struct {
		Deputes []DeputeRow `json:"deputes"`
		Total   int         `json:"total"`
	}
	getJSON(t, ts.URL+"/api/legis/deputes?sort=n", &d)
	if d.Total != 3 || d.Deputes[0].Nom != "Alice Martin" || d.Deputes[0].N != 2 {
		t.Fatalf("deputes = %+v", d)
	}
	if d.Deputes[0].Cosigne != 1 {
		t.Errorf("Alice cosigned = %d, want 1", d.Deputes[0].Cosigne)
	}
	getJSON(t, ts.URL+"/api/legis/deputes?groupe=BBB&sort=nom&order=asc", &d)
	if d.Total != 2 || d.Deputes[0].Nom != "Chloé Durand" { // sorted by surname
		t.Errorf("filtered = %+v", d.Deputes)
	}
	var p struct {
		Metrics  Metrics `json:"metrics"`
		Rang     int     `json:"rang"`
		Partners []struct {
			Nom string `json:"nom"`
			N   int    `json:"n"`
		} `json:"partenaires"`
		Groupe struct {
			Auteurs int `json:"auteurs"`
		} `json:"groupe"`
	}
	getJSON(t, ts.URL+"/api/legis/deputes/PA10", &p)
	if p.Metrics.N != 2 || p.Rang != 1 || len(p.Partners) != 2 || p.Groupe.Auteurs != 1 {
		t.Errorf("profile = %+v", p)
	}
	resp, _ := http.Get(ts.URL + "/api/legis/deputes/PA999")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown deputy status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestLegisFiltersAndSearch(t *testing.T) {
	_, ts := newLegisFixture(t)
	var a struct {
		Amendements []map[string]any `json:"amendements"`
		Total       int              `json:"total"`
	}
	// Full-text search is diacritics-insensitive and spans dispositif + exposé.
	getJSON(t, ts.URL+"/api/legis/amendements?q=securite%20routi", &a)
	if a.Total != 5 {
		t.Errorf("q=securite routi total = %d, want 5 (exposé matches all)", a.Total)
	}
	getJSON(t, ts.URL+"/api/legis/amendements?q=decret", &a)
	if a.Total != 1 || a.Amendements[0]["uid"] != "A3" {
		t.Errorf("q=decret = %+v", a)
	}
	getJSON(t, ts.URL+"/api/legis/amendements?from=2025-03-01&to=2025-03-31", &a)
	if a.Total != 2 {
		t.Errorf("date range total = %d", a.Total)
	}
	getJSON(t, ts.URL+"/api/legis/amendements?operation=substitution&statut=adopte", &a)
	if a.Total != 1 || a.Amendements[0]["avant"] != "trois ans" || a.Amendements[0]["apres"] != "cinq ans" {
		t.Errorf("substitution = %+v", a.Amendements)
	}
	for _, bad := range []string{"from=2025-1-1", "lieu=x", "depute=abc"} {
		resp, _ := http.Get(ts.URL + "/api/legis/amendements?" + bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestLegisTexteNumero(t *testing.T) {
	srv, ts := newLegisFixture(t)
	for q, want := range map[string]string{
		"3305": "DLR5L17N2", "n° 3305": "DLR5L17N2", "N°3305": "DLR5L17N2", "Proposition de loi, n° 3305": "DLR5L17N2",
		"no 3410": "DLR5L17N2", "33": "DLR5L17N1", "0033": "DLR5L17N1", "2025-1": "DLR5L17N1",
		"n° 330": "", "500": "", "600": "", "2806": "", "loi n° 2025-1": "",
	} {
		var tx struct {
			Textes []map[string]any `json:"textes"`
			Total  int              `json:"total"`
		}
		getJSON(t, ts.URL+"/api/legis/textes?q="+url.QueryEscape(q), &tx)
		switch {
		case want == "" && tx.Total != 0:
			t.Errorf("q=%q: %+v, want nothing", q, tx.Textes)
		case want != "" && (tx.Total != 1 || tx.Textes[0]["id"] != want):
			t.Errorf("q=%q: %+v, want %s", q, tx.Textes, want)
		case q == "no 3410" && tx.Textes[0]["numero"] != "3305":
			t.Errorf("numero = %v, want the bill's", tx.Textes[0]["numero"])
		}
	}
	// A database from before the numbers: od_textes is dropped at startup and
	// must be refilled although the archives are unchanged.
	if _, err := srv.store.db.Exec(`ALTER TABLE od_textes DROP COLUMN numeros`); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.migrateLegis(); err != nil {
		t.Fatal(err)
	}
	if err := srv.importer.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if c, _ := srv.store.LegisCounts(); c["textes"] != 7 {
		t.Errorf("after migration: %v", c)
	}
}

func TestLegisTextesAndTemps(t *testing.T) {
	_, ts := newLegisFixture(t)
	var tx struct {
		Textes []map[string]any `json:"textes"`
		Total  int              `json:"total"`
	}
	getJSON(t, ts.URL+"/api/legis/textes?q=securite", &tx)
	if tx.Total != 1 || tx.Textes[0]["statut"] != "promulgue" || tx.Textes[0]["amendements"].(float64) != 5 {
		t.Fatalf("textes = %+v", tx)
	}
	var d struct {
		Votes []map[string]any `json:"votes"`
	}
	getJSON(t, ts.URL+"/api/legis/textes/DLR5L17N1", &d)
	if len(d.Votes) != 2 || d.Votes[0]["chambre"] != "AN" || d.Votes[1]["chambre"] != "CMP" {
		t.Errorf("votes = %+v", d.Votes)
	}
	var tm struct {
		Quotidien []SeriesPoint `json:"quotidien"`
		Heures    []struct {
			Heure   string `json:"heure"`
			Adoptes int    `json:"adoptes"`
		} `json:"heures_decision"`
		MoisAnnee map[string]map[string]int `json:"mois_annee"`
	}
	getJSON(t, ts.URL+"/api/legis/temps", &tm)
	if len(tm.Quotidien) != 4 || tm.MoisAnnee["02"]["2025"] != 3 {
		t.Errorf("temps = %+v", tm)
	}
	if len(tm.Heures) != 1 || tm.Heures[0].Heure != "21" {
		t.Errorf("heures = %+v", tm.Heures)
	}
}

func TestLegisCacheInvalidation(t *testing.T) {
	srv, ts := newLegisFixture(t)
	get := func() string {
		resp, err := http.Get(ts.URL + "/api/legis/overview")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("X-Cache")
	}
	if get() != "" || get() != "hit" {
		t.Error("second request should be served from cache")
	}
	srv.InvalidateLegisCache()
	if get() != "" {
		t.Error("cache not invalidated")
	}
}

func TestCensuresAndIdleStatuses(t *testing.T) {
	_, ts := newLegisFixture(t)
	var c struct {
		Censures []Censure `json:"censures"`
		Total    int       `json:"total"`
		Adoptees int       `json:"adoptees"`
	}
	getJSON(t, ts.URL+"/api/legis/censures", &c)
	by := map[int64]Censure{}
	for _, m := range c.Censures {
		by[m.Scrutin] = m
	}
	m4, m5 := by[4], by[5]
	if m4.Article != "49-2" || m4.Adoptee || m4.Pour != 190 || m4.Requis != 289 || m4.DossierID != "DLR5L17N3" || m4.DateDepot != "2025-02-02" ||
		m4.Signataires != 58 || m4.Auteurs != "Mme Alice Martin et 57 députés" || len(m4.ParGroupe) != 1 || m4.ParGroupe[0].N != 1 {
		t.Errorf("motion 4 = %+v", m4)
	}
	if m5.Article != "49-3" || m5.DossierID != "DLR5L17N5" || m5.Dossier != "Budget" {
		t.Errorf("motion 5 = %+v", m5)
	}
	if m6 := by[6]; m6.DossierID != "DLR5L17N6" || m6.Article != "49-2" || m6.Signataires != 42 {
		t.Errorf("orphan motion 6 = %+v", m6)
	}
	statut := func(id string) (string, []map[string]any) {
		var d struct {
			Texte map[string]any   `json:"texte"`
			Votes []map[string]any `json:"votes"`
		}
		getJSON(t, ts.URL+"/api/legis/textes/"+id, &d)
		return d.Texte["statut"].(string), d.Votes
	}
	if st, v := statut("DLR5L17N3"); st != "censure_rejetee" || len(v) != 1 || v[0]["decision"] != "Motion de censure rejetée" {
		t.Errorf("censure dossier = %s %+v", st, v)
	}
	if st, v := statut("DLR5L17N5"); st != "adopte" || len(v) != 1 || v[0]["adopte"] != true {
		t.Errorf("49.3 bill = %s %+v", st, v)
	}
	if st, v := statut("DLR5L17N6"); st != "censure_rejetee" || len(v) != 1 {
		t.Errorf("orphan censure dossier = %s %+v", st, v)
	}
	if st, _ := statut("DLR5L17N4"); st != "interrompu" {
		t.Errorf("interrupted bill = %s", st)
	}
	if st, _ := statut("DLR5L17N2"); st != "non_examine" {
		t.Errorf("never examined = %s", st)
	}
}

func TestRefineStatutTimeline(t *testing.T) {
	defer func(f func() time.Time) { statusNow = f }(statusNow)
	statusNow = func() time.Time { return time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC) }
	base := odTexte{Statut: "en_cours", DateDepot: "2025-01-01", DateMaj: "2025-02-20"}
	cases := []struct {
		name               string
		t                  odTexte
		proc               string
		examined, reported bool
		seance, want       string
	}{
		{"recent sitting", base, "Proposition de loi ordinaire", true, false, "2025-02-20", "en_cours"},
		{"young deposit", base, "Proposition de loi ordinaire", false, false, "", "en_cours"},
		{"dormant", odTexte{Statut: "en_cours", DateDepot: "2023-01-01", DateMaj: "2023-06-01"}, "Projet de loi ordinaire", true, false, "", "en_sommeil"},
		{"report", base, "Rapport d'information sans mission", false, true, "", "publie"},
		{"inquiry open", base, "Commission d'enquête", true, false, "", "en_cours"},
		{"inquiry done", base, "Commission d'enquête", true, true, "", "publie"},
		{"adopted stays", odTexte{Statut: "adopte", DateMaj: "2020-01-01"}, "Projet de loi ordinaire", true, false, "", "adopte"},
		{"engagement without motion", base, "Engagement de la responsabilité gouvernementale", true, false, "", "clos"},
	}
	for _, c := range cases {
		censure := strings.HasPrefix(c.proc, "Engagement")
		if got := refineStatut(c.t, c.proc, censure, c.examined, c.reported, c.seance); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
