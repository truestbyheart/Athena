package domain

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultSiloContextMaxBytes caps staged input/silo_context.md so agy turns
	// stay fast and compact without re-scanning full conversation transcripts.
	DefaultSiloContextMaxBytes = 1536
	// DefaultConversationRotationTurns rotates the agy --conversation thread
	// after this many heavy turns (seeding the new conversation from silo_context)
	// so multi-turn context never snowballs token spend.
	DefaultConversationRotationTurns = 4
)

// LanguageTrack stores the persistent silo state for a (user, target_language) pair.
type LanguageTrack struct {
	UserID         string    `json:"user_id"`
	TargetLanguage string    `json:"target_language"`
	WorkspaceDir   string    `json:"workspace_dir"`
	ConversationID string    `json:"conversation_id,omitempty"`
	TurnCount      int       `json:"turn_count"`
	OverallRating  int       `json:"overall_rating"`
	SiloDigest     string    `json:"silo_digest,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// Validate checks required LanguageTrack fields.
func (t LanguageTrack) Validate() error {
	if strings.TrimSpace(t.UserID) == "" {
		return errors.New("language track user_id is required")
	}
	if strings.TrimSpace(t.TargetLanguage) == "" {
		return errors.New("language track target_language is required")
	}
	if t.OverallRating < 0 || t.OverallRating > 100 {
		return fmt.Errorf("language track overall_rating must be 0..100, got %d", t.OverallRating)
	}
	if t.TurnCount < 0 {
		return fmt.Errorf("language track turn_count must be >= 0, got %d", t.TurnCount)
	}
	return nil
}

// ConceptMasteryRecord tracks longitudinal mastery for a single concept inside
// a user's target-language silo.
type ConceptMasteryRecord struct {
	UserID         string    `json:"user_id"`
	TargetLanguage string    `json:"target_language"`
	ConceptSlug    string    `json:"concept_slug"`
	Rating         int       `json:"rating"` // 0..100
	Status         string    `json:"status"` // skip | diff | learn | mastered | partial | missing
	Attempts       int       `json:"attempts"`
	FrictionCount  int       `json:"friction_count"`
	LastSeenAt     time.Time `json:"last_seen_at,omitempty"`
}

// Validate checks required ConceptMasteryRecord fields.
func (c ConceptMasteryRecord) Validate() error {
	if strings.TrimSpace(c.UserID) == "" {
		return errors.New("concept mastery user_id is required")
	}
	if strings.TrimSpace(c.TargetLanguage) == "" {
		return errors.New("concept mastery target_language is required")
	}
	if strings.TrimSpace(c.ConceptSlug) == "" {
		return errors.New("concept mastery concept_slug is required")
	}
	if c.Rating < 0 || c.Rating > 100 {
		return fmt.Errorf("concept mastery rating must be 0..100, got %d", c.Rating)
	}
	return nil
}

// MemoryEntry is a distilled, FTS5-indexed observation persisted after each
// Athena runtime turn (exam grade, path generation, skill test, friction hint).
type MemoryEntry struct {
	ID             string    `json:"id"`
	UserID         string    `json:"user_id"`
	TargetLanguage string    `json:"target_language"`
	Kind           string    `json:"kind"` // exam_gen | exam_grade | path_gen | skill_test | friction | debate | compaction
	ConceptSlug    string    `json:"concept_slug,omitempty"`
	Title          string    `json:"title"`
	Summary        string    `json:"summary"`
	RatingDelta    int       `json:"rating_delta,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
}

// Validate checks required MemoryEntry fields.
func (m MemoryEntry) Validate() error {
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("memory entry id is required")
	}
	if strings.TrimSpace(m.UserID) == "" {
		return errors.New("memory entry user_id is required")
	}
	if strings.TrimSpace(m.TargetLanguage) == "" {
		return errors.New("memory entry target_language is required")
	}
	if strings.TrimSpace(m.Kind) == "" {
		return errors.New("memory entry kind is required")
	}
	if strings.TrimSpace(m.Summary) == "" {
		return errors.New("memory entry summary is required")
	}
	return nil
}

// ProgressReport is the canonical JSON snapshot written to reports/progress_report.json
// inside each persistent per-language workspace.
type ProgressReport struct {
	UserID         string                 `json:"user_id"`
	TargetLanguage string                 `json:"target_language"`
	OverallRating  int                    `json:"overall_rating"`
	TurnCount      int                    `json:"turn_count"`
	Mastered       []string               `json:"mastered"`
	WeakSpots      []string               `json:"weak_spots"`
	Concepts       []ConceptMasteryRecord `json:"concepts"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

// BuildProgressReport constructs a normalized ProgressReport from track + concepts.
func BuildProgressReport(track LanguageTrack, concepts []ConceptMasteryRecord) ProgressReport {
	mastered := make([]string, 0)
	weak := make([]string, 0)
	sorted := make([]ConceptMasteryRecord, len(concepts))
	copy(sorted, concepts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Rating != sorted[j].Rating {
			return sorted[i].Rating < sorted[j].Rating
		}
		return sorted[i].ConceptSlug < sorted[j].ConceptSlug
	})
	for _, c := range sorted {
		if c.Rating >= 80 || strings.EqualFold(c.Status, "mastered") || strings.EqualFold(c.Status, "skip") {
			mastered = append(mastered, c.ConceptSlug)
		} else {
			weak = append(weak, c.ConceptSlug)
		}
	}
	updated := track.UpdatedAt
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	return ProgressReport{
		UserID:         track.UserID,
		TargetLanguage: track.TargetLanguage,
		OverallRating:  track.OverallRating,
		TurnCount:      track.TurnCount,
		Mastered:       mastered,
		WeakSpots:      weak,
		Concepts:       sorted,
		UpdatedAt:      updated,
	}
}

// SanitizeLanguageSlug normalizes a target language into a safe ASCII directory slug.
func SanitizeLanguageSlug(lang string) string {
	norm := NormalizeLanguage(lang)
	if norm == "" {
		return "general"
	}
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(norm) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.' || r == '+':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" || slug == "." || slug == ".." {
		return "general"
	}
	return slug
}

// FormatSiloContextMarkdown renders a compact, deterministic Markdown brief for
// input/silo_context.md capped at maxBytes.
func FormatSiloContextMarkdown(track LanguageTrack, concepts []ConceptMasteryRecord, memories []MemoryEntry, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = DefaultSiloContextMaxBytes
	}

	var b strings.Builder
	lang := track.TargetLanguage
	if strings.TrimSpace(lang) == "" {
		lang = "general"
	}
	fmt.Fprintf(&b, "# Athena Silo Context (%s)\n\n", lang)
	fmt.Fprintf(&b, "- **User ID**: `%s`\n", track.UserID)
	fmt.Fprintf(&b, "- **Overall Developer Rating**: `%d / 100`\n", track.OverallRating)
	fmt.Fprintf(&b, "- **Silo Turns**: `%d`\n", track.TurnCount)
	if digest := strings.TrimSpace(track.SiloDigest); digest != "" {
		fmt.Fprintf(&b, "- **Silo Digest**: %s\n", digest)
	}

	if len(concepts) > 0 {
		b.WriteString("\n## Concept Mastery\n")
		for _, c := range concepts {
			line := fmt.Sprintf("- `%s`: rating=%d/100 status=%s attempts=%d friction=%d\n",
				c.ConceptSlug, c.Rating, c.Status, c.Attempts, c.FrictionCount)
			if b.Len()+len(line) > maxBytes {
				break
			}
			b.WriteString(line)
		}
	}

	if len(memories) > 0 && b.Len() < maxBytes {
		b.WriteString("\n## Relevant Silo Memory\n")
		for _, m := range memories {
			title := strings.TrimSpace(m.Title)
			if title == "" {
				title = m.Kind
			}
			line := fmt.Sprintf("- [%s] **%s**: %s\n", m.Kind, title, strings.TrimSpace(m.Summary))
			if b.Len()+len(line) > maxBytes {
				remaining := maxBytes - b.Len()
				if remaining > 32 {
					b.WriteString(line[:remaining-4] + "...\n")
				}
				break
			}
			b.WriteString(line)
		}
	}

	return b.String()
}
