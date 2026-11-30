package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func testArticle() *DocArticle {
	return &DocArticle{Cle: "2", Titre: "Article 2", Alineas: []DocAlinea{
		{N: 1, Texte: "Le titre VII du livre II du code du cinéma est complété par un chapitre II ainsi rédigé :"},
		{N: 2, Texte: "« Chapitre II", Titre: true},
		{N: 3, Texte: "« Art. L. 272-1. – Lorsque l’éditeur cesse l’exploitation, il en informe le public."},
		{N: 4, Texte: "« Le délai est de trois ans à compter de la cessation."},
		{N: 5, Texte: "« À cette fin, l’éditeur transmet les éléments nécessaires au fonctionnement du jeu vidéo, afin de lui permettre de le mettre à disposition du public."},
	}}
}

func render(d AmdtDiff) string {
	var b strings.Builder
	for _, s := range d.Segs {
		switch s.T {
		case "del":
			b.WriteString("[-" + s.S + "-]")
		case "ins":
			b.WriteString("{+" + s.S + "+}")
		default:
			b.WriteString(s.S)
		}
	}
	return b.String()
}

func TestApplyDispositif(t *testing.T) {
	cases := []struct {
		name, disp string
		pointer    int
		etat       string
		want       []string // "type@alinea:render"
	}{
		{"insert after word", "À l’alinéa 5, après le mot :\n« vidéo »,\ninsérer les mots :\n« , à l’exclusion de toute donnée à caractère personnel ».", 5, "ok",
			[]string{"modif@5:« À cette fin, l’éditeur transmet les éléments nécessaires au fonctionnement du jeu vidéo{+, à l’exclusion de toute donnée à caractère personnel+}, afin de lui permettre de le mettre à disposition du public."}},
		{"substitution", "À l’alinéa 4, substituer au mot :\n« trois »\nle mot :\n« cinq ».", 4, "ok",
			[]string{"modif@4:« Le délai est de [-trois-]{+cinq+} ans à compter de la cessation."}},
		{"remove words, pointer only", "Supprimer les mots :\n« à compter de la cessation ».", 4, "ok",
			[]string{"modif@4:« Le délai est de trois ans[- à compter de la cessation-]."}},
		{"two operations", "À l’alinéa 3, substituer aux mots : « cesse l'exploitation » les mots : « met fin à l’exploitation » et après le mot : « informe », insérer les mots : « sans délai ».", 0, "ok",
			[]string{"modif@3:« Art. L. 272-1. – Lorsque l’éditeur [-cesse l’exploitation-]{+met fin à l’exploitation+}, il en informe{+ sans délai+} le public."}},
		{"complete alinea", "Compléter l’alinéa 4 par les mots : « , prorogeable une fois ».", 0, "ok",
			[]string{"modif@4:« Le délai est de trois ans à compter de la cessation{+, prorogeable une fois+}."}},
		{"rewrite alinea", "Rédiger ainsi l’alinéa 4 :\n« Le délai est fixé par décret. »", 4, "ok",
			[]string{"modif@4:[-« Le délai est de trois ans à compter de la cessation.-]{+Le délai est fixé par décret.+}"}},
		{"delete alineas", "Supprimer les alinéas 4 et 5.", 4, "ok", []string{"suppr@4:", "suppr@5:"}},
		{"insert alinea", "Après l’alinéa 3, insérer l’alinéa suivant :\n« Un décret précise les modalités. »", 3, "ok", []string{"ajout@3:"}},
		{"roman clauses", "I. – À l’alinéa 4, substituer au mot : « trois » le mot : « deux ».\nII. – Supprimer l’alinéa 5.", 4, "ok",
			[]string{"modif@4:« Le délai est de [-trois-]{+deux+} ans à compter de la cessation.", "suppr@5:"}},
		{"delete article", "Supprimer cet article.", 0, "ok", []string{"article_suppr@0:"}},
		{"whole words only", "À l’alinéa 5, après la première occurrence du mot : « le » insérer le mot : « bien ».", 5, "ok",
			[]string{"modif@5:« À cette fin, l’éditeur transmet les éléments nécessaires au fonctionnement du jeu vidéo, afin de lui permettre de le{+ bien+} mettre à disposition du public."}},
		{"fragment not found", "À l’alinéa 4, substituer au mot : « quatre » le mot : « cinq ».", 4, "non", nil},
		{"unread instruction", "Le Gouvernement remet au Parlement un rapport.", 0, "non", nil},
	}
	for _, c := range cases {
		res := ApplyDispositif(c.disp, testArticle(), c.pointer)
		if res.Etat != c.etat {
			t.Errorf("%s: etat %s, want %s (%+v)", c.name, res.Etat, c.etat, res.Diffs)
			continue
		}
		var got []string
		for _, d := range res.Diffs {
			s := d.Type + "@" + itoaInt(d.Alinea) + ":"
			if d.Type == "modif" {
				s += render(d)
			}
			got = append(got, s)
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestApplyAdditionalArticle(t *testing.T) {
	res := ApplyDispositif("Après l’article 2, insérer l’article suivant :\n« Article 2 bis\n« Le Gouvernement remet au Parlement un rapport. »", nil, 0)
	if res.Etat != "ok" || len(res.Diffs) != 1 || res.Diffs[0].Type != "article_ajout" || len(res.Diffs[0].Lignes) != 1 {
		t.Fatalf("%+v", res)
	}
}

func itoaInt(n int) string {
	return strconv.Itoa(n)
}

func TestParseDocHTML(t *testing.T) {
	page := `<p class="assnat4TitreNum0">TITRE II</p>
<p class="assnat9ArticleNum">Article 1<span>er</span></p>
<p class="assnatLoiTexte">Texte unique de l&#x2019;article.</p>
<p class="assnat9ArticleNum">Article 2</p>
<p class="assnatLoiTexte"><span><img src="x"/></span>Premier&#xa0;alinéa.</p>
<p class="assnat5ChapitreNum0"><span><img src="x"/></span>«&#xa0;Chapitre II</p>
<p class="assnatLoiTexte"><span><img src="x"/></span>«&#xa0;Art.&#xa0;L.&#xa0;272&#x2011;1. – Texte.</p>
<p class="assnatFooter">pied</p>`
	arts := ParseDocHTML(page)
	if len(arts) != 2 || arts[0].Cle != "1" || len(arts[0].Alineas) != 1 || arts[0].Alineas[0].N != 1 || arts[0].Alineas[0].Texte != "Texte unique de l’article." {
		t.Fatalf("article 1 = %+v", arts)
	}
	a2 := arts[1]
	if a2.Cle != "2" || len(a2.Alineas) != 3 || a2.Alineas[2].N != 3 || a2.Alineas[2].Texte != "« Art. L. 272-1. – Texte." || !a2.Alineas[1].Titre {
		t.Fatalf("article 2 = %+v", a2)
	}
	for in, want := range map[string]string{"Article PREMIER": "1", "Article 3 bis (nouveau)": "3 bis", "Article unique": "unique", "ÉTAT B": "", "Article 12 A": "12 a"} {
		if got := ArticleKey(in); got != want {
			t.Errorf("ArticleKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLectureEndpoint(t *testing.T) {
	srv, ts := newLegisFixture(t)
	hits := 0
	an := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/PRJLANR5L17B0001.html" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`<html><p class="assnat9ArticleNum">Article 3<br/>Durée</p>
<p class="assnatLoiTexte"><span><img src="1"/></span>Le permis est valable trois ans.</p>
<p class="assnatLoiTexte"><span><img src="2"/></span>Un décret fixe les modalités.</p></html>`))
	}))
	defer an.Close()
	srv.docs = newDocFetcher(an.URL + "/")

	var d struct {
		Ref         string        `json:"ref"`
		Doc         *Doc          `json:"doc"`
		Amendements []lectureAmdt `json:"amendements"`
		Total       int           `json:"total"`
		Facettes    struct {
			Statuts []facet `json:"statuts"`
		} `json:"facettes"`
	}
	getJSON(t, ts.URL+"/api/legis/lecture?texte=DLR5L17N1", &d)
	if d.Ref != "PRJLANR5L17B0001" || d.Doc == nil || len(d.Doc.Articles) != 1 || d.Doc.Articles[0].Objet != "Durée" || d.Total != 5 {
		t.Fatalf("lecture = %+v", d)
	}
	by := map[string]lectureAmdt{}
	for _, a := range d.Amendements {
		by[a.Numero] = a
	}
	a1 := by["1"]
	if a1.Etat != "ok" || a1.Ancre != 1 || len(a1.Diffs) != 1 || render(a1.Diffs[0]) != "Le permis est valable [-trois ans-]{+cinq ans+}." {
		t.Errorf("amendment 1 = %+v", a1)
	}
	if a2 := by["2"]; a2.Etat != "ok" || a2.Ancre != 0 || a2.Diffs[0].Type != "article_suppr" {
		t.Errorf("amendment 2 = %+v", a2)
	}
	// filters apply to the list, facets stay on the whole document
	getJSON(t, ts.URL+"/api/legis/lecture?texte=DLR5L17N1&statut=adopte", &d)
	if d.Total != 1 || len(d.Facettes.Statuts) < 3 {
		t.Errorf("filtered = %d, facets %+v", d.Total, d.Facettes.Statuts)
	}
	var c struct {
		Etat     string      `json:"etat"`
		Contexte []DocAlinea `json:"contexte"`
		Diffs    []AmdtDiff  `json:"diffs"`
	}
	getJSON(t, ts.URL+"/api/legis/lecture/amendement?uid=A1", &c)
	if c.Etat != "ok" || len(c.Contexte) != 2 || len(c.Diffs) != 1 {
		t.Errorf("context = %+v", c)
	}
	if hits != 1 {
		t.Errorf("document downloaded %d times, want 1 (cached)", hits)
	}
}
