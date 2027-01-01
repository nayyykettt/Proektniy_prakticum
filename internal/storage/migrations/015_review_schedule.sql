-- Отдельно от содержимого очереди храним ближайшую дату работы.
-- Новые назначения и изменения снимков будят обработчик раньше этой даты.
ALTER TABLE review_flow ADD COLUMN next_run INTEGER NOT NULL DEFAULT 0;
ALTER TABLE review_flow ADD COLUMN checked_generation INTEGER NOT NULL DEFAULT -1;
ALTER TABLE review_hooks ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE review_hooks ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
CREATE INDEX review_hooks_due ON review_hooks(project_id, processed, retry_at);
