CREATE TABLE score_policy_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    effective_at INTEGER NOT NULL,
    payload TEXT NOT NULL,
    UNIQUE(project_id,id)
);
CREATE INDEX idx_score_policy_project ON score_policy_versions(project_id,id DESC);

CREATE TABLE score_results (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    result_key TEXT NOT NULL,
    budget INTEGER NOT NULL CHECK(budget >= 0),
    PRIMARY KEY(project_id,result_key)
);
CREATE TABLE score_result_prs (
    project_id INTEGER NOT NULL,
    result_key TEXT NOT NULL,
    iid INTEGER NOT NULL CHECK(iid>0),
    PRIMARY KEY(project_id,iid),
    FOREIGN KEY(project_id,result_key) REFERENCES score_results(project_id,result_key) ON DELETE CASCADE
);
CREATE TABLE score_result_events (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    event_key TEXT NOT NULL,
    result_key TEXT NOT NULL,
    title TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT '',
    author_id INTEGER NOT NULL,
    author_name TEXT NOT NULL,
    points INTEGER NOT NULL,
    budget INTEGER NOT NULL CHECK(budget >= 0),
    occurred_at INTEGER NOT NULL,
    attributed_at INTEGER NOT NULL,
    evidence TEXT NOT NULL,
    accepted_by INTEGER NOT NULL,
    policy_version INTEGER,
    correction_of TEXT NOT NULL DEFAULT '',
    pr_ids TEXT NOT NULL DEFAULT '[]',
    legacy INTEGER NOT NULL DEFAULT 0 CHECK(legacy IN (0,1)),
    PRIMARY KEY(project_id,event_key),
    FOREIGN KEY(project_id,result_key) REFERENCES score_results(project_id,result_key) ON DELETE CASCADE,
    FOREIGN KEY(project_id,policy_version) REFERENCES score_policy_versions(project_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_score_result_canonical ON score_result_events(project_id,result_key);
CREATE INDEX idx_score_result_period ON score_result_events(project_id,occurred_at);
-- Preserve historical board awards as legacy, not newly verified work.
INSERT INTO score_results(project_id,result_key,budget)
SELECT project_id,'board:'||card_id,points FROM board_awards;
INSERT INTO score_result_events(project_id,event_key,result_key,title,author_id,author_name,points,budget,occurred_at,attributed_at,evidence,accepted_by,legacy)
SELECT b.project_id,'card:'||b.card_id,'board:'||b.card_id,b.title,b.author_id,COALESCE(a.name,''),
       b.points,b.points,b.closed_at,b.closed_at,'Историческое начисление доски; критерии приёмки не сохранены.',0,1
FROM board_awards b LEFT JOIN authors a ON a.id=b.author_id;
