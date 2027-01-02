-- Existing identity associations may have been inferred from a display name.
-- Retain the links/history, but require explicit owner confirmation.
ALTER TABLE authors ADD COLUMN verified INTEGER NOT NULL DEFAULT 0 CHECK (verified IN (0,1));
ALTER TABLE authors ADD COLUMN verification_source TEXT NOT NULL DEFAULT '';
UPDATE authors SET verification_source='legacy';

-- Do not infer historical team membership before the first observation.
-- Keep retired IDs for immutable ledger attribution even after author merge.
CREATE TABLE team_membership_history (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    author_id INTEGER NOT NULL,
    from_ts INTEGER NOT NULL,
    to_ts INTEGER,
    CHECK(to_ts IS NULL OR to_ts >= from_ts)
);
CREATE UNIQUE INDEX idx_team_history_open ON team_membership_history(team_id,author_id) WHERE to_ts IS NULL;
CREATE INDEX idx_team_history_scope ON team_membership_history(team_id,from_ts,to_ts);
INSERT INTO team_membership_history(team_id,author_id,from_ts)
SELECT team_id,author_id,unixepoch() FROM team_members;
