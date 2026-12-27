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

CREATE TRIGGER IF NOT EXISTS entries_no_update BEFORE UPDATE ON entries
BEGIN
	SELECT RAISE(ABORT, 'entries are append-only');
END;

CREATE TRIGGER IF NOT EXISTS entries_no_delete BEFORE DELETE ON entries
BEGIN
	SELECT RAISE(ABORT, 'entries are append-only');
END;
`
