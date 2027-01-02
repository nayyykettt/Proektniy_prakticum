-- Only new, explicitly approved actions enter these journals. No approved plan
-- or proof is invented for historical cards/awards.
CREATE TABLE board_plan_audit (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    card_id INTEGER NOT NULL,
    board_revision INTEGER NOT NULL,
    event_kind TEXT NOT NULL CHECK(event_kind IN ('approved','proposed','confirmed','rejected')),
    plan_version INTEGER NOT NULL,
    actor_id INTEGER NOT NULL,
    occurred_at INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY(project_id,card_id,board_revision,event_kind)
);
CREATE TABLE board_result_evidence (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    card_id INTEGER NOT NULL,
    result_key TEXT NOT NULL,
    evidence_key TEXT NOT NULL,
    evidence_note TEXT NOT NULL,
    accepted_by INTEGER NOT NULL,
    accepted_at INTEGER NOT NULL,
    plan_version INTEGER NOT NULL,
    policy_version INTEGER NOT NULL,
    recipient_id INTEGER NOT NULL,
    budget INTEGER NOT NULL CHECK(budget BETWEEN 0 AND 10000),
    PRIMARY KEY(project_id, card_id),
    UNIQUE(project_id,result_key),
    UNIQUE(project_id,evidence_key)
);
