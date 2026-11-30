package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestStorePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	d := DossierLegislatif{
		ID: "d1", UID: "17-001", Title: "T", Stage: StageCommission,
		AmendmentsTotal: 5, AmendmentsExamined: 2, AmendmentsAdopted: 1, AmendmentsRejected: 0,
		WhatsAdvancing: []string{"a"}, WhatsBlocking: []string{"b"},
		UpdatedAt: time.Now().UTC(),
	}
	d.RecomputeRemaining()
	if err := s.SaveDossiers([]DossierLegislatif{d}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveActivity([]ActivityEvent{{Timestamp: time.Now().UTC(), DossierID: "d1", DossierTitle: "T", Kind: EventAdopted, Summary: "ok"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("last_sync", "2026-11-26T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListDossiers()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d dossiers", len(got))
	}
	if got[0].AmendmentsRemaining != 4 || got[0].WhatsAdvancing[0] != "a" || got[0].WhatsBlocking[0] != "b" {
		t.Errorf("roundtrip mismatch: %+v", got[0])
	}

	ev, err := s.ListActivity(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev) != 1 || ev[0].Kind != EventAdopted {
		t.Errorf("activity mismatch: %+v", ev)
	}

	v, err := s.GetMeta("last_sync")
	if err != nil || v != "2026-11-26T00:00:00Z" {
		t.Errorf("meta = %q err=%v", v, err)
	}
}

func TestSaveActivityDeduplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	events := []ActivityEvent{
		{Timestamp: time.Now().UTC(), DossierID: "d1", DossierTitle: "T", Kind: EventAdopted, Summary: "ok"},
		{Timestamp: time.Now().UTC(), DossierID: "d1", DossierTitle: "T", Kind: EventSeance, Summary: "seance"},
	}
	if err := s.SaveActivity(events); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveActivity(events); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListActivity(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("got %d events, want 2 (deduped)", len(got))
	}
}

func TestSaveAmendmentsAndList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().UTC()
	ams := []Amendment{
		{ID: "d1-am-1", DossierID: "d1", Number: 1, Article: "Article 7", Author: "Mme Dupont", Group: "Renaissance", Status: AmendmentAdopted, Summary: "s", BeforeText: "before", AfterText: "after", UpdatedAt: now},
		{ID: "d1-am-2", DossierID: "d1", Number: 2, Article: "Article 9", Author: "M. Martin", Group: "LFI", Status: AmendmentRemaining, Summary: "s2", BeforeText: "b", AfterText: "a", UpdatedAt: now},
	}
	if err := s.SaveAmendments(ams); err != nil {
		t.Fatal(err)
	}
	// upsert same id with changed status
	ams[0].Status = AmendmentRejected
	if err := s.SaveAmendments(ams); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListAmendments("d1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d amendments, want 2", len(got))
	}
	if got[0].Status != AmendmentRejected {
		t.Errorf("upsert failed: status = %s, want rejected", got[0].Status)
	}
	if got[0].BeforeText != "before" || got[0].AfterText != "after" {
		t.Errorf("diff text not persisted: %+v", got[0])
	}
}

// Legacy DB without event_key must migrate (column before index) and the v2
// data fix must drop demo amendments that were re-keyed onto real dossiers.
func TestLegacyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE activity_events (id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT, dossier_id TEXT, dossier_title TEXT, kind TEXT, summary TEXT)`,
		`INSERT INTO activity_events (timestamp, dossier_id, dossier_title, kind, summary) VALUES ('2026-01-01T00:00:00Z','DLR5L17N1','T','adopted','Amendement 12 adopté'), ('2026-01-01T00:00:00Z','DLR5L17N1','T','stage','x'), ('2026-01-01T00:00:00Z','DLR5L17N1','T','stage','x')`,
		`CREATE TABLE amendments (id TEXT PRIMARY KEY, dossier_id TEXT, number INTEGER, article TEXT, author TEXT, political_group TEXT, status TEXT, summary TEXT, before_text TEXT, after_text TEXT, updated_at TEXT)`,
		`INSERT INTO amendments (id, dossier_id, number) VALUES ('DLR5L17N1-am-12','DLR5L17N1',12), ('demo-1-am-13','demo-1',13)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := OpenStore(path)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	defer s.Close()
	ev, _ := s.ListActivity(10)
	if len(ev) != 1 || ev[0].Summary != "x" {
		t.Errorf("events after migration = %+v", ev)
	}
	if am, _ := s.ListAmendments("DLR5L17N1"); len(am) != 0 {
		t.Errorf("fake amendments kept: %d", len(am))
	}
	if am, _ := s.ListAmendments("demo-1"); len(am) != 1 {
		t.Errorf("demo amendment lost")
	}
	var mode string
	s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode)
	if mode != "wal" {
		t.Errorf("journal_mode = %s, want wal", mode)
	}
	// reopening is idempotent
	s.Close()
	if s2, err := OpenStore(path); err != nil {
		t.Fatalf("reopen: %v", err)
	} else {
		s2.Close()
	}
}

func TestPruneDossiersNotIn(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	s.SaveDossiers([]DossierLegislatif{{ID: "keep", UpdatedAt: now}, {ID: "demo-1", UpdatedAt: now}})
	s.SaveAmendments([]Amendment{{ID: "demo-1-am-1", DossierID: "demo-1", Number: 1, UpdatedAt: now}})
	s.SaveActivity([]ActivityEvent{{Timestamp: now, DossierID: "demo-1", Kind: EventSeance, Summary: "s"}})
	if _, err := s.PruneDossiersNotIn(nil); err == nil {
		t.Error("empty keep set must be refused")
	}
	n, err := s.PruneDossiersNotIn([]string{"keep"})
	if err != nil || n != 1 {
		t.Fatalf("pruned %d err=%v", n, err)
	}
	if ds, _ := s.ListDossiers(); len(ds) != 1 || ds[0].ID != "keep" {
		t.Errorf("dossiers = %+v", ds)
	}
	if ev, _ := s.ListActivity(10); len(ev) != 0 {
		t.Errorf("events not pruned")
	}
}

func TestConcurrentReadWrite(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	errs := make(chan error, 200)
	done := make(chan struct{})
	for w := 0; w < 4; w++ {
		go func(w int) {
			for i := 0; i < 25; i++ {
				d := DossierLegislatif{ID: fmt.Sprintf("d%d-%d", w, i), UpdatedAt: time.Now().UTC()}
				errs <- s.SaveDossiers([]DossierLegislatif{d})
				_, err := s.ListDossiers()
				errs <- err
			}
			done <- struct{}{}
		}(w)
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent access: %v", err)
		}
	}
}
