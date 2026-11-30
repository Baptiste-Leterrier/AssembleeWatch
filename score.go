package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Indice de valeur parlementaire (IVP).
//
// One rule for every deputy, four components on a 0–100 scale, then a
// weighted mean. The full rationale is in METHODE-IVP.md; the constants below
// are the whole method, served as-is by GET /api/v1/score/methode.
//
//   C1 Amendements substantiels adoptés (35 %)
//      Adopted amendments (first signatory), weighted by substance:
//      0 when cosmetic (drafting, coordination, error fix, ≤ 3 characters),
//      0.25 for a report request, 1.5 for a whole-article deletion, 1 for a
//      credits transfer, otherwise 0.5 + 0.25·ln(1 + words changed), capped
//      at 2. Rapporteur amendments count half (structural advantage).
//      Rate per month of mandate, smoothed with 3 empty months, then
//      x / (x + median): the median deputy scores 50, returns diminish.
//   C2 Propositions de loi adoptées (20 %)
//      Bills the deputy first-signed: 3 points if promulgated, 1 if adopted
//      by the Assemblée only. 100·(1 − e^(−points/3)).
//   C3 Participation régulière (25 %)
//      70 × share of sitting weeks (weeks with public votes) with at least one
//      personal vote or a sitting presided + 30 × r / (r + median r), r = share of public votes
//      cast (a delegated vote counts half). Motions of censure are excluded,
//      as are votes where the deputy is officially "non-votant" (presiding).
//   C4 Diversité des sujets (20 %)
//      Topic = the AN committee in charge of the text. 60 × (effective number
//      of topics − 1) / 7 + 40 × D / (D + median D), D = distinct texts
//      worked on (non-cosmetic amendments, bills).

const ScoreVersion = "ivp-1"

const legislatureStart = "2024-07-18"

var scoreWeights = map[string]float64{"amendements": .35, "lois": .20, "participation": .25, "diversite": .20}

// ScoreComponent is one 0–100 component of the index.
type ScoreComponent struct {
	Key    string             `json:"key"`
	Label  string             `json:"label"`
	Valeur float64            `json:"valeur"`
	Poids  float64            `json:"poids"`
	Brut   map[string]float64 `json:"brut"`
}

// DeputeStats are the raw counts behind the index (also used by Hémicycle).
type DeputeStats struct {
	Amendements         int     `json:"amendements"`          // deposited, first signatory
	Adoptes             int     `json:"adoptes"`              // adopted, first signatory
	AdoptesSubstantiels int     `json:"adoptes_substantiels"` // adopted and not cosmetic
	AdoptesCosmetiques  int     `json:"adoptes_cosmetiques"`  // adopted and cosmetic
	AdoptesRapporteur   int     `json:"adoptes_rapporteur"`   // adopted as rapporteur
	Signes              int     `json:"signes"`               // characters changed (measurable ones)
	Mesures             int     `json:"mesures"`              // amendments with a measurable change
	Minimes             int     `json:"minimes"`              // measurable and ≤ 3 characters
	CreditsSolde        int64   `json:"credits_solde"`        // signed net CP of adopted amendments
	CreditsChiffres     int     `json:"credits_chiffres"`     // adopted amendments with credits
	PPLDeposees         int     `json:"ppl_deposees"`         // bills first-signed
	PPLAdoptees         int     `json:"ppl_adoptees"`         // adopted by the AN (incl. promulgated)
	PPLPromulguees      int     `json:"ppl_promulguees"`      // promulgated
	Scrutins            int     `json:"scrutins"`             // public votes during the mandate
	VotesPersonnels     int     `json:"votes_personnels"`     // cast in person
	VotesDelegues       int     `json:"votes_delegues"`       // cast by delegation
	Semaines            int     `json:"semaines"`             // sitting weeks during the mandate
	SemainesPresentes   int     `json:"semaines_presentes"`   // with ≥ 1 personal vote
	Themes              float64 `json:"themes"`               // effective number of topics
	Dossiers            int     `json:"dossiers"`             // distinct texts worked on
	ThemesDetail        []keyN  `json:"themes_detail"`
}

type keyN struct {
	Key string  `json:"key"`
	N   float64 `json:"n"`
}

// DeputeScore is stored per deputy in od_scores.
type DeputeScore struct {
	ID     int64   `json:"id"`
	UID    string  `json:"uid"`
	Nom    string  `json:"nom"`
	Groupe string  `json:"groupe"`
	Actif  bool    `json:"actif"`
	Mois   float64 `json:"mois"` // months of mandate in the window
	// Evaluable is false under one month of mandate: IVP is then 0 and
	// must not be read as a measure (consumers should use a neutral value).
	Evaluable   bool             `json:"evaluable"`
	IVP         float64          `json:"ivp"`
	Rang        int              `json:"rang"`       // among sitting deputies (0 otherwise)
	Percentile  float64          `json:"percentile"` // share of sitting deputies scoring lower
	Composantes []ScoreComponent `json:"composantes"`
	Stats       DeputeStats      `json:"stats"`
	Version     string           `json:"version"`
	DateDonnees string           `json:"date_donnees"`
}

// ScoreMethod documents the rule (served by the API).
func ScoreMethod() map[string]any {
	return map[string]any{
		"version": ScoreVersion,
		"nom":     "Indice de valeur parlementaire (IVP)",
		"echelle": "0 à 100, même règle pour tous les députés",
		"poids":   scoreWeights,
		"composantes": []map[string]string{
			{"key": "amendements", "label": "Amendements substantiels adoptés", "regle": "Amendements adoptés dont le député est premier signataire, pondérés par leur substance : 0 si cosmétique (rédactionnel, coordination, erreur matérielle, 3 caractères ou moins), 0,25 pour une demande de rapport, 1,5 pour la suppression d'un article, 1 pour un transfert de crédits, sinon 0,5 + 0,25 × ln(1 + mots modifiés) plafonné à 2. Les amendements de rapporteur comptent pour moitié. Rythme mensuel lissé (3 mois vides ajoutés), puis x / (x + médiane)."},
			{"key": "lois", "label": "Propositions de loi adoptées", "regle": "Propositions de loi dont le député est premier signataire : 3 points si promulguée, 1 point si adoptée par l'Assemblée. 100 × (1 − e^(−points/3))."},
			{"key": "participation", "label": "Participation régulière", "regle": "70 × part des semaines de séance (avec scrutins publics) où le député a voté en personne au moins une fois ou présidé la séance + 30 × r / (r + médiane), r = part des scrutins publics votés (un vote par délégation compte pour moitié). Hors motions de censure et hors scrutins où le député est non-votant (présidence de séance)."},
			{"key": "diversite", "label": "Diversité des sujets", "regle": "Sujet = commission saisie au fond du texte. 60 × (nombre effectif de sujets − 1) / 7 + 40 × D / (D + médiane), D = nombre de textes distincts travaillés (amendements non cosmétiques et propositions de loi). Nombre effectif = exp(entropie de Shannon)."},
		},
		"limites": []string{
			"L'adoption d'un amendement dépend aussi du rapport de forces : les députés des groupes dont les amendements sont rarement adoptés par les autres groupes obtiennent mécaniquement une composante « amendements » plus basse, quel que soit leur travail. Les écarts entre groupes doivent être lus composante par composante.",
			"Les présences en commission et les questions au Gouvernement ne sont pas publiées en données ouvertes exploitables : la participation repose sur les scrutins publics.",
			"Seul le premier signataire est crédité d'un amendement ou d'une proposition de loi ; les cosignataires ne le sont pas.",
			"Le sujet d'un texte est approximé par la commission saisie au fond (8 commissions permanentes) : un projet de loi de finances compte pour un seul sujet.",
			"Les fonctions particulières (présidence de l'Assemblée, de commission, de groupe) ne sont pas corrigées : la règle est la même pour tous.",
			"Un indice d'activité législative ne mesure ni la qualité politique des positions ni le travail de circonscription.",
		},
	}
}

type interval struct{ from, to string }

func inMandate(ms []interval, d string) bool {
	for _, m := range ms {
		if d >= m.from && (m.to == "" || d <= m.to) {
			return true
		}
	}
	return false
}

func monthsOf(ms []interval, end string) float64 {
	e, _ := time.Parse(time.DateOnly, end)
	days := 0.
	for _, m := range ms {
		from := max(m.from, legislatureStart)
		to := m.to
		if to == "" || to > end {
			to = end
		}
		a, err1 := time.Parse(time.DateOnly, from)
		b, err2 := time.Parse(time.DateOnly, to)
		if err1 == nil && err2 == nil && b.After(a) {
			days += b.Sub(a).Hours() / 24
		}
	}
	_ = e
	return days / 30.44
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

// amendmentWeight is the substance weight of an adopted amendment (C1).
func amendmentWeight(op string, motsAjoutes, motsSupprimes int, suppressionTotale, cosmetique bool, rapporteur bool) float64 {
	if cosmetique {
		return 0
	}
	var w float64
	switch {
	case op == "rapport":
		w = .25
	case suppressionTotale:
		w = 1.5
	case op == "credits":
		w = 1
	case op == "aucun" || op == "autre" || op == "":
		w = .5
	default:
		w = min(2, .5+.25*math.Log1p(float64(motsAjoutes+motsSupprimes)))
	}
	if rapporteur {
		w *= .5
	}
	return w
}

// ComputeScores rebuilds od_scores from the open-data tables.
func (s *Store) ComputeScores(ctx context.Context) error {
	q := func(query string, args ...any) (*sql.Rows, error) { return s.db.QueryContext(ctx, query, args...) }

	var end string
	s.db.QueryRowContext(ctx, `SELECT MAX(d) FROM (SELECT MAX(date) d FROM od_scrutins UNION ALL SELECT MAX(date_depot) FROM od_amdts)`).Scan(&end)
	if end == "" {
		end = time.Now().UTC().Format(time.DateOnly)
	}

	scores := map[int64]*DeputeScore{}
	rows, err := q(`SELECT id, uid, TRIM(COALESCE(prenom,'')||' '||COALESCE(nom,'')), COALESCE(groupe,''), COALESCE(actif,0) FROM od_acteurs WHERE is_depute = 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		d := &DeputeScore{Version: ScoreVersion, DateDonnees: end}
		var actif int
		if err := rows.Scan(&d.ID, &d.UID, &d.Nom, &d.Groupe, &actif); err != nil {
			rows.Close()
			return err
		}
		d.Actif = actif == 1
		scores[d.ID] = d
	}
	rows.Close()

	mandats := map[int64][]interval{}
	rows, err = q(`SELECT acteur_id, debut, COALESCE(fin,'') FROM od_mandats`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var m interval
		rows.Scan(&id, &m.from, &m.to)
		if m.from < legislatureStart {
			m.from = legislatureStart
		}
		mandats[id] = append(mandats[id], m)
	}
	rows.Close()
	for id, d := range scores {
		d.Mois = round1(monthsOf(mandats[id], end))
	}

	// Topic of a text: AN committee in charge; committee amendments fall back
	// to the committee that examined them.
	comper := map[string]string{}
	rows, err = q(`SELECT id, COALESCE(NULLIF(abrev,''), libelle) FROM od_organes WHERE type = 'COMPER'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, name string
		rows.Scan(&id, &name)
		comper[id] = name
	}
	rows.Close()
	topicOf := func(fond, examen string) string {
		if n := comper[fond]; n != "" {
			return n
		}
		if fond != "" {
			return "Commission spéciale"
		}
		return comper[examen]
	}

	// ---- amendments (C1, C4 and Hémicycle counters)
	weights := map[int64]float64{}
	topics := map[int64]map[string]float64{}
	dossiers := map[int64]map[string]bool{}
	addTopic := func(id int64, topic, texte string, w float64) {
		if topic != "" {
			if topics[id] == nil {
				topics[id] = map[string]float64{}
			}
			topics[id][topic] += w
		}
		if texte != "" {
			if dossiers[id] == nil {
				dossiers[id] = map[string]bool{}
			}
			dossiers[id][texte] = true
		}
	}
	rows, err = q(`SELECT a.auteur_id, a.auteur_type, a.statut, COALESCE(a.operation,''), COALESCE(a.mots_ajoutes,0), COALESCE(a.mots_supprimes,0),
		COALESCE(a.suppression_totale,0), COALESCE(a.cosmetique,0), COALESCE(a.signes,-1), COALESCE(a.credits_solde,0), COALESCE(a.texte_id,''),
		COALESCE(t.commission_fond,''), COALESCE(a.organe_examen,'')
		FROM od_amdts a LEFT JOIN od_textes t ON t.id = a.texte_id WHERE a.auteur_type IN ('Député','Rapporteur')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var typ, statut, op, texte, fond, examen string
		var ma, ms, sup, cos, signes int
		var solde int64
		if err := rows.Scan(&id, &typ, &statut, &op, &ma, &ms, &sup, &cos, &signes, &solde, &texte, &fond, &examen); err != nil {
			rows.Close()
			return err
		}
		d := scores[id]
		if d == nil {
			continue
		}
		st := &d.Stats
		st.Amendements++
		if signes >= 0 {
			st.Mesures++
			st.Signes += signes
			if signes <= 3 {
				st.Minimes++
			}
		}
		if cos == 0 {
			addTopic(id, topicOf(fond, examen), texte, 1)
		}
		if statut != "adopte" {
			continue
		}
		st.Adoptes++
		if typ == "Rapporteur" {
			st.AdoptesRapporteur++
		}
		if cos == 1 {
			st.AdoptesCosmetiques++
		} else {
			st.AdoptesSubstantiels++
		}
		if solde != 0 || op == "credits" {
			st.CreditsSolde += solde
			st.CreditsChiffres++
		}
		weights[id] += amendmentWeight(op, ma, ms, sup == 1, cos == 1, typ == "Rapporteur")
	}
	rows.Close()

	// ---- bills (C2, C4)
	pplPoints := map[int64]float64{}
	rows, err = q(`SELECT auteur_id, statut, id, COALESCE(commission_fond,'') FROM od_textes WHERE type_texte = 'PPL' AND auteur_id > 0 AND legislature = '17'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var statut, texte, fond string
		rows.Scan(&id, &statut, &texte, &fond)
		d := scores[id]
		if d == nil {
			continue
		}
		d.Stats.PPLDeposees++
		switch statut {
		case "promulgue":
			d.Stats.PPLPromulguees++
			d.Stats.PPLAdoptees++
			pplPoints[id] += 3
		case "adopte":
			d.Stats.PPLAdoptees++
			pplPoints[id] += 1
		}
		addTopic(id, topicOf(fond, ""), texte, 3)
	}
	rows.Close()

	// ---- public votes (C3)
	type scr struct {
		date string
		week string
	}
	scrs := map[int64]scr{}
	weekScr := map[string][]int64{}
	rows, err = q(`SELECT id, date FROM od_scrutins WHERE type <> 'MOC' AND date <> ''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var date string
		rows.Scan(&id, &date)
		t, err := time.Parse(time.DateOnly, date)
		if err != nil {
			continue
		}
		y, w := t.ISOWeek()
		wk := fmt.Sprintf("%d-%02d", y, w)
		scrs[id] = scr{date, wk}
		weekScr[wk] = append(weekScr[wk], id)
	}
	rows.Close()
	type vote struct {
		pos  string
		dele bool
	}
	votes := map[int64]map[int64]vote{}
	rows, err = q(`SELECT acteur_id, scrutin, position, delegation FROM od_scrutin_votes`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var a, sid int64
		var pos string
		var dl int
		rows.Scan(&a, &sid, &pos, &dl)
		if _, ok := scrs[sid]; !ok {
			continue
		}
		if votes[a] == nil {
			votes[a] = map[int64]vote{}
		}
		votes[a][sid] = vote{pos, dl == 1}
	}
	rows.Close()
	if err := ctx.Err(); err != nil {
		return err
	}

	rates := map[int64]float64{}
	for id, d := range scores {
		ms := mandats[id]
		vs := votes[id]
		st := &d.Stats
		for sid, sc := range scrs {
			if !inMandate(ms, sc.date) {
				continue
			}
			v, ok := vs[sid]
			if ok && v.pos == "non_votant" {
				continue // presiding / officially not voting
			}
			st.Scrutins++
			if ok {
				if v.dele {
					st.VotesDelegues++
				} else {
					st.VotesPersonnels++
				}
			}
		}
		for _, ids := range weekScr {
			inWeek, present := false, false
			for _, sid := range ids {
				if !inMandate(ms, scrs[sid].date) {
					continue
				}
				inWeek = true
				// Present: a personal vote, or presiding the sitting
				// (listed "non-votant").
				if v, ok := vs[sid]; ok && !v.dele {
					present = true
					break
				}
			}
			if inWeek {
				st.Semaines++
				if present {
					st.SemainesPresentes++
				}
			}
		}
		if st.Scrutins > 0 {
			rates[id] = (float64(st.VotesPersonnels) + .5*float64(st.VotesDelegues)) / float64(st.Scrutins)
		}
		// diversity
		total := 0.
		for _, n := range topics[id] {
			total += n
		}
		if total > 0 {
			h := 0.
			for k, n := range topics[id] {
				p := n / total
				h -= p * math.Log(p)
				st.ThemesDetail = append(st.ThemesDetail, keyN{k, n})
			}
			st.Themes = math.Round(math.Exp(h)*100) / 100
			sort.Slice(st.ThemesDetail, func(i, j int) bool { return st.ThemesDetail[i].N > st.ThemesDetail[j].N })
		}
		st.Dossiers = len(dossiers[id])
	}

	// ---- reference population: sitting deputies with ≥ 1 month of mandate
	var pop []*DeputeScore
	for _, d := range scores {
		if d.Actif && d.Mois >= 1 {
			pop = append(pop, d)
		}
	}
	rate1 := func(d *DeputeScore) float64 { return weights[d.ID] / (d.Mois + 3) }
	var r1, rv, rd []float64
	for _, d := range pop {
		r1 = append(r1, rate1(d))
		rv = append(rv, rates[d.ID])
		rd = append(rd, float64(d.Stats.Dossiers))
	}
	m1, mv, md := median(r1), median(rv), median(rd)
	sat := func(x, m float64) float64 {
		if x <= 0 {
			return 0
		}
		if m <= 0 {
			return 1
		}
		return x / (x + m)
	}

	for _, d := range scores {
		st := d.Stats
		x1 := rate1(d)
		c1 := 100 * sat(x1, m1)
		c2 := 100 * (1 - math.Exp(-pplPoints[d.ID]/3))
		weeks := 0.
		if st.Semaines > 0 {
			weeks = float64(st.SemainesPresentes) / float64(st.Semaines)
		}
		c3 := 70*weeks + 30*sat(rates[d.ID], mv)
		c4 := 0.
		if st.Themes >= 1 {
			c4 = 60*(min(st.Themes, 8)-1)/7 + 40*sat(float64(st.Dossiers), md)
		}
		d.Composantes = []ScoreComponent{
			{"amendements", "Amendements substantiels adoptés", round1(c1), scoreWeights["amendements"], map[string]float64{"poids_adoptes": round1(weights[d.ID]), "par_mois_lisse": math.Round(x1*1000) / 1000, "mediane": math.Round(m1*1000) / 1000}},
			{"lois", "Propositions de loi adoptées", round1(c2), scoreWeights["lois"], map[string]float64{"points": pplPoints[d.ID]}},
			{"participation", "Participation régulière", round1(c3), scoreWeights["participation"], map[string]float64{"semaines": math.Round(weeks*1000) / 1000, "taux_votes": math.Round(rates[d.ID]*1000) / 1000, "mediane_taux": math.Round(mv*1000) / 1000}},
			{"diversite", "Diversité des sujets", round1(c4), scoreWeights["diversite"], map[string]float64{"themes": st.Themes, "dossiers": float64(st.Dossiers), "mediane_dossiers": md}},
		}
		ivp := 0.
		for _, c := range d.Composantes {
			ivp += c.Poids * c.Valeur
		}
		d.IVP = round1(ivp)
		d.Evaluable = d.Mois >= 1
		if !d.Evaluable {
			d.IVP = 0 // not enough time in office to be assessed
		}
	}
	sort.Slice(pop, func(i, j int) bool {
		if pop[i].IVP != pop[j].IVP {
			return pop[i].IVP > pop[j].IVP
		}
		return pop[i].Nom < pop[j].Nom
	})
	for i, d := range pop {
		d.Rang = i + 1
		lower := 0
		for _, o := range pop {
			if o.IVP < d.IVP {
				lower++
			}
		}
		d.Percentile = round1(100 * float64(lower) / float64(len(pop)))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM od_scores`); err != nil {
		return err
	}
	ins, err := tx.Prepare(`INSERT INTO od_scores (acteur_id, version, data) VALUES (?,?,?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for id, d := range scores {
		b, _ := json.Marshal(d)
		if _, err := ins.Exec(id, ScoreVersion, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Scores returns all stored scores (sitting deputies first, by rank).
func (s *Store) Scores(actifsOnly bool) ([]DeputeScore, error) {
	rows, err := s.db.Query(`SELECT data FROM od_scores`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeputeScore{}
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var d DeputeScore
		if json.Unmarshal([]byte(b), &d) != nil || (actifsOnly && !d.Actif) {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := out[i].Rang, out[j].Rang
		if (ri == 0) != (rj == 0) {
			return ri != 0
		}
		if ri != rj {
			return ri < rj
		}
		return strings.Compare(out[i].Nom, out[j].Nom) < 0
	})
	return out, rows.Err()
}

func (s *Store) Score(id int64) (DeputeScore, error) {
	var b string
	if err := s.db.QueryRow(`SELECT data FROM od_scores WHERE acteur_id = ?`, id).Scan(&b); err != nil {
		return DeputeScore{}, err
	}
	var d DeputeScore
	err := json.Unmarshal([]byte(b), &d)
	return d, err
}

// ScoresStale reports whether od_scores must be (re)built: empty, or from
// another version of the method, while open data is present.
func (s *Store) ScoresStale() bool {
	var amdts, n, other int
	s.db.QueryRow(`SELECT COUNT(*) FROM od_amdts`).Scan(&amdts)
	s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(version <> ?),0) FROM od_scores`, ScoreVersion).Scan(&n, &other)
	return amdts > 0 && (n == 0 || other > 0)
}
