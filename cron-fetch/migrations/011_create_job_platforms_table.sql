-- Job systems (Oracle, Lever, ...) described as data instead of Go code: how
-- to recognise a career site on one, and a "recipe" for reading its jobs
-- through its JSON API. Adding a system means adding a row.
--
-- Career sites users add that we can't read are recorded here as 'waiting'
-- (recipe still empty) so they can be filled in later. See
-- docs/platform-recipes.md.
CREATE TABLE IF NOT EXISTS job_platforms (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    -- A known vendor ("oracle"), or the site's host for an unrecognised one.
    name TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'waiting'
        CHECK (status IN ('waiting', 'working', 'disabled')),

    -- Recognising a site. Regexes; board_pattern's first capture group is
    -- the company's ID on the system, read from the career URL or page.
    url_pattern TEXT NOT NULL DEFAULT '',
    html_pattern TEXT NOT NULL DEFAULT '',
    board_pattern TEXT NOT NULL DEFAULT '',

    -- The request. url_template and body_template may use {board}, {page},
    -- {offset} and {size}.
    method TEXT NOT NULL DEFAULT 'GET' CHECK (method IN ('GET', 'POST')),
    url_template TEXT NOT NULL DEFAULT '',
    headers JSONB NOT NULL DEFAULT '{}',
    body_template TEXT NOT NULL DEFAULT '',
    paging TEXT NOT NULL DEFAULT 'none' CHECK (paging IN ('none', 'page', 'offset')),
    page_size INT NOT NULL DEFAULT 0 CHECK (page_size >= 0),
    first_page INT NOT NULL DEFAULT 1,

    -- The response. Dot paths into the JSON; an empty jobs_path means the
    -- response itself is the list. fields maps id/title/location/url/
    -- description to paths inside one job, e.g. {"title": "text"}.
    jobs_path TEXT NOT NULL DEFAULT '',
    total_path TEXT NOT NULL DEFAULT '',
    fields JSONB NOT NULL DEFAULT '{}',
    -- Builds the job link when the response has none, e.g. ".../job/{id}".
    job_url_template TEXT NOT NULL DEFAULT '',

    -- For waiting rows: one career URL that needs this, and how many times
    -- users have added a site on it, so the most wanted are done first.
    example_url TEXT NOT NULL DEFAULT '',
    request_count INT NOT NULL DEFAULT 0,
    notes TEXT NOT NULL DEFAULT '',

    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- A working row must say where to send the request and where the jobs are.
    CHECK (status <> 'working' OR (url_template <> '' AND fields ? 'title'))
);
