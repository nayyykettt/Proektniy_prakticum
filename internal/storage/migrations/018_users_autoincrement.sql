-- Номер удалённой учётной записи не должен перейти к новому пользователю:
-- подписанные сессии и сохранённые автономные данные содержат этот номер.
CREATE TABLE users_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    login TEXT NOT NULL UNIQUE COLLATE NOCASE,
    password_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    oauth_identity TEXT
);
INSERT INTO users_new (id, login, password_hash, created_at, oauth_identity)
SELECT id, login, password_hash, created_at, oauth_identity FROM users;
DROP TABLE users;
ALTER TABLE users_new RENAME TO users;
CREATE UNIQUE INDEX users_oauth_identity ON users(oauth_identity);
