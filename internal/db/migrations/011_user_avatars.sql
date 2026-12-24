-- Add user avatar customization columns (emoji, allowlisted color preset, uploaded photo URI).

ALTER TABLE users
    ADD COLUMN avatar_emoji TEXT NOT NULL DEFAULT '';

ALTER TABLE users
    ADD COLUMN avatar_color TEXT NOT NULL DEFAULT '' CHECK (
        avatar_color IN (
            '', '#0f766e', '#1d4ed8', '#b45309', '#be123c',
            '#15803d', '#4338ca', '#0e7490', '#a16207'
        )
    );

ALTER TABLE users
    ADD COLUMN avatar_uri TEXT;

CREATE UNIQUE INDEX idx_users_avatar_uri ON users(avatar_uri) WHERE avatar_uri IS NOT NULL;
