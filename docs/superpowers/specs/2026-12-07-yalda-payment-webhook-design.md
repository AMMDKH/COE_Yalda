# Yalda Payment Webhook — Design

- Status: draft, under review
- Date: 2026-12-07
- Scope: payment-event ingestion + storage + read API for the Yalda event page
- Author's note: the token/fire/reward logic (آتشدان) belongs to the game team and is **out of scope** here. This document defines only the reliable pipeline that feeds it.

## 1. Intent and why

The Yalda page needs to know, near-real-time, how much each logged-in user has purchased in the game during the event window. The only source of truth for purchases is the game's payment server. We add a webhook: the developer's payment server POSTs every payment to our community backend; we store it durably and idempotently; the website reads per-user aggregates to drive the آتشدان fire level, daily rewards (5/day, 10–50% discount codes by purchase amount), and the top-3 grand prize (10M Toman by total purchase amount).

## 2. Goals, non-goals, anti-goals

**Goals**
- Never lose a payment event (sender retries + batch backfill + reconciliation)
- Never double-count a payment (DB-level idempotency)
- Never accept a forged request (HMAC signature)
- Store enough for a full audit (raw JSON, sender time + receive time)
- Give the Yalda page a clean read API (per-user totals by window and by day)

**Non-goals**
- Token/fire/reward computation — the user's own logic
- Generating discount codes — existing developer code pool
- Changing anything about how the game processes payments

**Anti-goals** (this design fails if any of these happens)
- A sender retry creates a second row → double tokens/rewards
- A lost event silently missing from the top-3 ranking
- A forged request credited to a user
- An integration so complicated the developer skips building retries

## 3. Constraints

- Backend: Go 1.27 `net/http` ServeMux + Postgres (pgx). Schema auto-migrates at startup from `internal/db/schema.sql` — new tables are picked up on the next deploy.
- Deploy: push to `main` of `venedikgames-deploy` → CI → prod. Env vars are set by SRE in docker-compose (we don't touch SRE files).
- The developer's payment server is outside our network; the integration on their side must stay minimal.
- The website frontend authenticates with the existing HMAC session cookie (`session`, kind:"user").
- The user's token logic will be built on top of this data by them — so the stored/returned shapes must be stable and documented.

## 4. The contract with the developer (what their side must do)

1. `POST https://api.venedikgames.com/api/webhooks/payment` with JSON body + signature header (below).
2. **Retry** on any network failure, timeout, or non-2xx response, with exponential backoff. They keep a delivery queue with a log of (orderId, sent, outcome).
3. `orderId` must be **unique per transaction**, stable across retries, and globally unique across all their game servers (recommended format: `<serverId>-<date>-<serial>`).
4. On receiving `{"status":"duplicate"}` they must **stop retrying** that order.
5. Daily: send a **batch backfill** of anything their delivery log shows as unsent/unacknowledged (endpoint below). This is the safety net for lost events.
6. If refunds exist on their side: push `eventType:"refund"` events. Without them, refunded purchases would inflate the grand-prize ranking.

## 5. Endpoint spec

### 5.1 Single event — `POST /api/webhooks/payment`

Headers:

| Header | Value |
|---|---|
| `Content-Type` | `application/json` |
| `X-Signature` | `hex(HMAC-SHA256(PAYMENT_WEBHOOK_SECRET, raw request body))` |
| `X-Sent-At` | RFC3339 send time (replay protection, ±5 min window) |

Body (JSON):

```json
{
  "orderId": "s5-20261207-48291",
  "eventType": "purchase",
  "uid": "38818255",
  "email": "player@example.com",
  "amount": 199000,
  "itemId": "pack_gold_199k",
  "serverId": 5,
  "paidAt": "2026-12-07T15:30:00+03:30",
  "test": false
}
```

| Field | Required | Notes |
|---|---|---|
| `orderId` | yes | unique per transaction, stable across retries |
| `eventType` | no | `"purchase"` (default) or `"refund"` |
| `uid` | yes | game UID, string |
| `email` | no | helps link to website accounts; not required |
| `amount` | yes | Toman, integer > 0 (refunds also sent positive with `eventType:"refund"`) |
| `itemId` | no | free text |
| `serverId` | no | int |
| `paidAt` | yes | when the user actually paid (their clock — kept as-is, not our receive time) |
| `test` | no | marks test events; excluded from real aggregates |

Responses:

| Status | Body | Meaning |
|---|---|---|
| 200 | `{"status":"stored"}` | new event stored |
| 200 | `{"status":"duplicate"}` | same (orderId, eventType) already stored — **stop retrying** |
| 400 | `{"error":"..."}` | malformed body / missing field — sender fixes and retries |
| 401 | `{"error":"bad signature"}` | wrong secret or tampered body |
| 403 | `{"error":"timestamp out of range"}` | replay or clock skew beyond ±5 min |
| 413 | `{"error":"body too large"}` | body > 1 MB |
| 503 | `{"error":"database unavailable"}` | **sender must retry with backoff** |

### 5.2 Batch backfill — `POST /api/webhooks/payment/batch`

Same signature header. Body: `{"events": [ ...same event objects... ]}` (cap: 1,000 per call, 2 MB body). Each event is validated and idempotently stored independently; the response reports counts: `{"stored": 997, "duplicates": 3, "errors": [{"orderId": "...", "error": "..."}]}`. One bad event never blocks the rest of the batch.

## 6. Storage schema

New table in `internal/db/schema.sql` (auto-migrated at startup):

```sql
CREATE TABLE IF NOT EXISTS payment_events (
    id BIGSERIAL PRIMARY KEY,
    order_id TEXT NOT NULL,
    event_type TEXT NOT NULL DEFAULT 'purchase',   -- 'purchase' | 'refund'
    game_uid TEXT NOT NULL,
    email TEXT NOT NULL DEFAULT '',
    amount BIGINT NOT NULL,                        -- Toman, always positive
    item_id TEXT NOT NULL DEFAULT '',
    server_id INT NOT NULL DEFAULT 0,
    paid_at TIMESTAMPTZ NOT NULL,                  -- sender's event time
    test BOOLEAN NOT NULL DEFAULT false,
    raw JSONB NOT NULL,                            -- full original payload, for audit/replay
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (order_id, event_type)
);
CREATE INDEX IF NOT EXISTS idx_payment_events_uid_paid ON payment_events(game_uid, paid_at);
CREATE INDEX IF NOT EXISTS idx_payment_events_paid ON payment_events(paid_at);
```

**Idempotency is the unique constraint.** The insert is `INSERT ... ON CONFLICT (order_id, event_type) DO NOTHING`; zero rows affected → the event was already stored → reply `duplicate`. This is atomic at the DB level, so two concurrent retries of the same order can never both insert (no race window, no lock code to write).

Design decisions in the schema:
- `amount` is always positive; a refund is a row with `event_type='refund'`. Net purchase = `SUM(amount WHERE event_type='purchase') − SUM(amount WHERE event_type='refund')`. Never negative numbers in the column — eliminates sign bugs in aggregates.
- `paid_at` keeps the sender's time — rankings and "did they buy today" use the user's real purchase moment, not when our server happened to receive it.
- `raw JSONB` keeps the exact original payload — if we ever need to re-derive anything (or prove what was sent), it's there.
- `received_at` is ours — for delivery-lag audits and reconciliation diffs.

## 7. Auth and anti-forgery

- **HMAC-SHA256 over the raw request body**, compared in constant time. Secret: `PAYMENT_WEBHOOK_SECRET` env var (SRE sets it; we read it — same pattern as `ADMIN_JWT_SECRET` today).
- **Replay protection**: `X-Sent-At` must be within ±5 minutes of our clock; otherwise 403. Combined with the idempotency key, this covers both "attacker replayed a captured request" (time window kills it) and "sender retried the same event" (dedupe accepts it).
- **Secret rotation**: during rotation both `PAYMENT_WEBHOOK_SECRET` and `PAYMENT_WEBHOOK_SECRET_OLD` are accepted; SRE drops the old one after the developer confirms cutover. (Marked as future hardening — v1 ships with one secret.)
- **IP allowlist**: deliberately NOT in v1. Their egress IPs can change without notice; HMAC is the real gate. If they want defense-in-depth later, it's an env var away.
- The endpoint is **not** CORS-exposed and never uses the website session — it is server-to-server only. Users can never post here without the secret.

## 8. Read API for the website (feeds the user's آتشدان logic)

`GET /api/yalda/purchases` — existing session cookie required (like `/api/me`). Returns, for the logged-in user's `game_uid`:

```json
{
  "windowTotal": 1234000,
  "todayTotal": 199000,
  "refundTotal": 0,
  "events": [
    {"orderId": "...", "eventType": "purchase", "amount": 199000, "itemId": "...", "paidAt": "...", "serverId": 5}
  ]
}
```

- `windowTotal` / `todayTotal` = purchases minus refunds, in the event window / since Tehran midnight. Tehran-day boundaries (not UTC) because "5 rewards per day" is a user-facing day.
- `events` is the window's list, newest first, capped at 500 (the page shows recent history; the totals are computed server-side so capping doesn't affect them).
- Event window comes from env `YALDA_WINDOW_START` / `YALDA_WINDOW_END` (RFC3339). Default: whole campaign. This is what the top-3 ranking will use.

The user's token logic consumes exactly this: fire level from `windowTotal`/recent purchases, daily rewards from `todayTotal`, grand prize from `windowTotal` at the end.

## 9. Failure modes and how each is handled

| # | Failure | Consequence if unhandled | Solution |
|---|---|---|---|
| 1 | Sender retries after a timeout (their request DID reach us) | double row → double tokens | `UNIQUE(order_id, event_type)` + `ON CONFLICT DO NOTHING`; reply `duplicate`; sender stops |
| 2 | Two retries arrive concurrently | race → double insert | the unique constraint is atomic — exactly one insert wins |
| 3 | Event lost in flight (our server down, their server crashes, network) | missing purchase → wrong fire level, wrong top-3 | their retry queue (contract §4) + daily batch backfill endpoint |
| 4 | Forged request (random attacker) | fake credits to a user | HMAC signature → 401; nothing stored |
| 5 | Replayed captured request | same as #4 | `X-Sent-At` ±5 min window |
| 6 | Malformed payload (bug on their side) | bad row or crash | strict validation → 400 with field-level error; nothing stored; they fix and resend |
| 7 | User paid but never logged into the website (no users row exists) | event dropped → user's purchases missing when they later log in | we store by `game_uid` regardless — linking happens at login/read time, never at write time |
| 8 | Refund after purchase | refunded purchase inflates top-3 and totals | `eventType:"refund"` rows; all aggregates are net |
| 9 | Their clock and ours disagree / out-of-order events | events rejected or misordered | `paid_at` is the sender's — used for "today"/ranking; `received_at` (ours) only for audits; ±5 min only guards replay, not ordering |
| 10 | Our DB down when event arrives | 503 → event lost if sender doesn't retry | 503 forces the retry contract; insert is a single atomic statement — no partial state possible |
| 11 | Oversized body (attack or bug) | memory/CPU drain | 1 MB limit → 413 |
| 12 | Secret leaked | forgery possible | secret rotation env (old+new accepted during cutover) |
| 13 | Sender reuses an orderId with different data (their bug) | wrong amount under a stored order | first write wins; we log a loud mismatch warning with both payloads for them to investigate |
| 14 | Multiple game servers generate colliding orderIds | silently overwritten event | contract: globally unique orderIds (`serverId-date-serial`) |
| 15 | Event arrives after the window ended (late delivery) | missed from ranking | ranking by `paid_at` (purchase moment), not `received_at`; plus a reconciliation pass before the top-3 payout |
| 16 | Test events pollute real totals | wrong fire/rewards | `test` flag excluded from all real aggregates |

## 10. Reconciliation before the grand prize

Webhooks give best-effort delivery; money-tier decisions need certainty. Before paying the top-3:

1. Developer exports their delivery log (orderId, amount, uid, paidAt, status) for the window.
2. We diff our `payment_events` against it by `orderId` — anything in theirs but not ours is re-imported via the batch endpoint; anything in ours but not theirs is investigated.
3. Payout happens only after the diff is clean.

This is a one-off manual step at the end of the campaign, not a system we need to build now.

## 11. Build list (after this design is approved)

1. `internal/db/schema.sql` — add `payment_events` table + indexes
2. `internal/db/payments.go` — `InsertPaymentEvent` (idempotent insert, returns stored/duplicate), aggregate queries (window, today, refunds, recent events)
3. `internal/api/webhook.go` — signature verify (constant-time), timestamp window, validation, single + batch handlers
4. `internal/api/yalda.go` — `GET /api/yalda/purchases` behind `requireUser`, joins session email → `game_uid`
5. `internal/api/api.go` — register routes
6. Tests: signature accept/reject, duplicate sequential + concurrent, refund net, timestamp window, unknown-uid storage, batch partial failure
7. Docs for the developer: the §4 contract + §5 endpoint spec as a shareable page

## 12. Decisions I made (my calls — push back if you disagree)

- HMAC-SHA256 over API-key/IP-allowlist (standard webhook practice; no infra dependency on their IPs)
- `(order_id, event_type)` as the idempotency key (not order_id alone — allows one refund event per purchase)
- Refunds as positive `amount` rows with `event_type='refund'` (avoids negative-number bugs)
- Batch endpoint for backfill (vs. asking them to build a pull API — push is simpler for them)
- Tehran-day boundaries for "today" (matches the user-facing "5 rewards per day")
- 500-event cap on the read API's list (totals unaffected)
- Test flag as a column (explicit is better than convention)

## 13. Open questions (yours / the developer's)

1. **Will the developer push refund events?** If not, refunded purchases inflate totals and the top-3 ranking. (I'd require it for the grand prize.)
2. **Can they include `email`?** Not required for storage, but it makes linking to website accounts immediate for users who pay before ever logging in.
3. **Event window dates** for `YALDA_WINDOW_START/END`.
4. **Does the developer accept the HMAC signing + retry contract?** This is the one thing they must implement on their side.
5. Grand-prize split (10M across top 3) and discount-code source are the user's campaign logic — confirmed out of this doc's scope, but flagging so nothing is forgotten.
