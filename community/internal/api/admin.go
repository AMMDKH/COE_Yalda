// Admin API for nabard-community: login with HMAC-signed tokens, first-run
// admin bootstrap, and token-guarded announcement CRUD. Every admin endpoint
// except login and bootstrap sits behind requireAdmin (global constraint).
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/auth"
	"nabard-community/internal/db"
)

// registerAdminRoutes mounts the admin API on the given mux. login and
// bootstrap are public; everything else requires a valid Bearer token.
func (s *server) registerAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/login", s.handleAdminLogin)
	mux.HandleFunc("POST /api/admin/bootstrap", s.handleAdminBootstrap)
	mux.HandleFunc("GET /api/admin/announcements", s.requireAdmin(s.handleAdminListAnnouncements))
	mux.HandleFunc("POST /api/admin/announcements", s.requireAdmin(s.handleAdminCreateAnnouncement))
	mux.HandleFunc("PUT /api/admin/announcements/{id}", s.requireAdmin(s.handleAdminUpdateAnnouncement))
	mux.HandleFunc("DELETE /api/admin/announcements/{id}", s.requireAdmin(s.handleAdminDeleteAnnouncement))
}

// requireAdmin guards an admin handler: the request must carry a valid
// "Authorization: Bearer <token>" header signed with ADMIN_JWT_SECRET. Every
// verification failure collapses into the same 401 body — the reason is
// never disclosed.
func (s *server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing bearer token"})
			return
		}
		if _, err := auth.VerifyToken(token); err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
			return
		}
		next(w, r)
	}
}

// bearerToken extracts the token from an "Authorization: Bearer <token>"
// header, or ok=false when the header is missing or malformed.
func bearerToken(r *http.Request) (string, bool) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return "", false
	}
	token := strings.TrimSpace(strings.TrimPrefix(h, prefix))
	return token, token != ""
}

// handleAdminLogin serves POST /api/admin/login: {username,password} against
// the admins table → {token} signed for 24h. Unknown users and wrong
// passwords both answer 401 with the same body — and, through the dummy
// bcrypt compare on the unknown-username path, the same amount of bcrypt
// work, so response timing does not reveal which usernames exist.
func (s *server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	admin, err := db.GetAdminByUsername(r.Context(), s.pool, req.Username)
	if errors.Is(err, pgx.ErrNoRows) {
		// No such username: burn the same bcrypt work as a wrong password
		// against the fixed dummy hash (result ignored) so the two paths
		// are indistinguishable by timing, then answer the identical 401.
		auth.CheckPassword(auth.DummyPasswordHash, req.Password)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	if err == nil && !auth.CheckPassword(admin.PasswordHash, req.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to log in"})
		return
	}
	token, err := auth.SignToken(admin.Username)
	if err != nil {
		// Only reachable when ADMIN_JWT_SECRET is unset — a config error.
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue token"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// handleAdminBootstrap serves POST /api/admin/bootstrap — first-run admin
// creation. It creates admin/ADMIN_INITIAL_PASSWORD only while the admins
// table is empty; every later call is a no-op and reports created:false.
func (s *server) handleAdminBootstrap(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	pw := os.Getenv("ADMIN_INITIAL_PASSWORD")
	if pw == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ADMIN_INITIAL_PASSWORD is not set"})
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	created, err := db.BootstrapAdmin(r.Context(), s.pool, "admin", hash)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to bootstrap admin"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": created})
}

// adminAnnouncementDTO is the admin JSON shape: the public fields plus the
// internal ones the dashboard needs (status badge, sourceUrl, updatedAt).
type adminAnnouncementDTO struct {
	announcementDTO
	Status    string    `json:"status"`
	SourceURL string    `json:"sourceUrl"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func toAdminDTO(a db.Announcement) adminAnnouncementDTO {
	return adminAnnouncementDTO{
		announcementDTO: toDTO(a),
		Status:          a.Status,
		SourceURL:       a.SourceURL,
		UpdatedAt:       a.UpdatedAt,
	}
}

// announcementInput is the JSON body for create and update. PUT uses the
// five fields the brief names; POST additionally accepts publishedAt and
// sourceUrl for manager-written posts.
type announcementInput struct {
	TitleFa     string `json:"titleFa"`
	SummaryFa   string `json:"summaryFa"`
	ContentFa   string `json:"contentFa"`
	Category    string `json:"category"`
	Status      string `json:"status"`
	PublishedAt string `json:"publishedAt"`
	SourceURL   string `json:"sourceUrl"`
}

// validate returns a non-empty error message when the input holds values
// outside the schema/UI vocabulary. Empty status/category pass here — the
// per-endpoint rules decide how empty is treated.
func (in *announcementInput) validate() string {
	switch in.Status {
	case "", "draft", "published":
	default:
		return "invalid status (want draft or published)"
	}
	switch in.Category {
	case "", "notice", "activity":
	default:
		return "invalid category (want notice or activity)"
	}
	return ""
}

// handleAdminListAnnouncements serves GET /api/admin/announcements — every
// row including drafts, newest first, optionally filtered by category and
// status. The limit defaults to no limit (the dashboard renders the whole
// table); an explicit limit caps at 1000.
func (s *server) handleAdminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	rows, err := db.ListAnnouncements(
		r.Context(), s.pool,
		r.URL.Query().Get("category"),
		r.URL.Query().Get("status"),
		parseAdminLimit(r.URL.Query().Get("limit")),
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list announcements"})
		return
	}
	items := make([]adminAnnouncementDTO, 0, len(rows))
	for _, a := range rows {
		items = append(items, toAdminDTO(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// parseAdminLimit maps the ?limit= query param for admin endpoints: absent
// or invalid → 0 (no limit), anything over 1000 clamps to 1000.
func parseAdminLimit(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	if n > 1000 {
		return 1000
	}
	return n
}

// handleAdminCreateAnnouncement serves POST /api/admin/announcements — the
// manager writes an original Persian post. titleFa is required; status and
// category default to draft/notice; publishedAt defaults to today.
func (s *server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var in announcementInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if msg := in.validate(); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if strings.TrimSpace(in.TitleFa) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "titleFa is required"})
		return
	}
	if in.PublishedAt == "" {
		in.PublishedAt = time.Now().Format("2006-01-02")
	}
	a := &db.Announcement{
		TitleFa:     in.TitleFa,
		SummaryFa:   in.SummaryFa,
		ContentFa:   in.ContentFa,
		Category:    in.Category,
		Status:      in.Status,
		SourceURL:   in.SourceURL,
		PublishedAt: in.PublishedAt,
	}
	if err := db.InsertAnnouncement(r.Context(), s.pool, a); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create announcement"})
		return
	}
	got, err := db.GetAnnouncement(r.Context(), s.pool, a.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read back announcement"})
		return
	}
	writeJSON(w, http.StatusCreated, toAdminDTO(got))
}

// handleAdminUpdateAnnouncement serves PUT /api/admin/announcements/{id} with
// {titleFa, summaryFa, contentFa, category, status}. Every field is written
// as sent, so status and category are required. English fields and
// published_at are never touched (the crawler owns the English fields).
func (s *server) handleAdminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	}
	var in announcementInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if msg := in.validate(); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if in.Status == "" || in.Category == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status and category are required"})
		return
	}
	fa := &db.Announcement{
		TitleFa:   in.TitleFa,
		SummaryFa: in.SummaryFa,
		ContentFa: in.ContentFa,
		Category:  in.Category,
		Status:    in.Status,
	}
	if err := db.UpdateAnnouncement(r.Context(), s.pool, id, fa); errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update announcement"})
		return
	}
	got, err := db.GetAnnouncement(r.Context(), s.pool, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read back announcement"})
		return
	}
	writeJSON(w, http.StatusOK, toAdminDTO(got))
}

// handleAdminDeleteAnnouncement serves DELETE /api/admin/announcements/{id}.
func (s *server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	}
	if err := db.DeleteAnnouncement(r.Context(), s.pool, id); errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "announcement not found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to delete announcement"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
