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
CREATE UNIQUE INDEX sessions_one_open_per_group ON sessions (group_id) WHERE status = 'open';

CREATE TABLE availability_submissions (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    time_zone TEXT NOT NULL,
    PRIMARY KEY (session_id, user_id)
);

CREATE TABLE availability_ranges (
    session_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    start DATETIME NOT NULL,
    end DATETIME NOT NULL,
    PRIMARY KEY (session_id, user_id, start),
    FOREIGN KEY (session_id, user_id) REFERENCES availability_submissions(session_id, user_id) ON DELETE CASCADE,
    CHECK (end > start)
);
