package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Follows ("suivis") let the user star an amendment, a text, a deputy, a
// group or a live dossier. Each follow keeps a snapshot of a few tracked
// fields; after every open-data import (and every live poll for dossiers)
// the snapshot is recomputed and each difference becomes a notification,
// pushed to the page over SSE.
//
// The app has no accounts: follows are shared by everyone using this server.

const followsSchema = `
CREATE TABLE IF NOT EXISTS follows (
  kind TEXT NOT NULL,
  ref TEXT NOT NULL,
  label TEXT,
  snapshot TEXT,
  created_at TEXT,
  checked_at TEXT,
  PRIMARY KEY (kind, ref)
);
CREATE TABLE IF NOT EXISTS notifications (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT,
  ref TEXT,
  label TEXT,
  at TEXT,
  changes TEXT,
  read INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_notifications_unread ON notifications(read, id);
`

const (
	FollowAmendement = "amendement"
	FollowTexte      = "texte"
	FollowDepute     = "depute"
	FollowGroupe     = "groupe"
	FollowDossier    = "dossier" // live dossier ("En direct")
)

var followKinds = []string{FollowAmendement, FollowTexte, FollowDepute, FollowGroupe, FollowDossier}

// maxNotifications bounds the notifications table.
const maxNotifications = 1000

// FollowField is one tracked value of a followed item.
type FollowField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// FollowChange is one field that moved between two snapshots.
type FollowChange struct {
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type Follow struct {
	Kind      string        `json:"kind"`
	Ref       string        `json:"ref"`
	Label     string        `json:"label"`
	Fields    []FollowField `json:"fields"`
	CreatedAt string        `json:"created_at"`
	CheckedAt string        `json:"checked_at"`
	Unread    int           `json:"unread"`
	Missing   bool          `json:"missing,omitempty"`
}

type Notification struct {
	ID      int64          `json:"id"`
	Kind    string         `json:"kind"`
	Ref     string         `json:"ref"`
	Label   string         `json:"label"`
	At      string         `json:"at"`
	Changes []FollowChange `json:"changes"`
	Read    bool           `json:"read"`
}

var errFollowNotFound = errors.New("élément introuvable")

var amdtStatutLabels = map[string]string{
	"adopte": "Adopté", "rejete": "Rejeté", "tombe": "Tombé", "non_soutenu": "Non soutenu",
	"retire": "Retiré", "irrecevable": "Irrecevable", "en_cours": "En cours d'examen",
}

var texteStatutLabels = map[string]string{
	"promulgue": "Promulgué", "adopte": "Adopté", "rejete": "Rejeté", "retire": "Retiré", "en_cours": "En cours",
}

var stageLabels = map[string]string{
	StageDepot: "Dépôt", StageCommission: "Commission", StageSeancePublique: "Séance publique",
	StageNavetteSenat: "Navette Sénat", StageCMP: "CMP", StagePromugue: "Promulgué",
}

func labelOr(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

func itoa(n int) string { return strconv.Itoa(n) }

// snapshotFollow computes the label and tracked fields of an item.
func (s *Store) snapshotFollow(kind, ref string) (string, []FollowField, error) {
	var label string
	var fields []FollowField
	add := func(key, lbl, val string) { fields = append(fields, FollowField{key, lbl, val}) }
	var err error
	switch kind {
	case FollowAmendement:
		var numero, texte, texteID, statut, etat, dateSort string
		var cosign int
		err = s.db.QueryRow(`SELECT COALESCE(a.numero,''), COALESCE(t.titre, a.texte_id, ''), COALESCE(a.texte_id,''), COALESCE(a.statut,''),
			COALESCE(a.etat,''), COALESCE(substr(a.date_sort,1,10),''), COALESCE(a.nb_cosign,0)
			FROM od_amdts a LEFT JOIN od_textes t ON t.id = a.texte_id WHERE a.uid = ?`, ref).
			Scan(&numero, &texte, &texteID, &statut, &etat, &dateSort, &cosign)
		label = "Amendement n° " + numero + " — " + texte
		add("statut", "Sort", labelOr(amdtStatutLabels, statut))
		add("etat", "État", etat)
		add("date_sort", "Date de décision", dateSort)
		add("cosign", "Cosignataires", itoa(cosign))
		add("_texte", "", texteID) // navigation only, never notified
	case FollowTexte:
		var titre, statut, etape, dernier, dateMaj, voteAN, loi string
		err = s.db.QueryRow(`SELECT COALESCE(titre,''), COALESCE(statut,''), COALESCE(etape,''), COALESCE(dernier_acte,''),
			COALESCE(date_maj,''), COALESCE(date_vote_an,''), COALESCE(loi_numero,'') FROM od_textes WHERE id = ?`, ref).
			Scan(&titre, &statut, &etape, &dernier, &dateMaj, &voteAN, &loi)
		if err != nil {
			break
		}
		var n, adoptes, votes int
		s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(statut='adopte'),0) FROM od_amdts WHERE texte_id = ?`, ref).Scan(&n, &adoptes)
		s.db.QueryRow(`SELECT COUNT(*) FROM od_votes WHERE texte_id = ?`, ref).Scan(&votes)
		label = titre
		add("statut", "Statut", labelOr(texteStatutLabels, statut))
		add("etape", "Étape", labelOr(stageLabels, etape))
		dern := dernier
		if dateMaj != "" {
			dern = strings.TrimSpace(dernier + " (" + dateMaj + ")")
		}
		add("dernier_acte", "Dernier acte", dern)
		add("votes", "Votes enregistrés", itoa(votes))
		add("vote_an", "Dernier vote AN", voteAN)
		add("loi", "Loi", loi)
		add("amendements", "Amendements", itoa(n))
		add("adoptes", "Amendements adoptés", itoa(adoptes))
	case FollowDepute:
		id, perr := strconv.Atoi(strings.TrimPrefix(ref, "PA"))
		if perr != nil {
			return "", nil, errFollowNotFound
		}
		var prenom, nom, groupe string
		err = s.db.QueryRow(`SELECT COALESCE(prenom,''), COALESCE(nom,''), COALESCE(groupe,'') FROM od_acteurs WHERE id = ?`, id).
			Scan(&prenom, &nom, &groupe)
		if err != nil {
			break
		}
		var n, adoptes, cosignes int
		s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(statut='adopte'),0) FROM od_amdts WHERE auteur_id = ?`, id).Scan(&n, &adoptes)
		s.db.QueryRow(`SELECT COUNT(*) FROM od_cosign WHERE acteur_id = ?`, id).Scan(&cosignes)
		label = strings.TrimSpace(prenom + " " + nom)
		add("groupe", "Groupe", groupe)
		add("amendements", "Amendements déposés", itoa(n))
		add("adoptes", "Amendements adoptés", itoa(adoptes))
		add("cosignes", "Amendements cosignés", itoa(cosignes))
	case FollowGroupe:
		var libelle string
		err = s.db.QueryRow(`SELECT COALESCE(libelle,'') FROM od_groupes WHERE abrev = ?`, ref).Scan(&libelle)
		if err != nil {
			break
		}
		var n, adoptes, deputes int
		s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(statut='adopte'),0) FROM od_amdts WHERE groupe = ?`, ref).Scan(&n, &adoptes)
		s.db.QueryRow(`SELECT COUNT(*) FROM od_acteurs WHERE groupe = ? AND is_depute = 1`, ref).Scan(&deputes)
		label = ref + " — " + libelle
		add("deputes", "Députés", itoa(deputes))
		add("amendements", "Amendements déposés", itoa(n))
		add("adoptes", "Amendements adoptés", itoa(adoptes))
	case FollowDossier:
		var title, short, stage, article, lastEvent string
		var seance, total, examined, adopted int
		err = s.db.QueryRow(`SELECT COALESCE(title,''), COALESCE(short_title,''), COALESCE(stage,''), COALESCE(current_article,''),
			COALESCE(last_event,''), COALESCE(active_in_seance,0), COALESCE(amendments_total,0),
			COALESCE(amendments_examined,0), COALESCE(amendments_adopted,0) FROM dossiers WHERE id = ?`, ref).
			Scan(&title, &short, &stage, &article, &lastEvent, &seance, &total, &examined, &adopted)
		label = title
		if label == "" {
			label = short
		}
		add("stage", "Étape", labelOr(stageLabels, stage))
		add("seance", "En séance", map[bool]string{true: "Oui", false: "Non"}[seance == 1])
		add("article", "Article en discussion", article)
		add("amendements", "Amendements", itoa(total))
		add("examines", "Amendements examinés", itoa(examined))
		add("adoptes", "Amendements adoptés", itoa(adopted))
		add("evenement", "Dernier événement", lastEvent)
	default:
		return "", nil, fmt.Errorf("type de suivi inconnu : %q", kind)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errFollowNotFound
	}
	if err != nil {
		return "", nil, err
	}
	return label, fields, nil
}

// diffFields lists fields whose value changed. A field absent from the old
// snapshot (added in a later version) is not reported, nor are "_" fields
// (navigation data).
func diffFields(old, cur []FollowField) []FollowChange {
	prev := map[string]string{}
	for _, f := range old {
		prev[f.Key] = f.Value
	}
	var out []FollowChange
	for _, f := range cur {
		before, ok := prev[f.Key]
		if ok && before != f.Value && !strings.HasPrefix(f.Key, "_") {
			out = append(out, FollowChange{Label: f.Label, Before: before, After: f.Value})
		}
	}
	return out
}

func validFollowKind(k string) bool {
	for _, v := range followKinds {
		if v == k {
			return true
		}
	}
	return false
}

// AddFollow starts following an item, storing its current snapshot.
func (s *Store) AddFollow(kind, ref string) (Follow, error) {
	label, fields, err := s.snapshotFollow(kind, ref)
	if err != nil {
		return Follow{}, err
	}
	snap, _ := json.Marshal(fields)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.Exec(`INSERT INTO follows(kind, ref, label, snapshot, created_at, checked_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(kind, ref) DO UPDATE SET label = excluded.label`, kind, ref, label, string(snap), now, now)
	if err != nil {
		return Follow{}, err
	}
	return Follow{Kind: kind, Ref: ref, Label: label, Fields: fields, CreatedAt: now, CheckedAt: now}, nil
}

func (s *Store) RemoveFollow(kind, ref string) error {
	_, err := s.db.Exec(`DELETE FROM follows WHERE kind = ? AND ref = ?`, kind, ref)
	return err
}

func (s *Store) ListFollows() ([]Follow, error) {
	rows, err := s.db.Query(`SELECT f.kind, f.ref, COALESCE(f.label,''), COALESCE(f.snapshot,'[]'), COALESCE(f.created_at,''), COALESCE(f.checked_at,''),
		(SELECT COUNT(*) FROM notifications n WHERE n.kind = f.kind AND n.ref = f.ref AND n.read = 0)
		FROM follows f ORDER BY f.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Follow{}
	for rows.Next() {
		var f Follow
		var snap string
		if err := rows.Scan(&f.Kind, &f.Ref, &f.Label, &snap, &f.CreatedAt, &f.CheckedAt, &f.Unread); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(snap), &f.Fields)
		out = append(out, f)
	}
	return out, rows.Err()
}

// CheckFollows recomputes the snapshot of every follow of the given kinds
// and records one notification per item that changed.
func (s *Store) CheckFollows(kinds ...string) ([]Notification, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",")
	args := make([]any, len(kinds))
	for i, k := range kinds {
		args[i] = k
	}
	rows, err := s.db.Query(`SELECT kind, ref, COALESCE(snapshot,'[]') FROM follows WHERE kind IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	type item struct{ kind, ref, snap string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.kind, &it.ref, &it.snap); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	var out []Notification
	for _, it := range items {
		label, fields, err := s.snapshotFollow(it.kind, it.ref)
		if errors.Is(err, errFollowNotFound) {
			continue // temporarily absent from the source: keep the old snapshot
		}
		if err != nil {
			return out, err
		}
		var old []FollowField
		json.Unmarshal([]byte(it.snap), &old)
		changes := diffFields(old, fields)
		snap, _ := json.Marshal(fields)
		if _, err := s.db.Exec(`UPDATE follows SET label = ?, snapshot = ?, checked_at = ? WHERE kind = ? AND ref = ?`,
			label, string(snap), now, it.kind, it.ref); err != nil {
			return out, err
		}
		if len(changes) == 0 {
			continue
		}
		ch, _ := json.Marshal(changes)
		res, err := s.db.Exec(`INSERT INTO notifications(kind, ref, label, at, changes) VALUES(?,?,?,?,?)`,
			it.kind, it.ref, label, now, string(ch))
		if err != nil {
			return out, err
		}
		id, _ := res.LastInsertId()
		out = append(out, Notification{ID: id, Kind: it.kind, Ref: it.ref, Label: label, At: now, Changes: changes})
	}
	if len(out) > 0 {
		s.db.Exec(`DELETE FROM notifications WHERE id <= (SELECT id FROM notifications ORDER BY id DESC LIMIT 1 OFFSET ?)`, maxNotifications)
	}
	return out, nil
}

func (s *Store) ListNotifications(limit int) ([]Notification, int, error) {
	var unread int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE read = 0`).Scan(&unread); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT id, kind, ref, COALESCE(label,''), at, COALESCE(changes,'[]'), read FROM notifications ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		var ch string
		var read int
		if err := rows.Scan(&n.ID, &n.Kind, &n.Ref, &n.Label, &n.At, &ch, &read); err != nil {
			return nil, 0, err
		}
		n.Read = read == 1
		json.Unmarshal([]byte(ch), &n.Changes)
		out = append(out, n)
	}
	return out, unread, rows.Err()
}

// MarkNotificationsRead marks the given ids read, or all when ids is empty.
func (s *Store) MarkNotificationsRead(ids []int64) error {
	if len(ids) == 0 {
		_, err := s.db.Exec(`UPDATE notifications SET read = 1 WHERE read = 0`)
		return err
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := s.db.Exec(`UPDATE notifications SET read = 1 WHERE id IN (`+ph+`)`, args...)
	return err
}

// ---------- server side ----------

// checkFollows runs after an import or a poll and pushes new notifications.
func (s *Server) checkFollows(kinds ...string) {
	s.followMu.Lock()
	defer s.followMu.Unlock()
	notes, err := s.store.CheckFollows(kinds...)
	if err != nil {
		log.Printf("suivis: %v", err)
	}
	for _, n := range notes {
		b, _ := json.Marshal(n)
		s.broadcast("follow", string(b))
	}
}

func followKindRef(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	kind, ref := r.PathValue("kind"), strings.TrimSpace(r.PathValue("ref"))
	if !validFollowKind(kind) || ref == "" || len(ref) > 120 {
		writeError(w, http.StatusBadRequest, "suivi invalide")
		return "", "", false
	}
	return kind, ref, true
}

func (s *Server) handleFollows(w http.ResponseWriter, r *http.Request) {
	fs, err := s.store.ListFollows()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"follows": fs})
}

func (s *Server) handleFollowAdd(w http.ResponseWriter, r *http.Request) {
	kind, ref, ok := followKindRef(w, r)
	if !ok {
		return
	}
	s.followMu.Lock()
	f, err := s.store.AddFollow(kind, ref)
	s.followMu.Unlock()
	if errors.Is(err, errFollowNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleFollowRemove(w http.ResponseWriter, r *http.Request) {
	kind, ref, ok := followKindRef(w, r)
	if !ok {
		return
	}
	s.followMu.Lock()
	err := s.store.RemoveFollow(kind, ref)
	s.followMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	ns, unread, err := s.store.ListNotifications(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": ns, "unread": unread})
}

func (s *Server) handleNotificationsRead(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "corps JSON invalide")
			return
		}
	}
	if err := s.store.MarkNotificationsRead(body.IDs); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
