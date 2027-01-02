-- Server-side revocation: no raw session cookie or signing secret is persisted.
CREATE TABLE user_sessions (
    token_hash TEXT PRIMARY KEY NOT NULL CHECK(length(token_hash)=64),
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
);
CREATE INDEX idx_user_sessions_user ON user_sessions(user_id);
CREATE INDEX idx_user_sessions_expiry ON user_sessions(expires_at);
