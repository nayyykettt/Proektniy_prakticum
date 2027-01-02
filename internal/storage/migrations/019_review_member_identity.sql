-- Bind existing review memberships to the active TeamPulse account ID once.
-- Missing/unknown legacy login bindings remain unauthorized; no runtime fallback
-- to a reusable login. Member metadata is preserved for project history.
UPDATE review_flow
SET payload = json_set(payload, '$.Members', json((SELECT json_group_object(m.key,
    json(json_set(m.value, '$.UserID', COALESCE((SELECT u.id FROM users u
        WHERE u.login = json_extract(m.value, '$.User') COLLATE NOCASE), 0))))
    FROM json_each(review_flow.payload, '$.Members') m)))
WHERE json_type(payload, '$.Members') = 'object';
