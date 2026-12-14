-- Earlier schemas have no chat Group identity. Require an explicit data migration
-- rather than assigning legacy sessions to invented groups or discarding them.
CREATE TEMP TABLE group_identity_guard (
    valid INTEGER NOT NULL CONSTRAINT existing_sessions_require_explicit_group_migration CHECK (valid = 1)
);
INSERT INTO group_identity_guard
SELECT CASE WHEN EXISTS (SELECT 1 FROM sessions) THEN 0 ELSE 1 END;
DROP TABLE group_identity_guard;

DROP TABLE availability_ranges;
DROP TABLE participants;
DROP TABLE sessions;

CREATE TABLE sessions (
    id TEXT PRIMARY KEY NOT NULL,
    group_id TEXT NOT NULL CHECK (length(trim(group_id)) > 0),
    creator_id TEXT NOT NULL,
    title TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('open', 'confirmed')),
    confirmed_start DATETIME,
    confirmed_end DATETIME,
    CHECK ((status = 'confirmed' AND confirmed_start IS NOT NULL AND confirmed_end IS NOT NULL AND confirmed_end > confirmed_start)
        OR (status = 'open' AND confirmed_start IS NULL AND confirmed_end IS NULL))
);

CREATE INDEX sessions_group_id ON sessions (group_id, id);

CREATE TABLE participants (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    time_zone TEXT NOT NULL,
    submitted INTEGER NOT NULL CHECK (submitted IN (0, 1)),
    PRIMARY KEY (session_id, user_id)
);

CREATE TABLE availability_ranges (
    session_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    start DATETIME NOT NULL,
    end DATETIME NOT NULL,
    PRIMARY KEY (session_id, user_id, start),
    FOREIGN KEY (session_id, user_id) REFERENCES participants(session_id, user_id) ON DELETE CASCADE,
    CHECK (end > start)
);
