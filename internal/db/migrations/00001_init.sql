-- +goose Up

CREATE TABLE app_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'user',
  locale TEXT NOT NULL DEFAULT 'zh-Hant',
  email_verified INTEGER NOT NULL DEFAULT 0,
  light_remaining INTEGER NOT NULL DEFAULT 3,
  totp_secret TEXT,
  totp_enabled INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE sessions (
  token TEXT PRIMARY KEY,
  data BLOB NOT NULL,
  expiry INTEGER NOT NULL
);
CREATE INDEX sessions_expiry ON sessions(expiry);

CREATE TABLE email_tokens (
  token TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  purpose TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT
);

CREATE TABLE entitlements (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  sku TEXT NOT NULL,
  state TEXT NOT NULL,
  paid_at TEXT,
  window_end TEXT,
  deep_remaining INTEGER NOT NULL DEFAULT 0,
  weekly_remaining INTEGER NOT NULL DEFAULT 0,
  correction_used INTEGER NOT NULL DEFAULT 0,
  compare_count INTEGER NOT NULL DEFAULT 0,
  joint_deep_rounds INTEGER NOT NULL DEFAULT 0,
  version_sig TEXT NOT NULL DEFAULT '',
  chart_id TEXT,
  scenario TEXT,
  amount_cents INTEGER NOT NULL DEFAULT 0,
  currency TEXT NOT NULL DEFAULT 'usd',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX entitlements_user ON entitlements(user_id, created_at);

CREATE TABLE payment_intents (
  id TEXT PRIMARY KEY,
  entitlement_id TEXT NOT NULL REFERENCES entitlements(id),
  provider TEXT NOT NULL,
  provider_ref TEXT NOT NULL UNIQUE,
  amount_cents INTEGER NOT NULL,
  currency TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE payment_events (
  id TEXT PRIMARY KEY,
  provider_ref TEXT NOT NULL,
  event_key TEXT NOT NULL UNIQUE,
  payload TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE quota_reservations (
  id TEXT PRIMARY KEY,
  entitlement_id TEXT NOT NULL REFERENCES entitlements(id),
  user_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  units INTEGER NOT NULL,
  state TEXT NOT NULL,
  job_id TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX quota_reservations_ent ON quota_reservations(entitlement_id, state);

CREATE TABLE charts (
  id TEXT PRIMARY KEY,
  user_id TEXT,
  entitlement_id TEXT,
  role TEXT NOT NULL,
  birth_key_hmac TEXT NOT NULL,
  engine_input TEXT NOT NULL,
  normalization TEXT NOT NULL,
  chart_packet TEXT NOT NULL,
  version_sig TEXT NOT NULL,
  superseded_by TEXT,
  created_at TEXT NOT NULL
);
CREATE INDEX charts_user ON charts(user_id, created_at);

CREATE TABLE jobs (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  state TEXT NOT NULL,
  run_at TEXT NOT NULL,
  payload TEXT NOT NULL,
  result TEXT,
  locked_by TEXT,
  lease_until TEXT,
  fencing INTEGER NOT NULL DEFAULT 0,
  attempts INTEGER NOT NULL DEFAULT 0,
  max_attempts INTEGER NOT NULL DEFAULT 5,
  last_error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX jobs_claim ON jobs(state, run_at, id);

CREATE TABLE reports (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  entitlement_id TEXT NOT NULL,
  chart_id TEXT NOT NULL,
  scenario TEXT NOT NULL,
  locale TEXT NOT NULL,
  body TEXT NOT NULL,
  claims TEXT NOT NULL,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE asks (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  chart_id TEXT,
  entitlement_id TEXT,
  kind TEXT NOT NULL,
  week_key TEXT,
  question TEXT NOT NULL,
  answer TEXT NOT NULL,
  claims TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE memories (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  chart_id TEXT,
  item TEXT NOT NULL,
  layer TEXT NOT NULL,
  user_confirmed INTEGER NOT NULL DEFAULT 1,
  source_date TEXT NOT NULL,
  deleted_at TEXT
);

CREATE TABLE comparisons (
  id TEXT PRIMARY KEY,
  entitlement_id TEXT NOT NULL REFERENCES entitlements(id),
  base_chart_id TEXT NOT NULL,
  candidate_chart_id TEXT NOT NULL,
  diff TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE joint_workspaces (
  id TEXT PRIMARY KEY,
  buyer_user_id TEXT NOT NULL,
  entitlement_id TEXT,
  epoch INTEGER NOT NULL DEFAULT 1,
  state TEXT NOT NULL,
  free_points_used INTEGER NOT NULL DEFAULT 0,
  deep_rounds INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE joint_members (
  workspace_id TEXT NOT NULL REFERENCES joint_workspaces(id),
  user_id TEXT NOT NULL,
  chart_id TEXT,
  consented_at TEXT,
  role TEXT NOT NULL,
  PRIMARY KEY (workspace_id, user_id)
);

CREATE TABLE joint_invites (
  token TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES joint_workspaces(id),
  epoch INTEGER NOT NULL,
  expires_at TEXT NOT NULL,
  accepted_by TEXT
);

CREATE TABLE joint_points (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  epoch INTEGER NOT NULL,
  kind TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE objects (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  path TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  entitlement_id TEXT,
  report_id TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE short_links (
  token TEXT PRIMARY KEY,
  object_id TEXT,
  workspace_id TEXT,
  epoch INTEGER NOT NULL DEFAULT 1,
  user_id TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  revoked INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE audit_log (
  id TEXT PRIMARY KEY,
  actor_id TEXT,
  action TEXT NOT NULL,
  entity TEXT NOT NULL,
  entity_id TEXT NOT NULL,
  detail TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE creators (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  code TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL
);

CREATE TABLE attributions (
  id TEXT PRIMARY KEY,
  entitlement_id TEXT NOT NULL UNIQUE,
  creator_id TEXT,
  referral_user_id TEXT,
  touched_at TEXT NOT NULL,
  net_cents INTEGER NOT NULL DEFAULT 0,
  commission_cents INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE ref_touches (
  id TEXT PRIMARY KEY,
  session_key TEXT NOT NULL,
  creator_code TEXT NOT NULL,
  touched_at TEXT NOT NULL
);

CREATE TABLE knowledge_chunks (
  id TEXT PRIMARY KEY,
  source_id TEXT NOT NULL,
  license_ok INTEGER NOT NULL,
  term_ids TEXT NOT NULL,
  predicate TEXT,
  body TEXT NOT NULL,
  embedding_status TEXT NOT NULL DEFAULT 'pending',
  content_rev INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE knowledge_fts USING fts5(
  body,
  term_ids,
  content='knowledge_chunks',
  content_rowid='rowid',
  tokenize='trigram'
);

CREATE VIRTUAL TABLE knowledge_vec USING vec0(
  chunk_embedding float[32]
);

-- +goose StatementBegin
CREATE TRIGGER knowledge_chunks_ai AFTER INSERT ON knowledge_chunks BEGIN
  INSERT INTO knowledge_fts(rowid, body, term_ids) VALUES (new.rowid, new.body, new.term_ids);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER knowledge_chunks_ad AFTER DELETE ON knowledge_chunks BEGIN
  INSERT INTO knowledge_fts(knowledge_fts, rowid, body, term_ids) VALUES('delete', old.rowid, old.body, old.term_ids);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER knowledge_chunks_au AFTER UPDATE ON knowledge_chunks BEGIN
  INSERT INTO knowledge_fts(knowledge_fts, rowid, body, term_ids) VALUES('delete', old.rowid, old.body, old.term_ids);
  INSERT INTO knowledge_fts(rowid, body, term_ids) VALUES (new.rowid, new.body, new.term_ids);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS knowledge_chunks_au;
DROP TRIGGER IF EXISTS knowledge_chunks_ad;
DROP TRIGGER IF EXISTS knowledge_chunks_ai;
DROP TABLE IF EXISTS knowledge_vec;
DROP TABLE IF EXISTS knowledge_fts;
DROP TABLE IF EXISTS knowledge_chunks;
DROP TABLE IF EXISTS ref_touches;
DROP TABLE IF EXISTS attributions;
DROP TABLE IF EXISTS creators;
DROP TABLE IF EXISTS audit_log;
DROP TABLE IF EXISTS short_links;
DROP TABLE IF EXISTS objects;
DROP TABLE IF EXISTS joint_points;
DROP TABLE IF EXISTS joint_invites;
DROP TABLE IF EXISTS joint_members;
DROP TABLE IF EXISTS joint_workspaces;
DROP TABLE IF EXISTS comparisons;
DROP TABLE IF EXISTS memories;
DROP TABLE IF EXISTS asks;
DROP TABLE IF EXISTS reports;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS charts;
DROP TABLE IF EXISTS quota_reservations;
DROP TABLE IF EXISTS payment_events;
DROP TABLE IF EXISTS payment_intents;
DROP TABLE IF EXISTS entitlements;
DROP TABLE IF EXISTS email_tokens;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS app_meta;
