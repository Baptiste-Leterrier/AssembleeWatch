package main

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Legislature-wide tables, filled from the Assemblée nationale open data
// (data.assemblee-nationale.fr). They are fully rebuilt on each import.
const legisSchema = `
CREATE TABLE IF NOT EXISTS od_organes (
  id TEXT PRIMARY KEY,
  type TEXT,
  libelle TEXT,
  abrev TEXT,
  couleur TEXT,
  date_debut TEXT,
  date_fin TEXT
);
CREATE TABLE IF NOT EXISTS od_acteurs (
  id INTEGER PRIMARY KEY,          -- PA123 -> 123
  uid TEXT,
  civ TEXT,
  prenom TEXT,
  nom TEXT,
  is_depute INTEGER,
  groupe_id TEXT,                  -- current (latest) political group in the 17e
  groupe TEXT,                     -- its acronym (groups are compared by acronym)
  departement TEXT,
  circo TEXT,
  search TEXT,
  commission TEXT,                 -- current permanent committee (short name)
  actif INTEGER                    -- 1 when the AN mandate is ongoing
);
CREATE TABLE IF NOT EXISTS od_mandats (
  acteur_id INTEGER,               -- AN mandates of the 17e (dates YYYY-MM-DD, fin '' = ongoing)
  debut TEXT,
  fin TEXT
);
CREATE TABLE IF NOT EXISTS od_textes (
  id TEXT PRIMARY KEY,             -- DLR5L17N…
  titre TEXT,
  url TEXT,
  procedure TEXT,
  statut TEXT,                     -- promulgue | adopte | rejete | retire | en_cours
  etape TEXT,
  date_depot TEXT,
  date_maj TEXT,
  dernier_acte TEXT,
  date_vote_an TEXT,
  date_promulgation TEXT,
  loi_numero TEXT,
  loi_url TEXT,
  search TEXT,
  legislature TEXT,
  type_texte TEXT,                 -- PPL (proposition de loi) | PJL (projet de loi) | autre
  auteur_id INTEGER,               -- first initiator (deputy) of a PPL, 0 otherwise
  commission_fond TEXT,            -- AN committee in charge (organe id): topic proxy
  numero TEXT,                     -- AN number of the bill as tabled ("3305"), '' when unknown
  numeros TEXT,                    -- every AN document number of the dossier: ' 3305 3410 '
  source TEXT                      -- '' = open data archives | site = website, see sitefill.go
);
CREATE TABLE IF NOT EXISTS od_votes (
  texte_id TEXT,
  date TEXT,
  chambre TEXT,                    -- AN | SN
  lecture TEXT,
  libelle TEXT,
  decision TEXT,
  adopte INTEGER
);
CREATE TABLE IF NOT EXISTS od_amdts (
  id INTEGER PRIMARY KEY,
  uid TEXT UNIQUE,
  texte_id TEXT,
  texte_ref TEXT,
  numero TEXT,
  ordre INTEGER,
  organe_examen TEXT,
  seance INTEGER,                  -- 1 = séance publique, 0 = commission
  auteur_type TEXT,                -- Député | Rapporteur | Gouvernement | …
  auteur_id INTEGER,
  groupe_id TEXT,
  groupe TEXT,                     -- acronym of the author's group at deposit
  nb_cosign INTEGER,
  article TEXT,
  article_add INTEGER,
  date_depot TEXT,                 -- YYYY-MM-DD
  date_sort TEXT,                  -- RFC3339 or ''
  statut TEXT,                     -- adopte | rejete | tombe | non_soutenu | retire | irrecevable | en_cours
  etat TEXT,
  operation TEXT,
  mots_ajoutes INTEGER,
  mots_supprimes INTEGER,
  suppression_totale INTEGER,
  mots_dispositif INTEGER,
  credits_eur INTEGER,
  avant TEXT,
  apres TEXT,
  dispositif TEXT,
  expose TEXT,
  signes INTEGER,                  -- characters changed in the quoted text, -1 unknown
  cosmetique INTEGER,              -- 1 = drafting / coordination / ≤ 3 characters
  credits_solde INTEGER,           -- signed net payment credits (CP), PLF amendments
  article_pos TEXT,                -- A on the article | AV before | AP after (additional articles)
  alinea INTEGER,                  -- alinéa pointed at, 0 = whole article
  alinea_pos TEXT,                 -- A | AV | AP
  tri TEXT                         -- AN discussion order key
);
CREATE TABLE IF NOT EXISTS od_scrutins (
  id INTEGER PRIMARY KEY,          -- scrutin number
  date TEXT,
  type TEXT,                       -- SPO ordinaire | SPS solennel | MOC motion de censure
  dossier_id TEXT,
  titre TEXT,
  adopte INTEGER,
  pour INTEGER,
  contre INTEGER,
  abstentions INTEGER,
  votants INTEGER,
  requis INTEGER                   -- votes needed (absolute majority of members for a censure)
);
CREATE TABLE IF NOT EXISTS od_motions (
  scrutin INTEGER PRIMARY KEY,     -- censure vote (od_scrutins.id)
  dossier_id TEXT,                 -- dossier holding the motion
  article TEXT,                    -- 49-2 (spontaneous) | 49-3 (after the Government engaged its responsibility)
  lecture TEXT,
  date_depot TEXT,
  date_vote TEXT,
  adoptee INTEGER
);
CREATE TABLE IF NOT EXISTS od_scrutin_votes (
  acteur_id INTEGER,
  scrutin INTEGER,
  position TEXT,                   -- pour | contre | abstention | non_votant
  delegation INTEGER,
  PRIMARY KEY (acteur_id, scrutin)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS od_scores (
  acteur_id INTEGER PRIMARY KEY,
  version TEXT,
  data TEXT                        -- JSON DeputeScore
);
CREATE TABLE IF NOT EXISTS od_groupes (
  abrev TEXT PRIMARY KEY,
  libelle TEXT,
  couleur TEXT
);
CREATE TABLE IF NOT EXISTS od_cosign (
  acteur_id INTEGER,
  amdt_id INTEGER,
  PRIMARY KEY (acteur_id, amdt_id)
) WITHOUT ROWID;
CREATE VIRTUAL TABLE IF NOT EXISTS od_amdts_fts USING fts5(texte, content='', tokenize='unicode61 remove_diacritics 2');
CREATE INDEX IF NOT EXISTS idx_od_amdts_auteur ON od_amdts(auteur_id);
CREATE INDEX IF NOT EXISTS idx_od_amdts_groupe ON od_amdts(groupe);
CREATE INDEX IF NOT EXISTS idx_od_amdts_texte ON od_amdts(texte_id);
CREATE INDEX IF NOT EXISTS idx_od_amdts_ref ON od_amdts(texte_ref);
CREATE TABLE IF NOT EXISTS od_docs (
  ref TEXT PRIMARY KEY,            -- document uid (PIONANR5L17B3169…)
  fetched TEXT,
  data TEXT,                       -- JSON Doc (articles and alinéas)
  html BLOB,                       -- the page, gzip (re-parsed when the parser changes)
  version INTEGER                  -- docParserVersion of data
);
CREATE INDEX IF NOT EXISTS idx_od_amdts_date ON od_amdts(date_depot);
CREATE INDEX IF NOT EXISTS idx_od_cosign_amdt ON od_cosign(amdt_id, acteur_id);
CREATE INDEX IF NOT EXISTS idx_od_acteurs_groupe ON od_acteurs(groupe);
CREATE INDEX IF NOT EXISTS idx_od_votes_texte ON od_votes(texte_id);
CREATE INDEX IF NOT EXISTS idx_od_votes_date ON od_votes(date);
CREATE INDEX IF NOT EXISTS idx_od_mandats ON od_mandats(acteur_id);
CREATE INDEX IF NOT EXISTS idx_od_scrutins_date ON od_scrutins(date);
CREATE INDEX IF NOT EXISTS idx_od_textes_auteur ON od_textes(auteur_id);
`

func (s *Store) migrateLegis() error {
	// Tables from an earlier schema without the "groupe" columns are dropped:
	// they only hold re-importable open data.
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('od_amdts')`).Scan(&n); err == nil && n > 0 {
		var hasGroupe int
		s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('od_amdts') WHERE name='groupe'`).Scan(&hasGroupe)
		if hasGroupe == 0 {
			for _, t := range []string{"od_amdts", "od_acteurs", "od_cosign", "od_amdts_fts"} {
				if _, err := s.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
					return err
				}
			}
		}
	}
	// Columns added later (open data is re-importable): a table missing one
	// is dropped and recreated empty, which triggers a full re-import.
	for _, c := range []struct{ table, col string }{
		{"od_textes", "legislature"}, {"od_textes", "commission_fond"}, {"od_textes", "numeros"}, {"od_textes", "source"},
		{"od_amdts", "credits_solde"}, {"od_acteurs", "actif"}, {"od_scrutins", "requis"}, {"od_amdts", "tri"},
	} {
		var cols, has int
		s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?)`, c.table).Scan(&cols)
		s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.col).Scan(&has)
		if cols > 0 && has == 0 {
			drop := []string{c.table}
			if c.table == "od_amdts" {
				drop = append(drop, "od_cosign", "od_amdts_fts")
			}
			for _, t := range drop {
				if _, err := s.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
					return err
				}
			}
		}
	}
	_, err := s.db.Exec(legisSchema)
	return err
}

// acteurNum converts "PA841845" to 841845 (0 when not an actor reference).
func acteurNum(ref string) int64 {
	if !strings.HasPrefix(ref, "PA") {
		return 0
	}
	n, err := strconv.ParseInt(ref[2:], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// legisWriter inserts one full open-data snapshot inside a single transaction,
// so readers keep seeing the previous snapshot until commit (WAL).
type legisWriter struct {
	tx                                             *sql.Tx
	insOrg, insAct, insTxt, insVote, insAm, insCos *sql.Stmt
	insFTS, insMandat, insScrutin, insSV           *sql.Stmt
	insMotion, insMotionKeep                       *sql.Stmt
	abrev                                          map[string]string // organe id -> acronym (groups)
	orgAbrev                                       map[string]string // organe id -> short name (all)
}

func (s *Store) beginLegisImport() (*legisWriter, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	// Texts taken from the website are kept until the archives hold them.
	if _, err := tx.Exec(`DELETE FROM od_textes WHERE source <> 'site'`); err != nil {
		tx.Rollback()
		return nil, err
	}
	for _, t := range []string{"od_organes", "od_groupes", "od_acteurs", "od_mandats", "od_votes", "od_amdts", "od_cosign", "od_scrutins", "od_scrutin_votes", "od_motions"} {
		if _, err := tx.Exec("DELETE FROM " + t); err != nil {
			tx.Rollback()
			return nil, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO od_amdts_fts(od_amdts_fts) VALUES('delete-all')`); err != nil {
		tx.Rollback()
		return nil, err
	}
	w := &legisWriter{tx: tx, abrev: map[string]string{}, orgAbrev: map[string]string{}}
	prep := func(q string) *sql.Stmt {
		if err != nil {
			return nil
		}
		var st *sql.Stmt
		st, err = tx.Prepare(q)
		return st
	}
	w.insOrg = prep(`INSERT OR REPLACE INTO od_organes VALUES (?,?,?,?,?,?,?)`)
	w.insAct = prep(`INSERT OR REPLACE INTO od_acteurs VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	w.insTxt = prep(`INSERT OR REPLACE INTO od_textes VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	w.insMandat = prep(`INSERT INTO od_mandats VALUES (?,?,?)`)
	w.insScrutin = prep(`INSERT OR REPLACE INTO od_scrutins VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
	w.insMotion = prep(`INSERT OR REPLACE INTO od_motions VALUES (?,?,?,?,?,?,?)`)
	w.insMotionKeep = prep(`INSERT OR IGNORE INTO od_motions VALUES (?,?,?,?,?,?,?)`)
	w.insSV = prep(`INSERT OR REPLACE INTO od_scrutin_votes VALUES (?,?,?,?)`)
	w.insVote = prep(`INSERT INTO od_votes VALUES (?,?,?,?,?,?,?)`)
	w.insAm = prep(`INSERT OR IGNORE INTO od_amdts (uid, texte_id, texte_ref, numero, ordre, organe_examen, seance, auteur_type, auteur_id, groupe_id, groupe, nb_cosign, article, article_add, date_depot, date_sort, statut, etat, operation, mots_ajoutes, mots_supprimes, suppression_totale, mots_dispositif, credits_eur, avant, apres, dispositif, expose, signes, cosmetique, credits_solde, article_pos, alinea, alinea_pos, tri) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	w.insCos = prep(`INSERT OR IGNORE INTO od_cosign VALUES (?,?)`)
	w.insFTS = prep(`INSERT INTO od_amdts_fts(rowid, texte) VALUES (?,?)`)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return w, nil
}

func (w *legisWriter) rollback() { w.tx.Rollback() }

func (w *legisWriter) commit() error {
	if err := w.linkOrphanMotions(); err != nil {
		return err
	}
	// A website text the archives have clearly gone past will never be in them
	// (dossier merged or withdrawn); if still listed, the next fill restores it.
	if _, err := w.tx.Exec(`DELETE FROM od_textes WHERE source = 'site'
		AND date_depot < (SELECT date(MAX(date_depot), '-7 days') FROM od_textes WHERE source = '')`); err != nil {
		return err
	}
	// One row per group acronym, taking the name and colour of the most
	// recent organ carrying it (groups are sometimes re-created mid-term).
	if _, err := w.tx.Exec(`INSERT INTO od_groupes (abrev, libelle, couleur)
		SELECT abrev, libelle, couleur FROM (
		  SELECT abrev, libelle, couleur, ROW_NUMBER() OVER (PARTITION BY abrev ORDER BY date_debut DESC) rn
		  FROM od_organes WHERE type = 'GP' AND abrev <> '' AND id IN (SELECT DISTINCT groupe_id FROM od_amdts UNION SELECT groupe_id FROM od_acteurs)
		) WHERE rn = 1`); err != nil {
		return err
	}
	return w.tx.Commit()
}

func (w *legisWriter) organe(o odOrgane) error {
	if o.Type == "GP" && o.Abrev != "" {
		w.abrev[o.ID] = o.Abrev
	}
	if o.Abrev != "" {
		w.orgAbrev[o.ID] = o.Abrev
	}
	_, err := w.insOrg.Exec(o.ID, o.Type, o.Libelle, o.Abrev, o.Couleur, o.Debut, o.Fin)
	return err
}

func (w *legisWriter) acteur(a odActeur) error {
	id := acteurNum(a.UID)
	_, err := w.insAct.Exec(id, a.UID, a.Civ, a.Prenom, a.Nom, boolToInt(a.Depute), a.GroupeID, w.abrev[a.GroupeID], a.Departement, a.Circo,
		NormalizeSearch(a.Prenom+" "+a.Nom+" "+a.Departement), w.orgAbrev[a.CommissionID], boolToInt(a.Actif))
	if err != nil {
		return err
	}
	for _, m := range a.Mandats {
		if _, err := w.insMandat.Exec(id, m[0], m[1]); err != nil {
			return err
		}
	}
	return nil
}

// row lists the values of an od_textes row, in column order.
func (t odTexte) row(source string) []any {
	numeros := ""
	if len(t.Numeros) > 0 {
		numeros = " " + strings.Join(t.Numeros, " ") + " "
	}
	return []any{t.ID, t.Titre, t.URL, t.Procedure, t.Statut, t.Etape, t.DateDepot, t.DateMaj, t.DernierActe, t.DateVoteAN, t.DatePromulgation, t.LoiNumero, t.LoiURL,
		NormalizeSearch(t.Titre + " " + t.ID + " " + t.LoiNumero), t.Legislature, t.Type, acteurNum(t.Auteur), t.CommissionFond, t.Numero, numeros, source}
}

func (w *legisWriter) texte(t odTexte) error {
	if _, err := w.insTxt.Exec(t.row("")...); err != nil {
		return err
	}
	for _, m := range t.Motions {
		// A 49.3 vote appears both in the bill's dossier and in the
		// "engagement" dossier: the bill wins, it names the text.
		ins := w.insMotion
		if m.Lecture == "AN21" {
			ins = w.insMotionKeep
		}
		if _, err := ins.Exec(m.Scrutin, t.ID, m.Article, m.Lecture, m.DateDepot, m.DateVote, boolToInt(m.Adoptee)); err != nil {
			return err
		}
	}
	for _, v := range t.Votes {
		if _, err := w.insVote.Exec(t.ID, v.Date, v.Chambre, v.Lecture, v.Libelle, v.Decision, boolToInt(v.Adopte)); err != nil {
			return err
		}
	}
	return nil
}

func (w *legisWriter) amendement(a odAmdt) error {
	res, err := w.insAm.Exec(a.UID, a.TexteID, a.TexteRef, a.Numero, a.Ordre, a.OrganeExamen, boolToInt(a.Seance), a.AuteurType, a.AuteurID, a.GroupeID, w.abrev[a.GroupeID],
		len(a.Cosign), a.Article, boolToInt(a.ArticleAdd), a.DateDepot, a.DateSort, a.Statut, a.Etat,
		a.Diff.Operation, a.Diff.WordsAdded, a.Diff.WordsRemoved, boolToInt(a.Diff.FullRemoval), a.Diff.Words, a.CreditsEUR,
		a.Diff.Before, a.Diff.After, a.Dispositif, a.Expose, a.Signes, boolToInt(a.Cosmetique), a.CreditsSolde, a.ArticlePos, a.Alinea, a.AlineaPos, a.Tri)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // duplicate uid
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for _, c := range a.Cosign {
		if _, err := w.insCos.Exec(c, id); err != nil {
			return err
		}
	}
	_, err = w.insFTS.Exec(id, a.Article+"\n"+a.Dispositif+"\n"+a.Expose)
	return err
}

func (w *legisWriter) scrutin(s odScrutin) error {
	if _, err := w.insScrutin.Exec(s.Numero, s.Date, s.Type, s.DossierID, s.Titre, boolToInt(s.Adopte), s.Pour, s.Contre, s.Abstentions, s.Votants, s.Requis); err != nil {
		return err
	}
	for _, v := range s.Votes {
		if _, err := w.insSV.Exec(v.Acteur, s.Numero, v.Position, boolToInt(v.Delegation)); err != nil {
			return err
		}
	}
	return nil
}

// LegisCounts reports row counts of the open-data tables.
func (s *Store) LegisCounts() (map[string]int, error) {
	out := map[string]int{}
	for _, t := range []string{"od_textes", "od_amdts", "od_acteurs", "od_votes", "od_scrutins"} {
		var n int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM " + t).Scan(&n); err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		out[strings.TrimPrefix(t, "od_")] = n
	}
	return out, nil
}

var reMotionAuteur = regexp.MustCompile(`(?i)\bpar (?:Mme|M\.) ([^,]+?)(?:,| et |\s*$)`)

// linkOrphanMotions attaches censure votes to motion dossiers that carry no
// vote act (seen in the open data for some motions): same week, same first
// author in the vote title.
func (w *legisWriter) linkOrphanMotions() error {
	rows, err := w.tx.Query(`SELECT id, titre, date_depot FROM od_textes WHERE statut = 'clos' AND procedure LIKE 'Engagement de la responsabilit%'`)
	if err != nil {
		return err
	}
	type orphan struct{ id, titre, depot string }
	var list []orphan
	for rows.Next() {
		var o orphan
		rows.Scan(&o.id, &o.titre, &o.depot)
		list = append(list, o)
	}
	rows.Close()
	for _, o := range list {
		m := reMotionAuteur.FindStringSubmatch(o.titre)
		if m == nil || o.depot == "" {
			continue
		}
		var num int64
		var date string
		var adopte bool
		err := w.tx.QueryRow(`SELECT id, date, adopte FROM od_scrutins WHERE type = 'MOC' AND date >= ? AND date <= date(?, '+10 days') AND instr(titre, ?) > 0
			AND id NOT IN (SELECT scrutin FROM od_motions) ORDER BY date, id LIMIT 1`, o.depot, o.depot, strings.TrimSpace(m[1])).Scan(&num, &date, &adopte)
		if err != nil {
			continue // no match: stays "clos"
		}
		article := "49-2"
		if strings.Contains(strings.ToLower(o.titre), "alinéa 3") {
			article = "49-3"
		}
		statut, dec := "censure_rejetee", "Motion de censure rejetée"
		if adopte {
			statut, dec = "censure_adoptee", "Motion de censure adoptée : le Gouvernement est renversé"
		}
		if _, err := w.insMotion.Exec(num, o.id, article, "AN21", o.depot, date, boolToInt(adopte)); err != nil {
			return err
		}
		if _, err := w.insVote.Exec(o.id, date, "AN", "Motion de censure", "Décision sur une motion de censure", dec, boolToInt(adopte)); err != nil {
			return err
		}
		if _, err := w.tx.Exec(`UPDATE od_textes SET statut = ?, date_vote_an = ?, date_maj = MAX(date_maj, ?) WHERE id = ?`, statut, date, date, o.id); err != nil {
			return err
		}
	}
	return nil
}
