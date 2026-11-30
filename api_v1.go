package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Stable, versioned API for other applications (Hémicycle first).
//
//   GET /api/v1/meta                    data date, method version, counts
//   GET /api/v1/deputes[?actifs=0]      every deputy: identity, stats, index
//   GET /api/v1/deputes/{id}            one deputy (PA123 or 123) + mandates
//   GET /api/v1/amendements/recents     latest amendment events
//   GET /api/v1/score/methode           the index rule, weights and limits
//
// Responses carry an ETag derived from the import date and the method
// version: a client polling with If-None-Match gets 304 until the data change.
// Field names are part of the contract: add fields, never rename or remove
// them within v1.

const APIVersion = "v1"

type DeputeV1 struct {
	ID              string           `json:"id"` // PA123
	Nom             string           `json:"nom"`
	Prenom          string           `json:"prenom"`
	NomFamille      string           `json:"nom_famille"`
	Civilite        string           `json:"civilite"`
	Groupe          string           `json:"groupe"`
	GroupeLibelle   string           `json:"groupe_libelle"`
	Couleur         string           `json:"couleur"`
	Departement     string           `json:"departement"`
	Circonscription string           `json:"circonscription"`
	Commission      string           `json:"commission"`
	Actif           bool             `json:"actif"`
	URL             string           `json:"url"`
	Mois            float64          `json:"mois"`
	Evaluable       bool             `json:"evaluable"`
	IVP             float64          `json:"ivp"`
	Rang            int              `json:"rang"`
	Percentile      float64          `json:"percentile"`
	Composantes     []ScoreComponent `json:"composantes"`
	Stats           DeputeStats      `json:"stats"`
	Mandats         []MandatV1       `json:"mandats,omitempty"`
}

type MandatV1 struct {
	Debut string `json:"debut"`
	Fin   string `json:"fin,omitempty"`
}

type AmendementV1 struct {
	ID         string `json:"id"`
	DeputeID   string `json:"depute_id"`
	Nom        string `json:"nom"`
	Numero     string `json:"numero"`
	Titre      string `json:"titre"`
	Article    string `json:"article"`
	Statut     string `json:"statut"` // adopte | rejete | … | en_cours
	StatutLib  string `json:"statut_libelle"`
	Cosmetique bool   `json:"cosmetique"`
	Date       string `json:"date"` // decision date, else deposit date
	TexteID    string `json:"texte_id"`
	Texte      string `json:"texte"`
	URL        string `json:"url"`
}

// v1 adds ETag / 304 handling, then the response cache.
func (s *Server) v1(h http.HandlerFunc) http.HandlerFunc {
	cached := s.cached(h)
	return func(w http.ResponseWriter, r *http.Request) {
		imp, _ := s.store.GetMeta("od_last_import")
		sum := sha256.Sum256([]byte(APIVersion + "|" + ScoreVersion + "|" + imp + "|" + r.URL.Path + "?" + r.URL.RawQuery))
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-API-Version", APIVersion)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		cached(w, r)
	}
}

func (s *Server) v1Ready(w http.ResponseWriter) bool {
	var n int
	s.store.db.QueryRow(`SELECT COUNT(*) FROM od_scores`).Scan(&n)
	if n == 0 {
		writeError(w, http.StatusServiceUnavailable, "données de la législature pas encore importées")
		return false
	}
	return true
}

type acteurInfo struct {
	prenom, nom, civ, groupe, libelle, couleur, dep, circo, commission string
}

func (s *Store) acteurInfos() (map[int64]acteurInfo, error) {
	rows, err := s.db.Query(`SELECT a.id, COALESCE(a.prenom,''), COALESCE(a.nom,''), COALESCE(a.civ,''), COALESCE(a.groupe,''), COALESCE(g.libelle,''), COALESCE(g.couleur,''),
		COALESCE(a.departement,''), COALESCE(a.circo,''), COALESCE(a.commission,'')
		FROM od_acteurs a LEFT JOIN od_groupes g ON g.abrev = a.groupe WHERE a.is_depute = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]acteurInfo{}
	for rows.Next() {
		var id int64
		var a acteurInfo
		if err := rows.Scan(&id, &a.prenom, &a.nom, &a.civ, &a.groupe, &a.libelle, &a.couleur, &a.dep, &a.circo, &a.commission); err != nil {
			return nil, err
		}
		out[id] = a
	}
	return out, rows.Err()
}

func toV1(d DeputeScore, a acteurInfo) DeputeV1 {
	return DeputeV1{
		ID: d.UID, Nom: d.Nom, Prenom: a.prenom, NomFamille: a.nom, Civilite: a.civ,
		Groupe: a.groupe, GroupeLibelle: a.libelle, Couleur: a.couleur, Departement: a.dep, Circonscription: a.circo,
		Commission: a.commission, Actif: d.Actif, URL: "https://www.assemblee-nationale.fr/dyn/deputes/" + d.UID,
		Mois: d.Mois, Evaluable: d.Evaluable, IVP: d.IVP, Rang: d.Rang, Percentile: d.Percentile, Composantes: d.Composantes, Stats: d.Stats,
	}
}

func (s *Server) handleV1Meta(w http.ResponseWriter, r *http.Request) {
	counts, _ := s.store.LegisCounts()
	imp, _ := s.store.GetMeta("od_last_import")
	var actifs int
	var date sql.NullString
	s.store.db.QueryRow(`SELECT COUNT(*) FROM od_acteurs WHERE actif = 1`).Scan(&actifs)
	s.store.db.QueryRow(`SELECT MAX(json_extract(data,'$.date_donnees')) FROM od_scores`).Scan(&date)
	writeJSON(w, http.StatusOK, map[string]any{
		"api_version": APIVersion, "score_version": ScoreVersion, "derniere_import": imp,
		"date_donnees": date.String, "deputes_actifs": actifs, "volumes": counts,
		"source": "https://data.assemblee-nationale.fr (17e législature)",
	})
}

func (s *Server) handleV1Deputes(w http.ResponseWriter, r *http.Request) {
	if !s.v1Ready(w) {
		return
	}
	actifs := r.URL.Query().Get("actifs") != "0"
	scores, err := s.store.Scores(actifs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	infos, err := s.store.acteurInfos()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]DeputeV1, 0, len(scores))
	for _, d := range scores {
		out = append(out, toV1(d, infos[d.ID]))
	}
	imp, _ := s.store.GetMeta("od_last_import")
	writeJSON(w, http.StatusOK, map[string]any{"api_version": APIVersion, "score_version": ScoreVersion, "derniere_import": imp, "deputes": out})
}

func (s *Server) handleV1Depute(w http.ResponseWriter, r *http.Request) {
	if !s.v1Ready(w) {
		return
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(r.PathValue("id"), "PA"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "identifiant invalide")
		return
	}
	d, err := s.store.Score(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "député inconnu")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	infos, err := s.store.acteurInfos()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	v := toV1(d, infos[id])
	rows, err := s.store.db.Query(`SELECT debut, COALESCE(fin,'') FROM od_mandats WHERE acteur_id = ? ORDER BY debut`, id)
	if err == nil {
		for rows.Next() {
			var m MandatV1
			rows.Scan(&m.Debut, &m.Fin)
			v.Mandats = append(v.Mandats, m)
		}
		rows.Close()
	}
	writeJSON(w, http.StatusOK, v)
}

var statutLibelles = map[string]string{
	"adopte": "Adopté", "rejete": "Rejeté", "tombe": "Tombé", "non_soutenu": "Non soutenu",
	"retire": "Retiré", "irrecevable": "Irrecevable", "en_cours": "Déposé",
}

func (s *Server) handleV1Recents(w http.ResponseWriter, r *http.Request) {
	if !s.v1Ready(w) {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	where := []string{"a.auteur_type IN ('Député','Rapporteur')"}
	var args []any
	if dep := q.Get("depute"); dep != "" {
		id, err := strconv.ParseInt(strings.TrimPrefix(dep, "PA"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "député invalide")
			return
		}
		where = append(where, "a.auteur_id = ?")
		args = append(args, id)
	}
	if st := q.Get("statut"); st != "" {
		where = append(where, "a.statut = ?")
		args = append(args, st)
	}
	if since := q.Get("depuis"); since != "" {
		where = append(where, "COALESCE(NULLIF(substr(a.date_sort,1,10),''), a.date_depot) >= ?")
		args = append(args, since)
	}
	args = append(args, limit)
	rows, err := s.store.db.Query(`SELECT a.uid, a.auteur_id, TRIM(COALESCE(ac.prenom,'')||' '||COALESCE(ac.nom,'')), COALESCE(a.numero,''), COALESCE(a.article,''),
		COALESCE(a.statut,''), COALESCE(a.cosmetique,0), COALESCE(NULLIF(substr(a.date_sort,1,10),''), a.date_depot), COALESCE(a.texte_id,''), COALESCE(t.titre,'')
		FROM od_amdts a LEFT JOIN od_acteurs ac ON ac.id = a.auteur_id LEFT JOIN od_textes t ON t.id = a.texte_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY COALESCE(NULLIF(substr(a.date_sort,1,10),''), a.date_depot) DESC, a.id DESC LIMIT ?`, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []AmendementV1{}
	for rows.Next() {
		var a AmendementV1
		var aid int64
		var cos int
		if err := rows.Scan(&a.ID, &aid, &a.Nom, &a.Numero, &a.Article, &a.Statut, &cos, &a.Date, &a.TexteID, &a.Texte); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.DeputeID = "PA" + strconv.FormatInt(aid, 10)
		a.Cosmetique = cos == 1
		a.StatutLib = statutLibelles[a.Statut]
		if a.StatutLib == "" {
			a.StatutLib = a.Statut
		}
		a.Titre = "Amendement " + a.Numero
		a.URL = "https://www.assemblee-nationale.fr/dyn/17/amendements/" + a.ID
		out = append(out, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"amendements": out})
}

func (s *Server) handleV1Methode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, ScoreMethod())
}
