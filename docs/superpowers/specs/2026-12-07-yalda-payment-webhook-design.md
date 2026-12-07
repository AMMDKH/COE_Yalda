# Yalda Payment Webhook — Design

- Status: draft, under review (rev 2 — answers locked in)
- Date: 2026-12-07
- Scope: payment-event ingestion + storage + read API for the Yalda event page
- Author's note: the token/fire/reward logic (آتشدان) belongs to the user and is **out of scope** here. This document defines only the reliable pipeline that feeds it.

## 1. Intent and why

The Yalda page needs to know, near-real-time, how much each logged-in user has purchased in the game during the event window. The only source of truth for purchases is the game's payment server. We add a webhook: the developer's payment server POSTs every payment to our community backend; we store it durably and idempotently; the website reads per-user aggregates to drive the آتشدان fire level, daily rewards (5/day, 10–50% discount codes by purchase amount), and the top-3 grand prize (10M Toman by total purchase amount).

**Locked decisions from the user** (rev 2):
- The developer already validates each purchase against Bazaar's own API before notifying us. We do **not** call Bazaar — the signed webhook is trusted. No Bazaar integration in v1.
- Every purchase has **exactly one `purchaseToken`** (Bazaar purchase token) → this is the idempotency key.
- **No refunds exist.** All refund parts are removed.
- One email = one game account; `uid` is account-level and stable.
- Purchases are stored by `uid` regardless of website registration; matching to website users happens at display time. Ranking (grand prize) includes ALL purchases in the window — even ones from before the user registered on the website. Daily rewards count only after registration (the user's own logic — our API must provide the data for both).
- Amount resolution: developer sends `itemId`, or the Toman `amount`, or both. The user maintains an itemId → Toman price list. Rules in §5.1.

## 2. Goals, non-goals, anti-goals

**Goals**
- Never lose a payment event (sender retries + batch backfill + reconciliation)
- Never double-count a payment (DB-level idempotency on `purchase_token`)
- Never accept a forged request (HMAC signature)
- Store enough for a full audit (raw JSON, sender time + receive time, flagged rows)
- Give the Yalda page a clean read API (window total, per-day totals, today total, recent events)

**Non-goals**
- Token/fire/reward computation — the user's own logic
- Generating discount codes — existing developer code pool
- Changing anything about how the game processes payments
- Calling Bazaar's validation API (the developer already does this)

**Anti-goals** (this design fails if any of these happens)
- A sender retry creates a second row → double tokens/rewards
- A lost event silently missing from the top-3 ranking
- A forged request credited to a user
- An event with an unresolvable amount silently dropped or silently miscounted
- An integration so complicated the developer skips building retries

## 3. Constraints

- Backend: Go 1.27 `net/http` ServeMux + Postgres (pgx). Schema auto-migrates at startup from `internal/db/schema.sql` — new tables are picked up on the next deploy.
- Deploy: push to `main` of `venedikgames-deploy` → CI → prod. Env vars are set by SRE in docker-compose (we don't touch SRE files).
- The developer's payment server is outside our network; the integration on their side must stay minimal.
- The website frontend authenticates with the existing HMAC session cookie (`session`, kind:"user").
- The user's token logic will be built on top of this data by them — so the stored/returned shapes must be stable and documented.

## 4. The contract with the developer (what their side must do)

1. `POST https://api.venedikgames.com/api/webhooks/payment` with JSON body + signature header (below).
2. **Retry** on any network failure, timeout, or non-2xx response, with exponential backoff. They keep a delivery queue with a log of (purchaseToken, sent, outcome).
3. `purchaseToken` is the Bazaar purchase token — **unique per purchase, stable across retries**. It is the identity of the event.
4. `itemId` (SKU / product ID) must always be sent. `amount` (Toman, integer) should be sent whenever their system knows it.
5. On receiving `{"status":"duplicate"}` they must **stop retrying** that event.
6. Daily: send a **batch backfill** of anything their delivery log shows as unsent/unacknowledged (endpoint below). This is the safety net for lost events.
7. A `400` answer means "we cannot accept this event yet" (missing field, unknown itemId without price) — keep it in the retry queue; it is NOT a permanent failure. A `401`/`403` means "your signature or clock is wrong" — fix config and retry.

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
  "purchaseToken": "bazaar-purchase-token-string",
  "uid": "38818255",
  "email": "player@example.com",
  "amount": 199000,
  "amountUsd": 2.99,
  "itemId": "pack_gold_199k",
  "serverId": 5,
  "paidAt": "2026-12-07T15:30:00+03:30",
  "test": false
}
```

| Field | Required | Notes |
|---|---|---|
| `purchaseToken` | yes | Bazaar purchase token; unique per purchase; the idempotency key |
| `uid` | yes | game UID, string, account-level (one email = one account) |
| `email` | no | helps link to website accounts; not required |
| `amount` | no* | Toman, integer > 0; *at least one of `amount`/`amountUsd` is required unless `itemId` is in our price list |
| `amountUsd` | no* | only when their system has USD and not Toman; converted with the fixed `YALDA_USD_RATE` env |
| `itemId` | yes | SKU / product ID — always sent |
| `serverId` | no | int |
| `paidAt` | yes | when the user actually paid (their clock — kept as-is, not our receive time) |
| `test` | no | marks test events; excluded from real aggregates |

**Amount resolution rules** (run at ingest; the result is a single Toman `amount` stored on the row):

| # | Developer sent | Our price list | What we store |
|---|---|---|---|
| 1 | `amount` + `itemId` | itemId known, price matches | amount, not flagged |
| 2 | `amount` + `itemId` | itemId known, price differs | **developer's amount**, `flagged=true` (both values kept in `raw` for you to review before the grand prize) |
| 3 | `amount` + `itemId` | itemId unknown | developer's amount, `flagged=true` |
| 4 | only `itemId` | itemId known | list price, not flagged |
| 5 | only `itemId` | itemId unknown | **400** `{"error":"unknown itemId; send amount or add price"}` — the event stays in their retry queue until the price is added. Nothing is lost. |
| 6 | only `amount` | — | amount, `flagged=true` (no item to check against) |
| 7 | only `amountUsd` | — | converted: `amount = round(amountUsd * YALDA_USD_RATE)`, `flagged=false` only if itemId is also known and matches; otherwise flagged |

The price list is a **check, not a gate** — a real payment is never rejected just because our list is incomplete, and a wrong price is never silently accepted.

**Price list storage**: `community/internal/pricing/product_prices.json` in the repo — `{"pack_gold_199k": 199000, ...}` (values in Toman), embedded into the binary at build time. Update = edit file + push (CI redeploys). The user must send the full itemId → Toman list before launch, covering every product purchasable during the window.

Responses:

| Status | Body | Meaning |
|---|---|---|
| 200 | `{"status":"stored"}` | new event stored |
| 200 | `{"status":"duplicate"}` | same `purchaseToken` already stored — **stop retrying** |
| 400 | `{"error":"..."}` | malformed body / missing field / unresolvable amount — sender fixes (or we add the price) and retries; **not a permanent failure** |
| 401 | `{"error":"bad signature"}` | wrong secret or tampered body |
| 403 | `{"error":"timestamp out of range"}` | replay or clock skew beyond ±5 min |
| 413 | `{"error":"body too large"}` | body > 1 MB |
| 503 | `{"error":"database unavailable"}` | **sender must retry with backoff** |

### 5.2 Batch backfill — `POST /api/webhooks/payment/batch`

Same signature header. Body: `{"events": [ ...same event objects... ]}` (cap: 1,000 per call, 2 MB body). Each event is validated, resolved, and idempotently stored independently; the response reports counts: `{"stored": 997, "duplicates": 3, "errors": [{"purchaseToken": "...", "error": "..."}]}`. One bad event never blocks the rest of the batch.

## 6. Storage schema

New table in `internal/db/schema.sql` (auto-migrated at startup):

```sql
CREATE TABLE IF NOT EXISTS payment_events (
    id BIGSERIAL PRIMARY KEY,
    purchase_token TEXT NOT NULL UNIQUE,
    game_uid TEXT NOT NULL,
    email TEXT NOT NULL DEFAULT '',
    amount BIGINT NOT NULL,                        -- Toman, resolved by §5.1 rules
    item_id TEXT NOT NULL,
    server_id INT NOT NULL DEFAULT 0,
    paid_at TIMESTAMPTZ NOT NULL,                  -- sender's event time
    test BOOLEAN NOT NULL DEFAULT false,
    flagged BOOLEAN NOT NULL DEFAULT false,        -- price mismatch / unknown item / no item
    raw JSONB NOT NULL,                            -- full original payload, for audit
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payment_events_uid_paid ON payment_events(game_uid, paid_at);
CREATE INDEX IF NOT EXISTS idx_payment_events_paid ON payment_events(paid_at);
```

**Idempotency is the unique constraint on `purchase_token`.** The insert is `INSERT ... ON CONFLICT (purchase_token) DO NOTHING`; zero rows affected → the event was already stored → reply `duplicate`. This is atomic at the DB level, so two concurrent retries of the same purchase can never both insert (no race window, no lock code to write).

Design decisions in the schema:
- No `event_type` column — refunds don't exist. One row per purchase, `amount` always positive. Totals are plain `SUM(amount)` — no sign bugs possible.
- `flagged` marks rows needing human review before the grand prize (price mismatch / unknown item). Reconciliation (§10) reviews exactly these plus the delivery-log diff.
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

`GET /api/yalda/purchases` — existing session cookie required (like `/api/me`). Resolves the session email → `game_uid` and returns:

```json
{
  "windowTotal": 1234000,
  "todayTotal": 199000,
  "dailyTotals": [
    {"date": "2026-12-06", "total": 500000},
    {"date": "2026-12-07", "total": 199000}
  ],
  "events": [
    {"purchaseToken": "...", "amount": 199000, "itemId": "...", "paidAt": "...", "serverId": 5}
  ]
}
```

- `windowTotal` = **all** purchases in the event window for this `game_uid` — including purchases made **before** the user registered on the website. The grand-prize ranking uses this (a user who joins the campaign on day 3 keeps their full total).
- `dailyTotals` = per-Tehran-day totals across the whole window (a small array, one entry per day). This is what the user's daily-reward logic needs: count only the days **after** the registration date (registration date comes from `/api/me` → `users.created_at`). Days before registration are already inside `windowTotal` for ranking — the two rules never fight.
- `todayTotal` = purchases since Tehran midnight (convenience; same value as the last `dailyTotals` entry).
- `events` = window's list, newest first, capped at 500 (page display only; totals are computed server-side so capping never affects them).
- **Display rules are the user's logic, not this API's**: the ranking shows only registered users; unregistered users' purchases stay stored by `uid` but are never displayed. This API only ever answers for the logged-in user's own session, so it can't leak other users' numbers anyway — the user's ranking code decides who is shown.
- Event window comes from env `YALDA_WINDOW_START` / `YALDA_WINDOW_END` (RFC3339). Default: whole campaign.
- Test events (`test=true`) and flagged rows are **included in `windowTotal`** — flagged rows are real purchases (the flag is for our review, not for hiding money). Test events are excluded everywhere.

The user's token logic consumes exactly this: fire level from `windowTotal`/recent purchases, daily rewards from `dailyTotals` (after registration), grand prize from `windowTotal` at the end.

## 9. Failure modes and how each is handled

| # | Failure | Consequence if unhandled | Solution |
|---|---|---|---|
| 1 | Sender retries after a timeout (their request DID reach us) | double row → double tokens | `UNIQUE(purchase_token)` + `ON CONFLICT DO NOTHING`; reply `duplicate`; sender stops |
| 2 | Two retries arrive concurrently | race → double insert | the unique constraint is atomic — exactly one insert wins |
| 3 | Event lost in flight (our server down, their server crashes, network) | missing purchase → wrong fire level, wrong top-3 | their retry queue (contract §4) + daily batch backfill endpoint |
| 4 | Forged request (random attacker) | fake credits to a user | HMAC signature → 401; nothing stored |
| 5 | Replayed captured request | same as #4 | `X-Sent-At` ±5 min window |
| 6 | Malformed payload (bug on their side) | bad row or crash | strict validation → 400 with field-level error; nothing stored; they fix and resend |
| 7 | User paid but never logged into the website (no users row exists) | event dropped → purchases missing when they later log in | we store by `game_uid` regardless — linking happens at login/read time, never at write time |
| 8 | User registered mid-campaign (e.g. day 3) | daily rewards wrongly backfilled, or ranking wrongly cut | ranking uses `windowTotal` (full history); daily rewards use `dailyTotals` filtered by registration date — both numbers exist in the API; the user's logic picks each one where it belongs |
| 9 | itemId not in our price list and no amount sent | amount unresolvable → event would be silently dropped | **400 + clear error**; the event stays in their retry queue until the price is added to `product_prices.json` — never lost |
| 10 | Developer's price differs from our list (their bug or a price change) | wrong totals feed rewards and top-3 | developer's amount wins for counting, `flagged=true`; reviewed before the grand prize (§10) |
| 11 | Their clock and ours disagree / out-of-order events | events rejected or misordered | `paid_at` is the sender's — used for "today"/ranking; `received_at` (ours) only for audits; ±5 min only guards replay, not ordering |
| 12 | Our DB down when event arrives | 503 → event lost if sender doesn't retry | 503 forces the retry contract; insert is a single atomic statement — no partial state possible |
| 13 | Oversized body (attack or bug) | memory/CPU drain | 1 MB limit → 413 |
| 14 | Secret leaked | forgery possible | secret rotation env (old+new accepted during cutover) |
| 15 | Same purchaseToken reused with different data (their bug) | wrong amount under a stored purchase | first write wins; we log a loud mismatch warning with both payloads for them to investigate |
| 16 | Event arrives after the window ended (late delivery) | missed from ranking | ranking by `paid_at` (purchase moment), not `received_at`; plus a reconciliation pass before the top-3 payout |
| 17 | Test events pollute real totals | wrong fire/rewards | `test` flag excluded from all real aggregates |
| 18 | USD rate wrong or changes mid-event | amounts off for `amountUsd` events | rate is a fixed env (`YALDA_USD_RATE`) set once at launch; any change is a deliberate deploy; `amountUsd` events are visible in `raw` for audit |

## 10. Reconciliation before the grand prize

Webhooks give best-effort delivery; money-tier decisions need certainty. Before paying the top-3:

1. Developer exports their delivery log (purchaseToken, amount, uid, paidAt, status) for the window.
2. We diff our `payment_events` against it by `purchaseToken` — anything in theirs but not ours is re-imported via the batch endpoint; anything in ours but not theirs is investigated.
3. Every `flagged=true` row is reviewed with the developer (price mismatch or unknown item) and corrected if needed.
4. Payout happens only after the diff and the flagged review are clean.

This is a one-off manual step at the end of the campaign, not a system we need to build now.

## 11. Build list (after this design is approved)

1. `internal/db/schema.sql` — add `payment_events` table + indexes
2. `internal/pricing/product_prices.json` — the price list the user sent (477 items, Toman); embedded via go:embed
3. `internal/db/payments.go` — `InsertPaymentEvent` (idempotent insert, returns stored/duplicate), aggregate queries (window total, per-day totals, today, recent events)
4. `internal/api/webhook.go` — signature verify (constant-time), timestamp window, validation, amount resolution (§5.1 rules), single + batch handlers
5. `internal/api/yalda.go` — `GET /api/yalda/purchases` behind `requireUser`, joins session email → `game_uid`
6. `internal/api/api.go` — register routes
7. Tests: signature accept/reject, duplicate sequential + concurrent, timestamp window, amount-resolution rules (all 7), unknown-uid storage, batch partial failure
8. Docs for the developer: the §4 contract + §5 endpoint spec as a shareable page

## 12. Decisions I made (my calls — push back if you disagree)

- HMAC-SHA256 over API-key/IP-allowlist (standard webhook practice; no infra dependency on their IPs)
- `purchase_token` as the idempotency key (the user's rule: one purchase = one token)
- No refunds anywhere (the user's rule — no `event_type`, no net computations)
- Amount resolution table in §5.1 — price list is a check, never a gate; unresolvable → 400 + retry queue keeps it alive
- Price list as `config/product_prices.json` loaded at startup; updates via deploy (no admin UI in v1)
- `flagged` column instead of rejecting mismatches — real money is never silently dropped OR silently trusted
- Tehran-day boundaries for "today" (matches the user-facing "5 rewards per day")
- 500-event cap on the read API's list (totals unaffected)
- Test flag as a column (explicit is better than convention)
- `dailyTotals` array in the read API so the user's two rules (daily-after-registration vs full-history ranking) both have their number

## 13. Open questions (yours / the developer's)

1. **Send me the itemId → Toman price list before launch.** This is the only input the design blocks on.
2. **Can they include `email`?** Not required for storage, but it makes linking to website accounts immediate for users who pay before ever logging in.
3. **Event window dates** for `YALDA_WINDOW_START/END`.
4. **Does the developer accept the HMAC signing + retry contract?** This is the one thing they must implement on their side.
5. Grand-prize split (10M across top 3) and discount-code source are the user's campaign logic — confirmed out of this doc's scope, but flagging so nothing is forgotten.
