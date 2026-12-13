-- Oracle Recruiting Cloud, the first system added only as a recipe, with no
-- Go reader (step 4 of docs/platform-recipes.md).
--
-- Each company has its own server and site code, both in its career URL,
-- e.g. https://eeho.fa.us2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_45001
-- url_pattern pulls them out as {host} and {site}. The API needs no login.
--
-- internal/fetcher/recipe_test.go holds the same recipe: change both together.
INSERT INTO job_platforms (name, status, url_pattern, method, url_template, paging, page_size,
    jobs_path, total_path, fields, job_url_template, notes)
VALUES (
    'oracle', 'working',
    'https://(?P<host>[A-Za-z0-9.-]+\.oraclecloud\.com)/hcmUI/CandidateExperience/[A-Za-z-]+/sites/(?P<site>[A-Za-z0-9_]+)',
    'GET',
    'https://{host}/hcmRestApi/resources/latest/recruitingCEJobRequisitions?onlyData=true&expand=requisitionList.secondaryLocations&finder=findReqs;siteNumber={site},limit={size},offset={offset}',
    'offset', 100,
    'items.requisitionList', 'items.TotalJobsCount',
    '{"id": "Id", "title": "Title", "description": "ShortDescriptionStr",
      "location": ["PrimaryLocation", "secondaryLocations.Name"]}',
    'https://{host}/hcmUI/CandidateExperience/en/sites/{site}/job/{id}',
    'Page size 100 works; the description is only a short summary.')
ON CONFLICT (name) DO UPDATE SET
    status = EXCLUDED.status,
    url_pattern = EXCLUDED.url_pattern,
    method = EXCLUDED.method,
    url_template = EXCLUDED.url_template,
    paging = EXCLUDED.paging,
    page_size = EXCLUDED.page_size,
    jobs_path = EXCLUDED.jobs_path,
    total_path = EXCLUDED.total_path,
    fields = EXCLUDED.fields,
    job_url_template = EXCLUDED.job_url_template,
    notes = EXCLUDED.notes,
    updated_at = now();
