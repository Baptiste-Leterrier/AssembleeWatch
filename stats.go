package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ---------- Filters shared by every legislature endpoint ----------

// amdtFilter is the set of filters applied to od_amdts (alias "a").
type amdtFilter struct {
	where []string
	args  []any
}

var reFTSToken = regexp.MustCompile(`[\p{L}\p{N}]+`)

// ftsQuery turns free text into a safe FTS5 prefix query: «sécu routi» →
// "sécu"* "routi"* (diacritics are folded by the tokenizer).
func ftsQuery(q string) string {
	toks := reFTSToken.FindAllString(q, 12)
	for i, t := range toks {
		toks[i] = `"` + t + `"*`
	}
	return strings.Join(toks, " ")
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (f *amdtFilter) add(cond string, args ...any) {
	f.where = append(f.where, cond)
	f.args = append(f.args, args...)
}

func (f *amdtFilter) in(col string, vals []string) {
	if len(vals) == 0 {
		return
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(vals)), ",")
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	f.add(col+" IN ("+ph+")", args...)
}

var reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// parseAmdtFilter reads the common query parameters. skip lists parameters to
// ignore (e.g. a group page ignores its own "groupe" filter for comparisons).
func parseAmdtFilter(r *http.Request, skip ...string) (amdtFilter, error) {
	q := r.URL.Query()
	ignored := map[string]bool{}
	for _, s := range skip {
		ignored[s] = true
	}
	get := func(k string) string {
		if ignored[k] {
			return ""
		}
		return strings.TrimSpace(q.Get(k))
	}
	var f amdtFilter
	if v := get("from"); v != "" {
		if !reDate.MatchString(v) {
			return f, fmt.Errorf("from: date AAAA-MM-JJ attendue")
		}
		f.add("a.date_depot >= ?", v)
	}
	if v := get("to"); v != "" {
		if !reDate.MatchString(v) {
			return f, fmt.Errorf("to: date AAAA-MM-JJ attendue")
		}
		f.add("a.date_depot <= ?", v)
	}
	f.in("a.groupe", splitList(get("groupe")))
	f.in("a.texte_id", splitList(get("texte")))
	f.in("a.statut", splitList(get("statut")))
	f.in("a.operation", splitList(get("operation")))
	f.in("a.auteur_type", splitList(get("auteur_type")))
	if v := get("depute"); v != "" {
		var ids []any
		for _, p := range splitList(v) {
			n, err := strconv.ParseInt(strings.TrimPrefix(p, "PA"), 10, 64)
			if err != nil {
				return f, fmt.Errorf("depute: identifiant invalide")
			}
			ids = append(ids, n)
		}
		f.add("a.auteur_id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", ids...)
	}
	switch get("lieu") {
	case "":
	case "seance":
		f.add("a.seance = 1")
	case "commission":
		f.add("a.seance = 0")
	default:
		return f, fmt.Errorf("lieu: seance|commission")
	}
	if v := get("q"); v != "" {
		if fq := ftsQuery(v); fq != "" {
			f.add("a.id IN (SELECT rowid FROM od_amdts_fts WHERE od_amdts_fts MATCH ?)", fq)
		}
	}
	return f, nil
}

func (f amdtFilter) sql(extra ...string) string {
	w := append(append([]string{}, f.where...), extra...)
	if len(w) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w, " AND ")
}

// ---------- Metrics ----------

// metricsSelect computes the standard amendment metrics over rows "a".
const metricsSelect = `
  COUNT(*) AS n,
  COALESCE(SUM(a.statut='adopte'),0),
  COALESCE(SUM(a.statut='rejete'),0),
  COALESCE(SUM(a.statut='tombe'),0),
  COALESCE(SUM(a.statut='non_soutenu'),0),
  COALESCE(SUM(a.statut='retire'),0),
  COALESCE(SUM(a.statut='irrecevable'),0),
  COALESCE(SUM(a.statut='en_cours'),0),
  COALESCE(AVG(CASE WHEN a.operation NOT IN ('aucun','credits') THEN a.mots_ajoutes END),0),
  COALESCE(AVG(CASE WHEN a.operation NOT IN ('aucun','credits') THEN a.mots_supprimes END),0),
  COALESCE(AVG(CASE WHEN a.statut='adopte' AND a.operation NOT IN ('aucun','credits') THEN a.mots_ajoutes + a.mots_supprimes END),0),
  COALESCE(SUM(CASE WHEN a.statut='adopte' THEN a.mots_ajoutes ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN a.statut='adopte' THEN a.mots_supprimes ELSE 0 END),0),
  COALESCE(AVG(a.nb_cosign),0),
  COALESCE(SUM(a.operation='rapport'),0),
  COALESCE(SUM(a.suppression_totale),0),
  COALESCE(SUM(a.credits_eur),0),
  COALESCE(SUM(a.seance),0),
  COUNT(DISTINCT a.texte_id)`

// Metrics are the standard indicators reported for any slice of amendments.
type Metrics struct {
	N                int     `json:"n"`
	Adoptes          int     `json:"adoptes"`
	Rejetes          int     `json:"rejetes"`
	Tombes           int     `json:"tombes"`
	NonSoutenus      int     `json:"non_soutenus"`
	Retires          int     `json:"retires"`
	Irrecevables     int     `json:"irrecevables"`
	EnCours          int     `json:"en_cours"`
	MoyAjoutes       float64 `json:"moy_mots_ajoutes"`
	MoySupprimes     float64 `json:"moy_mots_supprimes"`
	MoyAmpleurAdo    float64 `json:"moy_ampleur_adoptes"`
	MotsAjoutesAdo   int     `json:"mots_ajoutes_adoptes"`
	MotsSupprimesAdo int     `json:"mots_supprimes_adoptes"`
	MoyCosign        float64 `json:"moy_cosignataires"`
	Rapports         int     `json:"demandes_rapport"`
	SupprTotales     int     `json:"suppressions_totales"`
	CreditsEUR       int64   `json:"credits_eur"`
	EnSeance         int     `json:"en_seance"`
	Textes           int     `json:"textes"`
	// Derived rates (percent).
	TauxAdoption float64 `json:"taux_adoption"` // adoptés / déposés
	TauxSucces   float64 `json:"taux_succes"`   // adoptés / (adoptés + rejetés)
	TauxIrrecev  float64 `json:"taux_irrecevabilite"`
}

func (m *Metrics) scanDest() []any {
	return []any{&m.N, &m.Adoptes, &m.Rejetes, &m.Tombes, &m.NonSoutenus, &m.Retires, &m.Irrecevables, &m.EnCours,
		&m.MoyAjoutes, &m.MoySupprimes, &m.MoyAmpleurAdo, &m.MotsAjoutesAdo, &m.MotsSupprimesAdo, &m.MoyCosign, &m.Rapports, &m.SupprTotales, &m.CreditsEUR, &m.EnSeance, &m.Textes}
}

func (m *Metrics) derive() {
	if m.N > 0 {
		m.TauxAdoption = float64(m.Adoptes) / float64(m.N) * 100
		m.TauxIrrecev = float64(m.Irrecevables) / float64(m.N) * 100
	}
	if d := m.Adoptes + m.Rejetes; d > 0 {
		m.TauxSucces = float64(m.Adoptes) / float64(d) * 100
	}
}

func (s *Store) metrics(f amdtFilter, extra ...string) (Metrics, error) {
	var m Metrics
	err := s.db.QueryRow(`SELECT`+metricsSelect+` FROM od_amdts a`+f.sql(extra...), f.args...).Scan(m.scanDest()...)
	m.derive()
	return m, err
}

// ---------- Generic grouped queries ----------

type keyCount struct {
	Key string `json:"key"`
	N   int    `json:"n"`
}

func (s *Store) countBy(expr string, f amdtFilter) ([]keyCount, error) {
	rows, err := s.db.Query(`SELECT `+expr+` AS k, COUNT(*) FROM od_amdts a`+f.sql()+` GROUP BY k ORDER BY k`, f.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []keyCount{}
	for rows.Next() {
		var k sql.NullString
		var kc keyCount
		if err := rows.Scan(&k, &kc.N); err != nil {
			return nil, err
		}
		kc.Key = k.String
		out = append(out, kc)
	}
	return out, rows.Err()
}

// SeriesPoint is one period of a time series, split by outcome.
type SeriesPoint struct {
	Periode      string `json:"periode"`
	N            int    `json:"n"`
	Adoptes      int    `json:"adoptes"`
	Rejetes      int    `json:"rejetes"`
	Irrecevables int    `json:"irrecevables"`
	Autres       int    `json:"autres"`
}

// series groups by a period expression over date_depot (e.g. substr(...,1,7)).
func (s *Store) series(periodExpr string, f amdtFilter) ([]SeriesPoint, error) {
	rows, err := s.db.Query(`SELECT `+periodExpr+` AS p, COUNT(*), SUM(a.statut='adopte'), SUM(a.statut='rejete'), SUM(a.statut='irrecevable')
		FROM od_amdts a`+f.sql("a.date_depot <> ''")+` GROUP BY p ORDER BY p`, f.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPoint{}
	for rows.Next() {
		var p SeriesPoint
		if err := rows.Scan(&p.Periode, &p.N, &p.Adoptes, &p.Rejetes, &p.Irrecevables); err != nil {
			return nil, err
		}
		p.Autres = p.N - p.Adoptes - p.Rejetes - p.Irrecevables
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---------- Handlers ----------

func (s *Server) legisReady(w http.ResponseWriter) bool {
	var n int
	if err := s.store.db.QueryRow(`SELECT COUNT(*) FROM od_amdts`).Scan(&n); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if n == 0 {
		writeError(w, http.StatusServiceUnavailable, "données de la législature en cours d'import")
		return false
	}
	return true
}

func filterOr400(w http.ResponseWriter, r *http.Request, skip ...string) (amdtFilter, bool) {
	f, err := parseAmdtFilter(r, skip...)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return f, false
	}
	return f, true
}

// GET /api/legis/status
func (s *Server) handleLegisStatus(w http.ResponseWriter, r *http.Request) {
	counts, err := s.store.LegisCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var minD, maxD sql.NullString
	s.store.db.QueryRow(`SELECT MIN(NULLIF(date_depot,'')), MAX(date_depot) FROM od_amdts`).Scan(&minD, &maxD)
	out := map[string]any{"counts": counts, "date_min": minD.String, "date_max": maxD.String}
	if s.importer != nil {
		out["import"] = s.importer.Status()
		out["sources"] = s.store.SourceStatus()
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/legis/facets — values for filter controls.
func (s *Server) handleLegisFacets(w http.ResponseWriter, r *http.Request) {
	type groupe struct {
		ID      string `json:"id"`
		Abrev   string `json:"abrev"`
		Libelle string `json:"libelle"`
		Couleur string `json:"couleur"`
		N       int    `json:"n"`
	}
	type depute struct {
		ID     int64  `json:"id"`
		Nom    string `json:"nom"`
		Groupe string `json:"groupe_id"`
		Dept   string `json:"departement"`
		IsDep  bool   `json:"depute"`
	}
	groupes := []groupe{}
	rows, err := s.store.db.Query(`SELECT a.groupe, a.groupe, COALESCE(g.libelle,''), COALESCE(g.couleur,''), COUNT(*) n
		FROM od_amdts a LEFT JOIN od_groupes g ON g.abrev=a.groupe WHERE a.groupe<>'' GROUP BY a.groupe ORDER BY n DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var g groupe
		rows.Scan(&g.ID, &g.Abrev, &g.Libelle, &g.Couleur, &g.N)
		groupes = append(groupes, g)
	}
	rows.Close()
	deputes := []depute{}
	rows, err = s.store.db.Query(`SELECT id, prenom || ' ' || nom, COALESCE(groupe,''), COALESCE(departement,''), is_depute FROM od_acteurs
		WHERE id IN (SELECT DISTINCT auteur_id FROM od_amdts) OR is_depute=1 ORDER BY nom, prenom`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var d depute
		rows.Scan(&d.ID, &d.Nom, &d.Groupe, &d.Dept, &d.IsDep)
		deputes = append(deputes, d)
	}
	rows.Close()
	var minD, maxD sql.NullString
	s.store.db.QueryRow(`SELECT MIN(NULLIF(date_depot,'')), MAX(date_depot) FROM od_amdts`).Scan(&minD, &maxD)
	procs := []keyCount{}
	rows, err = s.store.db.Query(`SELECT procedure, COUNT(*) FROM od_textes GROUP BY procedure ORDER BY 2 DESC`)
	if err == nil {
		for rows.Next() {
			var k keyCount
			rows.Scan(&k.Key, &k.N)
			procs = append(procs, k)
		}
		rows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"groupes": groupes, "deputes": deputes, "procedures": procs, "date_min": minD.String, "date_max": maxD.String})
}

// GET /api/legis/overview — whole-legislature synthesis for the current filters.
func (s *Server) handleLegisOverview(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	f, ok := filterOr400(w, r)
	if !ok {
		return
	}
	m, err := s.store.metrics(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	monthly, err := s.store.series("substr(a.date_depot,1,7)", f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	byStatut, _ := s.store.countBy("a.statut", f)
	byOp, _ := s.store.countBy("a.operation", f)
	type auteurRow struct {
		Type    string  `json:"type"`
		N       int     `json:"n"`
		Adoptes int     `json:"adoptes"`
		Rejetes int     `json:"rejetes"`
		Taux    float64 `json:"taux_adoption"`
		Succes  float64 `json:"taux_succes"`
	}
	byAuteur := []auteurRow{}
	if rows, err := s.store.db.Query(`SELECT a.auteur_type, COUNT(*), SUM(a.statut='adopte'), SUM(a.statut='rejete') FROM od_amdts a`+f.sql()+` GROUP BY 1 ORDER BY 2 DESC`, f.args...); err == nil {
		for rows.Next() {
			var x auteurRow
			rows.Scan(&x.Type, &x.N, &x.Adoptes, &x.Rejetes)
			if x.N > 0 {
				x.Taux = float64(x.Adoptes) / float64(x.N) * 100
			}
			if d := x.Adoptes + x.Rejetes; d > 0 {
				x.Succes = float64(x.Adoptes) / float64(d) * 100
			}
			byAuteur = append(byAuteur, x)
		}
		rows.Close()
	}

	// Textes: counts over the same period (by deposit date of the dossier).
	q := r.URL.Query()
	tw, targs := []string{"1=1"}, []any{}
	if v := q.Get("from"); reDate.MatchString(v) {
		tw, targs = append(tw, "date_maj >= ?"), append(targs, v)
	}
	if v := q.Get("to"); reDate.MatchString(v) {
		tw, targs = append(tw, "date_depot <= ?"), append(targs, v)
	}
	textes := map[string]int{}
	rows, err := s.store.db.Query(`SELECT statut, COUNT(*) FROM od_textes WHERE `+strings.Join(tw, " AND ")+` GROUP BY statut`, targs...)
	if err == nil {
		for rows.Next() {
			var k string
			var n int
			rows.Scan(&k, &n)
			textes[k] = n
		}
		rows.Close()
	}
	var votesAN int
	vw, vargs := []string{"chambre='AN'"}, []any{}
	if v := q.Get("from"); reDate.MatchString(v) {
		vw, vargs = append(vw, "date >= ?"), append(vargs, v)
	}
	if v := q.Get("to"); reDate.MatchString(v) {
		vw, vargs = append(vw, "date <= ?"), append(vargs, v)
	}
	// Motions of censure are votes on the Government, not on a text.
	vw = append(vw, "texte_id NOT IN (SELECT id FROM od_textes WHERE statut IN ('censure_adoptee','censure_rejetee','clos'))")
	s.store.db.QueryRow(`SELECT COUNT(DISTINCT texte_id) FROM od_votes WHERE `+strings.Join(vw, " AND "), vargs...).Scan(&votesAN)
	textes["votes_an"] = votesAN

	// Top textes by amendments for the current filters.
	type topTexte struct {
		ID      string  `json:"id"`
		Titre   string  `json:"titre"`
		Statut  string  `json:"statut"`
		N       int     `json:"n"`
		Adoptes int     `json:"adoptes"`
		Taux    float64 `json:"taux_adoption"`
	}
	tops := []topTexte{}
	rows, err = s.store.db.Query(`SELECT a.texte_id, COALESCE(t.titre, a.texte_id), COALESCE(t.statut,''), COUNT(*) n, SUM(a.statut='adopte')
		FROM od_amdts a LEFT JOIN od_textes t ON t.id=a.texte_id`+f.sql()+` GROUP BY a.texte_id ORDER BY n DESC LIMIT 10`, f.args...)
	if err == nil {
		for rows.Next() {
			var t topTexte
			rows.Scan(&t.ID, &t.Titre, &t.Statut, &t.N, &t.Adoptes)
			if t.N > 0 {
				t.Taux = float64(t.Adoptes) / float64(t.N) * 100
			}
			tops = append(tops, t)
		}
		rows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"metrics": m, "mensuel": monthly, "par_statut": byStatut, "par_operation": byOp,
		"par_auteur": byAuteur, "textes": textes, "top_textes": tops,
	})
}

// GroupRow is one political group with its metrics.
type GroupRow struct {
	ID      string  `json:"id"`
	Abrev   string  `json:"abrev"`
	Libelle string  `json:"libelle"`
	Couleur string  `json:"couleur"`
	Auteurs int     `json:"auteurs"`
	ParDep  float64 `json:"amendements_par_depute"`
	Metrics
}

// GET /api/legis/groupes — comparison of political groups.
func (s *Server) handleLegisGroupes(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	f, ok := filterOr400(w, r, "groupe")
	if !ok {
		return
	}
	rows, err := s.store.db.Query(`SELECT a.groupe, a.groupe, COALESCE(g.libelle,''), COALESCE(g.couleur,''), COUNT(DISTINCT a.auteur_id),`+metricsSelect+`
		FROM od_amdts a LEFT JOIN od_groupes g ON g.abrev=a.groupe`+f.sql("a.groupe <> ''")+` GROUP BY a.groupe ORDER BY n DESC`, f.args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	groupes := []GroupRow{}
	for rows.Next() {
		var g GroupRow
		dest := append([]any{&g.ID, &g.Abrev, &g.Libelle, &g.Couleur, &g.Auteurs}, g.Metrics.scanDest()...)
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		g.derive()
		if g.Auteurs > 0 {
			g.ParDep = float64(g.N) / float64(g.Auteurs)
		}
		groupes = append(groupes, g)
	}
	rows.Close()

	// Monthly volume per group (stacked chart) and operation mix per group.
	mensuel := map[string]map[string]int{}
	rows, err = s.store.db.Query(`SELECT substr(a.date_depot,1,7) p, a.groupe, COUNT(*) FROM od_amdts a`+f.sql("a.groupe <> ''", "a.date_depot <> ''")+` GROUP BY p, a.groupe`, f.args...)
	if err == nil {
		for rows.Next() {
			var p, g string
			var n int
			rows.Scan(&p, &g, &n)
			if mensuel[p] == nil {
				mensuel[p] = map[string]int{}
			}
			mensuel[p][g] = n
		}
		rows.Close()
	}
	ops := map[string]map[string]int{}
	rows, err = s.store.db.Query(`SELECT a.groupe, a.operation, COUNT(*) FROM od_amdts a`+f.sql("a.groupe <> ''")+` GROUP BY 1,2`, f.args...)
	if err == nil {
		for rows.Next() {
			var g, op string
			var n int
			rows.Scan(&g, &op, &n)
			if ops[g] == nil {
				ops[g] = map[string]int{}
			}
			ops[g][op] = n
		}
		rows.Close()
	}
	// Cross-group cosignatures: who co-signs amendments of which group.
	cross := map[string]map[string]int{}
	rows, err = s.store.db.Query(`SELECT a.groupe, d.groupe, COUNT(*) FROM od_amdts a
		JOIN od_cosign c ON c.amdt_id = a.id JOIN od_acteurs d ON d.id = c.acteur_id`+f.sql("a.groupe <> ''", "d.groupe <> ''", "d.groupe <> a.groupe")+` GROUP BY 1,2`, f.args...)
	if err == nil {
		for rows.Next() {
			var g, h string
			var n int
			rows.Scan(&g, &h, &n)
			if cross[g] == nil {
				cross[g] = map[string]int{}
			}
			cross[g][h] = n
		}
		rows.Close()
	}
	all, _ := s.store.metrics(f)
	writeJSON(w, http.StatusOK, map[string]any{"groupes": groupes, "mensuel": mensuel, "operations": ops, "cosignatures_croisees": cross, "assemblee": all})
}

// DeputeRow is one author with metrics.
type DeputeRow struct {
	ID       int64  `json:"id"`
	Nom      string `json:"nom"`
	Civ      string `json:"civ"`
	GroupeID string `json:"groupe_id"`
	Abrev    string `json:"groupe"`
	Couleur  string `json:"couleur"`
	Dept     string `json:"departement"`
	Cosigne  int    `json:"cosignes"`
	Metrics
}

var deputeSorts = map[string]string{
	"n": "n", "adoptes": "2", "taux_adoption": "CAST(SUM(a.statut='adopte') AS REAL)/COUNT(*)",
	"taux_succes":   "CAST(SUM(a.statut='adopte') AS REAL)/MAX(1,SUM(a.statut IN ('adopte','rejete')))",
	"moy_ajoutes":   "AVG(CASE WHEN a.operation NOT IN ('aucun','credits') THEN a.mots_ajoutes END)",
	"moy_supprimes": "AVG(CASE WHEN a.operation NOT IN ('aucun','credits') THEN a.mots_supprimes END)",
	"irrecevables":  "SUM(a.statut='irrecevable')", "rapports": "SUM(a.operation='rapport')",
	"cosign": "AVG(a.nb_cosign)", "nom": "MIN(d.nom)",
}

// GET /api/legis/deputes — ranking of authors.
func (s *Server) handleLegisDeputes(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	f, ok := filterOr400(w, r, "depute")
	if !ok {
		return
	}
	q := r.URL.Query()
	sortKey := q.Get("sort")
	if sortKey == "" {
		sortKey = "n"
	}
	expr, ok := deputeSorts[sortKey]
	if !ok {
		writeError(w, http.StatusBadRequest, "sort inconnu")
		return
	}
	dir := "DESC"
	if q.Get("order") == "asc" {
		dir = "ASC"
	}
	limit, offset := 50, 0
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, 700)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	minN := 1
	if v, err := strconv.Atoi(q.Get("min")); err == nil && v > 0 {
		minN = v
	}
	extra := []string{"a.auteur_id > 0", "a.auteur_type = 'Député'"}
	listArgs := append([]any{}, f.args...)
	if name := strings.TrimSpace(q.Get("nom")); name != "" {
		extra = append(extra, "d.search LIKE ?")
		listArgs = append(listArgs, "%"+NormalizeSearch(name)+"%")
	}
	base := ` FROM od_amdts a JOIN od_acteurs d ON d.id = a.auteur_id LEFT JOIN od_groupes g ON g.abrev = d.groupe` + f.sql(extra...) +
		` GROUP BY a.auteur_id HAVING COUNT(*) >= ` + strconv.Itoa(minN)
	var total int
	if err := s.store.db.QueryRow(`SELECT COUNT(*) FROM (SELECT a.auteur_id`+base+`)`, listArgs...).Scan(&total); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := s.store.db.Query(`SELECT a.auteur_id, d.prenom || ' ' || d.nom, d.civ, COALESCE(d.groupe,''), COALESCE(d.groupe,''), COALESCE(g.couleur,''), COALESCE(d.departement,''),`+metricsSelect+
		base+` ORDER BY `+expr+` `+dir+`, a.auteur_id LIMIT ? OFFSET ?`, append(listArgs, limit, offset)...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []DeputeRow{}
	for rows.Next() {
		var d DeputeRow
		dest := append([]any{&d.ID, &d.Nom, &d.Civ, &d.GroupeID, &d.Abrev, &d.Couleur, &d.Dept}, d.Metrics.scanDest()...)
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		d.derive()
		out = append(out, d)
	}
	rows.Close()
	// Cosignatures for the listed deputies, same filters.
	if len(out) > 0 {
		idx := map[int64]int{}
		for i, d := range out {
			idx[d.ID] = i
		}
		cf, _ := parseAmdtFilter(r, "depute", "groupe", "auteur_type")
		// Driven from the (filtered) amendments, then the cosign index: much
		// faster than starting from the 3.8M cosignature rows.
		crow, err := s.store.db.Query(`SELECT c.acteur_id, COUNT(*) FROM od_amdts a CROSS JOIN od_cosign c ON c.amdt_id = a.id`+
			cf.sql()+` GROUP BY c.acteur_id`, cf.args...)
		if err == nil {
			for crow.Next() {
				var id int64
				var n int
				crow.Scan(&id, &n)
				if i, ok := idx[id]; ok {
					out[i].Cosigne = n
				}
			}
			crow.Close()
		}
	}
	all, _ := s.store.metrics(f, "a.auteur_type = 'Député'")
	var auteurs int
	s.store.db.QueryRow(`SELECT COUNT(DISTINCT a.auteur_id) FROM od_amdts a`+f.sql("a.auteur_type = 'Député'"), f.args...).Scan(&auteurs)
	writeJSON(w, http.StatusOK, map[string]any{"deputes": out, "total": total, "moyenne_deputes": all, "auteurs": auteurs})
}

// GET /api/legis/deputes/{id} — profile of one deputy.
func (s *Server) handleLegisDepute(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(r.PathValue("id"), "PA"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "identifiant invalide")
		return
	}
	f, ok := filterOr400(w, r, "depute", "groupe")
	if !ok {
		return
	}
	var info struct {
		ID       int64  `json:"id"`
		UID      string `json:"uid"`
		Civ      string `json:"civ"`
		Nom      string `json:"nom"`
		GroupeID string `json:"groupe_id"`
		Groupe   string `json:"groupe"`
		GroupeL  string `json:"groupe_libelle"`
		Couleur  string `json:"couleur"`
		Dept     string `json:"departement"`
		Circo    string `json:"circo"`
	}
	err = s.store.db.QueryRow(`SELECT d.id, d.uid, d.civ, d.prenom || ' ' || d.nom, COALESCE(d.groupe,''), COALESCE(d.groupe,''), COALESCE(g.libelle,''), COALESCE(g.couleur,''), COALESCE(d.departement,''), COALESCE(d.circo,'')
		FROM od_acteurs d LEFT JOIN od_groupes g ON g.abrev=d.groupe WHERE d.id=?`, id).
		Scan(&info.ID, &info.UID, &info.Civ, &info.Nom, &info.GroupeID, &info.Groupe, &info.GroupeL, &info.Couleur, &info.Dept, &info.Circo)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "député inconnu")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	own := f
	own.where = append(append([]string{}, f.where...), "a.auteur_id = ?")
	own.args = append(append([]any{}, f.args...), id)
	m, err := s.store.metrics(own)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Comparisons: average deputy of the same group, and of the Assembly.
	// perDep returns metrics of all deputies (optionally of one group) and
	// the number of distinct authors, to express per-deputy averages.
	perDep := func(groupeID string) (Metrics, int) {
		g := amdtFilter{where: append(append([]string{}, f.where...), "a.auteur_type = 'Député'"), args: append([]any{}, f.args...)}
		if groupeID != "" {
			g.add("a.groupe = ?", groupeID)
		}
		mm, _ := s.store.metrics(g)
		var n int
		s.store.db.QueryRow(`SELECT COUNT(DISTINCT a.auteur_id) FROM od_amdts a`+g.sql(), g.args...).Scan(&n)
		return mm, n
	}
	grp, grpAuteurs := Metrics{}, 0
	if info.GroupeID != "" {
		grp, grpAuteurs = perDep(info.GroupeID)
	}
	all, allAuteurs := perDep("")

	monthly, _ := s.store.series("substr(a.date_depot,1,7)", own)
	byStatut, _ := s.store.countBy("a.statut", own)
	byOp, _ := s.store.countBy("a.operation", own)

	type texteRow struct {
		ID      string `json:"id"`
		Titre   string `json:"titre"`
		N       int    `json:"n"`
		Adoptes int    `json:"adoptes"`
	}
	textes := []texteRow{}
	rows, err := s.store.db.Query(`SELECT a.texte_id, COALESCE(t.titre, a.texte_id), COUNT(*) n, SUM(a.statut='adopte') FROM od_amdts a LEFT JOIN od_textes t ON t.id=a.texte_id`+own.sql()+` GROUP BY a.texte_id ORDER BY n DESC LIMIT 8`, own.args...)
	if err == nil {
		for rows.Next() {
			var t texteRow
			rows.Scan(&t.ID, &t.Titre, &t.N, &t.Adoptes)
			textes = append(textes, t)
		}
		rows.Close()
	}
	type partner struct {
		ID      int64  `json:"id"`
		Nom     string `json:"nom"`
		Groupe  string `json:"groupe"`
		Couleur string `json:"couleur"`
		N       int    `json:"n"`
	}
	partners := []partner{}
	rows, err = s.store.db.Query(`SELECT c.acteur_id, d.prenom || ' ' || d.nom, COALESCE(o.abrev,''), COALESCE(o.couleur,''), COUNT(*) n
		FROM od_amdts a JOIN od_cosign c ON c.amdt_id = a.id JOIN od_acteurs d ON d.id = c.acteur_id LEFT JOIN od_groupes o ON o.abrev = d.groupe`+
		own.sql()+` GROUP BY c.acteur_id ORDER BY n DESC LIMIT 10`, own.args...)
	if err == nil {
		for rows.Next() {
			var p partner
			rows.Scan(&p.ID, &p.Nom, &p.Groupe, &p.Couleur, &p.N)
			partners = append(partners, p)
		}
		rows.Close()
	}
	var cosigned int
	s.store.db.QueryRow(`SELECT COUNT(*) FROM od_cosign c JOIN od_amdts a ON a.id=c.amdt_id`+f.sql("c.acteur_id = ?"), append(append([]any{}, f.args...), id)...).Scan(&cosigned) // PK prefix on acteur_id
	// Rank of the deputy by volume among deputies (same filters).
	var rank int
	s.store.db.QueryRow(`SELECT COUNT(*) + 1 FROM (SELECT a.auteur_id, COUNT(*) n FROM od_amdts a`+f.sql("a.auteur_type = 'Député'")+` GROUP BY a.auteur_id) WHERE n > ?`, append(append([]any{}, f.args...), m.N)...).Scan(&rank)

	writeJSON(w, http.StatusOK, map[string]any{
		"depute": info, "metrics": m, "cosignes": cosigned, "rang": rank, "auteurs": allAuteurs,
		"groupe":    map[string]any{"metrics": grp, "auteurs": grpAuteurs},
		"assemblee": map[string]any{"metrics": all, "auteurs": allAuteurs},
		"mensuel":   monthly, "par_statut": byStatut, "par_operation": byOp, "textes": textes, "partenaires": partners,
	})
}

// GET /api/legis/temps — daily / weekday / month-of-year / hour patterns.
func (s *Server) handleLegisTemps(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	f, ok := filterOr400(w, r)
	if !ok {
		return
	}
	daily, err := s.store.series("a.date_depot", f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Day of week (0 = dimanche) of deposits.
	weekday, _ := s.store.countBy("strftime('%w', a.date_depot)", f)
	// Month of year × year of deposits.
	moisAnnee := map[string]map[string]int{}
	rows, err := s.store.db.Query(`SELECT substr(a.date_depot,6,2), substr(a.date_depot,1,4), COUNT(*) FROM od_amdts a`+f.sql("a.date_depot <> ''")+` GROUP BY 1,2`, f.args...)
	if err == nil {
		for rows.Next() {
			var m, y string
			var n int
			rows.Scan(&m, &y, &n)
			if moisAnnee[m] == nil {
				moisAnnee[m] = map[string]int{}
			}
			moisAnnee[m][y] = n
		}
		rows.Close()
	}
	// Decisions: hour of day and weekday of the "sort" (vote), local time as published.
	type hourRow struct {
		Heure   string `json:"heure"`
		Adoptes int    `json:"adoptes"`
		Rejetes int    `json:"rejetes"`
		Autres  int    `json:"autres"`
	}
	heures := []hourRow{}
	rows, err = s.store.db.Query(`SELECT substr(a.date_sort,12,2) h, SUM(a.statut='adopte'), SUM(a.statut='rejete'), SUM(a.statut NOT IN ('adopte','rejete'))
		FROM od_amdts a`+f.sql("length(a.date_sort) >= 13", "substr(a.date_sort,12,8) <> '00:00:00'")+` GROUP BY h ORDER BY h`, f.args...)
	if err == nil {
		for rows.Next() {
			var h hourRow
			rows.Scan(&h.Heure, &h.Adoptes, &h.Rejetes, &h.Autres)
			heures = append(heures, h)
		}
		rows.Close()
	}
	decisionsJour, _ := s.store.countBy("substr(a.date_sort,1,10)", amdtFilter{where: append(append([]string{}, f.where...), "a.date_sort <> ''", "a.statut IN ('adopte','rejete','tombe','non_soutenu')"), args: f.args})
	// Busiest days.
	top := append([]SeriesPoint{}, daily...)
	sort.Slice(top, func(i, j int) bool { return top[i].N > top[j].N })
	if len(top) > 10 {
		top = top[:10]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"quotidien": daily, "jour_semaine": weekday, "mois_annee": moisAnnee,
		"heures_decision": heures, "decisions_quotidiennes": decisionsJour, "jours_records": top,
	})
}

// reTexteNum recognises a document number in a (normalized) search: "3305",
// "n° 3305", "Proposition de loi, n° 3305". "loi n° 2025-12" is a law number,
// searched as text.
var reTexteNum = regexp.MustCompile(`^0*(\d{1,5})$|(?:^|[\s,(])n\s?[°ºo]\.?\s*0*(\d{1,5})(?:$|[\s,;.)])`)

func texteNumQuery(norm string) string {
	if m := reTexteNum.FindStringSubmatch(norm); m != nil {
		return m[1] + m[2]
	}
	return ""
}

// GET /api/legis/textes — every text of the legislature.
func (s *Server) handleLegisTextes(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	num := ""
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		norm := NormalizeSearch(v)
		if num = texteNumQuery(norm); num != "" {
			where, args = append(where, "(t.numeros LIKE ? OR t.search LIKE ?)"), append(args, "% "+num+" %", "%"+norm+"%")
		} else {
			where, args = append(where, "t.search LIKE ?"), append(args, "%"+norm+"%")
		}
	}
	if l := splitList(q.Get("statut")); len(l) > 0 {
		where = append(where, "t.statut IN ("+strings.TrimSuffix(strings.Repeat("?,", len(l)), ",")+")")
		for _, v := range l {
			args = append(args, v)
		}
	}
	if v := q.Get("procedure"); v != "" {
		where, args = append(where, "t.procedure = ?"), append(args, v)
	}
	if v := q.Get("from"); reDate.MatchString(v) {
		where, args = append(where, "t.date_maj >= ?"), append(args, v)
	}
	if v := q.Get("to"); reDate.MatchString(v) {
		where, args = append(where, "t.date_depot <= ?"), append(args, v)
	}
	if q.Get("votes") == "1" {
		where = append(where, "EXISTS (SELECT 1 FROM od_votes v WHERE v.texte_id = t.id AND v.chambre='AN') AND t.statut NOT IN ('censure_adoptee','censure_rejetee','clos')")
	}
	if q.Get("amendes") == "1" {
		where = append(where, "COALESCE(am.n,0) > 0")
	}
	sorts := map[string]string{
		"recent": "t.date_maj DESC", "depot": "t.date_depot DESC", "amendements": "COALESCE(am.n,0) DESC",
		"adoptes": "COALESCE(am.adoptes,0) DESC", "titre": "t.titre COLLATE NOCASE ASC", "vote": "t.date_vote_an DESC",
	}
	order := sorts[q.Get("sort")]
	if order == "" {
		order = sorts["recent"]
	}
	if num != "" { // digits only: the text bearing that number comes first
		order = "(t.numeros LIKE '% " + num + " %') DESC, " + order
	}
	limit, offset := 50, 0
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, 500)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	from := ` FROM od_textes t LEFT JOIN (SELECT texte_id, COUNT(*) n, SUM(statut='adopte') adoptes, COUNT(DISTINCT NULLIF(groupe,'')) groupes FROM od_amdts GROUP BY texte_id) am ON am.texte_id = t.id
		WHERE ` + strings.Join(where, " AND ")
	var total int
	if err := s.store.db.QueryRow(`SELECT COUNT(*)`+from, args...).Scan(&total); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := s.store.db.Query(`SELECT t.id, t.titre, t.url, t.procedure, t.statut, t.etape, t.date_depot, t.date_maj, t.dernier_acte, t.date_vote_an, t.date_promulgation, t.loi_numero, t.loi_url, COALESCE(t.legislature,''), COALESCE(t.numero,''), COALESCE(t.source,''),
		COALESCE(am.n,0), COALESCE(am.adoptes,0), COALESCE(am.groupes,0), (SELECT COUNT(*) FROM od_votes v WHERE v.texte_id=t.id)`+from+` ORDER BY `+order+`, t.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type row struct {
		ID, Titre, URL, Procedure, Statut, Etape string
		DateDepot, DateMaj, DernierActe          string
		DateVoteAN, DatePromulgation             string
		LoiNumero, LoiURL, Legislature, Numero   string
		Source                                   string
		N, Adoptes, Groupes, Votes               int
	}
	out := []map[string]any{}
	for rows.Next() {
		var t row
		if err := rows.Scan(&t.ID, &t.Titre, &t.URL, &t.Procedure, &t.Statut, &t.Etape, &t.DateDepot, &t.DateMaj, &t.DernierActe, &t.DateVoteAN, &t.DatePromulgation, &t.LoiNumero, &t.LoiURL, &t.Legislature, &t.Numero, &t.Source, &t.N, &t.Adoptes, &t.Groupes, &t.Votes); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, map[string]any{
			"id": t.ID, "titre": t.Titre, "url": t.URL, "procedure": t.Procedure, "statut": t.Statut, "etape": t.Etape,
			"date_depot": t.DateDepot, "date_maj": t.DateMaj, "dernier_acte": t.DernierActe, "date_vote_an": t.DateVoteAN,
			"date_promulgation": t.DatePromulgation, "loi_numero": t.LoiNumero, "loi_url": t.LoiURL,
			"amendements": t.N, "adoptes": t.Adoptes, "groupes": t.Groupes, "votes": t.Votes, "legislature": t.Legislature, "numero": t.Numero, "source": t.Source,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"textes": out, "total": total})
}

// GET /api/legis/textes/{id} — one text: votes and amendments by group.
func (s *Server) handleLegisTexte(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	id := r.PathValue("id")
	var t struct {
		ID, Titre, URL, Procedure, Statut, Etape, DateDepot, DateMaj, DernierActe, DatePromulgation, LoiNumero, LoiURL, Numero string
	}
	err := s.store.db.QueryRow(`SELECT id, titre, url, procedure, statut, etape, date_depot, date_maj, dernier_acte, date_promulgation, loi_numero, loi_url, COALESCE(numero,'') FROM od_textes WHERE id=?`, id).
		Scan(&t.ID, &t.Titre, &t.URL, &t.Procedure, &t.Statut, &t.Etape, &t.DateDepot, &t.DateMaj, &t.DernierActe, &t.DatePromulgation, &t.LoiNumero, &t.LoiURL, &t.Numero)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "texte inconnu")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	votes := []map[string]any{}
	rows, err := s.store.db.Query(`SELECT date, chambre, lecture, libelle, decision, adopte FROM od_votes WHERE texte_id=? ORDER BY date`, id)
	if err == nil {
		for rows.Next() {
			var d, c, l, lib, dec string
			var a bool
			rows.Scan(&d, &c, &l, &lib, &dec, &a)
			votes = append(votes, map[string]any{"date": d, "chambre": c, "lecture": l, "libelle": lib, "decision": dec, "adopte": a})
		}
		rows.Close()
	}
	f := amdtFilter{where: []string{"a.texte_id = ?"}, args: []any{id}}
	m, _ := s.store.metrics(f)
	byGroup := []map[string]any{}
	rows, err = s.store.db.Query(`SELECT a.groupe, CASE WHEN a.auteur_type IN ('Gouvernement') THEN 'Gouvernement' WHEN a.groupe <> '' THEN a.groupe ELSE a.auteur_type END k, COALESCE(g.couleur,''), COUNT(*), SUM(a.statut='adopte'), SUM(a.statut='rejete'), SUM(a.statut='irrecevable')
		FROM od_amdts a LEFT JOIN od_groupes g ON g.abrev=a.groupe WHERE a.texte_id=? GROUP BY k ORDER BY 4 DESC`, id)
	if err == nil {
		for rows.Next() {
			var g, ab, col string
			var n, ad, rj, ir int
			rows.Scan(&g, &ab, &col, &n, &ad, &rj, &ir)
			byGroup = append(byGroup, map[string]any{"groupe_id": g, "groupe": ab, "couleur": col, "n": n, "adoptes": ad, "rejetes": rj, "irrecevables": ir})
		}
		rows.Close()
	}
	articles, _ := s.store.countBy("COALESCE(NULLIF(a.article,''),'(sans article)')", f)
	sort.Slice(articles, func(i, j int) bool { return articles[i].N > articles[j].N })
	if len(articles) > 15 {
		articles = articles[:15]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"texte": map[string]any{"id": t.ID, "titre": t.Titre, "url": t.URL, "procedure": t.Procedure, "statut": t.Statut, "etape": t.Etape,
			"date_depot": t.DateDepot, "date_maj": t.DateMaj, "dernier_acte": t.DernierActe, "date_promulgation": t.DatePromulgation, "loi_numero": t.LoiNumero, "loi_url": t.LoiURL, "numero": t.Numero},
		"votes": votes, "metrics": m, "par_groupe": byGroup, "articles": articles,
	})
}

// GET /api/legis/amendements — paginated list for drill-down.
func (s *Server) handleLegisAmendements(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	f, ok := filterOr400(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, offset := 25, 0
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, 200)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	order := "a.date_depot DESC, a.id DESC"
	switch q.Get("sort") {
	case "ampleur":
		order = "(a.mots_ajoutes + a.mots_supprimes) DESC, a.id DESC"
	case "cosign":
		order = "a.nb_cosign DESC, a.id DESC"
	case "ancien":
		order = "a.date_depot ASC, a.id ASC"
	}
	var total int
	if err := s.store.db.QueryRow(`SELECT COUNT(*) FROM od_amdts a`+f.sql(), f.args...).Scan(&total); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := s.store.db.Query(`SELECT a.uid, a.numero, a.texte_id, COALESCE(t.titre,''), a.article, a.auteur_type, a.auteur_id, COALESCE(d.prenom || ' ' || d.nom, ''),
		COALESCE(a.groupe,''), COALESCE(g.couleur,''), a.nb_cosign, a.date_depot, a.date_sort, a.statut, a.etat, a.operation, a.mots_ajoutes, a.mots_supprimes,
		a.suppression_totale, a.credits_eur, a.seance, a.avant, a.apres, a.dispositif, a.expose, COALESCE(a.texte_ref,''), COALESCE(a.alinea,0)
		FROM od_amdts a LEFT JOIN od_textes t ON t.id=a.texte_id LEFT JOIN od_acteurs d ON d.id=a.auteur_id LEFT JOIN od_groupes g ON g.abrev=a.groupe`+
		f.sql()+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(f.args, limit, offset)...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var uid, num, tid, titre, art, atype, nom, grp, col, dd, ds, st, etat, op, avant, apres, disp, expo, ref string
		var aid int64
		var cos, add, rem, supp, seance, alinea int
		var credits int64
		if err := rows.Scan(&uid, &num, &tid, &titre, &art, &atype, &aid, &nom, &grp, &col, &cos, &dd, &ds, &st, &etat, &op, &add, &rem, &supp, &credits, &seance, &avant, &apres, &disp, &expo, &ref, &alinea); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, map[string]any{
			"uid": uid, "numero": num, "texte_id": tid, "texte": titre, "article": art, "auteur_type": atype, "auteur_id": aid, "auteur": nom,
			"groupe": grp, "couleur": col, "cosignataires": cos, "date_depot": dd, "date_sort": ds, "statut": st, "etat": etat,
			"operation": op, "mots_ajoutes": add, "mots_supprimes": rem, "suppression_totale": supp == 1, "credits_eur": credits,
			"seance": seance == 1, "avant": avant, "apres": apres, "dispositif": disp, "expose": expo, "texte_ref": ref, "alinea": alinea,
			"url": "https://www.assemblee-nationale.fr/dyn/17/amendements/" + uid,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"amendements": out, "total": total})
}

// POST /api/legis/import — trigger a re-import (download if changed).
func (s *Server) handleLegisImport(w http.ResponseWriter, r *http.Request) {
	if s.importer == nil {
		writeError(w, http.StatusServiceUnavailable, "import désactivé")
		return
	}
	if s.importer.Status().Running {
		writeError(w, http.StatusConflict, "import déjà en cours")
		return
	}
	go func() {
		s.importer.Run(context.Background(), false)
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}
