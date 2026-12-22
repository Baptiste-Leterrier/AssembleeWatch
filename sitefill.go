package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The open data archives sometimes stay frozen for days while the website
// goes on. FillFromSite adds the dossiers they lack from the public list of
// dossiers (title, number, deposit, stage). Such rows carry source = 'site'
// and are replaced by the archive's record as soon as it is published.
// Amendments and votes are not on that list: they wait for the archives.

const (
	siteBase     = "https://www.assemblee-nationale.fr"
	sitePageSize = 100
	siteMaxPages = 6
	sourceSite   = "site"
)

// siteDelay follows the Crawl-delay of the site's robots.txt (tests shorten it).
var siteDelay = 30 * time.Second

var (
	reSiteNum   = regexp.MustCompile(`n°\s*(\d+)`)
	reSiteDepot = regexp.MustCompile(`Dépôt[^()]*? le (?:\p{L}+ )?(\d{1,2})(?:er)? (\p{L}+) (\d{4})`)
	reSiteText  = regexp.MustCompile(`/textes/l17b0*(\d+)_`)
)

var moisFR = map[string]int{"janvier": 1, "fevrier": 2, "mars": 3, "avril": 4, "mai": 5, "juin": 6,
	"juillet": 7, "aout": 8, "septembre": 9, "octobre": 10, "novembre": 11, "decembre": 12}

// siteProcedure maps the website's label to the open data's one, so both
// sources share the same filter values.
func siteProcedure(label string) string {
	l := strings.ToLower(label)
	switch {
	case l == "proposition de loi", l == "projet de loi":
		return label + " ordinaire"
	case strings.HasSuffix(l, "de loi constitutionnelle"):
		return "Projet ou proposition de loi constitutionnelle"
	case strings.HasSuffix(l, "de loi organique"):
		return "Projet ou proposition de loi organique"
	case l == "proposition de résolution":
		return "Résolution"
	}
	return label
}

func siteStatut(line string) string {
	l := strings.ToLower(line)
	switch {
	case strings.HasPrefix(l, "en cours"):
		return "en_cours"
	case strings.Contains(l, "promulgu"):
		return "promulgue"
	case strings.Contains(l, "rejet"):
		return "rejete"
	case strings.Contains(l, "retir"):
		return "retire"
	case strings.Contains(l, "adopt"), strings.Contains(l, "définitive"):
		return "adopte"
	}
	return "en_cours"
}

// parseSiteDossiers reads the list page into open data records.
func parseSiteDossiers(page, baseURL string) []odTexte {
	var out []odTexte
	for _, b := range splitDossierBlocks(page) {
		id, link := reDataID.FindStringSubmatch(b), reLinkBig.FindStringSubmatch(b)
		if id == nil || link == nil {
			continue
		}
		uid, _, _ := strings.Cut(strings.TrimSpace(id[1]), " ")
		t := odTexte{ID: uid, Titre: stripTags(link[2]), Legislature: "17", Type: "autre", Statut: "en_cours"}
		if !strings.HasPrefix(uid, "DLR5L17N") || t.Titre == "" {
			continue
		}
		t.URL = html.UnescapeString(link[1])
		if !strings.HasPrefix(t.URL, "http") {
			t.URL = strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(t.URL, "/")
		}
		if m := reTypeBold.FindStringSubmatch(b); m != nil {
			// Without a type, the first bold text is the number of the deposit.
			if label := stripTags(m[1]); !strings.HasPrefix(label, "n°") {
				t.Procedure = siteProcedure(label)
			}
		}
		switch l := strings.ToLower(t.Procedure); {
		case strings.HasPrefix(l, "proposition de loi"):
			t.Type = "PPL"
		case strings.HasPrefix(l, "projet de loi"):
			t.Type = "PJL"
		}
		text := stripTags(b)
		if m := reSiteDepot.FindStringSubmatch(text); m != nil {
			if mo := moisFR[NormalizeSearch(m[2])]; mo > 0 {
				d, _ := strconv.Atoi(m[1])
				t.DateDepot = fmt.Sprintf("%s-%02d-%02d", m[3], mo, d)
				t.DateMaj = t.DateDepot
			}
		}
		// Bills coming from the Senate show the Senate's number: only trust the
		// displayed one for deposits made at the Assemblée.
		if m := reSiteText.FindStringSubmatch(b); m != nil {
			t.Numero = m[1]
		} else if m := reSiteNum.FindStringSubmatch(text); m != nil && strings.Contains(b, "logo_an") {
			t.Numero = m[1]
		}
		if t.Numero != "" {
			t.Numeros = []string{t.Numero}
		}
		if m := reStatusLine.FindStringSubmatch(b); m != nil {
			line := stripTags(m[1])
			t.Statut, t.Etape = siteStatut(line), stageFromStatusLine(line)
		} else {
			t.Etape = StageDepot
		}
		out = append(out, t)
	}
	return out
}

// FillFromSite adds or refreshes the dossiers missing from the archives and
// returns how many rows changed. It does nothing before the first import or
// while an import runs.
func (im *Importer) FillFromSite(ctx context.Context) (n int, err error) {
	if im.Offline || !im.run.TryLock() {
		return 0, nil
	}
	defer im.run.Unlock()
	known, err := im.Store.archiveTextes()
	if err != nil || len(known) == 0 {
		return 0, err
	}
	n, err = im.fillFromSite(ctx, known)
	if ctx.Err() != nil {
		return n, err
	}
	// Recorded before OnImported, which tells the browsers to reload the status.
	msg := ""
	if err != nil {
		msg = err.Error()
		log.Printf("complément depuis le site : %v", err)
	} else {
		im.Store.SetMeta("od_site_checked", time.Now().UTC().Format(time.RFC3339))
	}
	im.Store.SetMeta("od_site_error", msg)
	if n > 0 {
		log.Printf("complément depuis le site : %d texte(s) ajouté(s) ou mis à jour", n)
		if im.OnImported != nil {
			im.OnImported()
		}
	}
	return n, err
}

func (im *Importer) fillFromSite(ctx context.Context, known map[string]bool) (int, error) {
	missing := map[string]odTexte{}
	for page := 1; page <= siteMaxPages; page++ {
		if page > 1 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(siteDelay):
			}
		}
		body, err := im.sitePage(ctx, page)
		if err != nil {
			return 0, err
		}
		list := parseSiteDossiers(body, siteBase)
		if len(list) == 0 && page == 1 {
			return 0, errors.New("aucun dossier lu sur le site (page modifiée ?)")
		}
		// The list runs from the latest deposit: a page holding only dossiers
		// of the archives means the gap is closed.
		fresh := 0
		for _, t := range list {
			if !known[t.ID] {
				missing[t.ID] = t
				fresh++
			}
		}
		if fresh == 0 {
			break
		}
	}
	return im.Store.saveSiteTextes(missing)
}

func (im *Importer) sitePage(ctx context.Context, page int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	url := fmt.Sprintf("%s/dyn/17/dossiers?limit=%d&page=%d", strings.TrimRight(im.SiteURL, "/"), sitePageSize, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "assemblee-watch/1.0")
	resp, err := im.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("site : HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return string(b), err
}

// archiveTextes returns the dossiers that came from the archives.
func (s *Store) archiveTextes() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT id FROM od_textes WHERE source = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *Store) saveSiteTextes(list map[string]odTexte) (int, error) {
	if len(list) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	total := 0
	for _, t := range list {
		// Never touches an archive row; an unchanged row does not count.
		res, err := tx.Exec(`INSERT INTO od_textes VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET titre=excluded.titre, url=excluded.url, procedure=excluded.procedure, statut=excluded.statut, etape=excluded.etape,
				date_depot=excluded.date_depot, date_maj=excluded.date_maj, search=excluded.search, type_texte=excluded.type_texte, numero=excluded.numero, numeros=excluded.numeros
			WHERE od_textes.source = 'site' AND (titre, url, procedure, statut, etape, date_depot, numero)
				IS NOT (excluded.titre, excluded.url, excluded.procedure, excluded.statut, excluded.etape, excluded.date_depot, excluded.numero)`,
			t.row(sourceSite)...)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	return total, tx.Commit()
}

// SourceStatus tells a frozen source from a failing sync.
type SourceStatus struct {
	Fichiers map[string]SourceFile `json:"fichiers"`
	Site     struct {
		Verifie string `json:"verifie"` // last successful reading of the list
		Textes  int    `json:"textes"`  // texts currently taken from the site
		Erreur  string `json:"erreur,omitempty"`
	} `json:"site"`
}

type SourceFile struct {
	Date    string `json:"date"`    // Last-Modified published by the Assemblée
	Verifie string `json:"verifie"` // last time the server answered about it
}

func (s *Store) SourceStatus() SourceStatus {
	st := SourceStatus{Fichiers: map[string]SourceFile{}}
	for _, f := range openDataFiles {
		var sf SourceFile
		if v, _ := s.GetMeta("od_lastmod_" + f.Key); v != "" {
			if t, err := http.ParseTime(v); err == nil {
				sf.Date = t.UTC().Format(time.RFC3339)
			}
		}
		sf.Verifie, _ = s.GetMeta("od_checked_" + f.Key)
		st.Fichiers[f.Key] = sf
	}
	st.Site.Verifie, _ = s.GetMeta("od_site_checked")
	st.Site.Erreur, _ = s.GetMeta("od_site_error")
	s.db.QueryRow(`SELECT COUNT(*) FROM od_textes WHERE source = 'site'`).Scan(&st.Site.Textes)
	return st
}
