// Yalda fire event state: one stored number per user (fire), walked down by
// midnight drops and claims, fed by webhook purchases. Every mutation and
// every read goes through WithFireTx, which keeps the row up to date with
// lazy midnight-drop catch-up inside the same transaction — there is no
// cron; an untouched user simply costs nothing.
//
// Fire math (spec: yalda_fire_logic.md):
//
//	level_of(fire) = highest level whose threshold <= fire
//	midnight drop   fire = threshold(level_of(fire) - 1)   (threshold(0)=0)
//	claim at L      issue code; fire = threshold(L - 1)
package db

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Iran time: fixed +03:30 (no DST since 2022). Fixed zone on purpose — the
// container has no tzdata and the event windows are hard-coded Iran dates.
var iranZone = time.FixedZone("+03:30", 3*3600+30*60)

// YaldaLevel is one row of the level table: threshold in Toman and the
// discount code parameters for that level.
type YaldaLevel struct {
	Threshold int64
	Pct       int64
	Cap       int64
}

// YaldaLevels is the event's level table, ascending.
var YaldaLevels = []YaldaLevel{
	{Threshold: 250000, Pct: 15, Cap: 100000},
	{Threshold: 750000, Pct: 20, Cap: 300000},
	{Threshold: 1750000, Pct: 30, Cap: 750000},
	{Threshold: 4000000, Pct: 40, Cap: 1600000},
}

// YaldaMaxLevel is the highest level; fire above its threshold stays there.
const YaldaMaxLevel = 4

// YaldaFireFull is the top threshold: a full bar that must warn before any
// further purchase.
const YaldaFireFull = 4000000

// YaldaClaimsPerDay is the claim cap, reset at every Iran midnight.
const YaldaClaimsPerDay = 5

// YaldaDropNights are the Iran calendar dates whose 00:00 runs the drop:
// nights of Dec 14 -> Dec 21. The last drop is Dec 21 00:00; Dec 22 00:00
// does NOT drop (grace freezes the fire).
func YaldaDropNights() (time.Time, time.Time) {
	return time.Date(2026, 12, 15, 0, 0, 0, 0, iranZone),
		time.Date(2026, 12, 21, 0, 0, 0, 0, iranZone)
}

// IranDate returns t's calendar date in Iran (00:00 Iran).
func IranDate(t time.Time) time.Time {
	y, m, d := t.In(iranZone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, iranZone)
}

// IranDayStart returns the start of t's Iran day (claims_today reset point).
func IranDayStart(t time.Time) time.Time { return IranDate(t) }

// YaldaLevelOf returns the highest level whose threshold <= fire, 0 when
// the fire is out. Fire above the top threshold stays at the top level.
func YaldaLevelOf(fire int64) int {
	lv := 0
	for i, l := range YaldaLevels {
		if fire >= l.Threshold {
			lv = i + 1
		}
	}
	return lv
}

// YaldaThresholdBelow returns threshold(level-1): the fire value a claim or
// midnight drop at the given level leaves behind. threshold(0) = 0.
func YaldaThresholdBelow(level int) int64 {
	if level <= 1 {
		return 0
	}
	return YaldaLevels[level-2].Threshold
}

// FireRow is one yalda_fire row.
type FireRow struct {
	GameUID      string
	Fire         int64
	LastDropDate time.Time // Iran calendar date through which drops ran
}

// YaldaCode is one yalda_codes row.
type YaldaCode struct {
	Code       string
	Level      int
	Pct        int64
	Cap        int64
	UsableFrom time.Time
	Expires    time.Time
	Status     string
	ClaimedAt  time.Time
}

// queryer is the slice of pgx satisfied by both *pgxpool.Pool and pgx.Tx.
type queryer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// YaldaFireErr values are returned by WithFireTx mutators to abort the
// transaction; the API layer maps them to friendly responses.
var (
	ErrYaldaNoLevel = errors.New("yalda: fire below level 1")
	ErrYaldaCap     = errors.New("yalda: daily claim cap reached")
)

// isDropNight reports whether the midnight at the START of date d runs the
// one-level drop (nights of Dec 14 -> Dec 21).
func isDropNight(d time.Time) bool {
	first, last := YaldaDropNights()
	return !d.Before(first) && !d.After(last)
}

// loadFireRow reads the fire row. ok=false when the row does not exist.
func loadFireRow(ctx context.Context, q queryer, gameUID string) (FireRow, bool, error) {
	var f FireRow
	err := q.QueryRow(ctx, `
		SELECT game_uid, fire, last_drop_date
		FROM yalda_fire
		WHERE game_uid = $1`, gameUID,
	).Scan(&f.GameUID, &f.Fire, &f.LastDropDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return FireRow{}, false, nil
	}
	if err != nil {
		return FireRow{}, false, fmt.Errorf("load yalda fire row: %w", err)
	}
	return f, true, nil
}

// replayFire rebuilds the fire from the full history as of `now`: purchase
// events and issued codes merged in chronological order, with the midnight
// drop applied at the start of each drop night. This is the exact backfill
// for users who bought before the yalda_fire table existed, and the exact
// recompute for webhook events that arrive after one or more midnights past
// their purchase time (a payment made Dec 15 and delivered Dec 18 must have
// been dropped at Dec 16, 17 and 18 00:00). Claims apply by their issued
// level: fire = threshold(level - 1), so the recorded codes are replayed
// verbatim, never re-litigated.
func replayFire(ctx context.Context, q queryer, gameUID string, windowStart, windowEnd, now time.Time) (int64, error) {
	evRows, err := q.Query(ctx, `
		SELECT amount, paid_at
		FROM payment_events
		WHERE game_uid = $1 AND test = false AND paid_at >= $2 AND paid_at < $3
		ORDER BY paid_at, id`,
		gameUID, windowStart, windowEnd,
	)
	if err != nil {
		return 0, fmt.Errorf("yalda replay events: %w", err)
	}
	defer evRows.Close()

	type op struct {
		at     time.Time
		amount int64 // +amount for purchases
		level  int   // >0 for claims (issued level)
		ref    bool  // referral reward: +1 level
	}
	var ops []op
	for evRows.Next() {
		var amount int64
		var paidAt time.Time
		if err := evRows.Scan(&amount, &paidAt); err != nil {
			return 0, fmt.Errorf("scan yalda replay event: %w", err)
		}
		ops = append(ops, op{at: paidAt, amount: amount})
	}
	if err := evRows.Err(); err != nil {
		return 0, fmt.Errorf("iterate yalda replay events: %w", err)
	}

	codeRows, err := q.Query(ctx, `
		SELECT level, claimed_at
		FROM yalda_codes
		WHERE game_uid = $1
		ORDER BY claimed_at, id`,
		gameUID,
	)
	if err != nil {
		return 0, fmt.Errorf("yalda replay codes: %w", err)
	}
	for codeRows.Next() {
		var level int
		var claimedAt time.Time
		if err := codeRows.Scan(&level, &claimedAt); err != nil {
			codeRows.Close()
			return 0, fmt.Errorf("scan yalda replay code: %w", err)
		}
		ops = append(ops, op{at: claimedAt, level: level})
	}
	codeRows.Close()
	if err := codeRows.Err(); err != nil {
		return 0, fmt.Errorf("iterate yalda replay codes: %w", err)
	}

	// Rewarded referrals: each is a +1-level op at the invitee's qualifying
	// purchase time (see yalda_ref.go). Capped at the top level, where it is
	// consumed but invisible.
	refRows, err := q.Query(ctx, `
		SELECT rewarded_at
		FROM yalda_ref_bindings
		WHERE inviter_uid = $1 AND rewarded_at IS NOT NULL
		ORDER BY rewarded_at, invitee_email`,
		gameUID,
	)
	if err != nil {
		return 0, fmt.Errorf("yalda replay refs: %w", err)
	}
	for refRows.Next() {
		var rewardedAt time.Time
		if err := refRows.Scan(&rewardedAt); err != nil {
			refRows.Close()
			return 0, fmt.Errorf("scan yalda replay ref: %w", err)
		}
		ops = append(ops, op{at: rewardedAt, ref: true})
	}
	refRows.Close()
	if err := refRows.Err(); err != nil {
		return 0, fmt.Errorf("iterate yalda replay refs: %w", err)
	}

	// Merge by timestamp: stable sort keeps the appended order (purchases,
	// claims, referral rewards) for ops sharing a timestamp, then walk the
	// days, dropping at each drop-night boundary before the day's ops.
	sort.SliceStable(ops, func(i, j int) bool { return ops[i].at.Before(ops[j].at) })

	start := IranDate(windowStart)
	end := IranDate(now)
	if end.Before(start) {
		end = start
	}
	fire := int64(0)
	idx := 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if isDropNight(d) {
			fire = YaldaThresholdBelow(YaldaLevelOf(fire))
		}
		next := d.AddDate(0, 0, 1)
		for idx < len(ops) && ops[idx].at.Before(next) {
			if ops[idx].ref {
				lv := YaldaLevelOf(fire) + 1
				if lv > YaldaMaxLevel {
					lv = YaldaMaxLevel
				}
				fire = YaldaLevels[lv-1].Threshold
			} else if ops[idx].level > 0 {
				fire = YaldaThresholdBelow(ops[idx].level)
			} else {
				fire += ops[idx].amount
			}
			idx++
		}
	}
	return fire, nil
}

// ReplayFire recomputes the exact fire from full history as of now. Used by
// the webhook path when an event arrives after one or more midnights past
// its purchase time: the increment would have skipped the drops that
// happened in between, so the fire is rebuilt instead.
func ReplayFire(ctx context.Context, q queryer, gameUID string, windowStart, windowEnd, now time.Time) (int64, error) {
	return replayFire(ctx, q, gameUID, windowStart, windowEnd, now)
}

// ensureFireRowTx makes sure the row exists inside the transaction: on
// first-ever access it replays the user's purchase history with drops up to
// now (exact), then inserts. Returns the row and whether this call created
// it. The created flag matters to the webhook path: a fresh row's replay
// already includes the event being ingested (it is visible in the same
// transaction), so the amount must not be added again.
func ensureFireRowTx(ctx context.Context, tx pgx.Tx, gameUID string, windowStart, windowEnd, now time.Time) (FireRow, bool, error) {
	f, ok, err := loadFireRow(ctx, tx, gameUID)
	if err != nil {
		return FireRow{}, false, err
	}
	if ok {
		// The row predates this transaction: the replay that could have
		// included an in-flight event never ran, so the caller may credit
		// on top of the stored value.
		return f, false, nil
	}
	fire, err := replayFire(ctx, tx, gameUID, windowStart, windowEnd, now)
	if err != nil {
		return FireRow{}, false, err
	}
	lastDrop := IranDate(now)
	if windowFirst := IranDate(windowStart); lastDrop.Before(windowFirst) {
		lastDrop = windowFirst
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO yalda_fire (game_uid, fire, last_drop_date)
		VALUES ($1, $2, $3)
		ON CONFLICT (game_uid) DO NOTHING`,
		gameUID, fire, lastDrop,
	)
	if err != nil {
		return FireRow{}, false, fmt.Errorf("insert yalda fire row: %w", err)
	}
	// Re-select: a concurrent transaction may have won the insert (same
	// replay result, so either row is correct).
	return loadFireRow(ctx, tx, gameUID)
}

// catchUpDrops advances the row through every Iran midnight since
// last_drop_date, applying the one-level drop on drop nights. During grace
// the marker still advances (so the scan is not repeated) but the fire is
// frozen. Returns whether anything changed.
func catchUpDrops(f *FireRow, now time.Time) bool {
	changed := false
	today := IranDate(now)
	d := IranDate(f.LastDropDate).AddDate(0, 0, 1)
	for !d.After(today) {
		if isDropNight(d) && f.Fire > 0 {
			f.Fire = YaldaThresholdBelow(YaldaLevelOf(f.Fire))
			changed = true
		}
		d = d.AddDate(0, 0, 1)
	}
	if d.After(f.LastDropDate) {
		f.LastDropDate = today
		changed = true
	}
	return changed
}

// WithFireTx runs mutate against the user's locked fire row in one
// transaction: the row is ensured (replay backfill on first access),
// brought up to date with midnight drops, mutated, persisted, and returned.
// Before the drops, pending referral rewards are resolved under the row
// lock (see applyPendingRefRewards); a newly applied reward has a timestamp
// in the past, so the only exact way forward is a full chronological
// replay, which replaces the drop catch-up for that call. mutate receives
// the transaction (for code inserts / claim counts), the row pointer, and
// whether this transaction created the row; it returns whether it changed
// the fire. Aborting with one of the ErrYalda* sentinels propagates it; the
// fire is not written.
func WithFireTx(ctx context.Context, pool *pgxpool.Pool, gameUID string, windowStart, windowEnd, now time.Time,
	mutate func(tx pgx.Tx, f *FireRow, created bool) (bool, error)) (FireRow, error) {

	tx, err := pool.Begin(ctx)
	if err != nil {
		return FireRow{}, fmt.Errorf("yalda tx begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	f, created, err := ensureFireRowTx(ctx, tx, gameUID, windowStart, windowEnd, now)
	if err != nil {
		return FireRow{}, err
	}
	f, ok, err := loadFireRowForUpdate(ctx, tx, gameUID)
	if err != nil {
		return FireRow{}, err
	}
	if !ok { // impossible after ensure, but never run on a nil row
		return FireRow{}, fmt.Errorf("yalda fire row vanished for %q", gameUID)
	}

	changed := false
	nRef, err := applyPendingRefRewards(ctx, tx, gameUID, windowStart, windowEnd)
	if err != nil {
		return FireRow{}, err
	}
	if nRef > 0 {
		fire, err := replayFire(ctx, tx, gameUID, windowStart, windowEnd, now)
		if err != nil {
			return FireRow{}, err
		}
		f.Fire = fire
		f.LastDropDate = IranDate(now)
		changed = true
	} else {
		changed = catchUpDrops(&f, now)
	}
	mutated, err := mutate(tx, &f, created)
	if err != nil {
		return FireRow{}, err
	}

	if changed || mutated {
		_, err = tx.Exec(ctx, `
			UPDATE yalda_fire SET fire = $2, last_drop_date = $3, updated_at = now()
			WHERE game_uid = $1`,
			f.GameUID, f.Fire, f.LastDropDate,
		)
		if err != nil {
			return FireRow{}, fmt.Errorf("update yalda fire: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return FireRow{}, fmt.Errorf("yalda tx commit: %w", err)
	}
	return f, nil
}

// loadFireRowForUpdate locks the fire row inside a transaction. Concurrent
// claims and webhook credits serialize here.
func loadFireRowForUpdate(ctx context.Context, tx pgx.Tx, gameUID string) (FireRow, bool, error) {
	var f FireRow
	err := tx.QueryRow(ctx, `
		SELECT game_uid, fire, last_drop_date
		FROM yalda_fire
		WHERE game_uid = $1
		FOR UPDATE`, gameUID,
	).Scan(&f.GameUID, &f.Fire, &f.LastDropDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return FireRow{}, false, nil
	}
	if err != nil {
		return FireRow{}, false, fmt.Errorf("lock yalda fire row: %w", err)
	}
	return f, true, nil
}

// CountClaimsOnDay returns the number of codes issued on the Iran day that
// starts at dayStart.
func CountClaimsOnDay(ctx context.Context, q queryer, gameUID string, dayStart time.Time) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM yalda_codes
		WHERE game_uid = $1 AND claimed_at >= $2 AND claimed_at < $3`,
		gameUID, dayStart, dayStart.Add(24*time.Hour),
	).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count yalda claims: %w", err)
	}
	return n, nil
}

// InsertYaldaCode stores one issued code.
func InsertYaldaCode(ctx context.Context, q queryer, gameUID, code string, level int, l YaldaLevel, usableFrom, expires, now time.Time) error {
	_, err := q.Exec(ctx, `
		INSERT INTO yalda_codes (game_uid, code, level, pct, cap, usable_from, expires, status, claimed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'issued', $8)`,
		gameUID, code, level, l.Pct, l.Cap, usableFrom, expires, now,
	)
	if err != nil {
		return fmt.Errorf("insert yalda code: %w", err)
	}
	return nil
}

// ListYaldaCodes returns the user's codes, newest claim first.
func ListYaldaCodes(ctx context.Context, q queryer, gameUID string) ([]YaldaCode, error) {
	rows, err := q.Query(ctx, `
		SELECT code, level, pct, cap, usable_from, expires, status, claimed_at
		FROM yalda_codes
		WHERE game_uid = $1
		ORDER BY claimed_at DESC, id DESC`,
		gameUID,
	)
	if err != nil {
		return nil, fmt.Errorf("list yalda codes: %w", err)
	}
	defer rows.Close()

	var out []YaldaCode
	for rows.Next() {
		var c YaldaCode
		if err := rows.Scan(&c.Code, &c.Level, &c.Pct, &c.Cap, &c.UsableFrom, &c.Expires, &c.Status, &c.ClaimedAt); err != nil {
			return nil, fmt.Errorf("scan yalda code: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate yalda codes: %w", err)
	}
	return out, nil
}
