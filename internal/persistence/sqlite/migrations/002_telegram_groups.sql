CREATE TABLE telegram_groups (
    group_id TEXT PRIMARY KEY NOT NULL,
    initial_chat_id INTEGER NOT NULL UNIQUE CHECK (initial_chat_id < 0),
    current_chat_id INTEGER NOT NULL UNIQUE CHECK (current_chat_id < 0),
    language TEXT NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'ko')),
    notification_mode TEXT NOT NULL DEFAULT 'default' CHECK (notification_mode IN ('default', 'silent', 'off'))
);
