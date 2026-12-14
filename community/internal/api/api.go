// Package api provides the HTTP API for nabard-community: the public
// announcement and forum endpoints plus health check, the user auth API
// (email OTP via leme, session cookies, profile), and the token-guarded
// admin API (login, bootstrap, announcement CRUD), all with CORS headers
// for the website frontend.
package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/leme"
	"nabard-community/internal/pricing"
)

// server carries the shared dependencies of the API handlers.
type server struct {
	pool        *pgxpool.Pool
	leme        *leme.Client
	otpLimiter  *ipLimiter
	prices      pricing.PriceList
	windowStart time.Time
	windowEnd   time.Time
	now         func() time.Time // injectable clock (tests)
}

// newServer builds the handler dependencies. lemeBaseURL names the leme
// login-service gateway (empty = production); tests pass a mock server URL.
func newServer(pool *pgxpool.Pool, lemeBaseURL string) *server {
	prices, err := pricing.NewPriceList()
	if err != nil {
		// A malformed embedded price list is a build bug, not a reason to
		// refuse startup: keep the empty list, which makes every itemId-only
		// webhook event answer 400 until the file is fixed.
		log.Printf("api: load price list: %v", err)
	}
	windowStart, windowEnd := yaldaWindow()
	return &server{
		pool:        pool,
		leme:        leme.NewClient(lemeBaseURL),
		otpLimiter:  newIPLimiter(),
		prices:      prices,
		windowStart: windowStart,
		windowEnd:   windowEnd,
		now:         time.Now,
	}
}

// NewHandler builds the API routes: the public announcement/health/forum
// endpoints, the user auth API, and the admin API. pool may be nil (server
// started without a database): endpoints that need the DB then answer 503,
// health still reports ok.
func NewHandler(pool *pgxpool.Pool) http.Handler {
	return corsMiddleware(newServer(pool, "").routes())
}

// routes mounts every endpoint on a fresh mux.
func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/announcements", s.handleListAnnouncements)
	mux.HandleFunc("GET /api/announcements/{id}", s.handleGetAnnouncement)
	mux.HandleFunc("GET /api/forum/threads", s.handleListForumThreads)
	mux.HandleFunc("GET /api/forum/threads/{id}", s.handleGetForumThread)
	mux.HandleFunc("POST /api/forum/threads", s.requireUser(s.handleCreateForumThread))
	mux.HandleFunc("POST /api/forum/threads/{id}/comments", s.requireUser(s.handleCreateForumComment))
	mux.HandleFunc("POST /api/webhooks/payment", s.handlePaymentWebhook)
	mux.HandleFunc("POST /api/webhooks/payment/batch", s.handlePaymentBatch)
	mux.HandleFunc("GET /api/yalda/purchases", s.requireUser(s.handleYaldaPurchases))
	mux.HandleFunc("POST /api/yalda/claim", s.requireUser(s.handleYaldaClaim))
	mux.HandleFunc("POST /api/yalda/ref", s.requireUser(s.handleYaldaRefBind))
	s.registerAuthRoutes(mux)
	s.registerAdminRoutes(mux)
	return mux
}

// handleHealth reports service liveness. It deliberately does not depend on
// the database so load balancers can distinguish "up" from "db down".
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// allowedOrigins are the website origins the CORS middleware answers with
// credentials (cookies). Requests from anywhere else keep the permissive
// wildcard for the unauthenticated GET endpoints.
var allowedOrigins = map[string]bool{
	"https://venedikgames.com":     true,
	"https://www.venedikgames.com": true,
}

// corsMiddleware sets CORS headers for the website frontend and the admin
// dashboard and answers preflight requests directly. Known website origins
// get their origin echoed with credentials enabled so the session cookie
// can flow; unknown origins get the wildcard (without credentials). The
// method/header lists cover the admin API (POST/PUT/DELETE with a Bearer
// token) and the auth/forum POSTs.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if isAllowedOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Add("Vary", "Origin")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isAllowedOrigin reports whether origin may receive credentialed responses.
// Localhost variants are allowed for development.
func isAllowedOrigin(origin string) bool {
	if allowedOrigins[origin] {
		return true
	}
	return strings.HasPrefix(origin, "http://localhost") || strings.HasPrefix(origin, "http://127.0.0.1")
}

// writeJSON writes v as a JSON response body with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("api: encode response: %v", err)
	}
}
