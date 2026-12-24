-- Allow a single user checkpoint to close multiple open settlements
-- (for example, a partial payment followed by a final closing payment).

CREATE TABLE settlement_user_checkpoints_new (
    settlement_id TEXT NOT NULL REFERENCES settlements(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    user_checkpoint_id TEXT NOT NULL REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    PRIMARY KEY (settlement_id, user_id)
);

INSERT INTO settlement_user_checkpoints_new (settlement_id, user_id, user_checkpoint_id)
SELECT settlement_id, user_id, user_checkpoint_id
FROM settlement_user_checkpoints;

DROP TABLE settlement_user_checkpoints;

ALTER TABLE settlement_user_checkpoints_new RENAME TO settlement_user_checkpoints;

CREATE INDEX IF NOT EXISTS idx_settlement_user_checkpoints_checkpoint
    ON settlement_user_checkpoints(user_checkpoint_id);
