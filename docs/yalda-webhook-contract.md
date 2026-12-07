# Yalda Event — Purchase Webhook Contract

**For:** the COE (Clash of Empires) developer team
**From:** venedikgames community backend
**Version:** 1.0 (2026-12-07)

The game's payment server sends every real purchase to the community backend.
This document is the complete contract: endpoints, request shape, and the
rules you must follow. Nothing else is required from your side — validation
against the Bazaar API stays yours; storage, totals, and the event logic stay
ours.

---

## 1. Your obligations (summary)

1. `POST` every purchase to the single-event endpoint (below) with the
   signature header.
2. **Retry** on any network failure, timeout, or non-2xx response, with
   exponential backoff. Keep a delivery log of `(purchaseToken, sent,
   outcome)`.
3. `purchaseToken` is the Bazaar purchase token — **unique per purchase,
   stable across retries**. It is the identity of the event.
4. `itemId` (SKU / product ID) must always be sent. `amount` (Toman,
   integer) should be sent whenever your system knows it.
5. On receiving `{"status":"duplicate"}` you must **stop retrying** that
   event.
6. Daily: send a **batch backfill** of anything your delivery log shows as
   unsent or unacknowledged. This is the safety net for lost events.
7. A `400` answer means "we cannot accept this event yet" (missing field,
   unknown itemId without an amount) — keep it in the retry queue; it is
   **not** a permanent failure. A `401`/`403` means "your signature or clock
   is wrong" — fix config and retry. A `503` means "we are down" — retry
   with backoff.

---

## 2. Single event — `POST https://api.venedikgames.com/api/webhooks/payment`

### Headers

| Header | Value |
|---|---|
| `Content-Type` | `application/json` |
| `X-Signature` | `hex(HMAC-SHA256(PAYMENT_WEBHOOK_SECRET, raw request body))` |
| `X-Sent-At` | RFC3339 send time (replay protection, ±5 minutes window) |

`PAYMENT_WEBHOOK_SECRET` is a shared secret string delivered to you
separately. The signature is computed over the **exact bytes** of the body —
sign before any whitespace changes; if the body changes, the signature
changes.

### Body (JSON)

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
| `email` | no | helps link purchases to website accounts |
| `amount` | no* | Toman, integer > 0; *at least one of `amount`/`amountUsd` is required unless `itemId` is in our price list |
| `amountUsd` | no* | only when your system has USD and not Toman; we convert with a fixed rate |
| `itemId` | yes | SKU / product ID — always sent |
| `serverId` | no | integer |
| `paidAt` | yes | RFC3339, the moment the user actually paid (your clock — kept as-is) |
| `test` | no | mark test/sandbox purchases; excluded from real aggregates |

### Amount resolution (what we store)

We store a single Toman `amount` per event. When you send an `amount` (or
`amountUsd`) and an `itemId`, we cross-check against our price list:

| # | You sent | Our price list | What we store |
|---|---|---|---|
| 1 | `amount` + `itemId` | itemId known, price matches | your amount, clean |
| 2 | `amount` + `itemId` | itemId known, price differs | **your amount**, flagged for review (both values kept for audit) |
| 3 | `amount` + `itemId` | itemId unknown | your amount, flagged for review |
| 4 | only `itemId` | itemId known | our list price, clean |
| 5 | only `itemId` | itemId unknown | **400** — the event stays in your retry queue until the price is added. Nothing is lost. |
| 6 | only `amount` | — | your amount, flagged for review |
| 7 | only `amountUsd` | — | `round(amountUsd × rate)`, flagged unless itemId is known and matches |

The price list is a **check, not a gate** — a real payment is never rejected
just because our list is incomplete, and a wrong price is never silently
accepted. When both `amount` and `amountUsd` are sent, `amount` wins.

### Responses

| Status | Body | Meaning |
|---|---|---|
| 200 | `{"status":"stored"}` | new event stored |
| 200 | `{"status":"duplicate"}` | same `purchaseToken` already stored — **stop retrying** |
| 400 | `{"error":"..."}` | malformed body / missing field / unresolvable amount — fix (or we add the price) and retry; **not** permanent |
| 401 | `{"error":"bad signature"}` | wrong secret or tampered body |
| 403 | `{"error":"..."}` | replay or clock skew beyond ±5 minutes |
| 413 | `{"error":"body too large"}` | body over 1 MB |
| 503 | `{"error":"database unavailable"}` | we are down — retry with backoff |

---

## 3. Batch backfill — `POST https://api.venedikgames.com/api/webhooks/payment/batch`

Same `X-Signature` and `X-Sent-At` headers, same event objects.

```json
{
  "events": [
    { "purchaseToken": "...", "uid": "...", "amount": 199000, "itemId": "...", "paidAt": "..." },
    { "...": "..." }
  ]
}
```

- Cap: **1,000 events per call**, body **2 MB** max.
- Each event is validated and stored independently; one bad event never
  blocks the rest.
- Success is always `200`:

```json
{
  "stored": 997,
  "duplicates": 3,
  "errors": [
    { "purchaseToken": "some-token", "error": "invalid uid" }
  ]
}
```

- `stored` = newly inserted, `duplicates` = already known (stop retrying
  those), `errors` = per-event failures with the reason — keep those in the
  queue and retry later.
- Whole-request failures answer **400** (fix and retry): more than 1,000
  events in one call (chunk the batch), body over 2 MB, a body without the
  `events` key, or malformed JSON.
- `401`/`403` still short-circuit the whole batch (that is a config problem
  on your side, not a per-event problem).

---

## 4. Endpoint URLs

| Purpose | URL |
|---|---|
| Single event | `POST https://api.venedikgames.com/api/webhooks/payment` |
| Daily batch backfill | `POST https://api.venedikgames.com/api/webhooks/payment/batch` |
