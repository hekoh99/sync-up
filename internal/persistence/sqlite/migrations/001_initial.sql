CREATE TABLE sessions (
    id TEXT PRIMARY KEY NOT NULL,
    creator_id TEXT NOT NULL,
    title TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('open', 'confirmed', 'cancelled')),
    confirmed_start TEXT,
    confirmed_end TEXT,
    CHECK ((status = 'confirmed' AND confirmed_start IS NOT NULL AND confirmed_end IS NOT NULL
            AND length(confirmed_start) = 39 AND length(confirmed_end) = 39 AND confirmed_end > confirmed_start)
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
    start TEXT NOT NULL CHECK (length(start) = 39),
    end TEXT NOT NULL CHECK (length(end) = 39),
    PRIMARY KEY (session_id, user_id, start),
    FOREIGN KEY (session_id, user_id) REFERENCES participants(session_id, user_id) ON DELETE CASCADE,
    CHECK (end > start)
);
