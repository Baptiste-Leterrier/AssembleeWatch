package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Open data archives of the 17e législature (updated daily by the AN).
const openDataBase = "https://data.assemblee-nationale.fr/static/openData/repository/17"

// Optional archives may be missing (offline mode, server error) without
// blocking the import: the features that need them are then empty.
var openDataFiles = []struct {
	Key, Path string
	Optional  bool
}{
	{"amo", "/amo/tous_acteurs_mandats_organes_xi_legislature/AMO30_tous_acteurs_tous_mandats_tous_organes_historique.json.zip", false},
	{"dossiers", "/loi/dossiers_legislatifs/Dossiers_Legislatifs.json.zip", false},
	{"amendements", "/loi/amendements_div_legis/Amendements.json.zip", false},
	{"scrutins", "/loi/scrutins/Scrutins.json.zip", true},
}

// maxExpose caps the stored "exposé sommaire" (full text stays on the AN site).
const maxExpose = 700

// ImportStatus is exposed to the UI while an import runs.
type ImportStatus struct {
	Running    bool      `json:"running"`
	Phase      string    `json:"phase"`
	Done       int       `json:"done"`
	Total      int       `json:"total"`
	LastImport time.Time `json:"last_import,omitzero"`
	LastError  string    `json:"last_error,omitempty"`
}

// Importer downloads the open data archives and rebuilds the od_* tables.
type Importer struct {
	Store   *Store
	Client  *http.Client
	BaseURL string
	SiteURL string // public website, see FillFromSite
	Dir     string // cache directory for the archives
	// Offline reuses cached archives without any network request.
	Offline bool
	// OnImported runs after each successful import.
	OnImported func()

	mu     sync.Mutex
	status ImportStatus
	run    sync.Mutex
}

// openDataTransport forces HTTP/1.1: over HTTP/2 the AN CDN resets long
// streams ("stream error: INTERNAL_ERROR"), and HTTP/1.1 is as fast.
func openDataTransport() *http.Transport {
	t := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ResponseHeaderTimeout: time.Minute,
		TLSHandshakeTimeout:   30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	return t
}

func NewImporter(store *Store, dir string) *Importer {
	return &Importer{
		Store: store,
		// No global timeout: a 370 Mo archive can legitimately take long; stalls
		// are caught per attempt by the download watchdog.
		Client:  &http.Client{Transport: openDataTransport()},
		BaseURL: openDataBase,
		SiteURL: siteBase,
		Dir:     dir,
	}
}

func (im *Importer) Status() ImportStatus {
	im.mu.Lock()
	defer im.mu.Unlock()
	st := im.status
	if st.LastImport.IsZero() {
		if v, _ := im.Store.GetMeta("od_last_import"); v != "" {
			st.LastImport, _ = time.Parse(time.RFC3339, v)
		}
	}
	return st
}

func (im *Importer) setPhase(phase string, done, total int) {
	im.mu.Lock()
	im.status.Phase, im.status.Done, im.status.Total = phase, done, total
	im.mu.Unlock()
}

// Run downloads changed archives and re-imports when anything changed (or
// when the tables are empty). force re-imports even if nothing changed.
func (im *Importer) Run(ctx context.Context, force bool) (err error) {
	if !im.run.TryLock() {
		return errors.New("import déjà en cours")
	}
	defer im.run.Unlock()
	im.mu.Lock()
	im.status.Running, im.status.LastError = true, ""
	im.mu.Unlock()
	defer func() {
		im.mu.Lock()
		im.status.Running, im.status.Phase = false, ""
		if err != nil {
			im.status.LastError = err.Error()
		}
		im.mu.Unlock()
		if err != nil {
			log.Printf("open data import: %v", err)
		}
	}()

	if err := os.MkdirAll(im.Dir, 0o755); err != nil {
		return err
	}
	// Another process (server or "import" command) on the same data dir
	// would write the same .part file and database tables.
	unlock, err := lockDir(filepath.Join(im.Dir, ".import.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	changed := force
	paths := map[string]string{}
	for _, f := range openDataFiles {
		im.setPhase("Téléchargement "+f.Key, 0, 0)
		p, ch, err := im.download(ctx, f.Key, f.Path)
		if err != nil && f.Optional && ctx.Err() == nil {
			log.Printf("open data %s (facultatif) : %v", f.Key, err)
			continue
		}
		if err != nil {
			return fmt.Errorf("téléchargement %s: %w", f.Key, err)
		}
		paths[f.Key] = p
		changed = changed || ch
	}
	// A schema change drops the outdated table only: any empty one must be
	// refilled, even when the archives have not changed.
	archive, _ := im.Store.archiveTextes() // website texts do not count
	if counts, err := im.Store.LegisCounts(); err == nil && (counts["amdts"] == 0 || len(archive) == 0 || counts["acteurs"] == 0) {
		changed = true
	}
	if !changed {
		return nil
	}
	start := time.Now()
	if err := im.importAll(ctx, paths); err != nil {
		return err
	}
	im.setPhase("Calcul de l'indice des députés", 0, 0)
	if err := im.Store.ComputeScores(ctx); err != nil {
		return fmt.Errorf("indice: %w", err)
	}
	now := time.Now().UTC()
	im.Store.SetMeta("od_last_import", now.Format(time.RFC3339))
	im.mu.Lock()
	im.status.LastImport = now
	im.mu.Unlock()
	log.Printf("open data imported in %s", time.Since(start).Round(time.Second))
	if im.OnImported != nil {
		im.OnImported()
	}
	return nil
}

// Download tuning (variables so tests can shorten them).
var (
	// downloadAttempts is the number of consecutive attempts that make no
	// progress before giving up; an attempt that received bytes resets it.
	downloadAttempts = 6
	downloadMaxTries = 40
	downloadBackoff  = 2 * time.Second
	downloadStall    = 45 * time.Second
)

// download fetches path into the cache dir. It returns the local file and
// whether its content changed.
//
// The AN CDN is served by several origin nodes that report different
// Last-Modified dates for the same file, so Last-Modified is only a hint:
//   - an interrupted transfer stays in <key>.zip.part and is resumed with a
//     plain Range request, validated by the total size in Content-Range
//     (If-Range would fail on every node switch and restart from zero);
//   - "changed" is decided by the SHA-256 of the archive, so an unchanged file
//     re-sent by another node does not trigger a re-import.
//
// The archive replaces the cached one only once complete and readable as zip.
func (im *Importer) download(ctx context.Context, key, path string) (string, bool, error) {
	local := filepath.Join(im.Dir, key+".zip")
	if im.Offline {
		if _, err := os.Stat(local); err != nil {
			return "", false, fmt.Errorf("mode hors ligne : archive %s absente", local)
		}
		return local, false, nil
	}
	var lastErr error
	fails := 0
	for try := 1; try <= downloadMaxTries; try++ {
		if try > 1 {
			wait := downloadBackoff // progress was made: resume promptly
			if fails > 0 {
				wait *= time.Duration(1 << min(fails-1, 5))
			}
			log.Printf("open data %s: reprise %d dans %s (%v)", key, try, wait, lastErr)
			im.setPhase(fmt.Sprintf("Téléchargement %s (reprise %d)", key, try), 0, 0)
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(wait):
			}
		}
		p, ch, retry, progressed, err := im.downloadOnce(ctx, key, path)
		if err == nil {
			return p, ch, nil
		}
		lastErr = err
		if progressed {
			fails = 0
		} else {
			fails++
		}
		if !retry || ctx.Err() != nil || fails >= downloadAttempts {
			break
		}
	}
	if _, serr := os.Stat(local); serr == nil && ctx.Err() == nil {
		log.Printf("open data %s: %v — archive en cache conservée", key, lastErr)
		return local, false, nil
	}
	return "", false, lastErr
}

// downloadOnce makes one attempt. retry reports whether a new attempt may
// help, progressed whether any byte was written.
func (im *Importer) downloadOnce(ctx context.Context, key, path string) (local string, changed, retry, progressed bool, err error) {
	local = filepath.Join(im.Dir, key+".zip")
	part := local + ".part"
	metaKey := "od_lastmod_" + key
	sizeKey := "od_partsize_" + key

	actx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(actx, http.MethodGet, strings.TrimRight(im.BaseURL, "/")+path, nil)
	if err != nil {
		return "", false, false, false, err
	}
	req.Header.Set("User-Agent", "assemblee-watch/1.0")
	// Byte offsets must match the file: no transparent compression.
	req.Header.Set("Accept-Encoding", "identity")
	var offset, expected int64
	if v, _ := im.Store.GetMeta(sizeKey); v != "" {
		expected, _ = strconv.ParseInt(v, 10, 64)
	}
	if fi, err := os.Stat(part); err == nil && fi.Size() > 0 && expected > fi.Size() {
		offset = fi.Size()
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	} else {
		os.Remove(part)
		if lm, _ := im.Store.GetMeta(metaKey); lm != "" {
			if _, err := os.Stat(local); err == nil {
				req.Header.Set("If-Modified-Since", lm)
			}
		}
	}

	resp, err := im.Client.Do(req)
	if err != nil {
		if c := context.Cause(actx); c != nil && ctx.Err() == nil {
			err = c
		}
		return "", false, true, false, err
	}
	defer resp.Body.Close()

	flags := os.O_WRONLY | os.O_CREATE
	switch resp.StatusCode {
	case http.StatusNotModified:
		im.markChecked(key)
		return local, false, false, false, nil
	case http.StatusPartialContent:
		start, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if offset == 0 || !ok || start != offset || total != expected {
			// Another version of the archive: start over.
			os.Remove(part)
			return "", false, true, false, fmt.Errorf("reprise impossible (Content-Range %q, attendu %d octets)", resp.Header.Get("Content-Range"), expected)
		}
		flags |= os.O_APPEND
	case http.StatusOK:
		flags |= os.O_TRUNC // full body: the server ignored the Range
		offset = 0
		if resp.ContentLength > 0 {
			im.Store.SetMeta(sizeKey, strconv.FormatInt(resp.ContentLength, 10))
			expected = resp.ContentLength
		} else {
			im.Store.SetMeta(sizeKey, "")
			expected = -1
		}
	case http.StatusRequestedRangeNotSatisfiable:
		os.Remove(part)
		return "", false, true, false, errors.New("HTTP 416, reprise depuis le début")
	default:
		retry := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		return "", false, retry, false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(part, flags, 0o600)
	if err != nil {
		return "", false, false, false, err
	}
	// Stall watchdog: abort the attempt if no byte arrives for downloadStall.
	stall := time.AfterFunc(downloadStall, func() { cancel(errors.New("téléchargement bloqué")) })
	defer stall.Stop()
	pr := &progressReader{r: resp.Body, n: int(offset), fn: func(n int) {
		stall.Reset(downloadStall)
		im.setPhase("Téléchargement "+key, n>>20, int(expected)>>20)
	}}
	n, err := io.Copy(f, pr)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	progressed = n > 0
	if err != nil {
		if c := context.Cause(actx); c != nil && ctx.Err() == nil {
			err = c
		}
		return "", false, true, progressed, fmt.Errorf("%w (%d Mo reçus, reprise possible)", err, (offset+n)>>20)
	}
	if expected > 0 && offset+n != expected {
		return "", false, true, progressed, fmt.Errorf("archive tronquée : %d/%d octets", offset+n, expected)
	}
	if err := checkZip(part); err != nil {
		os.Remove(part)
		return "", false, true, progressed, fmt.Errorf("archive invalide : %w", err)
	}
	sum, err := fileSHA256(part)
	if err != nil {
		return "", false, false, progressed, err
	}
	shaKey := "od_sha_" + key
	prev, _ := im.Store.GetMeta(shaKey)
	_, haveLocal := os.Stat(local)
	if err := os.Rename(part, local); err != nil {
		return "", false, false, progressed, err
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		im.Store.SetMeta(metaKey, lm)
	}
	im.Store.SetMeta(sizeKey, "")
	im.Store.SetMeta(shaKey, sum)
	im.markChecked(key)
	changed = sum != prev || haveLocal != nil
	if !changed {
		log.Printf("open data %s: contenu identique, pas de réimport", key)
	}
	return local, changed, false, progressed, nil
}

// markChecked records that the server answered about an archive (new or not).
func (im *Importer) markChecked(key string) {
	im.Store.SetMeta("od_checked_"+key, time.Now().UTC().Format(time.RFC3339))
}

// parseContentRange reads "bytes <start>-<end>/<total>".
func parseContentRange(v string) (start, total int64, ok bool) {
	var end int64
	if _, err := fmt.Sscanf(v, "bytes %d-%d/%d", &start, &end, &total); err != nil {
		return 0, 0, false
	}
	return start, total, true
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkZip verifies the central directory is readable (a truncated download
// fails here).
func checkZip(path string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	return zr.Close()
}

type progressReader struct {
	r    io.Reader
	n    int
	last time.Time
	fn   func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += n
	if n > 0 && time.Since(p.last) > 300*time.Millisecond {
		p.last = time.Now()
		p.fn(p.n)
	}
	return n, err
}

func (im *Importer) importAll(ctx context.Context, paths map[string]string) error {
	w, err := im.Store.beginLegisImport()
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			w.rollback()
		}
	}()

	im.setPhase("Députés et groupes", 0, 0)
	if err := importAMO(ctx, paths["amo"], w); err != nil {
		return fmt.Errorf("AMO: %w", err)
	}
	im.setPhase("Dossiers législatifs", 0, 0)
	if err := importDossiers(ctx, paths["dossiers"], w); err != nil {
		return fmt.Errorf("dossiers: %w", err)
	}
	if err := importAmendements(ctx, paths["amendements"], w, func(done, total int) { im.setPhase("Amendements", done, total) }); err != nil {
		return fmt.Errorf("amendements: %w", err)
	}
	if p := paths["scrutins"]; p != "" {
		if err := importScrutins(ctx, p, w, func(done, total int) { im.setPhase("Scrutins", done, total) }); err != nil {
			return fmt.Errorf("scrutins: %w", err)
		}
	}
	im.setPhase("Enregistrement", 0, 0)
	if err := w.commit(); err != nil {
		return err
	}
	ok = true
	return nil
}

// ---------- JSON helpers: the open data mixes strings, objects, arrays and
// {"@xsi:nil":"true"} markers for the same field. ----------

func rawStr(r json.RawMessage) string {
	var s string
	if len(r) > 0 && r[0] == '"' && json.Unmarshal(r, &s) == nil {
		return s
	}
	return ""
}

func rawStrs(r json.RawMessage) []string {
	if len(r) == 0 {
		return nil
	}
	switch r[0] {
	case '"':
		if s := rawStr(r); s != "" {
			return []string{s}
		}
	case '[':
		var out []string
		var items []json.RawMessage
		if json.Unmarshal(r, &items) == nil {
			for _, it := range items {
				if s := rawStr(it); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}

// rawList returns the elements of an object-or-array field.
func rawList(r json.RawMessage) []json.RawMessage {
	if len(r) == 0 {
		return nil
	}
	if r[0] == '[' {
		var items []json.RawMessage
		json.Unmarshal(r, &items)
		return items
	}
	if r[0] == '{' {
		return []json.RawMessage{r}
	}
	return nil
}

func eachZipJSON(ctx context.Context, path, prefix string, fn func(name string, data []byte) error) (int, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	n := 0
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".json") || (prefix != "" && !strings.HasPrefix(f.Name, prefix)) {
			continue
		}
		if n%500 == 0 && ctx.Err() != nil {
			return n, ctx.Err()
		}
		rc, err := f.Open()
		if err != nil {
			return n, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return n, err
		}
		if err := fn(f.Name, data); err != nil {
			return n, fmt.Errorf("%s: %w", f.Name, err)
		}
		n++
	}
	return n, nil
}

// ---------- AMO: actors and organs ----------

type odOrgane struct{ ID, Type, Libelle, Abrev, Couleur, Debut, Fin string }

type odActeur struct {
	UID, Civ, Prenom, Nom string
	Depute                bool
	GroupeID              string
	Departement, Circo    string
	CommissionID          string      // current permanent committee
	Actif                 bool        // AN mandate ongoing
	Mandats               [][2]string // AN mandates of the 17e: [début, fin]
}

func importAMO(ctx context.Context, path string, w *legisWriter) error {
	_, err := eachZipJSON(ctx, path, "json/organe/", func(_ string, data []byte) error {
		var doc struct {
			Organe struct {
				UID           string          `json:"uid"`
				CodeType      string          `json:"codeType"`
				Libelle       string          `json:"libelle"`
				LibelleAbrege json.RawMessage `json:"libelleAbrege"`
				Couleur       json.RawMessage `json:"couleurAssociee"`
				ViMoDe        struct {
					DateDebut json.RawMessage `json:"dateDebut"`
					DateFin   json.RawMessage `json:"dateFin"`
				} `json:"viMoDe"`
			} `json:"organe"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		o := doc.Organe
		return w.organe(odOrgane{o.UID, o.CodeType, o.Libelle, rawStr(o.LibelleAbrege), rawStr(o.Couleur), rawStr(o.ViMoDe.DateDebut), rawStr(o.ViMoDe.DateFin)})
	})
	if err != nil {
		return err
	}
	_, err = eachZipJSON(ctx, path, "json/acteur/", func(_ string, data []byte) error {
		var doc struct {
			Acteur struct {
				UID       json.RawMessage `json:"uid"`
				EtatCivil struct {
					Ident struct {
						Civ    string `json:"civ"`
						Prenom string `json:"prenom"`
						Nom    string `json:"nom"`
					} `json:"ident"`
				} `json:"etatCivil"`
				Mandats struct {
					Mandat json.RawMessage `json:"mandat"`
				} `json:"mandats"`
			} `json:"acteur"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		a := doc.Acteur
		uid := rawStr(a.UID)
		if uid == "" {
			var u struct {
				Text string `json:"#text"`
			}
			json.Unmarshal(a.UID, &u)
			uid = u.Text
		}
		act := odActeur{UID: uid, Civ: a.EtatCivil.Ident.Civ, Prenom: a.EtatCivil.Ident.Prenom, Nom: a.EtatCivil.Ident.Nom}
		in17 := false
		var gpStart, comStart string
		for _, raw := range rawList(a.Mandats.Mandat) {
			var m struct {
				Legislature json.RawMessage `json:"legislature"`
				TypeOrgane  string          `json:"typeOrgane"`
				DateDebut   json.RawMessage `json:"dateDebut"`
				DateFin     json.RawMessage `json:"dateFin"`
				Mandature   struct {
					PriseFonction json.RawMessage `json:"datePriseFonction"`
				} `json:"mandature"`
				Organes struct {
					OrganeRef json.RawMessage `json:"organeRef"`
				} `json:"organes"`
				Election struct {
					Lieu struct {
						Departement json.RawMessage `json:"departement"`
						NumCirco    json.RawMessage `json:"numCirco"`
					} `json:"lieu"`
				} `json:"election"`
			}
			if json.Unmarshal(raw, &m) != nil || rawStr(m.Legislature) != "17" {
				continue
			}
			in17 = true
			switch m.TypeOrgane {
			case "ASSEMBLEE":
				act.Depute = true
				act.Departement = rawStr(m.Election.Lieu.Departement)
				act.Circo = rawStr(m.Election.Lieu.NumCirco)
				// A substitute's mandate starts at the election date; the
				// seat is actually taken at datePriseFonction.
				debut, fin := day(rawStr(m.DateDebut)), day(rawStr(m.DateFin))
				if pf := day(rawStr(m.Mandature.PriseFonction)); pf > debut {
					debut = pf
				}
				if debut != "" {
					act.Mandats = append(act.Mandats, [2]string{debut, fin})
				}
				if fin == "" {
					act.Actif = true
				}
			case "COMPER":
				start := rawStr(m.DateDebut)
				refs := rawStrs(m.Organes.OrganeRef)
				if len(refs) > 0 && rawStr(m.DateFin) == "" && start >= comStart {
					comStart, act.CommissionID = start, refs[0]
				}
			case "GP":
				start := rawStr(m.DateDebut)
				refs := rawStrs(m.Organes.OrganeRef)
				if len(refs) > 0 && start >= gpStart {
					gpStart, act.GroupeID = start, refs[0]
				}
			}
		}
		if !in17 || acteurNum(uid) == 0 {
			return nil
		}
		return w.acteur(act)
	})
	return err
}

// ---------- Dossiers législatifs ----------

type odVote struct {
	Date, Chambre, Lecture, Libelle, Decision string
	Adopte                                    bool
}

type odTexte struct {
	ID, Titre, URL, Procedure, Statut, Etape string
	DateDepot, DateMaj, DernierActe          string
	DateVoteAN, DatePromulgation             string
	LoiNumero, LoiURL                        string
	Legislature                              string
	Type                                     string   // PPL | PJL | autre
	Auteur                                   string   // first initiator (PA…)
	CommissionFond                           string   // AN committee in charge
	Numero                                   string   // AN number of the bill as tabled
	Numeros                                  []string // every AN document number of the dossier
	Votes                                    []odVote
	Motions                                  []odMotion
}

// odMotion is a motion of censure voted on (article 49 of the Constitution).
type odMotion struct {
	Scrutin             int64
	Article             string // 49-2 | 49-3
	Lecture             string
	DateDepot, DateVote string
	Adoptee             bool
}

// statusNow is the reference date for time-based statuses (tests override it).
var statusNow = time.Now

// Statuses of a dossier still open, by how long it has been idle.
const (
	interruptedAfter = 30  // days after an unfinished AN sitting with nothing since
	waitingAfter     = 180 // days after deposit without any examination
	dormantAfter     = 365 // days without any act
)

type odActe struct {
	CodeActe    string          `json:"codeActe"`
	DateActe    json.RawMessage `json:"dateActe"`
	LibelleActe struct {
		NomCanonique string `json:"nomCanonique"`
	} `json:"libelleActe"`
	StatutConclusion json.RawMessage `json:"statutConclusion"`
	CodeLoi          json.RawMessage `json:"codeLoi"`
	InfoJO           json.RawMessage `json:"infoJO"`
	OrganeRef        json.RawMessage `json:"organeRef"`
	Decision         json.RawMessage `json:"decision"`
	VoteRefs         struct {
		VoteRef json.RawMessage `json:"voteRef"`
	} `json:"voteRefs"`
	ActesLegislatifs struct {
		ActeLegislatif json.RawMessage `json:"acteLegislatif"`
	} `json:"actesLegislatifs"`
}

func day(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// lectureLabels translates the top-level procedure step codes.
var lectureLabels = map[string]string{
	"AN1": "1re lecture AN", "SN1": "1re lecture Sénat", "AN2": "2e lecture AN", "SN2": "2e lecture Sénat",
	"ANLUNI": "Lecture unique", "CMP": "Commission mixte paritaire", "ANNLEC": "Nouvelle lecture AN",
	"SNNLEC": "Nouvelle lecture Sénat", "ANLDEF": "Lecture définitive AN", "PROM": "Promulgation",
	"CC": "Conseil constitutionnel", "AN20": "Résolution", "AN3": "3e lecture AN", "SN3": "3e lecture Sénat",
}

func etapeFromCode(code string) string {
	switch {
	case strings.HasPrefix(code, "PROM"):
		return StagePromugue
	case strings.HasPrefix(code, "CMP"):
		return StageCMP
	case strings.HasPrefix(code, "SN"):
		return StageNavetteSenat
	case strings.Contains(code, "DEBATS"):
		return StageSeancePublique
	case strings.Contains(code, "COM"):
		return StageCommission
	default:
		return StageDepot
	}
}

// reDocNum extracts the number of an AN document of the 17e (bill, report,
// committee text) from its uid. Adopted texts (BTA) have their own numbering
// ("T.A. n° 12") and Senate documents another one: both are left out.
var reDocNum = regexp.MustCompile(`^([A-Z]+)ANR5L17B(TC)?0*(\d+)$`)

type docNums struct {
	bill int // number of the bill or resolution as tabled, 0 when unknown
	all  map[int]bool
}

// dossierNums indexes the document numbers by dossier: they are published in
// json/document/, not in the dossiers themselves.
func dossierNums(ctx context.Context, path string) (map[string]*docNums, error) {
	out := map[string]*docNums{}
	_, err := eachZipJSON(ctx, path, "json/document/", func(_ string, data []byte) error {
		var doc struct {
			Document struct {
				UID        string          `json:"uid"`
				DossierRef json.RawMessage `json:"dossierRef"`
			} `json:"document"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		ref := rawStr(doc.Document.DossierRef)
		m := reDocNum.FindStringSubmatch(doc.Document.UID)
		if ref == "" || m == nil {
			return nil
		}
		n, _ := strconv.Atoi(m[3])
		d := out[ref]
		if d == nil {
			d = &docNums{all: map[int]bool{}}
			out[ref] = d
		}
		d.all[n] = true
		bill := m[2] == "" && (m[1] == "PION" || m[1] == "PRJL" || m[1] == "PNRE")
		if bill && (d.bill == 0 || n < d.bill) {
			d.bill = n
		}
		return nil
	})
	return out, err
}

func importDossiers(ctx context.Context, path string, w *legisWriter) error {
	nums, err := dossierNums(ctx, path)
	if err != nil {
		return err
	}
	_, err = eachZipJSON(ctx, path, "json/dossierParlementaire/", func(_ string, data []byte) error {
		var doc struct {
			D struct {
				UID         string `json:"uid"`
				Legislature string `json:"legislature"`
				Titre       struct {
					Titre  string          `json:"titre"`
					Chemin json.RawMessage `json:"titreChemin"`
				} `json:"titreDossier"`
				Procedure struct {
					Libelle string `json:"libelle"`
				} `json:"procedureParlementaire"`
				Actes      json.RawMessage `json:"actesLegislatifs"`
				Initiateur struct {
					Acteurs struct {
						Acteur json.RawMessage `json:"acteur"`
					} `json:"acteurs"`
				} `json:"initiateur"`
			} `json:"dossierParlementaire"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		d := doc.D
		// Dossiers opened under an earlier legislature and continued in the
		// 17e are kept: amendments of the 17e reference them.
		t := odTexte{ID: d.UID, Titre: d.Titre.Titre, Procedure: d.Procedure.Libelle, Statut: "en_cours", Legislature: d.Legislature, Type: "autre"}
		switch proc := strings.ToLower(d.Procedure.Libelle); {
		case strings.HasPrefix(proc, "proposition de loi"):
			t.Type = "PPL"
		case strings.HasPrefix(proc, "projet de loi"):
			t.Type = "PJL"
		}
		if t.Type == "PPL" {
			for _, raw := range rawList(d.Initiateur.Acteurs.Acteur) {
				var a struct {
					Ref json.RawMessage `json:"acteurRef"`
				}
				if json.Unmarshal(raw, &a) == nil && strings.HasPrefix(rawStr(a.Ref), "PA") {
					t.Auteur = rawStr(a.Ref)
					break
				}
			}
		}
		if dn := nums[d.UID]; dn != nil {
			if dn.bill > 0 {
				t.Numero = strconv.Itoa(dn.bill)
			}
			list := make([]int, 0, len(dn.all))
			for n := range dn.all {
				list = append(list, n)
			}
			sort.Ints(list)
			for _, n := range list {
				t.Numeros = append(t.Numeros, strconv.Itoa(n))
			}
		}
		if c := rawStr(d.Titre.Chemin); c != "" {
			leg := d.Legislature
			if leg == "" {
				leg = "17"
			}
			t.URL = "https://www.assemblee-nationale.fr/dyn/" + leg + "/dossiers/" + c
		}
		var top struct {
			ActeLegislatif json.RawMessage `json:"acteLegislatif"`
		}
		json.Unmarshal(d.Actes, &top)
		var lastCode, firstDate, motionDate, lastSeanceAN string
		retire, examined, engagement, reported := false, false, false, false
		censure := strings.Contains(strings.ToLower(d.Procedure.Libelle), "engagement de la responsabilit")
		var walk func(items []json.RawMessage, lecture string)
		walk = func(items []json.RawMessage, lecture string) {
			for _, raw := range items {
				var a odActe
				if json.Unmarshal(raw, &a) != nil {
					continue
				}
				lec := lecture
				if lec == "" {
					lec = a.CodeActe
				}
				date := day(rawStr(a.DateActe))
				if date != "" && (firstDate == "" || date < firstDate) {
					firstDate = date
				}
				code := a.CodeActe
				if strings.Contains(code, "-REUNION") || strings.Contains(code, "-RAPPORT") || strings.Contains(code, "-DEBATS") {
					examined = true
				}
				if strings.Contains(code, "-DEBATS") && strings.HasSuffix(code, "-SEANCE") && (strings.HasPrefix(code, "AN") || strings.Contains(code, "-AN-")) && date > lastSeanceAN {
					lastSeanceAN = date
				}
				if strings.HasSuffix(code, "-RAPPORT") {
					reported = true
				}
				if strings.HasSuffix(code, "-DGVT") {
					engagement = true
				}
				if strings.HasSuffix(code, "-MOTION") {
					motionDate = date
				}
				if date != "" {
					if strings.HasSuffix(a.CodeActe, "-DEPOT") && (t.DateDepot == "" || date < t.DateDepot) {
						t.DateDepot = date
					}
					if date >= t.DateMaj {
						t.DateMaj, t.DernierActe, lastCode = date, a.LibelleActe.NomCanonique, a.CodeActe
					}
				}
				// Committee in charge at the Assemblée (first referral).
				if t.CommissionFond == "" && strings.HasSuffix(a.CodeActe, "-COM-FOND-SAISIE") && strings.HasPrefix(a.CodeActe, "AN") {
					t.CommissionFond = rawStr(a.OrganeRef)
				}
				switch {
				case strings.HasPrefix(a.CodeActe, "RTRINI"):
					retire = true
				case a.CodeActe == "PROM-PUB":
					t.Statut = "promulgue"
					t.DatePromulgation = date
					t.LoiNumero = rawStr(a.CodeLoi)
					var jo struct {
						URL json.RawMessage `json:"urlLegifrance"`
					}
					json.Unmarshal(a.InfoJO, &jo)
					t.LoiURL = rawStr(jo.URL)
				case strings.HasSuffix(code, "-MOTION-VOTE") && !strings.Contains(code, "-DEBATS-"):
					// Motion of censure: the decision sits in "decision", the
					// vote in voteRefs. Under a bill reading it follows the
					// Government engaging its responsibility (49.3): a rejected
					// motion means the text is considered adopted.
					var dc struct {
						Libelle string `json:"libelle"`
					}
					json.Unmarshal(a.Decision, &dc)
					if dc.Libelle == "" {
						json.Unmarshal(a.StatutConclusion, &dc)
					}
					if dc.Libelle == "" || date == "" {
						break
					}
					adoptee := strings.Contains(strings.ToLower(dc.Libelle), "adopt")
					m := odMotion{Lecture: lec, DateDepot: motionDate, DateVote: date, Adoptee: adoptee, Article: "49-3"}
					if censure && !engagement && !strings.Contains(strings.ToLower(d.Titre.Titre), "alinéa 3") {
						m.Article = "49-2"
					}
					for _, ref := range rawStrs(a.VoteRefs.VoteRef) {
						if i := strings.LastIndex(ref, "V"); i >= 0 {
							m.Scrutin, _ = strconv.ParseInt(ref[i+1:], 10, 64)
						}
					}
					t.Motions = append(t.Motions, m)
					lecLabel := lectureLabels[lec]
					if lecLabel == "" || lec == "AN21" {
						lecLabel = "Motion de censure"
					}
					v := odVote{Date: date, Chambre: "AN", Lecture: lecLabel, Libelle: a.LibelleActe.NomCanonique}
					switch {
					case censure && adoptee:
						v.Decision, v.Adopte = "Motion de censure adoptée : le Gouvernement est renversé", true
					case censure:
						v.Decision = "Motion de censure rejetée"
					case adoptee:
						v.Decision = "Motion de censure adoptée : texte rejeté, le Gouvernement est renversé"
					default:
						v.Decision, v.Adopte = "Motion de censure rejetée : texte considéré comme adopté (article 49, alinéa 3)", true
					}
					t.Votes = append(t.Votes, v)
				case strings.HasSuffix(a.CodeActe, "-DEC") || strings.HasSuffix(a.CodeActe, "MOTION-VOTE"):
					var sc struct {
						Libelle string `json:"libelle"`
					}
					json.Unmarshal(a.StatutConclusion, &sc)
					dec := sc.Libelle
					if dec == "" || date == "" {
						break
					}
					// Chamber of the decision: explicit -AN-/-SN- in the act code
					// wins (e.g. AN reading of CMP conclusions), then the reading.
					ch := "AN"
					switch {
					case strings.Contains(a.CodeActe, "-SN-"):
						ch = "SN"
					case strings.Contains(a.CodeActe, "-AN-"):
						ch = "AN"
					case strings.HasPrefix(lec, "SN"):
						ch = "SN"
					case strings.HasPrefix(lec, "CMP"):
						ch = "CMP"
					}
					l := strings.ToLower(dec)
					adopte := (strings.Contains(l, "adopt") || strings.Contains(l, "modifi") || strings.Contains(l, "définitive") || strings.Contains(l, "conforme")) &&
						!strings.Contains(l, "rejet")
					if strings.HasSuffix(a.CodeActe, "MOTION-VOTE") {
						// Procedural motion (rejet préalable…): when adopted the
						// text is rejected; when rejected the debate goes on.
						if !strings.Contains(l, "adopt") {
							break
						}
						adopte, dec = false, "Motion de rejet adoptée : texte rejeté"
					}
					lecLabel := lectureLabels[lec]
					if lecLabel == "" {
						lecLabel = lec
					}
					t.Votes = append(t.Votes, odVote{Date: date, Chambre: ch, Lecture: lecLabel, Libelle: a.LibelleActe.NomCanonique, Decision: dec, Adopte: adopte})
				}
				walk(rawList(a.ActesLegislatifs.ActeLegislatif), lec)
			}
		}
		walk(rawList(top.ActeLegislatif), "")
		sort.Slice(t.Votes, func(i, j int) bool { return t.Votes[i].Date < t.Votes[j].Date })
		t.Etape = etapeFromCode(lastCode)
		var lastAN *odVote
		for i := range t.Votes {
			if t.Votes[i].Chambre == "AN" {
				lastAN = &t.Votes[i]
			}
		}
		if lastAN != nil {
			t.DateVoteAN = lastAN.Date
		}
		switch {
		case t.Statut == "promulgue":
			t.Etape = StagePromugue
		case retire:
			t.Statut = "retire"
		case lastAN != nil && lastAN.Adopte:
			t.Statut = "adopte"
		case lastAN != nil:
			t.Statut = "rejete"
		}
		if t.DateDepot == "" {
			t.DateDepot = firstDate
		}
		t.Statut = refineStatut(t, d.Procedure.Libelle, censure, examined, reported, lastSeanceAN)
		return w.texte(t)
	})
	return err
}

// refineStatut replaces the catch-all "en_cours" with what the record says:
// motions of censure carry their own outcome, reports are published rather
// than pending, and a bill nobody has touched for months is told apart from
// one being examined.
func refineStatut(t odTexte, procedure string, censure, examined, reported bool, lastSeanceAN string) string {
	proc := strings.ToLower(procedure)
	switch {
	case censure:
		if n := len(t.Motions); n > 0 {
			if t.Motions[n-1].Adoptee {
				return "censure_adoptee"
			}
			return "censure_rejetee"
		}
		return "clos"
	case t.Statut != "en_cours":
		return t.Statut
	case strings.HasPrefix(proc, "rapport d'information"), strings.HasPrefix(proc, "pétition"), strings.HasPrefix(proc, "allocution"):
		return "publie"
	case strings.HasPrefix(proc, "mission d'information"), strings.HasPrefix(proc, "commission d'enquête"):
		if reported {
			return "publie"
		}
	}
	now := statusNow()
	idle := func(date string, days int) bool {
		d, err := time.Parse("2006-01-02", date)
		return err == nil && now.Sub(d) > time.Duration(days)*24*time.Hour
	}
	switch {
	case lastSeanceAN != "" && lastSeanceAN >= t.DateMaj && idle(lastSeanceAN, interruptedAfter):
		// Discussed in the AN chamber, no decision, nothing since (e.g. a
		// minority-group day that ended at midnight before the vote).
		return "interrompu"
	case !examined && idle(t.DateDepot, waitingAfter):
		return "non_examine"
	case idle(t.DateMaj, dormantAfter):
		return "en_sommeil"
	}
	return "en_cours"
}

// ---------- Amendements ----------

type odAmdt struct {
	UID, TexteID, TexteRef, Numero string
	Ordre                          int
	OrganeExamen                   string
	Seance                         bool
	AuteurType                     string
	AuteurID                       int64
	GroupeID                       string
	Cosign                         []int64
	Article                        string
	ArticleAdd                     bool
	ArticlePos                     string // A (on the article) | AV (before) | AP (after)
	Alinea                         int    // alinéa pointed at, 0 = whole article
	AlineaPos                      string // A | AV | AP
	Tri                            string // AN discussion order key
	DateDepot, DateSort            string
	Statut, Etat                   string
	Diff                           DispositifDiff
	CreditsEUR                     int64
	CreditsSolde                   int64
	Dispositif, Expose             string
	Signes                         int  // characters changed, -1 unknown
	Cosmetique                     bool // drafting / coordination / ≤ 3 characters
}

var reOrgane = regexp.MustCompile(`PO\d+`)

// seanceOrgane is the organ id used by examenRef for the séance publique.
const seanceOrgane = "PO838901"

func amendementStatut(sort, etat, sousEtat string) string {
	switch strings.ToLower(sort) {
	case "adopté":
		return "adopte"
	case "rejeté":
		return "rejete"
	case "tombé":
		return "tombe"
	case "non soutenu":
		return "non_soutenu"
	case "retiré":
		return "retire"
	}
	e := strings.ToLower(etat)
	switch {
	case strings.HasPrefix(e, "irrecevable"):
		return "irrecevable"
	case strings.HasPrefix(e, "retiré"):
		return "retire"
	case strings.ToLower(sousEtat) == "adopté":
		return "adopte"
	case strings.ToLower(sousEtat) == "rejeté":
		return "rejete"
	}
	return "en_cours"
}

func importAmendements(ctx context.Context, path string, w *legisWriter, progress func(done, total int)) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	total := 0
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".json") {
			total++
		}
	}
	zr.Close()
	progress(0, total)
	done := 0
	_, err = eachZipJSON(ctx, path, "json/", func(name string, data []byte) error {
		if done++; done%2000 == 0 {
			progress(done, total)
		}
		a, err := parseAmendement(name, data)
		if err != nil {
			return err
		}
		if a.UID == "" {
			return nil
		}
		if err := w.amendement(a); err != nil {
			return err
		}
		return nil
	})
	progress(total, total)
	return err
}

type odAmendementDoc struct {
	A struct {
		UID            string `json:"uid"`
		Identification struct {
			NumeroLong       string `json:"numeroLong"`
			NumeroOrdreDepot string `json:"numeroOrdreDepot"`
		} `json:"identification"`
		ExamenRef          string          `json:"examenRef"`
		TexteLegislatifRef string          `json:"texteLegislatifRef"`
		TriAmendement      json.RawMessage `json:"triAmendement"`
		Signataires        struct {
			Auteur struct {
				TypeAuteur         string          `json:"typeAuteur"`
				ActeurRef          json.RawMessage `json:"acteurRef"`
				GroupePolitiqueRef json.RawMessage `json:"groupePolitiqueRef"`
			} `json:"auteur"`
			Cosignataires json.RawMessage `json:"cosignataires"`
		} `json:"signataires"`
		Pointeur struct {
			Division json.RawMessage `json:"division"`
			Standard struct {
				Alinea struct {
					Numero json.RawMessage `json:"numero"`
					Pos    json.RawMessage `json:"avant_A_Apres"`
				} `json:"alinea"`
			} `json:"amendementStandard"`
		} `json:"pointeurFragmentTexte"`
		Corps      json.RawMessage `json:"corps"`
		CycleDeVie struct {
			DateDepot json.RawMessage `json:"dateDepot"`
			DateSort  json.RawMessage `json:"dateSort"`
			Sort      json.RawMessage `json:"sort"`
			Etat      json.RawMessage `json:"etatDesTraitements"`
		} `json:"cycleDeVie"`
	} `json:"amendement"`
}

func parseAmendement(name string, data []byte) (odAmdt, error) {
	var doc odAmendementDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return odAmdt{}, err
	}
	src := doc.A
	a := odAmdt{
		UID: src.UID, TexteRef: src.TexteLegislatifRef, Numero: src.Identification.NumeroLong,
		AuteurType: src.Signataires.Auteur.TypeAuteur,
		AuteurID:   acteurNum(rawStr(src.Signataires.Auteur.ActeurRef)),
		GroupeID:   rawStr(src.Signataires.Auteur.GroupePolitiqueRef),
		DateDepot:  day(rawStr(src.CycleDeVie.DateDepot)),
		DateSort:   rawStr(src.CycleDeVie.DateSort),
	}
	a.Ordre, _ = strconv.Atoi(src.Identification.NumeroOrdreDepot)
	// json/<DLR…>/<texte>/<amendement>.json
	if parts := strings.Split(name, "/"); len(parts) >= 3 && strings.HasPrefix(parts[1], "DLR") {
		a.TexteID = parts[1]
	}
	if m := reOrgane.FindString(src.ExamenRef); m != "" {
		a.OrganeExamen = m
		a.Seance = m == seanceOrgane
	}
	var cos struct {
		ActeurRef json.RawMessage `json:"acteurRef"`
	}
	if json.Unmarshal(src.Signataires.Cosignataires, &cos) == nil {
		for _, r := range rawStrs(cos.ActeurRef) {
			if n := acteurNum(r); n != 0 {
				a.Cosign = append(a.Cosign, n)
			}
		}
	}
	var div struct {
		Titre              json.RawMessage `json:"titre"`
		ArticleAdditionnel json.RawMessage `json:"articleAdditionnel"`
		Pos                json.RawMessage `json:"avant_A_Apres"`
	}
	if json.Unmarshal(src.Pointeur.Division, &div) == nil {
		a.Article = rawStr(div.Titre)
		a.ArticleAdd = rawStr(div.ArticleAdditionnel) == "true"
		a.ArticlePos = rawStr(div.Pos)
	}
	a.Alinea, _ = strconv.Atoi(rawStr(src.Pointeur.Standard.Alinea.Numero))
	a.AlineaPos = rawStr(src.Pointeur.Standard.Alinea.Pos)
	a.Tri = rawStr(src.TriAmendement)
	var etat struct {
		Etat struct {
			Libelle string `json:"libelle"`
		} `json:"etat"`
		SousEtat json.RawMessage `json:"sousEtat"`
	}
	json.Unmarshal(src.CycleDeVie.Etat, &etat)
	var sous struct {
		Libelle string `json:"libelle"`
	}
	json.Unmarshal(etat.SousEtat, &sous)
	a.Etat = etat.Etat.Libelle
	if sous.Libelle != "" && sous.Libelle != a.Etat {
		a.Etat += " — " + sous.Libelle
	}
	a.Statut = amendementStatut(rawStr(src.CycleDeVie.Sort), etat.Etat.Libelle, sous.Libelle)

	var corps struct {
		Contenu struct {
			Dispositif json.RawMessage `json:"dispositif"`
			Expose     json.RawMessage `json:"exposeSommaire"`
			CreditPLF  json.RawMessage `json:"dispositifAmdtCreditPLF"`
			CreditPLFR json.RawMessage `json:"dispositifAmdtCreditPLFR"`
		} `json:"contenuAuteur"`
	}
	json.Unmarshal(src.Corps, &corps)
	a.Dispositif = PlainText(rawStr(corps.Contenu.Dispositif))
	expose := PlainText(rawStr(corps.Contenu.Expose))
	if r := []rune(expose); len(r) > maxExpose {
		expose = string(r[:maxExpose]) + "…"
	}
	a.Expose = expose
	credit := false
	for _, raw := range []json.RawMessage{corps.Contenu.CreditPLF, corps.Contenu.CreditPLFR} {
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var c struct {
			Liste struct {
				Programme json.RawMessage `json:"programme"`
			} `json:"listeProgrammes"`
			TotalCP struct {
				Solde json.RawMessage `json:"solde"`
			} `json:"totalCP"`
		}
		if json.Unmarshal(raw, &c) != nil {
			continue
		}
		if n, err := strconv.ParseInt(rawStr(c.TotalCP.Solde), 10, 64); err == nil {
			a.CreditsSolde += n
		}
		for _, p := range rawList(c.Liste.Programme) {
			var prog struct {
				CP json.RawMessage `json:"creditPaiement"`
				AE json.RawMessage `json:"autorisationEngagement"`
			}
			if json.Unmarshal(p, &prog) != nil {
				continue
			}
			credit = true
			v := rawStr(prog.AE)
			if v == "" || v == "0" {
				v = rawStr(prog.CP)
			}
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				a.CreditsEUR += n
			}
		}
	}
	a.Diff = AnalyzeDispositif(a.Dispositif, credit && a.Dispositif == "")
	a.Signes = CharChange(a.Dispositif)
	a.Cosmetique = IsCosmetic(a.Expose, a.Signes, a.Diff)
	return a, nil
}
