// Package api provides the HTTP API for nabard-community: the public
// announcement and forum endpoints (forum writes are 501 placeholders until
// game-account auth ships) plus health check, and the token-guarded admin API
// (login, bootstrap, announcement CRUD), all with permissive CORS headers.
package api

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
)

// server carries the shared dependencies of the API handlers.
type server struct {
	pool *pgxpool.Pool
}

// NewHandler builds the API routes: the public announcement/health endpoints
// and the admin API (login, bootstrap, token-guarded CRUD). pool may be nil
// (server started without a database): endpoints that need the DB then
// answer 503, health still reports ok.
func NewHandler(pool *pgxpool.Pool) http.Handler {
	s := &server{pool: pool}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/announcements", s.handleListAnnouncements)
	mux.HandleFunc("GET /api/announcements/{id}", s.handleGetAnnouncement)
	mux.HandleFunc("GET /api/forum/threads", s.handleListForumThreads)
	mux.HandleFunc("GET /api/forum/threads/{id}", s.handleGetForumThread)
	mux.HandleFunc("POST /api/forum/threads", s.handleCreateForumThread)
	mux.HandleFunc("POST /api/forum/threads/{id}/comments", s.handleCreateForumComment)
	s.registerAdminRoutes(mux)
	return corsMiddleware(mux)
}

// handleHealth reports service liveness. It deliberately does not depend on
// the database so load balancers can distinguish "up" from "db down".
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// corsMiddleware sets the permissive CORS headers required by the website
// frontend and the admin dashboard and answers preflight requests directly.
// The method/header lists cover the admin API (POST/PUT/DELETE with a Bearer
// token) as well as the public GET endpoints.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writeJSON writes v as a JSON response body with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("api: encode response: %v", err)
	}
}
