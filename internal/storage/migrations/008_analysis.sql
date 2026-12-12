CREATE INDEX idx_accepted_time ON accepted_tasks(project_id, accepted_at);
CREATE INDEX idx_ready_time ON delivery_reviews(project_id, ready_at);
CREATE INDEX idx_released_time ON released_changes(project_id, released_at);
