package main

import "time"

// Legislative stages for the 17e législature.
const (
	StageDepot          = "depot"
	StageCommission     = "commission"
	StageSeancePublique = "seance_publique"
	StageNavetteSenat   = "navette_senat"
	StageCMP            = "cmp"
	StagePromugue       = "promulgue"
)

// Activity event kinds.
const (
	EventAdopted   = "adopted"
	EventRejected  = "rejected"
	EventBlocked   = "blocked"
	EventSeance    = "seance"
	EventAmendment = "amendment"
	EventStage     = "stage"
)

// Stages lists the legislative stages in procedural order.
var Stages = []string{StageDepot, StageCommission, StageSeancePublique, StageNavetteSenat, StageCMP, StagePromugue}

// StageProgressPct returns a coarse procedural progress for a stage, used
// when no amendment data is available to measure progress more precisely.
func StageProgressPct(stage string) float64 {
	for i, s := range Stages {
		if s == stage {
			return float64(i+1) / float64(len(Stages)) * 100
		}
	}
	return 0
}

// DossierLegislatif is a tracked legislative text.
type DossierLegislatif struct {
	ID                  string    `json:"id"`
	UID                 string    `json:"uid"`
	Title               string    `json:"title"`
	ShortTitle          string    `json:"short_title"`
	DossierURL          string    `json:"dossier_url"`
	Stage               string    `json:"stage"`
	ProgressPct         float64   `json:"progress_pct"`
	ActiveInSeance      bool      `json:"active_in_seance"`
	CurrentArticle      string    `json:"current_article"`
	AmendmentsTotal     int       `json:"amendments_total"`
	AmendmentsExamined  int       `json:"amendments_examined"`
	AmendmentsAdopted   int       `json:"amendments_adopted"`
	AmendmentsRejected  int       `json:"amendments_rejected"`
	AmendmentsRemaining int       `json:"amendments_remaining"`
	WhatsAdvancing      []string  `json:"whats_advancing"`
	WhatsBlocking       []string  `json:"whats_blocking"`
	LastEvent           string    `json:"last_event"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// RecomputeRemaining derives remaining amendments and progress from raw counts.
func (d *DossierLegislatif) RecomputeRemaining() {
	d.AmendmentsRemaining = d.AmendmentsTotal - d.AmendmentsAdopted - d.AmendmentsRejected
	if d.AmendmentsRemaining < 0 {
		d.AmendmentsRemaining = 0
	}
	if d.AmendmentsTotal > 0 {
		d.ProgressPct = float64(d.AmendmentsExamined) / float64(d.AmendmentsTotal) * 100
	}
}

// ActivityEvent is a single timestamped legislative event.
type ActivityEvent struct {
	ID           int64     `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	DossierID    string    `json:"dossier_id"`
	DossierTitle string    `json:"dossier_title"`
	Kind         string    `json:"kind"`
	Summary      string    `json:"summary"`
}

// Amendment statuses.
const (
	AmendmentAdopted    = "adopted"
	AmendmentRejected   = "rejected"
	AmendmentDiscussing = "discussing"
	AmendmentRemaining  = "remaining"
)

// Amendment is a single legislative amendment with a before/after text diff.
type Amendment struct {
	ID         string    `json:"id"`
	DossierID  string    `json:"dossier_id"`
	Number     int       `json:"number"`
	Article    string    `json:"article"`
	Author     string    `json:"author"`
	Group      string    `json:"group"`
	Status     string    `json:"status"` // adopted | rejected | discussing | remaining
	Summary    string    `json:"summary"`
	BeforeText string    `json:"before_text"`
	AfterText  string    `json:"after_text"`
	UpdatedAt  time.Time `json:"updated_at"`
}
