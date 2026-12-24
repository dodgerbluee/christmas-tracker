CREATE TABLE IF NOT EXISTS users (
 id INTEGER PRIMARY KEY,
 username TEXT NOT NULL UNIQUE COLLATE NOCASE,
 password TEXT
);
CREATE TABLE IF NOT EXISTS identities (
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY (issuer, subject)
);
CREATE TABLE IF NOT EXISTS sessions (
 token TEXT PRIMARY KEY,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 expires INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS groups (
 id INTEGER PRIMARY KEY,
 owner INTEGER NOT NULL REFERENCES users(id),
 name TEXT NOT NULL COLLATE NOCASE,
 UNIQUE (owner, name),
 UNIQUE (id, owner)
);
CREATE TABLE IF NOT EXISTS lists (
 id INTEGER PRIMARY KEY,
 group_id INTEGER NOT NULL,
 owner INTEGER NOT NULL,
 year INTEGER NOT NULL CHECK (year BETWEEN 1900 AND 9999),
 UNIQUE (group_id, year),
 UNIQUE (id, owner),
 FOREIGN KEY (group_id, owner) REFERENCES groups(id, owner)
);
CREATE TABLE IF NOT EXISTS recipients (
 id INTEGER PRIMARY KEY,
 owner INTEGER NOT NULL REFERENCES users(id),
 name TEXT NOT NULL COLLATE NOCASE,
 UNIQUE (owner, name),
 UNIQUE (id, owner)
);
CREATE TABLE IF NOT EXISTS gifts (
 id INTEGER PRIMARY KEY,
 list_id INTEGER NOT NULL,
 owner INTEGER NOT NULL,
 recipient_id INTEGER NOT NULL,
 name TEXT NOT NULL,
 price_cents INTEGER CHECK (price_cents >= 0),
 status TEXT NOT NULL CHECK (status IN ('Idea', 'Purchased', 'Received', 'Wrapped', 'Unspecified')),
 giver TEXT NOT NULL DEFAULT '',
 category TEXT NOT NULL DEFAULT '',
 notes TEXT NOT NULL DEFAULT '',
 gift_number TEXT NOT NULL DEFAULT '',
 source TEXT,
 UNIQUE (list_id, source),
 FOREIGN KEY (list_id, owner) REFERENCES lists(id, owner) ON DELETE CASCADE,
 FOREIGN KEY (recipient_id, owner) REFERENCES recipients(id, owner)
);
CREATE TABLE IF NOT EXISTS shares (
 list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 role TEXT NOT NULL CHECK (role IN ('viewer', 'editor')),
 PRIMARY KEY (list_id, user_id)
);
CREATE TABLE IF NOT EXISTS instance_admin (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 user_id INTEGER NOT NULL REFERENCES users(id)
);
CREATE TABLE IF NOT EXISTS login_settings (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 revision INTEGER NOT NULL DEFAULT 1,
 password_enabled INTEGER NOT NULL DEFAULT 1,
 oidc_enabled INTEGER NOT NULL DEFAULT 0,
 auto_register INTEGER NOT NULL DEFAULT 1,
 provider_name TEXT NOT NULL DEFAULT 'authentik',
 issuer TEXT NOT NULL DEFAULT '',
 client_id TEXT NOT NULL DEFAULT '',
 client_secret TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS recipient_order (
 list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
 recipient_id INTEGER NOT NULL REFERENCES recipients(id) ON DELETE CASCADE,
 position INTEGER NOT NULL,
 PRIMARY KEY (list_id, recipient_id)
);
CREATE TABLE IF NOT EXISTS gift_order (
 gift_id INTEGER PRIMARY KEY REFERENCES gifts(id) ON DELETE CASCADE,
 position INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS clear_gift_order_on_recipient_change
AFTER UPDATE OF recipient_id ON gifts
WHEN OLD.recipient_id <> NEW.recipient_id
BEGIN
 DELETE FROM gift_order WHERE gift_id = NEW.id;
END;
CREATE TABLE IF NOT EXISTS account_preferences (
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 theme TEXT CHECK (theme IN ('system','light','dark')),
 avatar BLOB
);
CREATE TABLE IF NOT EXISTS account_sales_tax (
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 zip TEXT NOT NULL DEFAULT '',
 rate_ppm INTEGER CHECK (rate_ppm BETWEEN 0 AND 1000000)
);
CREATE TABLE IF NOT EXISTS gift_flags (
 gift_id INTEGER PRIMARY KEY REFERENCES gifts(id) ON DELETE CASCADE,
 wish_list INTEGER NOT NULL DEFAULT 0,
 split_count INTEGER NOT NULL DEFAULT 0 CHECK (split_count = 0 OR split_count >= 2)
);
CREATE TRIGGER IF NOT EXISTS clear_gift_order_on_list_change
AFTER UPDATE OF list_id ON gifts
WHEN OLD.list_id <> NEW.list_id
BEGIN
 DELETE FROM gift_order WHERE gift_id = NEW.id;
END;
CREATE TABLE IF NOT EXISTS blocked_oidc_identities (
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 PRIMARY KEY (issuer, subject)
);
CREATE TABLE IF NOT EXISTS blocked_oidc_usernames (
 username TEXT PRIMARY KEY COLLATE NOCASE
);

-- Items keep their existing prices, statuses, split flags and identities.
CREATE TABLE IF NOT EXISTS gift_bundles (
 gift_id INTEGER PRIMARY KEY REFERENCES gifts(id) ON DELETE CASCADE,
 bundle_id INTEGER NOT NULL CHECK (bundle_id > 0)
);
CREATE INDEX IF NOT EXISTS bundle_members ON gift_bundles(bundle_id);
CREATE TRIGGER IF NOT EXISTS detach_moved_gift
AFTER UPDATE OF recipient_id, list_id ON gifts
WHEN OLD.recipient_id <> NEW.recipient_id OR OLD.list_id <> NEW.list_id
BEGIN
 DELETE FROM gift_bundles WHERE gift_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS dissolve_single_item_bundle
AFTER DELETE ON gift_bundles
WHEN (SELECT count(*) FROM gift_bundles WHERE bundle_id=OLD.bundle_id)=1
BEGIN
 DELETE FROM gift_bundles WHERE bundle_id=OLD.bundle_id;
END;

CREATE TABLE IF NOT EXISTS checklist_tasks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 owner INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 name TEXT NOT NULL,
 start_year INTEGER NOT NULL CHECK (start_year BETWEEN 1900 AND 9999),
 yearly INTEGER NOT NULL CHECK (yearly IN (0,1)),
 last_year INTEGER
);
CREATE INDEX IF NOT EXISTS checklist_owner ON checklist_tasks(owner, start_year);
CREATE TABLE IF NOT EXISTS checklist_completions (
 task_id INTEGER NOT NULL REFERENCES checklist_tasks(id) ON DELETE CASCADE,
 year INTEGER NOT NULL CHECK (year BETWEEN 1900 AND 9999),
 PRIMARY KEY (task_id, year)
);

CREATE TABLE IF NOT EXISTS gift_history (
 id INTEGER PRIMARY KEY,
 list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
 actor TEXT NOT NULL,
 action TEXT NOT NULL,
 recipient TEXT NOT NULL,
 items TEXT NOT NULL,
 created INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS history_by_list ON gift_history(list_id,id);
