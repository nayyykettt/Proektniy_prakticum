-- Reserve one automatic assignment per unassigned episode before sending PUT.
ALTER TABLE issues ADD COLUMN auto_assignment TEXT NOT NULL DEFAULT ''
    CHECK (auto_assignment IN ('', 'pending', 'sent'));
