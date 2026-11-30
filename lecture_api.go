package main

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// GET /api/legis/lecture?texte=DLR…[&ref=…][&statut=…][&groupe=…][&depute=…][&lieu=seance|commission]
//
// One amended document of a dossier: its full text (articles, alinéas) and
// the amendments placed on it, each with the change rebuilt as a diff.
// Facets are counted on the whole document, before the filters.

const lectureMax = 2500 // amendments returned at most (budget bills have more)

type lectureRef struct {
	Ref        string `json:"ref"`
	Label      string `json:"label"`
	N          int    `json:"n"`
	Seance     int    `json:"seance"`
	Commission int    `json:"commission"`
	Adoptes    int    `json:"adoptes"`
	Debut      string `json:"debut"`
}

type lectureAmdt struct {
	UID        string     `json:"uid"`
	Numero     string     `json:"numero"`
	Auteur     string     `json:"auteur"`
	AuteurID   int64      `json:"auteur_id"`
	AuteurType string     `json:"auteur_type"`
	Groupe     string     `json:"groupe"`
	Couleur    string     `json:"couleur"`
	DateDepot  string     `json:"date_depot"`
	DateSort   string     `json:"date_sort"`
	Statut     string     `json:"statut"`
	Seance     bool       `json:"seance"`
	Cosign     int        `json:"cosign"`
	Article    string     `json:"article"`
	Cle        string     `json:"cle"` // article key in the document, "" when none matches
	ArticleAdd bool       `json:"article_add"`
	ArticlePos string     `json:"article_pos"`
	Alinea     int        `json:"alinea"`
	Ancre      int        `json:"ancre"` // alinéa under which the card goes, 0 = article header
	Etat       string     `json:"etat"`  // ok | partiel | non | sans_texte
	Diffs      []AmdtDiff `json:"diffs"`
	Dispositif string     `json:"dispositif,omitempty"`
	URL        string     `json:"url"`
	Cosmetique bool       `json:"cosmetique"`
}

type facet struct {
	K       string `json:"k"`
	Label   string `json:"label,omitempty"`
	Couleur string `json:"couleur,omitempty"`
	N       int    `json:"n"`
}

func (s *Server) handleLegisLecture(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	q := r.URL.Query()
	texte := q.Get("texte")
	ref := q.Get("ref")
	if texte == "" && ref != "" {
		s.store.db.QueryRow(`SELECT texte_id FROM od_amdts WHERE texte_ref = ? LIMIT 1`, ref).Scan(&texte)
	}
	var titre, url string
	if err := s.store.db.QueryRow(`SELECT COALESCE(titre,''), COALESCE(url,'') FROM od_textes WHERE id = ?`, texte).Scan(&titre, &url); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "texte inconnu")
		return
	}

	// Documents amended within the dossier.
	refs := []lectureRef{}
	rows, err := s.store.db.Query(`SELECT texte_ref, COUNT(*), SUM(seance), SUM(1-seance), SUM(statut='adopte'), MIN(date_depot)
		FROM od_amdts WHERE texte_id = ? AND texte_ref <> '' GROUP BY texte_ref ORDER BY MIN(date_depot), texte_ref`, texte)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var x lectureRef
		rows.Scan(&x.Ref, &x.N, &x.Seance, &x.Commission, &x.Adoptes, &x.Debut)
		refs = append(refs, x)
	}
	rows.Close()
	for i := range refs {
		refs[i].Label = refLabel(refs[i])
	}
	if ref == "" && len(refs) > 0 {
		best := refs[0]
		for _, x := range refs {
			if x.N > best.N {
				best = x
			}
		}
		ref = best.Ref
	}
	out := map[string]any{"texte": map[string]any{"id": texte, "titre": titre, "url": url}, "refs": refs, "ref": ref}
	if ref == "" {
		out["amendements"] = []lectureAmdt{}
		writeJSON(w, http.StatusOK, out)
		return
	}

	doc, derr := s.store.Doc(r.Context(), s.docs, ref)
	if derr != nil {
		out["doc_erreur"] = derr.Error()
	} else if len(doc.Articles) == 0 {
		out["doc_erreur"] = "mise en page du texte non reconnue (lois de finances notamment) : amendements regroupés par article, sans le texte"
	}
	if doc != nil {
		out["doc"] = doc
	}
	arts := articleIndex(doc)

	rows, err = s.store.db.Query(`SELECT a.uid, COALESCE(a.numero,''), TRIM(COALESCE(ac.prenom,'')||' '||COALESCE(ac.nom,'')), COALESCE(a.auteur_id,0), COALESCE(a.auteur_type,''),
		COALESCE(a.groupe,''), COALESCE(g.couleur,''), COALESCE(a.date_depot,''), COALESCE(substr(a.date_sort,1,10),''), COALESCE(a.statut,''), COALESCE(a.seance,0),
		COALESCE(a.nb_cosign,0), COALESCE(a.article,''), COALESCE(a.article_add,0), COALESCE(a.article_pos,''), COALESCE(a.alinea,0), COALESCE(a.dispositif,''), COALESCE(a.cosmetique,0)
		FROM od_amdts a LEFT JOIN od_acteurs ac ON ac.id = a.auteur_id LEFT JOIN od_groupes g ON g.abrev = a.groupe
		WHERE a.texte_ref = ? ORDER BY COALESCE(a.tri,''), a.ordre, a.id`, ref)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	statuts, groupes, deputes := map[string]int{}, map[string]*facet{}, map[int64]*facet{}
	fStatut, fGroupe := splitList(q.Get("statut")), splitList(q.Get("groupe"))
	fDepute, _ := strconv.ParseInt(strings.TrimPrefix(q.Get("depute"), "PA"), 10, 64)
	lieu := q.Get("lieu")
	list := []lectureAmdt{}
	total, all := 0, 0
	for rows.Next() {
		var a lectureAmdt
		var seance, add, cos int
		if err := rows.Scan(&a.UID, &a.Numero, &a.Auteur, &a.AuteurID, &a.AuteurType, &a.Groupe, &a.Couleur, &a.DateDepot, &a.DateSort, &a.Statut, &seance,
			&a.Cosign, &a.Article, &add, &a.ArticlePos, &a.Alinea, &a.Dispositif, &cos); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.Seance, a.ArticleAdd, a.Cosmetique = seance == 1, add == 1, cos == 1
		all++
		statuts[a.Statut]++
		gk := a.Groupe
		if gk == "" {
			gk = a.AuteurType
		}
		if groupes[gk] == nil {
			groupes[gk] = &facet{K: gk, Couleur: a.Couleur}
		}
		groupes[gk].N++
		if a.AuteurID > 0 {
			if deputes[a.AuteurID] == nil {
				deputes[a.AuteurID] = &facet{K: strconv.FormatInt(a.AuteurID, 10), Label: a.Auteur, Couleur: a.Couleur}
			}
			deputes[a.AuteurID].N++
		}
		if (len(fStatut) > 0 && !contains(fStatut, a.Statut)) || (len(fGroupe) > 0 && !contains(fGroupe, gk)) ||
			(fDepute > 0 && a.AuteurID != fDepute) || (lieu == "seance" && !a.Seance) || (lieu == "commission" && a.Seance) {
			continue
		}
		total++
		if len(list) >= lectureMax {
			continue
		}
		a.URL = "https://www.assemblee-nationale.fr/dyn/17/amendements/" + a.UID
		placeAmendment(&a, doc, arts)
		list = append(list, a)
	}
	toList := func(m map[string]*facet) []facet {
		var l []facet
		for _, f := range m {
			l = append(l, *f)
		}
		sort.Slice(l, func(i, j int) bool { return l[i].N > l[j].N || (l[i].N == l[j].N && l[i].K < l[j].K) })
		return l
	}
	var sl []facet
	for k, n := range statuts {
		sl = append(sl, facet{K: k, N: n})
	}
	sort.Slice(sl, func(i, j int) bool { return sl[i].N > sl[j].N })
	dm := map[string]*facet{}
	for _, f := range deputes {
		dm[f.K] = f
	}
	out["amendements"] = list
	out["total"] = total
	out["total_ref"] = all
	out["tronque"] = total > len(list)
	out["facettes"] = map[string]any{"statuts": sl, "groupes": toList(groupes), "deputes": toList(dm)}
	writeJSON(w, http.StatusOK, out)
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// refLabel names a document version from its uid and where it was amended.
func refLabel(x lectureRef) string {
	where := "examen en commission"
	switch {
	case x.Seance > 0 && x.Commission == 0:
		where = "examen en séance"
	case x.Seance > 0:
		where = "commission et séance"
	}
	kind := "Texte déposé"
	switch {
	case strings.Contains(x.Ref, "BTC"):
		kind = "Texte de la commission"
	case strings.Contains(x.Ref, "BTA"):
		kind = "Texte adopté"
	}
	return kind + " · " + where
}

// placeAmendment finds the article of an amendment in the document and
// rebuilds its change.
func placeAmendment(a *lectureAmdt, doc *Doc, arts map[string]*DocArticle) {
	a.Cle = ArticleKey(a.Article)
	art := arts[a.Cle]
	switch {
	case doc == nil || len(doc.Articles) == 0:
		a.Etat = "sans_texte"
	case a.ArticleAdd:
		res := ArticleAddDiff(a.Dispositif)
		a.Diffs, a.Etat = res.Diffs, res.Etat
	case art == nil:
		a.Etat, a.Cle = "non", ""
	default:
		res := ApplyDispositif(a.Dispositif, art, a.Alinea)
		a.Diffs, a.Etat = res.Diffs, res.Etat
	}
	a.Ancre = a.Alinea
	for _, d := range a.Diffs {
		if d.Type == "article_suppr" || d.Type == "article_reecrit" {
			a.Ancre = 0
		}
	}
	for _, d := range a.Diffs {
		if d.Type == "modif" || d.Type == "suppr" || d.Type == "ajout" {
			a.Ancre = d.Alinea
			break
		}
	}
	if a.Diffs == nil {
		a.Diffs = []AmdtDiff{}
	}
	if a.Etat == "ok" {
		a.Dispositif = ""
	} else if len(a.Dispositif) > 3000 {
		a.Dispositif = strings.ToValidUTF8(a.Dispositif[:3000], "") + "…"
	}
}

func articleIndex(doc *Doc) map[string]*DocArticle {
	arts := map[string]*DocArticle{}
	if doc != nil {
		for i := range doc.Articles {
			if _, dup := arts[doc.Articles[i].Cle]; !dup {
				arts[doc.Articles[i].Cle] = &doc.Articles[i]
			}
		}
	}
	return arts
}

// GET /api/legis/lecture/amendement?uid=… — one amendment in its context:
// the alinéas it changes with the change shown, and their neighbours.
func (s *Server) handleLegisLectureAmdt(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	uid := r.URL.Query().Get("uid")
	var a lectureAmdt
	var ref, texte string
	var seance, add, cos int
	err := s.store.db.QueryRow(`SELECT a.uid, COALESCE(a.numero,''), COALESCE(a.texte_ref,''), COALESCE(a.texte_id,''), COALESCE(a.statut,''), COALESCE(a.seance,0),
		COALESCE(a.article,''), COALESCE(a.article_add,0), COALESCE(a.article_pos,''), COALESCE(a.alinea,0), COALESCE(a.dispositif,''), COALESCE(a.cosmetique,0)
		FROM od_amdts a WHERE a.uid = ?`, uid).Scan(&a.UID, &a.Numero, &ref, &texte, &a.Statut, &seance, &a.Article, &add, &a.ArticlePos, &a.Alinea, &a.Dispositif, &cos)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "amendement inconnu")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.Seance, a.ArticleAdd, a.Cosmetique = seance == 1, add == 1, cos == 1
	out := map[string]any{"uid": uid, "ref": ref, "texte_id": texte}
	doc, derr := s.store.Doc(r.Context(), s.docs, ref)
	if derr != nil {
		out["doc_erreur"] = derr.Error()
	}
	arts := articleIndex(doc)
	placeAmendment(&a, doc, arts)
	out["etat"], out["diffs"], out["cle"], out["ancre"], out["dispositif"] = a.Etat, a.Diffs, a.Cle, a.Ancre, a.Dispositif
	// Context: every alinéa touched, plus the one before and after.
	if art := arts[a.Cle]; art != nil && !a.ArticleAdd {
		out["article"] = map[string]any{"titre": art.Titre, "objet": art.Objet, "alineas": len(art.Alineas)}
		keep := map[int]bool{}
		for _, d := range a.Diffs {
			if d.Alinea > 0 {
				keep[d.Alinea-1], keep[d.Alinea], keep[d.Alinea+1] = true, true, true
			}
		}
		if len(keep) == 0 && a.Alinea > 0 {
			keep[a.Alinea-1], keep[a.Alinea], keep[a.Alinea+1] = true, true, true
		}
		ctx := []DocAlinea{}
		for _, al := range art.Alineas {
			if al.N > 0 && (keep[al.N] || len(art.Alineas) <= 4) {
				ctx = append(ctx, al)
			}
		}
		out["contexte"] = ctx
	}
	writeJSON(w, http.StatusOK, out)
}
