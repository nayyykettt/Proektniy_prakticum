ALTER TABLE users ADD COLUMN oauth_identity TEXT;
CREATE UNIQUE INDEX users_oauth_identity ON users(oauth_identity);
