-- Reject unsupported years before modifying the old tables.
CREATE TEMP TABLE timestamp_range_guard (
    valid INTEGER NOT NULL CONSTRAINT timestamp_year_must_be_0000_through_9999 CHECK (valid = 1)
);
INSERT INTO timestamp_range_guard SELECT CASE WHEN EXISTS (
    SELECT 1 FROM sessions WHERE confirmed_start IS NOT NULL AND
        (CAST(substr(confirmed_start, 1, 13) AS INTEGER) - 1000000000000 NOT BETWEEN 0 AND 9999 OR
         CAST(substr(confirmed_end, 1, 13) AS INTEGER) - 1000000000000 NOT BETWEEN 0 AND 9999)
    UNION ALL
    SELECT 1 FROM availability_ranges WHERE
        CAST(substr(start, 1, 13) AS INTEGER) - 1000000000000 NOT BETWEEN 0 AND 9999 OR
        CAST(substr(end, 1, 13) AS INTEGER) - 1000000000000 NOT BETWEEN 0 AND 9999
) THEN 0 ELSE 1 END;
DROP TABLE timestamp_range_guard;

ALTER TABLE availability_ranges RENAME TO old_availability_ranges;
ALTER TABLE participants RENAME TO old_participants;
ALTER TABLE sessions RENAME TO old_sessions;
DROP INDEX participants_user_id;

CREATE TABLE sessions (
    id TEXT PRIMARY KEY NOT NULL,
    creator_id TEXT NOT NULL,
    title TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('open', 'confirmed', 'cancelled')),
    confirmed_start DATETIME,
    confirmed_end DATETIME,
    CHECK ((status = 'confirmed' AND confirmed_start IS NOT NULL AND confirmed_end IS NOT NULL AND confirmed_end > confirmed_start)
        OR (status <> 'confirmed' AND confirmed_start IS NULL AND confirmed_end IS NULL))
);

CREATE TABLE participants (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    time_zone TEXT NOT NULL,
    submitted INTEGER NOT NULL CHECK (submitted IN (0, 1)),
    PRIMARY KEY (session_id, user_id)
);

CREATE INDEX participants_user_id ON participants (user_id, session_id);

CREATE TABLE availability_ranges (
    session_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    start DATETIME NOT NULL,
    end DATETIME NOT NULL,
    PRIMARY KEY (session_id, user_id, start),
    FOREIGN KEY (session_id, user_id) REFERENCES participants(session_id, user_id) ON DELETE CASCADE,
    CHECK (end > start)
);

INSERT INTO sessions (id, creator_id, title, status, confirmed_start, confirmed_end)
SELECT id, creator_id, title, status,
    CASE WHEN confirmed_start IS NULL THEN NULL ELSE printf('%04d%s%s+00:00', CAST(substr(confirmed_start, 1, 13) AS INTEGER) - 1000000000000, replace(substr(confirmed_start, 14, 15), 'T', ' '), CASE WHEN substr(confirmed_start, 30, 9) = '000000000' THEN '' ELSE '.' || rtrim(substr(confirmed_start, 30, 9), '0') END) END,
    CASE WHEN confirmed_end IS NULL THEN NULL ELSE printf('%04d%s%s+00:00', CAST(substr(confirmed_end, 1, 13) AS INTEGER) - 1000000000000, replace(substr(confirmed_end, 14, 15), 'T', ' '), CASE WHEN substr(confirmed_end, 30, 9) = '000000000' THEN '' ELSE '.' || rtrim(substr(confirmed_end, 30, 9), '0') END) END
FROM old_sessions;

INSERT INTO participants SELECT session_id, user_id, time_zone, submitted FROM old_participants;

INSERT INTO availability_ranges (session_id, user_id, start, end)
SELECT session_id, user_id, printf('%04d%s%s+00:00', CAST(substr(start, 1, 13) AS INTEGER) - 1000000000000, replace(substr(start, 14, 15), 'T', ' '), CASE WHEN substr(start, 30, 9) = '000000000' THEN '' ELSE '.' || rtrim(substr(start, 30, 9), '0') END), printf('%04d%s%s+00:00', CAST(substr(end, 1, 13) AS INTEGER) - 1000000000000, replace(substr(end, 14, 15), 'T', ' '), CASE WHEN substr(end, 30, 9) = '000000000' THEN '' ELSE '.' || rtrim(substr(end, 30, 9), '0') END)
FROM old_availability_ranges;

DROP TABLE old_availability_ranges;
DROP TABLE old_participants;
DROP TABLE old_sessions;
