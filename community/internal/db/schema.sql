CREATE TABLE IF NOT EXISTS announcements (
    id BIGSERIAL PRIMARY KEY,
    source_id TEXT UNIQUE,            -- e.g. "newsdetail-2301"
    category TEXT NOT NULL DEFAULT 'notice',  -- 'notice' | 'activity'
    title_en TEXT NOT NULL DEFAULT '',
    title_fa TEXT NOT NULL DEFAULT '',
    summary_en TEXT NOT NULL DEFAULT '',
    summary_fa TEXT NOT NULL DEFAULT '',
    content_en TEXT NOT NULL DEFAULT '',
    content_fa TEXT NOT NULL DEFAULT '',
    source_url TEXT NOT NULL DEFAULT '',
    published_at TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'draft',   -- 'draft' | 'published'
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_announcements_status ON announcements(status);
CREATE INDEX IF NOT EXISTS idx_announcements_category ON announcements(category);

CREATE TABLE IF NOT EXISTS forum_threads (
    id BIGSERIAL PRIMARY KEY,
    author_name TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'general',
    pinned BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS forum_comments (
    id BIGSERIAL PRIMARY KEY,
    thread_id BIGINT NOT NULL REFERENCES forum_threads(id) ON DELETE CASCADE,
    author_name TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS admins (
    id BIGSERIAL PRIMARY KEY,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS users (
    id BIGSERIAL PRIMARY KEY,
    email TEXT UNIQUE NOT NULL,
    game_uid TEXT NOT NULL DEFAULT '',
    game_name TEXT NOT NULL DEFAULT '',
    castle_level INT NOT NULL DEFAULT 0,
    power BIGINT NOT NULL DEFAULT 0,
    server_id INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_login TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS otp_codes (
    id BIGSERIAL PRIMARY KEY,
    email TEXT NOT NULL,
    code_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    attempts INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_otp_codes_email ON otp_codes(email);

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

-- Yalda fire event (Dec 14-24, 2026). fire = total Toman of valid in-window
-- purchases, one number per user, mutated only by the API's transactional
-- helpers: midnight drops (lazy catch-up), claims (walk-down), and webhook
-- credits. last_drop_date is the last Iran calendar date whose midnight
-- drop has been applied (or scanned as a no-op).
CREATE TABLE IF NOT EXISTS yalda_fire (
    game_uid TEXT PRIMARY KEY,
    fire BIGINT NOT NULL DEFAULT 0,
    last_drop_date DATE NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Referral bindings (Yalda invite system): invitee account (email) ->
-- inviter game uid, first inviter wins (PK). accepted_at must predate the
-- qualifying purchase; rewarded_at = paid_at of the invitee's first
-- in-window non-test purchase at/after accepting (NULL = pending). Max 2
-- rewarded invites per inviter, enforced by the fire-row lock in WithFireTx.
CREATE TABLE IF NOT EXISTS yalda_ref_bindings (
    invitee_email TEXT PRIMARY KEY,
    inviter_uid TEXT NOT NULL,
    accepted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    rewarded_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_yalda_refs_inviter ON yalda_ref_bindings(inviter_uid);

-- Issued discount codes. status is 'issued' | 'used'; used is set by the
-- optional code-used feed for monitoring and never affects the fire logic.
CREATE TABLE IF NOT EXISTS yalda_codes (
    id BIGSERIAL PRIMARY KEY,
    game_uid TEXT NOT NULL,
    code TEXT NOT NULL UNIQUE,
    level INT NOT NULL,
    pct INT NOT NULL,
    cap BIGINT NOT NULL,
    usable_from TIMESTAMPTZ NOT NULL,
    expires TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL DEFAULT 'issued',
    claimed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_yalda_codes_uid ON yalda_codes(game_uid);
CREATE INDEX IF NOT EXISTS idx_yalda_codes_claimed ON yalda_codes(claimed_at);
