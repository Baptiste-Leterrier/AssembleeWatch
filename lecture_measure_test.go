package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// LECTURE_DB=path go test -run TestLectureMeasure -v : success rate of the
// dispositif engine on real documents (downloads the texts).
func TestLectureMeasure(t *testing.T) {
	path := os.Getenv("LECTURE_DB")
	if path == "" {
		t.Skip("LECTURE_DB not set")
	}
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newDocFetcher(defaultDocBase)
	rows, _ := st.db.Query(`SELECT texte_ref, COUNT(*) FROM od_amdts WHERE texte_ref NOT LIKE 'PRJLANR5L17B0324' AND article NOT LIKE '%TAT%' GROUP BY 1 ORDER BY 2 DESC LIMIT ` + envOr("LECTURE_N", "12"))
	var refs []string
	for rows.Next() {
		var r string
		var n int
		rows.Scan(&r, &n)
		refs = append(refs, r)
	}
	rows.Close()
	tot := map[string]int{}
	samples := map[string][]string{}
	for _, ref := range refs {
		doc, err := st.Doc(context.Background(), f, ref)
		if err != nil {
			t.Logf("%s: %v", ref, err)
			continue
		}
		arts := map[string]*DocArticle{}
		for i := range doc.Articles {
			arts[doc.Articles[i].Cle] = &doc.Articles[i]
		}
		r2, _ := st.db.Query(`SELECT COALESCE(article,''), COALESCE(article_add,0), COALESCE(alinea,0), COALESCE(dispositif,''), statut FROM od_amdts WHERE texte_ref = ? AND statut <> 'irrecevable'`, ref)
		per := map[string]int{}
		for r2.Next() {
			var art, disp, statut string
			var add, al int
			r2.Scan(&art, &add, &al, &disp, &statut)
			var res ApplyResult
			switch {
			case len(doc.Articles) == 0:
				res.Etat = "sans_texte"
			case add == 1:
				res = ArticleAddDiff(disp)
			case arts[ArticleKey(art)] == nil:
				res.Etat = "article_inconnu"
			default:
				res = ApplyDispositif(disp, arts[ArticleKey(art)], al)
			}
			per[res.Etat]++
			tot[res.Etat]++
			if (res.Etat == "non" || res.Etat == "partiel" || res.Etat == "article_inconnu") && len(samples[res.Etat]) < 40 {
				samples[res.Etat] = append(samples[res.Etat], fmt.Sprintf("[%s %s al%d] %s", ref, art, al, strings.ReplaceAll(disp, "\n", " ⏎ ")))
			}
		}
		r2.Close()
		t.Logf("%s articles=%d %v", ref, len(doc.Articles), per)
	}
	t.Logf("TOTAL %v", tot)
	for k, l := range samples {
		for _, s := range l {
			if len(s) > 400 {
				s = s[:400]
			}
			t.Logf("%s: %s", k, s)
		}
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
