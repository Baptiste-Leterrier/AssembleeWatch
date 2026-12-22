package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Precompiled patterns. (?s) lets `.` match newlines: the official HTML wraps
// long titles and status lines over several lines.
var (
	reDataID     = regexp.MustCompile(`data-id="([^"]+)"`)
	reLinkBig    = regexp.MustCompile(`(?s)<a\s+class="link _big"\s+href="([^"]+)"[^>]*>(.*?)</a>`)
	reTypeBold   = regexp.MustCompile(`(?s)<span class="_bold">(.*?)</span>`)
	reStatusLine = regexp.MustCompile(`(?s)<span class="_colored-primary _bold">(.*?)</span>`)
	reTags       = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces     = regexp.MustCompile(`\s+`)
	reTitle      = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

// officialHost is the Assemblée nationale domain; amendment probes stop at the
// first 404 there because the JSON endpoint does not exist on the real site.
const officialHost = "assemblee-nationale.fr"

// maxBody caps how much of a remote response is read.
const maxBody = 8 << 20

// Source modes.
const (
	SourceLive   = "live"
	SourceCached = "cached"
)

// Fetcher pulls legislative data from the Assemblée nationale.
type Fetcher struct {
	Client  *http.Client
	BaseURL string
}

func NewFetcher() *Fetcher {
	return &Fetcher{
		Client:  &http.Client{Timeout: 10 * time.Second},
		BaseURL: "https://www.assemblee-nationale.fr",
	}
}

// FetchResult is the output of a single poll.
type FetchResult struct {
	Dossiers   []DossierLegislatif
	Events     []ActivityEvent
	Amendments []Amendment
	Source     string // SourceLive or SourceCached
}

// Fetch attempts a live pull; on any failure it falls back to demo data.
func (f *Fetcher) Fetch(ctx context.Context) FetchResult {
	d, ev, am, err := f.fetchLive(ctx)
	if err != nil {
		log.Printf("live fetch failed (%v) — falling back to cached demo data", err)
		d, ev, am = demoData()
		return FetchResult{Dossiers: d, Events: ev, Amendments: am, Source: SourceCached}
	}
	return FetchResult{Dossiers: d, Events: ev, Amendments: am, Source: SourceLive}
}

// fetchLive hits the real Assemblée nationale 17e dossiers page and parses it.
func (f *Fetcher) fetchLive(ctx context.Context) ([]DossierLegislatif, []ActivityEvent, []Amendment, error) {
	url := strings.TrimRight(f.BaseURL, "/") + "/dyn/17/dossiers"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "assemblee-watch/1.0")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, nil, nil, err
	}
	dossiers := parseDossiersHTML(string(body), f.BaseURL)
	if len(dossiers) == 0 {
		return nil, nil, nil, fmt.Errorf("empty feed")
	}
	// Best-effort: try to pull real amendments for each dossier. The official
	// site renders amendments client-side, so an empty result is the normal
	// case: dossiers then keep their real parliamentary metadata and stage-based
	// progress. Demo data is never mixed into a live snapshot.
	amendments := f.fetchAmendments(ctx, dossiers)
	counts := map[string][4]int{} // dossierID -> [total, adopted, rejected, examined]
	for _, a := range amendments {
		c := counts[a.DossierID]
		c[0]++
		switch a.Status {
		case AmendmentAdopted:
			c[1]++
		case AmendmentRejected:
			c[2]++
		}
		if a.Status == AmendmentAdopted || a.Status == AmendmentRejected || a.Status == AmendmentDiscussing {
			c[3]++
		}
		counts[a.DossierID] = c
	}
	for i := range dossiers {
		d := &dossiers[i]
		c := counts[d.ID]
		d.AmendmentsTotal, d.AmendmentsAdopted, d.AmendmentsRejected, d.AmendmentsExamined = c[0], c[1], c[2], c[3]
		d.ProgressPct = StageProgressPct(d.Stage)
		d.RecomputeRemaining() // overrides progress with amendment progress when available
	}
	events := stageEvents(dossiers)
	events = append(events, eventsFromAmendments(dossiers, amendments)...)
	return dossiers, events, amendments, nil
}

// stageEvents emits one activity event per dossier describing its current
// procedural step. Events are deduplicated in the store on
// (dossier, kind, summary), so a new event appears only when the step changes.
func stageEvents(dossiers []DossierLegislatif) []ActivityEvent {
	now := time.Now().UTC()
	out := make([]ActivityEvent, 0, len(dossiers))
	for _, d := range dossiers {
		if d.LastEvent == "" {
			continue
		}
		kind := EventStage
		if d.ActiveInSeance {
			kind = EventSeance
		}
		out = append(out, ActivityEvent{
			Timestamp: now, DossierID: d.ID, DossierTitle: d.Title,
			Kind: kind, Summary: d.LastEvent,
		})
	}
	return out
}

// eventsFromAmendments builds deduplicated ActivityEvents from amendment statuses.
func eventsFromAmendments(dossiers []DossierLegislatif, amendments []Amendment) []ActivityEvent {
	titles := map[string]string{}
	for _, d := range dossiers {
		titles[d.ID] = d.Title
	}
	now := time.Now().UTC()
	var out []ActivityEvent
	for _, a := range amendments {
		var kind, summary string
		switch a.Status {
		case AmendmentAdopted:
			kind, summary = EventAdopted, fmt.Sprintf("Amendement %d adopté", a.Number)
		case AmendmentRejected:
			kind, summary = EventRejected, fmt.Sprintf("Amendement %d rejeté", a.Number)
		case AmendmentDiscussing:
			kind, summary = EventAmendment, fmt.Sprintf("Amendement %d en discussion", a.Number)
		default:
			continue
		}
		out = append(out, ActivityEvent{
			Timestamp: now, DossierID: a.DossierID, DossierTitle: titles[a.DossierID],
			Kind: kind, Summary: summary,
		})
	}
	return out
}

// splitDossierBlocks cuts the dossiers list page into one block per dossier.
func splitDossierBlocks(page string) []string {
	marker := `<div class="an-bloc _style-dossier-legislatif`
	idx := 0
	var blocks []string
	for {
		pos := strings.Index(page[idx:], marker)
		if pos < 0 {
			break
		}
		start := idx + pos
		rest := page[start+len(marker):]
		next := strings.Index(rest, marker)
		if next < 0 {
			blocks = append(blocks, page[start:])
			break
		}
		blocks = append(blocks, page[start:start+len(marker)+next])
		idx = start + len(marker) + next
	}
	return blocks
}

// parseDossiersHTML parses the 17e dossiers list page into domain objects.
func parseDossiersHTML(page, baseURL string) []DossierLegislatif {
	blocks := splitDossierBlocks(page)
	now := time.Now().UTC()
	out := make([]DossierLegislatif, 0, len(blocks))
	for _, b := range blocks {
		idMatch := reDataID.FindStringSubmatch(b)
		if idMatch == nil {
			continue
		}
		uid := strings.TrimSpace(strings.Fields(idMatch[1] + " ")[0])
		if !strings.HasPrefix(uid, "DLR5L17") {
			continue
		}
		title, href := "", ""
		if m := reLinkBig.FindStringSubmatch(b); m != nil {
			href = html.UnescapeString(m[1])
			title = stripTags(m[2])
		}
		typeStr := ""
		if m := reTypeBold.FindStringSubmatch(b); m != nil {
			typeStr = stripTags(m[1])
		}
		statusLine := ""
		if m := reStatusLine.FindStringSubmatch(b); m != nil {
			statusLine = stripTags(m[1])
		}
		if title == "" {
			continue
		}
		if !strings.HasPrefix(href, "http") {
			href = strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(href, "/")
		}
		lower := strings.ToLower(statusLine)
		d := DossierLegislatif{
			ID:             uid,
			UID:            uid,
			Title:          title,
			ShortTitle:     typeStr,
			DossierURL:     href,
			Stage:          stageFromStatusLine(statusLine),
			ActiveInSeance: strings.Contains(lower, "séance") || strings.Contains(lower, "seance"),
			CurrentArticle: "—",
			WhatsAdvancing: statusSteps(statusLine),
			LastEvent:      statusLine,
			UpdatedAt:      now,
		}
		d.RecomputeRemaining()
		out = append(out, d)
	}
	return out
}

// stageFromStatusLine maps an "En cours : ..." status line to a stage.
func stageFromStatusLine(line string) string {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "promulg"):
		return StagePromugue
	case strings.Contains(l, "cmp") || strings.Contains(l, "commission mixte"):
		return StageCMP
	case strings.Contains(l, "navette") || strings.Contains(l, "sénat") || strings.Contains(l, "senat"):
		return StageNavetteSenat
	case strings.Contains(l, "séance") || strings.Contains(l, "seance") || strings.Contains(l, "débat"):
		return StageSeancePublique
	case strings.Contains(l, "commission"):
		return StageCommission
	default:
		return StageDepot
	}
}

// stripTags removes HTML tags, decodes every HTML entity and collapses
// whitespace (titles are often wrapped across several lines).
func stripTags(s string) string {
	s = reTags.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// statusSteps splits an "En cours : a, b (c, d)" status line into its steps,
// ignoring commas nested in parentheses.
func statusSteps(line string) []string {
	if i := strings.Index(line, ":"); i >= 0 {
		line = line[i+1:]
	}
	var out []string
	depth, start := 0, 0
	flush := func(end int) {
		if p := strings.TrimSpace(line[start:end]); p != "" {
			out = append(out, p)
		}
	}
	for i, r := range line {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				flush(i)
				start = i + 1
			}
		}
	}
	flush(len(line))
	return out
}

// ParseSeanceHTML extracts the current séance text from the Assemblée nationale HTML page.
func ParseSeanceHTML(page string) (string, bool) {
	m := reTitle.FindStringSubmatch(page)
	if m == nil {
		return "", false
	}
	title := stripTags(m[1])
	if title == "" {
		return "", false
	}
	return title, true
}

func normalizeStage(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "depot", "dépôt", "depo":
		return StageDepot
	case "commission":
		return StageCommission
	case "seance_publique", "seance", "séance publique", "séance":
		return StageSeancePublique
	case "navette_senat", "navette", "navette sénat":
		return StageNavetteSenat
	case "cmp", "commission mixte paritaire":
		return StageCMP
	case "promulgue", "promulgué", "promulguée":
		return StagePromugue
	}
	return s
}

// fetchAmendments best-effort pulls amendments for each dossier from a JSON
// endpoint. On the official domain the endpoint does not exist: probing stops
// at the first 404 instead of issuing one failing request per dossier.
func (f *Fetcher) fetchAmendments(ctx context.Context, dossiers []DossierLegislatif) []Amendment {
	base := strings.TrimRight(f.BaseURL, "/")
	official := false
	if u, err := url.Parse(base); err == nil {
		h := strings.ToLower(u.Hostname())
		official = h == officialHost || strings.HasSuffix(h, "."+officialHost)
	}
	var out []Amendment
	for _, d := range dossiers {
		if ctx.Err() != nil {
			break
		}
		endpoint := fmt.Sprintf("%s/api/dossiers/%s/amendements", base, url.PathEscape(d.UID))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "assemblee-watch/1.0")
		resp, err := f.Client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound && official {
				break
			}
			continue
		}
		var raw []struct {
			Number     int    `json:"number"`
			Article    string `json:"article"`
			Author     string `json:"author"`
			Group      string `json:"group"`
			Status     string `json:"status"`
			Summary    string `json:"summary"`
			BeforeText string `json:"before_text"`
			AfterText  string `json:"after_text"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&raw)
		resp.Body.Close()
		if err != nil {
			continue
		}
		now := time.Now().UTC()
		for _, r := range raw {
			out = append(out, Amendment{
				ID: fmt.Sprintf("%s-am-%d", d.ID, r.Number), DossierID: d.ID, Number: r.Number,
				Article: r.Article, Author: r.Author, Group: r.Group, Status: normalizeAmendmentStatus(r.Status),
				Summary: r.Summary, BeforeText: r.BeforeText, AfterText: r.AfterText,
				UpdatedAt: now,
			})
		}
	}
	return out
}

func normalizeAmendmentStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "adopté", "adopte", "adopted":
		return AmendmentAdopted
	case "rejeté", "rejete", "rejected":
		return AmendmentRejected
	case "en discussion", "discussing":
		return AmendmentDiscussing
	default:
		return AmendmentRemaining
	}
}

// demoData returns clearly-tagged cached 17e législature data.
func demoData() ([]DossierLegislatif, []ActivityEvent, []Amendment) {
	now := time.Now().UTC()
	mk := func(id, uid, title, short, stage string, total, examined, adopted, rejected int, active bool, article string, adv, blk []string) DossierLegislatif {
		d := DossierLegislatif{
			ID: id, UID: uid, Title: title, ShortTitle: short,
			DossierURL: "https://www.assemblee-nationale.fr/dyn/17/dossiers/" + uid,
			Stage:      stage, ActiveInSeance: active, CurrentArticle: article,
			AmendmentsTotal: total, AmendmentsExamined: examined,
			AmendmentsAdopted: adopted, AmendmentsRejected: rejected,
			WhatsAdvancing: adv, WhatsBlocking: blk,
			LastEvent: "Amendement examiné", UpdatedAt: now,
		}
		d.RecomputeRemaining()
		return d
	}
	dossiers := []DossierLegislatif{
		mk("demo-1", "17-001", "Proposition de loi relative à la transition énergétique", "Transition énergétique", StageSeancePublique, 42, 28, 19, 6, true, "Article 7", []string{"Adoption de l'article 7", "Vote des amendements de séance"}, []string{"Blocage sur l'article 9"}),
		mk("demo-2", "17-002", "Projet de loi de finances pour 2026", "PLF 2026", StageCommission, 18, 9, 5, 2, false, "Article 12", []string{"Rapport de commission"}, []string{"Renvoi en commission mixte"}),
		mk("demo-3", "17-003", "Proposition de loi sur l'égalité professionnelle", "Égalité pro.", StageNavetteSenat, 25, 25, 14, 8, false, "—", []string{"Navette au Sénat"}, []string{"Conciliation CMP"}),
		mk("demo-4", "17-004", "Projet de loi relatif aux transports", "Transports", StageDepot, 0, 0, 0, 0, false, "—", []string{"Dépôt au bureau"}, []string{"En attente d'examen en commission"}),
	}
	for i := range dossiers {
		if dossiers[i].AmendmentsTotal == 0 {
			dossiers[i].ProgressPct = StageProgressPct(dossiers[i].Stage)
		}
	}
	return dossiers, demoEvents(), demoAmendments(dossiers)
}

// demoAmendments builds rich realistic before/after diffs for cached data.
func demoAmendments(dossiers []DossierLegislatif) []Amendment {
	now := time.Now().UTC()
	var out []Amendment
	mk := func(d DossierLegislatif, n int, article, author, group, status, summary, before, after string) Amendment {
		return Amendment{
			ID: fmt.Sprintf("%s-am-%d", d.ID, n), DossierID: d.ID, Number: n,
			Article: article, Author: author, Group: group, Status: status,
			Summary: summary, BeforeText: before, AfterText: after, UpdatedAt: now,
		}
	}
	for _, d := range dossiers {
		switch d.ID {
		case "demo-1":
			out = append(out,
				mk(d, 12, "Article 7", "Mme Dupont", "Renaissance", AmendmentAdopted, "Suppression de la clause de sauvegarde",
					"Article 7. — Le texte initial prévoit une clause de sauvegarde automatique.",
					"Article 7. — Le texte est modifié : la clause de sauvegarde est supprimée."),
				mk(d, 13, "Article 7", "M. Martin", "LFI", AmendmentDiscussing, "Réécriture de l'article 7",
					"Article 7. — Les modalités d'application sont fixées par décret.",
					"Article 7. — Les modalités d'application sont fixées par décret en Conseil d'État."),
				mk(d, 14, "Article 9", "Mme Lefèvre", "LR", AmendmentRemaining, "Ajout d'une disposition transitoire",
					"Article 9. — Le présent article entre en vigueur le 1er janvier 2027.",
					"Article 9. — Le présent article entre en vigueur le 1er juillet 2026."),
			)
		case "demo-2":
			out = append(out,
				mk(d, 3, "Article 12", "Mme Bernard", "Renaissance", AmendmentRejected, "Modification du plafond de dépenses",
					"Article 12. — Le plafond est fixé à 12 milliards d'euros.",
					"Article 12. — Le plafond est fixé à 10 milliards d'euros."),
				mk(d, 4, "Article 12", "M. Petit", "LR", AmendmentDiscussing, "Révision du calendrier",
					"Article 12. — Le calendrier est fixé au 1er janvier 2026.",
					"Article 12. — Le calendrier est fixé au 1er mars 2026."),
			)
		case "demo-3":
			out = append(out,
				mk(d, 7, "Article 3", "Mme Moreau", "LFI", AmendmentAdopted, "Élargissement du champ d'application",
					"Article 3. — Le champ d'application est limité aux entreprises de plus de 50 salariés.",
					"Article 3. — Le champ d'application est étendu aux entreprises de plus de 20 salariés."),
			)
		}
	}
	return out
}

func demoEvents() []ActivityEvent {
	now := time.Now().UTC()
	return []ActivityEvent{
		{Timestamp: now.Add(-2 * time.Minute), DossierID: "demo-1", DossierTitle: "Proposition de loi relative à la transition énergétique", Kind: EventAmendment, Summary: "Amendement 12 adopté"},
		{Timestamp: now.Add(-9 * time.Minute), DossierID: "demo-1", DossierTitle: "Proposition de loi relative à la transition énergétique", Kind: EventSeance, Summary: "Séance publique en cours — article 7"},
		{Timestamp: now.Add(-25 * time.Minute), DossierID: "demo-2", DossierTitle: "Projet de loi de finances pour 2026", Kind: EventBlocked, Summary: "Renvoi en commission mixte paritaire"},
		{Timestamp: now.Add(-1 * time.Hour), DossierID: "demo-3", DossierTitle: "Proposition de loi sur l'égalité professionnelle", Kind: EventAdopted, Summary: "Adoption en commission"},
	}
}

// StartPoller runs fn every interval until ctx is cancelled.
func StartPoller(ctx context.Context, interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}
