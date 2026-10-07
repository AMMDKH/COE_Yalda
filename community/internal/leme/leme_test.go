package leme

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mockLeme returns an httptest server that mimics the leme login-service
// gateway: the type:1 path answers with a fixed code, the type:0 path with
// a fixed profile, and unknown emails answer result:1.
func mockLeme(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loginservice/getBazaarEMailCheckCode" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Email string `json:"email"`
			Type  int    `json:"type"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("mock leme: decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Email == "unknown@example.com" {
			_, _ = w.Write([]byte(`{"result":1,"code":0}`))
			return
		}
		switch req.Type {
		case 1:
			_, _ = w.Write([]byte(`{"result":0,"code":654321}`))
		default:
			_, _ = w.Write([]byte(`{"result":0,"code":0,"data":"{\"uid\":\"36234526\",\"payTotal\":4785.45,\"name\":\"Ammdkh\",\"castleLevel\":22,\"power\":7271294,\"taskInfo\":{},\"serverId\":132,\"channelId\":4}"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSendEmailCodeSuccess(t *testing.T) {
	srv := mockLeme(t)
	c := NewClient(srv.URL)
	code, err := c.SendEmailCode(context.Background(), "ammdkh10@gmail.com")
	if err != nil {
		t.Fatalf("SendEmailCode: %v", err)
	}
	if code != "654321" {
		t.Errorf("code = %q, want %q", code, "654321")
	}
}

func TestSendEmailCodeNotRegistered(t *testing.T) {
	srv := mockLeme(t)
	c := NewClient(srv.URL)
	_, err := c.SendEmailCode(context.Background(), "unknown@example.com")
	if err != ErrEmailNotRegistered {
		t.Errorf("err = %v, want ErrEmailNotRegistered", err)
	}
}

func TestGetProfileSuccess(t *testing.T) {
	srv := mockLeme(t)
	c := NewClient(srv.URL)
	p, err := c.GetProfile(context.Background(), "ammdkh10@gmail.com")
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	want := Profile{UID: "36234526", Name: "Ammdkh", CastleLevel: 22, Power: 7271294, ServerID: 132, ChannelID: 4}
	if p != want {
		t.Errorf("profile = %+v, want %+v", p, want)
	}
}

func TestGetProfileNotRegistered(t *testing.T) {
	srv := mockLeme(t)
	c := NewClient(srv.URL)
	_, err := c.GetProfile(context.Background(), "unknown@example.com")
	if err != ErrEmailNotRegistered {
		t.Errorf("err = %v, want ErrEmailNotRegistered", err)
	}
}

func TestClientRejectsBadURL(t *testing.T) {
	c := NewClient("://bad")
	_, err := c.GetProfile(context.Background(), "a@b.com")
	if err == nil {
		t.Fatal("expected error for malformed base URL")
	}
	if !strings.Contains(err.Error(), "build request") {
		t.Errorf("err = %v, want build request error", err)
	}
}
