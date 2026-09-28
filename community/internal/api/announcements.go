package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/db"
)

// announcementDTO is the public JSON shape of an announcement. Keys are
// camelCase per the global constraint. Status, sourceUrl and updatedAt are
// internal and not exposed on public endpoints.
type announcementDTO struct {
	ID          int64     `json:"id"`
	SourceID    string    `json:"sourceId"`
	Category    string    `json:"category"`
	TitleFa     string    `json:"titleFa"`
	TitleEn     string    `json:"titleEn"`
	SummaryFa   string    `json:"summaryFa"`
	SummaryEn   string    `json:"summaryEn"`
	ContentFa   string    `json:"contentFa"`
	ContentEn   string    `json:"contentEn"`
	PublishedAt string    `json:"publishedAt"`
	CreatedAt   time.Time `json:"createdAt"`
}

func toDTO(a db.Announcement) announcementDTO {
	return announcementDTO{
		ID:          a.ID,
		SourceID:    a.SourceID,
		Category:    a.Category,
		TitleFa:     a.TitleFa,
		TitleEn:     a.TitleEn,
		SummaryFa:   a.SummaryFa,
		SummaryEn:   a.SummaryEn,
		ContentFa:   a.ContentFa,
		ContentEn:   a.ContentEn,
		PublishedAt: a.PublishedAt,
		CreatedAt:   a.CreatedAt,
	}
}

const (
	defaultListLimit = 10
	maxListLimit     = 50
)

// parseLimit maps the ?limit= query param to a sane value: empty or invalid
// falls back to 10, anything over 50 clamps to 50, non-positive → default.
func parseLimit(raw string) int {
	if raw == "" {
		return defaultListLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultListLimit
	}
	if n > maxListLimit {
		return maxListLimit
	}
	return n
}

// handleListAnnouncements serves GET /api/announcements — published rows
// only, newest first, optionally filtered by category and limit.
func (s *server) handleListAnnouncements(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	rows, err := db.ListAnnouncements(
		r.Context(), s.pool,
		r.URL.Query().Get("category"),
		"published",
		parseLimit(r.URL.Query().Get("limit")),
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list announcements"})
		return
	}
	items := make([]announcementDTO, 0, len(rows))
	for _, a := range rows {
		items = append(items, toDTO(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleGetAnnouncement serves GET /api/announcements/{id}. Missing rows,
// malformed ids and drafts all answer 404 — drafts must be indistinguishable
// from nonexistent rows on public endpoints.
func (s *server) handleGetAnnouncement(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	}
	a, err := db.GetAnnouncement(r.Context(), s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to get announcement"})
		return
	}
	if a.Status != "published" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	}
	writeJSON(w, http.StatusOK, toDTO(a))
}
