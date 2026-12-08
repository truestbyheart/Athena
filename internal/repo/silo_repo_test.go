package repo

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"athena/internal/domain"
)

func TestSiloRepoTrackMasteryAndFTS5Memory(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "silo.db")
	r, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	// 1. Upsert & Get LanguageTrack (PHP vs Go isolation).
	phpTrack := domain.LanguageTrack{
		UserID:         "user-1",
		TargetLanguage: "PHP",
		WorkspaceDir:   "/data/workspaces/user-1/php",
		ConversationID: "conv-php-1",
		TurnCount:      3,
		OverallRating:  64,
		SiloDigest:     "Strong on MVC; struggling with PDO prepared statements.",
	}
	if err := r.UpsertLanguageTrack(ctx, phpTrack); err != nil {
		t.Fatalf("UpsertLanguageTrack php: %v", err)
	}
	goTrack := domain.LanguageTrack{
		UserID:         "user-1",
		TargetLanguage: "Go",
		WorkspaceDir:   "/data/workspaces/user-1/go",
		ConversationID: "conv-go-1",
		TurnCount:      1,
		OverallRating:  45,
	}
	if err := r.UpsertLanguageTrack(ctx, goTrack); err != nil {
		t.Fatalf("UpsertLanguageTrack go: %v", err)
	}

	gotPHP, err := r.GetLanguageTrack(ctx, "user-1", "php")
	if err != nil {
		t.Fatalf("GetLanguageTrack php: %v", err)
	}
	if gotPHP.ConversationID != "conv-php-1" || gotPHP.OverallRating != 64 || gotPHP.TurnCount != 3 {
		t.Fatalf("unexpected php track: %+v", gotPHP)
	}

	tracks, err := r.ListLanguageTracks(ctx, "user-1")
	if err != nil {
		t.Fatalf("ListLanguageTracks: %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("expected 2 tracks, got %d", len(tracks))
	}

	// 2. Upsert & List ConceptMastery.
	if err := r.UpsertConceptMastery(ctx, domain.ConceptMasteryRecord{
		UserID:         "user-1",
		TargetLanguage: "php",
		ConceptSlug:    "pdo-prepared-statements",
		Rating:         35,
		Status:         "learn",
		Attempts:       2,
		FrictionCount:  1,
	}); err != nil {
		t.Fatalf("UpsertConceptMastery: %v", err)
	}
	if err := r.UpsertConceptMastery(ctx, domain.ConceptMasteryRecord{
		UserID:         "user-1",
		TargetLanguage: "php",
		ConceptSlug:    "composer-psr4",
		Rating:         88,
		Status:         "mastered",
		Attempts:       1,
	}); err != nil {
		t.Fatalf("UpsertConceptMastery 2: %v", err)
	}

	concepts, err := r.ListConceptMastery(ctx, "user-1", "php")
	if err != nil {
		t.Fatalf("ListConceptMastery: %v", err)
	}
	if len(concepts) != 2 || concepts[0].ConceptSlug != "pdo-prepared-statements" {
		t.Fatalf("unexpected concepts order: %+v", concepts)
	}

	// 3. FTS5 MemoryEntries scoped strictly to (user_id, target_language).
	now := time.Now().UTC()
	entries := []domain.MemoryEntry{
		{
			ID:             "mem-1",
			UserID:         "user-1",
			TargetLanguage: "php",
			Kind:           "friction",
			ConceptSlug:    "pdo-prepared-statements",
			Title:          "PDO parameter binding error",
			Summary:        "Developer mixed positional ? and named :id placeholders in PDO::prepare.",
			CreatedAt:      now.Add(-2 * time.Minute),
		},
		{
			ID:             "mem-2",
			UserID:         "user-1",
			TargetLanguage: "php",
			Kind:           "exam_grade",
			ConceptSlug:    "composer-psr4",
			Title:          "PSR-4 autoloading mastered",
			Summary:        "Passed diagnostic exam question on Composer PSR-4 namespace mapping.",
			RatingDelta:    15,
			CreatedAt:      now.Add(-1 * time.Minute),
		},
		{
			ID:             "mem-3",
			UserID:         "user-1",
			TargetLanguage: "go",
			Kind:           "friction",
			ConceptSlug:    "goroutines",
			Title:          "PDO mention in Go track should not leak into PHP",
			Summary:        "Compared Go database/sql placeholders against PHP PDO.",
			CreatedAt:      now,
		},
	}
	for _, e := range entries {
		if err := r.AddMemoryEntry(ctx, e); err != nil {
			t.Fatalf("AddMemoryEntry %s: %v", e.ID, err)
		}
	}

	hits, err := r.SearchMemoryEntries(ctx, "user-1", "php", "PDO placeholders", 5)
	if err != nil {
		t.Fatalf("SearchMemoryEntries FTS: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "mem-1" {
		t.Fatalf("expected only mem-1 for PHP FTS search, got %+v", hits)
	}

	// Empty query falls back to recent entries in PHP silo only.
	recent, err := r.SearchMemoryEntries(ctx, "user-1", "php", "", 5)
	if err != nil {
		t.Fatalf("SearchMemoryEntries recent: %v", err)
	}
	if len(recent) != 2 || recent[0].ID != "mem-2" {
		t.Fatalf("expected 2 recent PHP entries with mem-2 first, got %+v", recent)
	}

	// 4. Regression (Audit #6): additive attempts/friction counters & mastery preservation.
	if err := r.UpsertConceptMastery(ctx, domain.ConceptMasteryRecord{
		UserID:         "user-1",
		TargetLanguage: "php",
		ConceptSlug:    "composer-psr4",
		Rating:         45,
		Status:         "learn",
		Attempts:       0,
		FrictionCount:  1,
	}); err != nil {
		t.Fatalf("UpsertConceptMastery friction on mastered: %v", err)
	}
	if err := r.UpsertConceptMastery(ctx, domain.ConceptMasteryRecord{
		UserID:         "user-1",
		TargetLanguage: "php",
		ConceptSlug:    "composer-psr4",
		Rating:         45,
		Status:         "learn",
		Attempts:       0,
		FrictionCount:  1,
	}); err != nil {
		t.Fatalf("UpsertConceptMastery second friction: %v", err)
	}
	after, err := r.ListConceptMastery(ctx, "user-1", "php")
	if err != nil {
		t.Fatalf("ListConceptMastery after friction: %v", err)
	}
	var psr4 domain.ConceptMasteryRecord
	for _, c := range after {
		if c.ConceptSlug == "composer-psr4" {
			psr4 = c
		}
	}
	if psr4.Rating != 88 || psr4.Status != "mastered" {
		t.Errorf("friction downgraded verified mastery: got rating=%d status=%q, want 88/mastered", psr4.Rating, psr4.Status)
	}
	if psr4.FrictionCount != 2 || psr4.Attempts != 1 {
		t.Errorf("counters not additive: got attempts=%d friction=%d, want 1/2", psr4.Attempts, psr4.FrictionCount)
	}

	// 5. Regression (Audit #10): AddMemoryEntry rejects cross-silo ID overwrite.
	if err := r.AddMemoryEntry(ctx, domain.MemoryEntry{
		ID:             "mem-1",
		UserID:         "user-2",
		TargetLanguage: "php",
		Kind:           "friction",
		Summary:        "Attempted cross-tenant overwrite",
	}); err == nil {
		t.Fatal("expected error when colliding memory entry ID belongs to another silo")
	}
}
