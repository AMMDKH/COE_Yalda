// Package leme is a minimal client for the leme (COE) login-service API at
// www2-out.leme.hk.cn. It covers the two calls the OTP login flow needs:
//
//   - SendEmailCode  — POST /loginservice/getBazaarEMailCheckCode {email,
//     type:1}. Leme emails a 6-digit code to the user's registered mailbox
//     AND returns that same code to the caller; the caller compares the
//     user's input against it (there is no separate verify endpoint).
//   - GetProfile     — the same endpoint with type:0. Checks that the email
//     belongs to a game account and returns the account profile (uid, name,
//     castle level, power, server id) as a JSON-encoded string in "data".
package leme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// BaseURL is the leme login-service gateway. Tests point a Client at a
// local httptest server instead.
const BaseURL = "https://www2-out.leme.hk.cn"

// ErrEmailNotRegistered is returned when leme reports the email does not
// belong to any game account (result != 0 on the check-code call).
var ErrEmailNotRegistered = errors.New("email is not registered with the game")

// Profile is the game profile returned by the email check API.
type Profile struct {
	UID         string
	Name        string
	CastleLevel int
	Power       int64
	ServerID    int
	ChannelID   int
}

// Client talks to the leme login-service API. The zero value is not usable;
// construct with NewClient.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient returns a leme API client. An empty baseURL means the production
// gateway; tests pass their mock server's URL.
func NewClient(baseURL string) *Client {
	if baseURL == "" {
		baseURL = BaseURL
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http: &http.Client{Timeout: 15 * time.Second},
	}
}

// checkCodeResponse is the outer response shape of getBazaarEMailCheckCode:
// result 0 means success; code carries the 6-digit check code on type:1 and
// data carries the profile as a JSON-encoded string on type:0.
type checkCodeResponse struct {
	Result int             `json:"result"`
	Code   int64           `json:"code"`
	Data   json.RawMessage `json:"data"`
}

// profileData is the inner JSON of checkCodeResponse.Data (type:0).
type profileData struct {
	UID         string  `json:"uid"`
	Name        string  `json:"name"`
	CastleLevel int     `json:"castleLevel"`
	Power       int64   `json:"power"`
	ServerID    int     `json:"serverId"`
	ChannelID   int     `json:"channelId"`
	PayTotal    float64 `json:"payTotal"`
}

// post sends body to path on the leme gateway and decodes the JSON
// response. Any non-2xx status or decode problem is an error.
func (c *Client) post(ctx context.Context, path string, body any) (checkCodeResponse, error) {
	var out checkCodeResponse
	payload, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("leme: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return out, fmt.Errorf("leme: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "venedikgames/1.0")

	resp, err := c.http.Do(req)
	if err != nil {
		return out, fmt.Errorf("leme: post %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, fmt.Errorf("leme: read %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("leme: post %s: status %d: %s", path, resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("leme: decode %s: %w", path, err)
	}
	return out, nil
}

// SendEmailCode asks leme to email a check code to email (type:1) and
// returns the code leme generated. ErrEmailNotRegistered is returned when
// the email does not belong to a game account.
func (c *Client) SendEmailCode(ctx context.Context, email string) (string, error) {
	resp, err := c.post(ctx, "/loginservice/getBazaarEMailCheckCode", map[string]any{
		"email": email,
		"type":  1,
	})
	if err != nil {
		return "", err
	}
	if resp.Result != 0 {
		return "", ErrEmailNotRegistered
	}
	if resp.Code <= 0 {
		return "", fmt.Errorf("leme: missing check code in response")
	}
	return fmt.Sprintf("%06d", resp.Code), nil
}

// GetProfile checks that email belongs to a game account (type:0) and
// returns the account profile.
func (c *Client) GetProfile(ctx context.Context, email string) (Profile, error) {
	var p Profile
	resp, err := c.post(ctx, "/loginservice/getBazaarEMailCheckCode", map[string]any{
		"email": email,
		"type":  0,
	})
	if err != nil {
		return p, err
	}
	if resp.Result != 0 {
		return p, ErrEmailNotRegistered
	}
	// data arrives as a JSON-encoded string; decode the inner object.
	var inner string
	if err := json.Unmarshal(resp.Data, &inner); err != nil {
		return p, fmt.Errorf("leme: decode profile wrapper: %w", err)
	}
	var d profileData
	if err := json.Unmarshal([]byte(inner), &d); err != nil {
		return p, fmt.Errorf("leme: decode profile: %w", err)
	}
	return Profile{
		UID:         d.UID,
		Name:        d.Name,
		CastleLevel: d.CastleLevel,
		Power:       d.Power,
		ServerID:    d.ServerID,
		ChannelID:   d.ChannelID,
	}, nil
}
