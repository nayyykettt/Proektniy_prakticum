ALTER TABLE file_changes ADD COLUMN previous_path TEXT NOT NULL DEFAULT '';
ALTER TABLE file_changes ADD COLUMN change_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE file_changes ADD COLUMN binary_file INTEGER NOT NULL DEFAULT 0;
ALTER TABLE commits ADD COLUMN paths_indexed INTEGER NOT NULL DEFAULT 0;
-- Старые версии сохраняли переименование как одно составное имя.
UPDATE file_changes SET previous_path=substr(path,1,instr(path,' => ')-1)
WHERE instr(path,' => ')>0;
