package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func doReq(t *testing.T, method, url, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestFollowsAndNotifications(t *testing.T) {
	srv, ts := newLegisFixture(t)
	srv.store.SaveDossiers([]DossierLegislatif{{ID: "DLR5L17N1", Title: "Sécurité routière", Stage: StageCommission, AmendmentsTotal: 5, UpdatedAt: time.Now()}})

	for _, p := range []string{"amendement/A5", "texte/DLR5L17N1", "depute/PA10", "groupe/AAA", "dossier/DLR5L17N1"} {
		resp := doReq(t, http.MethodPut, ts.URL+"/api/follows/"+p, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("follow %s: HTTP %d", p, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if r := doReq(t, http.MethodPut, ts.URL+"/api/follows/amendement/NOPE", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown item: HTTP %d", r.StatusCode)
	}
	if r := doReq(t, http.MethodPut, ts.URL+"/api/follows/bidule/A5", ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad kind: HTTP %d", r.StatusCode)
	}

	// Nothing changed yet: no notification.
	srv.checkFollows(followKinds...)
	var nl struct {
		Notifications []Notification `json:"notifications"`
		Unread        int            `json:"unread"`
	}
	getJSON(t, ts.URL+"/api/notifications", &nl)
	if nl.Unread != 0 {
		t.Fatalf("no change expected, got %+v", nl.Notifications)
	}

	// A5 gets adopted (next import) and the live dossier reaches the floor.
	sub := make(chan string, 16)
	srv.mu.Lock()
	srv.clients[sub] = struct{}{}
	srv.mu.Unlock()
	srv.store.db.Exec(`UPDATE od_amdts SET statut = 'adopte', date_sort = '2025-03-10T21:00:00+01:00' WHERE uid = 'A5'`)
	srv.store.SaveDossiers([]DossierLegislatif{{ID: "DLR5L17N1", Title: "Sécurité routière", Stage: StageSeancePublique, ActiveInSeance: true, AmendmentsTotal: 5, UpdatedAt: time.Now()}})
	srv.checkFollows(followKinds...)

	getJSON(t, ts.URL+"/api/notifications", &nl)
	// amendement, texte (adoptés), groupe? (A5 is BBB → no), dossier.
	byKind := map[string]Notification{}
	for _, n := range nl.Notifications {
		byKind[n.Kind] = n
	}
	a := byKind[FollowAmendement]
	if len(a.Changes) == 0 || a.Changes[0].Label != "Sort" || a.Changes[0].Before != "En cours d'examen" || a.Changes[0].After != "Adopté" {
		t.Fatalf("amendement notification: %+v", a)
	}
	if !strings.HasPrefix(a.Label, "Amendement n° 5") {
		t.Fatalf("label: %q", a.Label)
	}
	if _, ok := byKind[FollowTexte]; !ok {
		t.Fatal("texte notification missing")
	}
	if _, ok := byKind[FollowGroupe]; ok {
		t.Fatal("group AAA did not change")
	}
	d := byKind[FollowDossier]
	if len(d.Changes) < 2 {
		t.Fatalf("dossier notification: %+v", d)
	}
	if nl.Unread != len(nl.Notifications) || nl.Unread != 3 {
		t.Fatalf("unread=%d notifications=%d", nl.Unread, len(nl.Notifications))
	}
	// Pushed over SSE.
	got := 0
	for len(sub) > 0 {
		if strings.HasPrefix(<-sub, "follow\n") {
			got++
		}
	}
	if got != 3 {
		t.Fatalf("SSE follow events: %d", got)
	}

	// Follows list carries unread counts; then mark one read, then all.
	var fl struct{ Follows []Follow }
	getJSON(t, ts.URL+"/api/follows", &fl)
	if len(fl.Follows) != 5 {
		t.Fatalf("follows: %d", len(fl.Follows))
	}
	doReq(t, http.MethodPost, ts.URL+"/api/notifications/read", `{"ids":[`+itoa(int(a.ID))+`]}`)
	getJSON(t, ts.URL+"/api/notifications", &nl)
	if nl.Unread != 2 {
		t.Fatalf("unread after one read: %d", nl.Unread)
	}
	doReq(t, http.MethodPost, ts.URL+"/api/notifications/read", "")
	getJSON(t, ts.URL+"/api/notifications", &nl)
	if nl.Unread != 0 {
		t.Fatalf("unread after all read: %d", nl.Unread)
	}

	// Unfollow.
	if r := doReq(t, http.MethodDelete, ts.URL+"/api/follows/amendement/A5", ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("unfollow: HTTP %d", r.StatusCode)
	}
	getJSON(t, ts.URL+"/api/follows", &fl)
	if len(fl.Follows) != 4 {
		t.Fatalf("follows after delete: %d", len(fl.Follows))
	}
}
