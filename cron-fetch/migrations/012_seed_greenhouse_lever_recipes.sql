-- Greenhouse and Lever, the first systems read through recipes (step 3 of
-- docs/platform-recipes.md). Their detection still lives in Go
-- (internal/fetcher/detect.go), so the pattern columns stay empty.
--
-- internal/fetcher/recipe_test.go holds the same recipes and checks them
-- against the old Go readers: change both together.
INSERT INTO job_platforms (name, status, method, url_template, jobs_path, fields, notes)
VALUES
    ('greenhouse', 'working', 'GET',
     'https://boards-api.greenhouse.io/v1/boards/{board}/jobs?content=true',
     'jobs',
     '{"id": "id", "title": "title", "url": "absolute_url", "description": "content",
       "location": ["location.name", "metadata[name~location].value"]}',
     'Some companies keep the real city in a custom "... Location" metadata field.'),
    ('lever', 'working', 'GET',
     'https://api.lever.co/v0/postings/{board}?mode=json',
     '',
     '{"id": "id", "title": "text", "url": "hostedUrl", "description": "descriptionPlain",
       "location": ["categories.allLocations", "categories.location"]}',
     'The response is the list of postings itself.')
ON CONFLICT (name) DO UPDATE SET
    status = EXCLUDED.status,
    method = EXCLUDED.method,
    url_template = EXCLUDED.url_template,
    jobs_path = EXCLUDED.jobs_path,
    fields = EXCLUDED.fields,
    notes = EXCLUDED.notes,
    updated_at = now();
