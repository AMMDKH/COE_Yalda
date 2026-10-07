package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nabard-community/internal/db"
)

// mockLemeAuth returns an httptest server emulating the leme login-service
// for the auth flow: type:1 answers a fixed code, type:0 a fixed profile,
// and other@example.com is treated as unregistered.
func mockLemeAuth(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email string `json:"email"`
			Type  int    `json:"type"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Email == "other@example.com" {
			_, _ = w.Write([]byte(`{"result":1,"code":0}`))
			return
		}
		if req.Type == 1 {
			_, _ = w.Write([]byte(`{"result":0,"code":246810}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":0,"code":0,"data":"{\"uid\":\"36234526\",\"name\":\"Ammdkh\",\"castleLevel\":22,\"power\":7271294,\"serverId\":132,\"channelId\":4}"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// authHandler builds the API handler against the dev database with a mock
// leme client. Skips when DATABASE_URL is unset.
func authHandler(t *testing.T) http.Handler {
	t.Helper()
	pool := testPool(t)
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE email IN ('ammdkh10@gmail.com','newbie@example.com','other@example.com')`)
		_, _ = pool.Exec(context.Background(), `DELETE FROM otp_codes WHERE email IN ('ammdkh10@gmail.com','newbie@example.com','other@example.com')`)
	})
	return corsMiddleware(newServer(pool, mockLemeAuth(t).URL).routes())
}

// postJSON performs a POST with a JSON body against h.
func postJSON(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOTPRequestUnknownEmail(t *testing.T) {
	h := authHandler(t)
	rec := postJSON(t, h, "/api/auth/otp/request", `{"email":"other@example.com"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body: %s", rec.Code, rec.Body.String())
	}
}

func TestOTPFullLoginFlow(t *testing.T) {
	h := authHandler(t)

	// 1. Request a code — the mock leme "emails" 246810.
	rec := postJSON(t, h, "/api/auth/otp/request", `{"email":"ammdkh10@gmail.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("otp/request status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "246810") {
		t.Fatal("otp/request response leaked the code")
	}

	// 2. Verify with a wrong code.
	rec = postJSON(t, h, "/api/auth/otp/verify", `{"email":"ammdkh10@gmail.com","code":"000000"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong-code verify status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}

	// 3. Verify with the right code.
	rec = postJSON(t, h, "/api/auth/otp/verify", `{"email":"ammdkh10@gmail.com","code":"246810"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	var got userDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode verify body: %v", err)
	}
	want := userDTO{Email: "ammdkh10@gmail.com", GameUID: "36234526", Name: "Ammdkh", CastleLevel: 22, Power: 7271294, ServerID: 132}
	if got != want {
		t.Errorf("profile = %+v, want %+v", got, want)
	}

	// The session cookie must be set and HttpOnly.
	cookie := rec.Result().Cookies()
	if len(cookie) != 1 || cookie[0].Name != sessionCookieName || !cookie[0].HttpOnly {
		t.Fatalf("session cookie = %+v, want one HttpOnly session cookie", cookie)
	}

	// 4. /api/me with the session cookie returns the profile.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.AddCookie(cookie[0])
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("/api/me status = %d, want 200; body: %s", rec2.Code, rec2.Body.String())
	}

	// 5. The code is consumed: re-verifying must fail.
	rec = postJSON(t, h, "/api/auth/otp/verify", `{"email":"ammdkh10@gmail.com","code":"246810"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("re-verify status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}
}

func TestMeWithoutSession(t *testing.T) {
	h := authHandler(t)
	rec := do(t, h, http.MethodGet, "/api/me")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/api/me without session status = %d, want 401; body: %s", rec.Code, rec.Body.String())
	}
}

func TestLogoutClearsCookie(t *testing.T) {
	h := authHandler(t)
	rec := do(t, h, http.MethodPost, "/api/auth/logout")
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v, want cleared session cookie", cookies)
	}
}

func TestOTPRequestInvalidEmail(t *testing.T) {
	h := authHandler(t)
	rec := postJSON(t, h, "/api/auth/otp/request", `{"email":"not-an-email"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body: %s", rec.Code, rec.Body.String())
	}
}

func TestOTPRequestPersistsRow(t *testing.T) {
	pool := testPool(t)
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM otp_codes WHERE email = 'newbie@example.com'`)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE email = 'newbie@example.com'`)
	})
	h := corsMiddleware(newServer(pool, mockLemeAuth(t).URL).routes())

	rec := postJSON(t, h, "/api/auth/otp/request", `{"email":"newbie@example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("otp/request status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	otp, err := db.GetLatestOTPCode(context.Background(), pool, "newbie@example.com")
	if err != nil {
		t.Fatalf("GetLatestOTPCode: %v", err)
	}
	if otp.Attempts != 0 || otp.Email != "newbie@example.com" {
		t.Errorf("stored otp row = %+v, want fresh row for newbie@example.com", otp)
	}
}
