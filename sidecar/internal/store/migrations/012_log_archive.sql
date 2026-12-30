-- Only overflow from new runs is moved. Existing runs stay untouched.
CREATE TABLE IF NOT EXISTS log_archive (
    app_run_id TEXT NOT NULL,
    first_id INTEGER NOT NULL,
    last_id INTEGER NOT NULL,
    entries BLOB NOT NULL,
    PRIMARY KEY (app_run_id,last_id)
) WITHOUT ROWID;
