-- The last paid Firecrawl read of each career page, so a restart doesn't pay
-- for it again. An empty list means Firecrawl found no jobs on the page.
CREATE TABLE firecrawl_reads (
    career_url TEXT PRIMARY KEY,
    jobs       JSONB NOT NULL,
    read_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
