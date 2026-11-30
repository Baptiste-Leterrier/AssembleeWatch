package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sseHeartbeat is the interval of SSE comment pings that keep proxies and
// browsers from closing idle streams.
const sseHeartbeat = 25 * time.Second

// pollTimeout bounds a single fetch + persist cycle.
const pollTimeout = 90 * time.Second

// Server exposes the REST API and SSE stream.
type Server struct {
	store   *Store
	fetcher *Fetcher
	// importer rebuilds the legislature-wide open-data tables (may be nil).
	importer *Importer

	// pollMu serialises Poll: the periodic poller and POST /api/refresh must
	// never fetch and write concurrently.
	pollMu sync.Mutex

	mu        sync.Mutex
	source    string
	lastSync  time.Time
	lastError string
	clients   map[chan string]struct{}

	done     chan struct{}
	doneOnce sync.Once

	// cache holds successful legislature API responses; the open-data
	// snapshot only changes on import, which clears it.
	cacheMu sync.Mutex
	cache   map[string][]byte

	// followMu serialises follow snapshots (add / check).
	followMu sync.Mutex

	// docs downloads the full text of amended documents (lecture view).
	docs *docFetcher
}

const maxCacheEntries = 400

// cached memoises 200 responses of a read-only legislature endpoint.
func (s *Server) cached(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path + "?" + r.URL.RawQuery
		s.cacheMu.Lock()
		body, ok := s.cache[key]
		s.cacheMu.Unlock()
		if ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-Cache", "hit")
			w.Write(body)
			return
		}
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)
		if rec.status == http.StatusOK {
			s.cacheMu.Lock()
			if s.cache == nil || len(s.cache) >= maxCacheEntries {
				s.cache = map[string][]byte{}
			}
			s.cache[key] = rec.buf
			s.cacheMu.Unlock()
		}
	}
}

// PrewarmLegis computes the unfiltered legislature views into the cache so the
// first visitor does not wait for the heaviest aggregates.
func (s *Server) PrewarmLegis() {
	h := s.Handler()
	for _, u := range []string{
		"/api/legis/facets", "/api/legis/overview", "/api/legis/groupes", "/api/legis/temps",
		"/api/legis/deputes?limit=700&min=1", "/api/legis/textes?sort=amendements&limit=40&offset=0",
	} {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
}

// InvalidateLegisCache drops cached legislature responses (after an import).
func (s *Server) InvalidateLegisCache() {
	s.cacheMu.Lock()
	s.cache = nil
	s.cacheMu.Unlock()
}

type recorder struct {
	http.ResponseWriter
	status int
	buf    []byte
}

func (r *recorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }
func (r *recorder) Write(b []byte) (int, error) {
	r.buf = append(r.buf, b...)
	return r.ResponseWriter.Write(b)
}

func NewServer(store *Store, fetcher *Fetcher) *Server {
	return &Server{
		store:   store,
		fetcher: fetcher,
		source:  SourceCached,
		clients: map[chan string]struct{}{},
		done:    make(chan struct{}),
		docs:    newDocFetcher(defaultDocBase),
	}
}

// Shutdown releases long-lived SSE streams so http.Server.Shutdown can finish.
func (s *Server) Shutdown() {
	s.doneOnce.Do(func() { close(s.done) })
}

// Poll runs one fetch + persist cycle and broadcasts an SSE event.
func (s *Server) Poll(ctx context.Context) error {
	s.pollMu.Lock()
	defer s.pollMu.Unlock()

	res := s.fetcher.Fetch(ctx)

	prev, _ := s.store.GetMeta("source")
	// A failed live fetch falls back to demo data. Never overwrite a real
	// snapshot with demo data: keep serving the last live state.
	if res.Source == SourceCached {
		if n, _ := s.store.CountDossiers(); prev == SourceLive && n > 0 {
			return s.fail("source officielle indisponible — dernières données live conservées")
		}
	}

	ids := make([]string, 0, len(res.Dossiers))
	for _, d := range res.Dossiers {
		ids = append(ids, d.ID)
	}
	if err := s.store.SaveDossiers(res.Dossiers); err != nil {
		return s.fail("save failed: " + err.Error())
	}
	if err := s.store.ReplaceAmendments(ids, res.Amendments); err != nil {
		return s.fail("amendments save failed: " + err.Error())
	}
	if err := s.store.SaveActivity(res.Events); err != nil {
		return s.fail("activity save failed: " + err.Error())
	}
	// On a source change (cached → live or first sync) the new snapshot
	// replaces the old one entirely. Within the same source the official list
	// fluctuates between fetches, so dossiers are kept (with their history);
	// demo-* rows are nevertheless never allowed to linger in live mode.
	var pruned int64
	var err error
	switch {
	case prev != res.Source:
		pruned, err = s.store.PruneDossiersNotIn(ids)
	case res.Source == SourceLive:
		pruned, err = s.store.PruneDemoDossiers()
	}
	if err != nil {
		log.Printf("prune: %v", err)
	} else if pruned > 0 {
		log.Printf("pruned %d obsolete dossier(s)", pruned)
	}

	now := time.Now().UTC()
	s.store.SetMeta("last_sync", now.Format(time.RFC3339))
	s.store.SetMeta("source", res.Source)

	s.mu.Lock()
	s.source = res.Source
	s.lastSync = now
	s.lastError = ""
	s.mu.Unlock()

	payload, _ := json.Marshal(map[string]string{"source": res.Source, "updated_at": now.Format(time.RFC3339)})
	s.broadcast("sync", string(payload))
	s.checkFollows(FollowDossier)
	return nil
}

func (s *Server) fail(msg string) error {
	log.Printf("poll: %s", msg)
	s.mu.Lock()
	s.lastError = msg
	s.mu.Unlock()
	payload, _ := json.Marshal(map[string]string{"error": msg})
	s.broadcast("poll_error", string(payload))
	return fmt.Errorf("%s", msg)
}

// broadcast fans an event out to every SSE client. A client whose buffer is
// full is dropped: its channel is removed and closed exactly once, here, under
// s.mu. handleEvents detects the close via the `ok` flag and returns.
func (s *Server) broadcast(event, data string) {
	msg := event + "\n" + strings.ReplaceAll(data, "\n", " ")
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- msg:
		default:
			delete(s.clients, ch)
			close(ch)
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/dossiers", s.handleDossiers)
	mux.HandleFunc("GET /api/activity", s.handleActivity)
	mux.HandleFunc("GET /api/dossiers/{id}/amendments", s.handleAmendments)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/legis/status", s.handleLegisStatus)
	mux.HandleFunc("GET /api/legis/facets", s.cached(s.handleLegisFacets))
	mux.HandleFunc("GET /api/legis/overview", s.cached(s.handleLegisOverview))
	mux.HandleFunc("GET /api/legis/groupes", s.cached(s.handleLegisGroupes))
	mux.HandleFunc("GET /api/legis/deputes", s.cached(s.handleLegisDeputes))
	mux.HandleFunc("GET /api/legis/deputes/{id}", s.cached(s.handleLegisDepute))
	mux.HandleFunc("GET /api/legis/temps", s.cached(s.handleLegisTemps))
	mux.HandleFunc("GET /api/legis/textes", s.cached(s.handleLegisTextes))
	mux.HandleFunc("GET /api/legis/censures", s.cached(s.handleLegisCensures))
	mux.HandleFunc("GET /api/legis/lecture", s.handleLegisLecture)
	mux.HandleFunc("GET /api/legis/lecture/amendement", s.handleLegisLectureAmdt)
	mux.HandleFunc("GET /api/legis/textes/{id}", s.cached(s.handleLegisTexte))
	mux.HandleFunc("GET /api/legis/amendements", s.cached(s.handleLegisAmendements))
	mux.HandleFunc("POST /api/legis/import", s.handleLegisImport)
	mux.HandleFunc("GET /api/v1/meta", s.v1(s.handleV1Meta))
	mux.HandleFunc("GET /api/v1/deputes", s.v1(s.handleV1Deputes))
	mux.HandleFunc("GET /api/v1/deputes/{id}", s.v1(s.handleV1Depute))
	mux.HandleFunc("GET /api/v1/amendements/recents", s.v1(s.handleV1Recents))
	mux.HandleFunc("GET /api/v1/score/methode", s.v1(s.handleV1Methode))
	mux.HandleFunc("GET /api/v1/censures", s.v1(s.handleLegisCensures))
	mux.HandleFunc("GET /api/follows", s.handleFollows)
	mux.HandleFunc("PUT /api/follows/{kind}/{ref}", s.handleFollowAdd)
	mux.HandleFunc("DELETE /api/follows/{kind}/{ref}", s.handleFollowRemove)
	mux.HandleFunc("GET /api/notifications", s.handleNotifications)
	mux.HandleFunc("POST /api/notifications/read", s.handleNotificationsRead)
	static := http.FileServerFS(staticFS)
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		// Embedded assets have no modification time: force revalidation so a
		// new build is picked up immediately.
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /", s.handleIndex)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	dossiers, err := s.store.ListDossiers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	source, lastSync, lastError := s.source, s.lastSync, s.lastError
	s.mu.Unlock()
	if lastSync.IsZero() {
		if v, _ := s.store.GetMeta("last_sync"); v != "" {
			lastSync, _ = time.Parse(time.RFC3339, v)
		}
		if v, _ := s.store.GetMeta("source"); v != "" {
			source = v
		}
	}

	// dossiers are ordered by updated_at DESC: the first active one is the
	// most recent.
	var active *DossierLegislatif
	var activeCount, blocked int
	var total, examined, adopted, rejected, remaining int
	var totalProgress float64
	stageCounts := map[string]int{}
	for _, st := range Stages {
		stageCounts[st] = 0
	}
	for i := range dossiers {
		d := &dossiers[i]
		total += d.AmendmentsTotal
		examined += d.AmendmentsExamined
		adopted += d.AmendmentsAdopted
		rejected += d.AmendmentsRejected
		remaining += d.AmendmentsRemaining
		totalProgress += d.ProgressPct
		stageCounts[d.Stage]++
		if len(d.WhatsBlocking) > 0 {
			blocked++
		}
		if d.ActiveInSeance {
			activeCount++
			if active == nil {
				active = d
			}
		}
	}
	overall := 0.0
	if len(dossiers) > 0 {
		overall = totalProgress / float64(len(dossiers))
	}
	var lastSyncOut any
	if !lastSync.IsZero() {
		lastSyncOut = lastSync
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active_dossier":       active,
		"active_seance_count":  activeCount,
		"amendments_total":     total,
		"amendments_examined":  examined,
		"amendments_adopted":   adopted,
		"amendments_rejected":  rejected,
		"amendments_remaining": remaining,
		"overall_progress_pct": overall,
		"blocked_count":        blocked,
		"stage_counts":         stageCounts,
		"last_sync":            lastSyncOut,
		"last_error":           lastError,
		"source":               source,
		"total_dossiers":       len(dossiers),
	})
}

func (s *Server) handleDossiers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	stage := q.Get("stage")
	status := q.Get("status")
	sortBy := q.Get("sort")
	switch status {
	case "", "all", "seance", "blocked":
	default:
		writeError(w, http.StatusBadRequest, "unknown status filter")
		return
	}
	switch sortBy {
	case "", "progress", "remaining", "recent", "title":
	default:
		writeError(w, http.StatusBadRequest, "unknown sort")
		return
	}

	dossiers, err := s.store.ListDossiers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]DossierLegislatif, 0, len(dossiers))
	for _, d := range dossiers {
		if stage != "" && d.Stage != stage {
			continue
		}
		if status == "seance" && !d.ActiveInSeance {
			continue
		}
		if status == "blocked" && len(d.WhatsBlocking) == 0 {
			continue
		}
		out = append(out, d)
	}
	switch sortBy {
	case "", "progress":
		sort.SliceStable(out, func(i, j int) bool { return out[i].ProgressPct > out[j].ProgressPct })
	case "remaining":
		sort.SliceStable(out, func(i, j int) bool { return out[i].AmendmentsRemaining > out[j].AmendmentsRemaining })
	case "recent":
		sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	case "title":
		sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"dossiers": out})
}

func (s *Server) handleAmendments(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	amendments, err := s.store.ListAmendments(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if amendments == nil {
		amendments = []Amendment{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"amendments": amendments})
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = min(n, 500)
	}
	events, err := s.store.ListActivity(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if events == nil {
		events = []ActivityEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	// Detach from the request: a client disconnecting mid-fetch must not
	// abort the fetch and trigger a spurious fallback to demo data.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), pollTimeout)
	defer cancel()
	if err := s.Poll(ctx); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan string, 16)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		// Only unregister: the channel is closed by broadcast when it drops a
		// slow client, never here, so a double close is impossible.
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()

	fmt.Fprint(w, "retry: 5000\nevent: connected\ndata: ok\n\n")
	flusher.Flush()

	ping := time.NewTicker(sseHeartbeat)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case msg, ok := <-ch:
			if !ok {
				return // dropped as a slow client
			}
			parts := strings.SplitN(msg, "\n", 2)
			if len(parts) != 2 {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(indexHTML)
}
