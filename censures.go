package main

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Motions of censure (article 49 of the Constitution), built from the
// censure votes (scrutins of type MOC) and the dossiers that hold them.

type Censure struct {
	Scrutin     int64  `json:"scrutin"`
	DateVote    string `json:"date_vote"`
	DateDepot   string `json:"date_depot"`
	Article     string `json:"article"` // 49-2 | 49-3
	Auteurs     string `json:"auteurs"` // "Mme Mathilde Panot et 57 députés", from the vote title
	Titre       string `json:"titre"`
	DossierID   string `json:"dossier_id"`
	Dossier     string `json:"dossier"` // dossier title (the text engaged, for a 49.3)
	Pour        int    `json:"pour"`
	Requis      int    `json:"requis"` // absolute majority of the members
	Adoptee     bool   `json:"adoptee"`
	GvtDebut    string `json:"gouvernement_debut"`
	GvtFin      string `json:"gouvernement_fin"`
	URLScrutin  string `json:"url_scrutin"`
	URLDossier  string `json:"url_dossier"`
	MemeSeance  int    `json:"meme_seance"` // motions voted the same day
	ParGroupe   []kv   `json:"par_groupe"`  // "pour" votes by group
	Signataires int    `json:"signataires"` // from the title, 0 when unknown
}

type kv struct {
	K string `json:"k"`
	N int    `json:"n"`
}

var (
	reCensureAuteurs = regexp.MustCompile(`(?i)\bpar (.+?)\.?$`)
	reCivilite       = regexp.MustCompile(`\b(?:Mme|M\.) `)
	reCensureNb      = regexp.MustCompile(`(?i)et (\d+) (?:de ses collègues|de leurs collègues|députés|députées|membres|collègues)`)
)

func (s *Store) Censures() ([]Censure, error) {
	rows, err := s.db.Query(`SELECT s.id, s.date, COALESCE(m.date_depot,''), COALESCE(m.article,''), COALESCE(s.titre,''), COALESCE(m.dossier_id,''),
		COALESCE(t.titre,''), COALESCE(t.url,''), COALESCE(s.pour,0), COALESCE(s.requis,0), s.adopte,
		COALESCE((SELECT g.date_debut FROM od_organes g WHERE g.type='GOUVERNEMENT' AND g.date_debut <= s.date ORDER BY g.date_debut DESC LIMIT 1),''),
		COALESCE((SELECT COALESCE(g.date_fin,'') FROM od_organes g WHERE g.type='GOUVERNEMENT' AND g.date_debut <= s.date ORDER BY g.date_debut DESC LIMIT 1),''),
		(SELECT COUNT(*) FROM od_scrutins x WHERE x.type='MOC' AND x.date = s.date)
		FROM od_scrutins s LEFT JOIN od_motions m ON m.scrutin = s.id LEFT JOIN od_textes t ON t.id = m.dossier_id
		WHERE s.type = 'MOC' ORDER BY s.date DESC, s.id DESC`)
	if err != nil {
		return nil, err
	}
	out := []Censure{}
	idx := map[int64]int{}
	for rows.Next() {
		var c Censure
		var url string
		if err := rows.Scan(&c.Scrutin, &c.DateVote, &c.DateDepot, &c.Article, &c.Titre, &c.DossierID, &c.Dossier, &url, &c.Pour, &c.Requis, &c.Adoptee, &c.GvtDebut, &c.GvtFin, &c.MemeSeance); err != nil {
			rows.Close()
			return nil, err
		}
		// The vote title states the article and the authors.
		low := strings.ToLower(c.Titre)
		switch {
		case strings.Contains(low, "alinéa 3"):
			c.Article = "49-3"
		case strings.Contains(low, "alinéa 2"):
			c.Article = "49-2"
		}
		if m := reCensureAuteurs.FindStringSubmatch(c.Titre); m != nil {
			c.Auteurs = m[1]
		}
		if m := reCensureNb.FindStringSubmatch(c.Titre); m != nil {
			n, _ := strconv.Atoi(m[1])
			// named authors ("Mme X, M. Y et 40 députés") plus the others
			named := len(reCivilite.FindAllString(c.Auteurs, -1))
			c.Signataires = n + max(1, named)
		}
		c.URLDossier = url
		c.URLScrutin = "https://www.assemblee-nationale.fr/dyn/17/scrutins/" + strconv.FormatInt(c.Scrutin, 10)
		idx[c.Scrutin] = len(out)
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// "Pour" votes by political group, at the time of the vote.
	rows, err = s.db.Query(`SELECT v.scrutin, COALESCE(NULLIF(a.groupe,''),'NI'), COUNT(*) FROM od_scrutin_votes v
		JOIN od_scrutins s ON s.id = v.scrutin AND s.type='MOC' LEFT JOIN od_acteurs a ON a.id = v.acteur_id
		WHERE v.position = 'pour' GROUP BY 1, 2 ORDER BY 1, 3 DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var e kv
		if err := rows.Scan(&id, &e.K, &e.N); err != nil {
			return nil, err
		}
		if i, ok := idx[id]; ok {
			out[i].ParGroupe = append(out[i].ParGroupe, e)
		}
	}
	return out, rows.Err()
}

// GET /api/legis/censures — every motion of censure voted in the 17e.
func (s *Server) handleLegisCensures(w http.ResponseWriter, r *http.Request) {
	if !s.legisReady(w) {
		return
	}
	list, err := s.store.Censures()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	adoptees := 0
	for _, c := range list {
		if c.Adoptee {
			adoptees++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"censures": list, "total": len(list), "adoptees": adoptees,
		"note": "Groupe des votants à la date des données, pas à la date du vote."})
}
