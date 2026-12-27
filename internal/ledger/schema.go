package ledger

// schema is applied on Open. Statements are idempotent so reopening an
// existing database is safe.
const schema = `
CREATE TABLE IF NOT EXISTS accounts (
	id             TEXT PRIMARY KEY,
	name           TEXT NOT NULL,
	currency       TEXT NOT NULL CHECK (length(currency) = 3),
	allow_negative INTEGER NOT NULL DEFAULT 0 CHECK (allow_negative IN (0, 1)),
	-- posted is a cached running balance, updated in the same database
	-- transaction as the entries it summarises. CheckInvariants verifies it.
	posted         INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS transactions (
	id          TEXT PRIMARY KEY,
	description TEXT NOT NULL,
	currency    TEXT NOT NULL,
	hold_id     TEXT,
	created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS entries (
	seq            INTEGER PRIMARY KEY AUTOINCREMENT,
	id             TEXT NOT NULL UNIQUE,
	transaction_id TEXT NOT NULL REFERENCES transactions (id),
	account_id     TEXT NOT NULL REFERENCES accounts (id),
	amount         INTEGER NOT NULL CHECK (amount <> 0),
	created_at     TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS entries_by_account ON entries (account_id, seq);
CREATE INDEX IF NOT EXISTS entries_by_transaction ON entries (transaction_id);

CREATE TABLE IF NOT EXISTS holds (
	id                     TEXT PRIMARY KEY,
	source_account_id      TEXT NOT NULL REFERENCES accounts (id),
	destination_account_id TEXT NOT NULL REFERENCES accounts (id),
	currency               TEXT NOT NULL,
	amount                 INTEGER NOT NULL CHECK (amount > 0),
	-- 'expired' is never stored: an active hold past expires_at is reported
	-- as expired, so expiry needs no background job.
	status                 TEXT NOT NULL CHECK (status IN ('active', 'captured', 'released')),
	expires_at             TEXT,
	captured_amount        INTEGER NOT NULL DEFAULT 0 CHECK (captured_amount >= 0 AND captured_amount <= amount),
	transaction_id         TEXT REFERENCES transactions (id),
	created_at             TEXT NOT NULL,
	updated_at             TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS holds_active_by_source ON holds (source_account_id) WHERE status = 'active';

-- Stored responses for Idempotency-Key. Kept indefinitely here; a
-- production system would prune rows older than its retry window.
CREATE TABLE IF NOT EXISTS idempotency_keys (
	key          TEXT PRIMARY KEY,
	fingerprint  TEXT NOT NULL,
	status       INTEGER NOT NULL,
	content_type TEXT NOT NULL,
	body         BLOB NOT NULL,
	created_at   TEXT NOT NULL
);

CREATE TRIGGER IF NOT EXISTS entries_no_update BEFORE UPDATE ON entries
BEGIN
	SELECT RAISE(ABORT, 'entries are append-only');
END;

CREATE TRIGGER IF NOT EXISTS entries_no_delete BEFORE DELETE ON entries
BEGIN
	SELECT RAISE(ABORT, 'entries are append-only');
END;
`
