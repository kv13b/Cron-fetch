-- The Jobs page shows saved jobs, so it needs each job's stated experience and
-- the time of the company's last complete sync (null: the saved list can't be trusted).
ALTER TABLE jobs ADD COLUMN experience TEXT NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN jobs_synced_at TIMESTAMPTZ;
