# Yalda Payment Webhook Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a signed, idempotent payment webhook (single + batch) and a session-authenticated per-user purchase read API to the nabard-community backend, feeding the Yalda آتشدان event page.

**Architecture:** A new `internal/pricing` package owns the embedded itemId→Toman price list and amount resolution. A new `internal/db/payments.go` stores events with a UNIQUE(purchase_token) constraint (DB-level idempotency) and computes window/day aggregates. New handlers in `internal/api/webhook.go` (HMAC-verified ingest) and `internal/api/yalda.go` (session-authenticated read) mount into the existing ServeMux. Env-only config, same patterns as the existing code.

**Tech Stack:** Go 1.27, net/http ServeMux (method patterns), pgx v5, PostgreSQL, go:embed, crypto/hmac.

**Spec:** `docs/superpowers/specs/2026-12-07-yalda-payment-webhook-design.md` — the plan argues from the spec, so the spec travels with it; executors read both.

## Global Constraints

- Module `nabard-community`; backend root `community/`. New code follows existing patterns (handlers on `*server`, `writeJSON`, `requireUser`, db functions taking `*pgxpool.Pool`).
- Schema changes go into `internal/db/schema.sql` with `IF NOT EXISTS` (migration is idempotent, runs at every startup).
- **No SRE files are touched.** All config via env vars: `PAYMENT_WEBHOOK_SECRET`, `YALDA_WINDOW_START`, `YALDA_WINDOW_END`, `YALDA_USD_RATE` (SRE sets them).
- Amounts are **Toman integers** everywhere (prices file already converted; 477 entries, all divisible by 100).
- No refunds, no `event_type`, no Bazaar API calls. Idempotency key = `purchase_token`.
- Tests follow the codebase style: `httptest`, dev-Postgres via `DATABASE_URL` env, `t.Skip` when unset; non-DB tests must not skip.
- Every commit message ends with: `Co-Authored-By: Claude Code <noreply@anthropic.com>`
- The price file is `community/internal/pricing/product_prices.json` (currently at `community/config/product_prices.json` — move it in Task 1, embed it, no other copy may exist).

## Review Focus

1. **Duplicate purchaseToken resent with different data** — the spec says first write wins plus a loud log; a reasonable operator would want the conflicting payloads visible in the log, not silently dropped. → Task 3 test `TestPaymentWebhookDuplicateWithDifferentData`.
2. **Event whose itemId is unknown and has no amount** — must answer 400 with a message the developer can act on, and the sender's retry keeps the event alive; a silent 200 would lose money. → Task 3 test `TestPaymentWebhookUnresolvableAmount`.
3. **USD amount with an unset or non-positive `YALDA_USD_RATE`** — must be rejected (400), not converted to zero or to garbage. → Task 3 test `TestPaymentWebhookUsdNoRate`.
4. **A purchase paid_at exactly around Tehran midnight** — "today"/day grouping must follow Tehran days (Asia/Tehran, UTC+3:30), not UTC, or a 23:30 purchase lands on the wrong daily-reward day. → Task 2 test `TestPaymentTotalsTehranDayBoundary`.
5. **Bodies at and over the 1 MB limit** — the cap must be enforced by reading 1 MB + 1 byte, and oversized bodies must never reach the JSON decoder. → Task 3 test `TestPaymentWebhookBodyTooLarge`.

---

### Task 1: Pricing package — price list + amount resolution

**Files:**
- Create: `community/internal/pricing/product_prices.json` (git mv of `community/config/product_prices.json`, then delete the empty `community/config/` dir)
- Create: `community/internal/pricing/pricing.go`
- Test: `community/internal/pricing/pricing_test.go`

**Interfaces:**
- Consumes: nothing (leaf package)
- Produces (used by Tasks 3–4):
  - `var ErrUnresolvable = errors.New("pricing: itemId unknown and no amount sent")`
  - `type PriceList struct { … }` (unexported field `prices map[string]int64`)
  - `func NewPriceList() (PriceList, error)` — parses the embedded `product_prices.json` (strict `json.Unmarshal` into `map[string]int64`; any parse error is returned)
  - `func (p PriceList) Resolve(itemID string, amount *int64) (toman int64, flagged bool, err error)` — the five spec rules: amount+known+match → (amount, false); amount+known+mismatch → (amount, true); amount+unknown → (amount, true); no amount+known → (price, false); no amount+unknown → `ErrUnresolvable`
  - `func USDToToman(amountUsd float64, rate float64) (toman int64, ok bool)` — `ok=false` when `rate <= 0`; else `int64(math.Round(amountUsd * rate))`

- [ ] **Step 0: Commit the plan and the updated spec**

```bash
git add docs/superpowers/plans/2026-12-07-yalda-payment-webhook.md docs/superpowers/specs/2026-12-07-yalda-payment-webhook-design.md
git commit -m "docs: yalda payment webhook implementation plan + rev-2 spec

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

- [ ] **Step 1: Move the price file**

```bash
cd community
mkdir -p internal/pricing
mv config/product_prices.json internal/pricing/product_prices.json
rmdir config 2>/dev/null || true
```

- [ ] **Step 2: Write the failing tests** in `internal/pricing/pricing_test.go`

```go
func TestNewPriceListLoadsAllEntries(t *testing.T) {
    p, err := NewPriceList()
    // err must be nil; lookups must hit:
    // "com.leme.coe.supergift.00808" -> 3775000
    // "com.leme.coe.rechargegold.01" -> 35000
    // "__price_based_32000"         -> 3200
    // a missing key must not be found (Price method returns ok=false)
}

func TestResolveRules(t *testing.T) {
    // table over the 5 rules, with exact values:
    // {item "com.leme.coe.rechargegold.01", amount 35000}          -> (35000, false, nil)
    // {same item, amount 50000}                                    -> (50000, true, nil)
    // {item "com.leme.coe.unknown.item", amount 50000}             -> (50000, true, nil)
    // {item "com.leme.coe.rechargegold.01", amount nil}            -> (35000, false, nil)
    // {item "com.leme.coe.unknown.item", amount nil}               -> (0, false, ErrUnresolvable)
}

func TestUSDToToman(t *testing.T) {
    // USDToToman(2.99, 100000) -> 299000; USDToToman(2.99, 0) -> ok=false
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/pricing/`
Expected: FAIL (undefined package/type)

- [ ] **Step 4: Implement `internal/pricing/pricing.go`**

`//go:embed product_prices.json` + `var pricesJSON []byte`; `NewPriceList` unmarshals; `Resolve` and `USDToToman` exactly as the Interfaces block says. `Resolve` treats a `nil` amount as "not sent" and a non-nil amount as the developer's Toman number.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/pricing/`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/pricing/
git commit -m "feat: pricing package with embedded item price list and amount resolution

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

---

### Task 2: payment_events schema + db layer

**Files:**
- Modify: `community/internal/db/schema.sql` (append table + indexes, `IF NOT EXISTS`)
- Create: `community/internal/db/payments.go`
- Test: `community/internal/db/payments_test.go`

**Interfaces:**
- Consumes: nothing outside `db` (uses `*pgxpool.Pool`, `json.RawMessage` from encoding/json)
- Produces (used by Tasks 3–5):
  - `type PaymentEvent struct { ID int64; PurchaseToken string; GameUID string; Email string; Amount int64; ItemID string; ServerID int; PaidAt time.Time; Test bool; Flagged bool; Raw json.RawMessage; ReceivedAt time.Time }`
  - `func InsertPaymentEvent(ctx context.Context, pool *pgxpool.Pool, e *PaymentEvent) (stored bool, err error)` — `INSERT … ON CONFLICT (purchase_token) DO NOTHING`; `stored = (RowsAffected() == 1)`
  - `func GetPaymentEventByToken(ctx context.Context, pool *pgxpool.Pool, token string) (PaymentEvent, error)` — missing row = `pgx.ErrNoRows`
  - `type DailyTotal struct { Date string; Total int64 }` (Date = `"2006-01-02"` in Tehran)
  - `func PaymentTotals(ctx context.Context, pool *pgxpool.Pool, gameUID string, windowStart, windowEnd time.Time) (windowTotal int64, todayTotal int64, daily []DailyTotal, err error)` — excludes `test=true`; `daily` is one row per Tehran day via `GROUP BY (paid_at AT TIME ZONE 'Asia/Tehran')::date ORDER BY 1`; `todayTotal` = the total of the last Tehran day, or 0 when `daily` is empty; `windowTotal` = SUM over the window
  - `func ListPaymentEvents(ctx context.Context, pool *pgxpool.Pool, gameUID string, windowStart, windowEnd time.Time, limit int) ([]PaymentEvent, error)` — `test=false`, `ORDER BY paid_at DESC, id DESC LIMIT $n`

Table (verbatim from the spec §6):

```sql
CREATE TABLE IF NOT EXISTS payment_events (
    id BIGSERIAL PRIMARY KEY,
    purchase_token TEXT NOT NULL UNIQUE,
    game_uid TEXT NOT NULL,
    email TEXT NOT NULL DEFAULT '',
    amount BIGINT NOT NULL,
    item_id TEXT NOT NULL,
    server_id INT NOT NULL DEFAULT 0,
    paid_at TIMESTAMPTZ NOT NULL,
    test BOOLEAN NOT NULL DEFAULT false,
    flagged BOOLEAN NOT NULL DEFAULT false,
    raw JSONB NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payment_events_uid_paid ON payment_events(game_uid, paid_at);
CREATE INDEX IF NOT EXISTS idx_payment_events_paid ON payment_events(paid_at);
```

- [ ] **Step 1: Append the table + indexes to `schema.sql`**

- [ ] **Step 2: Write the failing tests** in `internal/db/payments_test.go` (helper mirrors `api_test.go`'s `testPool`: skip when `DATABASE_URL` unset; `db.Connect` + `db.Migrate`; cleanup deletes seeded rows by token)

```go
func TestInsertPaymentEventIdempotent(t *testing.T) {
    // insert stored=true; insert same token again stored=false
}

func TestInsertPaymentEventConcurrent(t *testing.T) {
    // 10 goroutines insert the same token; count stored==true == exactly 1
}

func TestPaymentTotalsTehranDayBoundary(t *testing.T) {
    // seed two events for one uid:
    //   paidAt 2026-12-06T20:29:59Z (2026-12-07 23:59:59 Tehran -> day "2026-12-07") 200000
    //   paidAt 2026-12-06T20:30:00Z (2026-12-07 00:00:00 Tehran -> day "2026-12-07" as well)
    //   paidAt 2026-12-05T20:29:59Z (day "2026-12-06") 100000
    // assert daily = [{2026-12-06,100000},{2026-12-07,400000}], windowTotal=500000, todayTotal=400000
}

func TestPaymentTotalsExcludesTestEvents(t *testing.T) {
    // one real event + one test=true event; totals count only the real one
}

func TestListPaymentEventsWindowAndOrder(t *testing.T) {
    // events outside the window are excluded; result newest-first; limit respected
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/db/ -run Payment`
Expected: FAIL (undefined functions)

- [ ] **Step 4: Implement `internal/db/payments.go`**

Signatures exactly as the Interfaces block. Insert binds `Raw` as `json.RawMessage` (pgx encodes it to jsonb). Totals queries: daily grouping in SQL with `AT TIME ZONE 'Asia/Tehran'`; windowTotal via `SELECT COALESCE(SUM(amount),0) … WHERE game_uid=$1 AND test=false AND paid_at >= $2 AND paid_at < $3`.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/db/`
Expected: PASS (payment tests skip only when `DATABASE_URL` is unset)

- [ ] **Step 6: Commit**

```bash
git add internal/db/schema.sql internal/db/payments.go internal/db/payments_test.go
git commit -m "feat: payment_events table and idempotent payment db layer

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

---

### Task 3: Webhook — single event endpoint

**Files:**
- Create: `community/internal/api/webhook.go`
- Modify: `community/internal/api/api.go` (server struct + newServer + route)
- Test: `community/internal/api/webhook_test.go`

**Interfaces:**
- Consumes: `pricing.PriceList`, `pricing.ErrUnresolvable`, `pricing.USDToToman` (Task 1); `db.InsertPaymentEvent`, `db.GetPaymentEventByToken`, `db.PaymentEvent` (Task 2); `writeJSON`, `*server`, `http.ResponseWriter`
- Produces (used by Task 4, and by the developer's server at runtime):
  - Route `POST /api/webhooks/payment` → `s.handlePaymentWebhook`
  - Request headers: `X-Signature` = `hex(HMAC-SHA256(PAYMENT_WEBHOOK_SECRET, rawBody))`, `X-Sent-At` = RFC3339 (within ±5 min of server clock)
  - Request body (JSON, ≤ 1 MB): `{"purchaseToken": string, "uid": string, "email": string?, "amount": int64?, "amountUsd": float64?, "itemId": string, "serverId": int?, "paidAt": RFC3339 string, "test": bool?}`
  - Responses (spec §5.1 table): 200 `{"status":"stored"}` | 200 `{"status":"duplicate"}` | 400 `{"error":…}` | 401 | 403 | 413 | 503
  - Validation order: body size → signature (constant-time, 401; unset secret → 503) → `X-Sent-At` (403) → JSON decode (400) → field checks (400) → amount resolution (400 `{"error":"unknown itemId; send amount or add price"}` when `ErrUnresolvable`)
  - Field checks: `purchaseToken`, `uid`, `itemId` non-empty (purchaseToken ≤ 512, uid ≤ 64, itemId ≤ 256, email ≤ 254); `amount` > 0 when present; `amountUsd` > 0 when present; `paidAt` parses as RFC3339; if `amount` absent and `amountUsd` present → `USDToToman`; if that returns `ok=false` → 400 `{"error":"USD rate not configured"}`
  - On `stored=false`: fetch `GetPaymentEventByToken`; if stored `game_uid`, `amount`, or `item_id` differ from the incoming payload → `log.Printf("webhook: duplicate purchase_token %q with different data: stored(uid=%s amount=%d item=%s) incoming(uid=%s amount=%d item=%s)", …)`; reply `duplicate` either way

- [ ] **Step 1: Write the failing tests** in `internal/api/webhook_test.go`

Helper: `signedReq(t, secret, body []byte) *http.Request` — builds the POST with `X-Signature` (hex HMAC) and `X-Sent-At` = now, via `crypto/hmac`; `newTestServer(t)` — `newServer(testPool(t), "")` (mirrors existing test helpers; skip when `DATABASE_URL` unset; `t.Setenv("PAYMENT_WEBHOOK_SECRET", "test-secret")`).

```go
func TestPaymentWebhookStoredAndDuplicate(t *testing.T) {
    // first POST -> 200 {"status":"stored"}; identical resend -> 200 {"status":"duplicate"}
    // body: {"purchaseToken":"<unique>","uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":now}
}

func TestPaymentWebhookBadSignature(t *testing.T) {
    // wrong secret -> 401; missing header -> 401
}

func TestPaymentWebhookStaleTimestamp(t *testing.T) {
    // X-Sent-At 10 minutes ago -> 403
}

func TestPaymentWebhookMissingFields(t *testing.T) {
    // no purchaseToken -> 400; no uid -> 400; no itemId -> 400
}

func TestPaymentWebhookUnresolvableAmount(t *testing.T) {
    // itemId "com.leme.coe.unknown.item", no amount -> 400 with error "unknown itemId; send amount or add price"
}

func TestPaymentWebhookUsdNoRate(t *testing.T) {
    // amountUsd 2.99, no amount, YALDA_USD_RATE unset -> 400 "USD rate not configured"
}

func TestPaymentWebhookUsdConversion(t *testing.T) {
    // t.Setenv("YALDA_USD_RATE","100000"); amountUsd 2.99, itemId known -> 200 stored;
    // db row amount == 299000, flagged == true (item mismatch: 2.99*100000 != 35000)
}

func TestPaymentWebhookBodyTooLarge(t *testing.T) {
    // body of 1 MB + 1 byte -> 413
}

func TestPaymentWebhookDuplicateWithDifferentData(t *testing.T) {
    // store event (uid A, amount 35000); resend same token with amount 99999 ->
    // 200 duplicate, stored row unchanged (amount still 35000)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/api/ -run PaymentWebhook`
Expected: FAIL (route/type undefined)

- [ ] **Step 3: Implement `internal/api/webhook.go` + wire `api.go`**

Add to `server`: `prices pricing.PriceList` (field). In `newServer`, `p, err := pricing.NewPriceList()`; on error `log.Printf` and keep the zero `PriceList` (empty map → every itemId-only event 400s; the server still runs). Route in `routes()`: `mux.HandleFunc("POST /api/webhooks/payment", s.handlePaymentWebhook)`. Handler per the Interfaces block; read body with `io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20+1))` — length > 1MB → 413 before decoding; HMAC via `hex.DecodeString(X-Signature)` + `hmac.Equal`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/api/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/api/webhook.go internal/api/webhook_test.go internal/api/api.go
git commit -m "feat: signed idempotent payment webhook endpoint

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

---

### Task 4: Webhook — batch backfill endpoint

**Files:**
- Modify: `community/internal/api/webhook.go`
- Test: `community/internal/api/webhook_test.go`

**Interfaces:**
- Consumes: everything from Task 3 (same validation helpers; refactor the per-event validate+resolve+insert into `func (s *server) ingestEvent(ctx context.Context, we *webhookEvent, raw json.RawMessage) (status string, err error)` returning `"stored"`, `"duplicate"`, or a validation error — used by both handlers)
- Produces: Route `POST /api/webhooks/payment/batch` → `s.handlePaymentBatch`
  - Same signature + timestamp headers; body `{"events":[...]}`; > 1,000 events or > 2 MB → 400; response always 200 with `{"stored":n,"duplicates":n,"errors":[{"purchaseToken":...,"error":...}]}`; one bad event never blocks the rest; a 401/403 still short-circuits the whole batch (auth failures are not per-event)

- [ ] **Step 1: Write the failing tests**

```go
func TestPaymentBatchMixed(t *testing.T) {
    // events: [valid new, repeat of the valid one, unknown item no amount, missing uid]
    // -> 200 {"stored":1,"duplicates":1,"errors":[2 entries with the matching tokens/messages]}
}

func TestPaymentBatchTooLarge(t *testing.T) {
    // 1001 events -> 400
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/api/ -run PaymentBatch`
Expected: FAIL

- [ ] **Step 3: Implement `handlePaymentBatch`**

Refactor Task 3's single-event logic into `ingestEvent` (same file) and have both handlers call it. Batch body cap: 2 MB via `MaxBytesReader`, events cap 1000 checked before ingest; per-event errors collected as `{"purchaseToken","error"}`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/api/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/api/webhook.go internal/api/webhook_test.go
git commit -m "feat: batch payment webhook endpoint for backfill

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

---

### Task 5: Yalda read API

**Files:**
- Create: `community/internal/api/yalda.go`
- Modify: `community/internal/api/api.go` (route)
- Test: `community/internal/api/yalda_test.go`

**Interfaces:**
- Consumes: `requireUser`, `sessionEmail`, `writeJSON` (existing); `db.GetUserByEmail`, `db.PaymentTotals`, `db.ListPaymentEvents`, `db.DailyTotal` (Task 2)
- Produces: Route `GET /api/yalda/purchases` behind `s.requireUser`; response shape (spec §8):

```json
{"windowTotal": 1234000, "todayTotal": 199000,
 "dailyTotals": [{"date": "2026-12-06", "total": 500000}],
 "events": [{"purchaseToken": "...", "amount": 199000, "itemId": "...", "paidAt": "...", "serverId": 5}]}
```

- Behavior: 401 when no session; 503 when pool nil; user with empty `game_uid` → 200 with zeros and empty arrays (page shows "no account linked", not an error); window = `YALDA_WINDOW_START`/`YALDA_WINDOW_END` env parsed once at handler construction (`time.Parse(time.RFC3339)`, unset/invalid → start `time.Unix(0,0)`, end `time.Now().Add(24*365*time.Hour)` = all-time); `events` capped at 500 newest-first; totals exclude `test=true`.

- [ ] **Step 1: Write the failing tests** (helpers: seed a user via `db.UpsertUser` with a fixed email + `game_uid`; make a session cookie by signing with `auth.SignUserToken(email)` — `os.Setenv("ADMIN_JWT_SECRET", "test-secret")` so signing works)

```go
func TestYaldaPurchasesRequiresSession(t *testing.T) {
    // no cookie -> 401
}

func TestYaldaPurchasesNoGameUID(t *testing.T) {
    // session for a user with game_uid "" -> 200 windowTotal=0 dailyTotals=[] events=[]
}

func TestYaldaPurchasesTotalsAndEvents(t *testing.T) {
    // seed 3 events for uid "38818255" (amounts 100000, 200000, 300000, one test=true)
    // session user mapped to that uid -> windowTotal=600000, todayTotal matches,
    // events has 2 entries newest-first (test event absent)
}

func TestYaldaPurchasesWindowFilter(t *testing.T) {
    // t.Setenv("YALDA_WINDOW_START", "2026-12-05T00:00:00+03:30");
    // an event paid_at 2026-12-01 is excluded from windowTotal and events
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/api/ -run Yalda`
Expected: FAIL

- [ ] **Step 3: Implement `internal/api/yalda.go` + route**

Route: `mux.HandleFunc("GET /api/yalda/purchases", s.requireUser(s.handleYaldaPurchases))`. Handler: `sessionEmail` → `db.GetUserByEmail` → `db.PaymentTotals` + `db.ListPaymentEvents` with the window from env; build the DTO exactly as above (`paidAt` serialized as RFC3339).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/api/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/api/yalda.go internal/api/yalda_test.go internal/api/api.go
git commit -m "feat: session-authenticated yalda purchases read API

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

---

### Task 6: Developer contract doc + full test pass

**Files:**
- Create: `docs/yalda-webhook-contract.md`
- (no code changes)

**Interfaces:**
- Consumes: the finalized behavior of Tasks 3–4
- Produces: a shareable one-page contract the user can send to the developer (spec §4 + §5 verbatim: endpoint URL `https://api.venedikgames.com/api/webhooks/payment` (+`/batch`), headers table, JSON field table incl. `amount` in Toman + `amountUsd`, the 7 amount-resolution rules, response codes table, retry-on-non-2xx rule, stop-on-`duplicate` rule, daily batch backfill rule)

- [ ] **Step 1: Write `docs/yalda-webhook-contract.md`**

Copy spec §4 and §5 (single + batch, headers, fields, resolution rules, response codes) into a standalone doc with the concrete endpoint URLs, no internal implementation detail.

- [ ] **Step 2: Run the full test suite**

Run: `go test ./...`
Expected: PASS (DB-backed tests skip when `DATABASE_URL` unset)

- [ ] **Step 3: Commit**

```bash
git add docs/yalda-webhook-contract.md docs/superpowers/specs/2026-12-07-yalda-payment-webhook-design.md
git commit -m "docs: developer-facing webhook contract for the yalda event

Co-Authored-By: Claude Code <noreply@anthropic.com>"
```

- [ ] **Step 4: Stop — do not push.** Push to `main` = auto prod deploy. The user decides when to push (after SRE sets the env vars).
