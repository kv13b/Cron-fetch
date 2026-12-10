# Platform recipes: career platforms stored in the database

**Status:** in progress. Steps 1 and 2 are done: the `job_platforms` table
exists, and sites we can't read are recorded in it. Job fetching still goes
through the Go readers in `internal/fetcher` until the shared reader in
step 3 exists.

## Why

Each job system (Lever, Greenhouse, Oracle, ...) used to need its own Go
reader. Most of them follow the same pattern, though:

1. Build a URL from a template and the company's ID on that system.
2. Send it, sometimes with headers or a JSON body.
3. Get JSON back and take the title, location, ID and link from known places.
4. Repeat for the next page, if there is one.

Only the details differ, and details can be stored as data. With them in a
table, adding a system means adding a row, with no code change or redeploy.
Career sites users add that we can't read are recorded in the same table, so
nothing they bring is lost.

## The `job_platforms` table

Created by `migrations/011_create_job_platforms_table.sql`. One row per job
system:

| Column | Meaning | Example (Lever) |
|---|---|---|
| `name` | vendor name, or the site's host if unrecognised | `lever` |
| `status` | `waiting` (no recipe yet), `working`, `disabled` | `working` |
| `url_pattern` | regex matched against the career URL | `jobs\.lever\.co/` |
| `html_pattern` | regex matched against the career page's HTML | `jobs\.lever\.co/` |
| `board_pattern` | regex whose first group is the company's ID | `jobs\.lever\.co/([a-z0-9_-]+)` |
| `method` | `GET` or `POST` | `GET` |
| `url_template` | request URL; may use `{board}`, `{page}`, `{offset}`, `{size}` | `https://api.lever.co/v0/postings/{board}?mode=json` |
| `headers` | extra request headers (JSON object) | `{}` |
| `body_template` | request body for `POST`, same placeholders | |
| `paging` | `none`, `page` or `offset` | `none` |
| `page_size` | jobs per page when paging | `0` |
| `first_page` | number of the first page (some systems start at 0) | `1` |
| `jobs_path` | dot path to the list of jobs; empty if the response is the list | |
| `total_path` | dot path to the total job count, to know when to stop | |
| `fields` | where each job field is, inside one job (JSON object) | `{"id":"id","title":"text","location":"categories.location","url":"hostedUrl","description":"descriptionPlain"}` |
| `job_url_template` | builds the job link when the response has none | |
| `example_url` | a career URL that needs this system (waiting rows) | |
| `request_count` | how many times users added a site on it | |
| `notes` | anything a person filling in the recipe should know | |

The database refuses a `working` row without a `url_template` and a `title`
field.

## How it will work

1. **A user adds a company we can't read** (or changes a company's career
   URL to one). The generic readers (JSON-LD) are tried first. If they find
   nothing, the server records the site in `job_platforms` as `waiting`: the
   vendor name if it recognised one (such as `oracle`), otherwise the site's
   host without `www.` (such as `careers.acme.com`). If the row exists, it adds
   1 to `request_count`; the first `example_url` is kept. The user's warning
   says the site has been noted. This happens in `checkReadable` in
   `internal/handlers/company.go`.

   Not recorded: sites that are only slow or down (they may work later),
   known systems where just the company's ID couldn't be found, and
   companies saved before this existed, until their career URL is saved
   again.

   To see what's waiting, most wanted first:

   ```sql
   SELECT name, request_count, example_url FROM job_platforms
   WHERE status = 'waiting' ORDER BY request_count DESC;
   ```
2. **Someone fills in the recipe once**, after looking at the site's network
   requests in the browser, and sets the status to `working`.
3. **The shared reader** loads `working` rows and reads any of these systems.
   Every company on that system then works for every user, including
   companies added while it was waiting.

## Who can add recipes

For now only the admin fills in recipes. A recipe makes the server send
requests to addresses it names, so a careless or malicious one could point it
at internal addresses (SSRF). Letting users submit recipes later would need:
https only, no private or cloud-metadata addresses, a successful test fetch,
use only for the submitter's own company until approved, and admin approval
before everyone gets it.

## Rollout

1. ~~Create the `job_platforms` table.~~ Done.
2. ~~Record unknown sites automatically when a company can't be read.~~ Done.
3. Build the shared reader (one Go file plus a small JSON path helper), and
   move Lever and Greenhouse onto it, comparing results with the old readers.
4. Add Oracle as the first system that's only a row, with no Go code.
5. Move the other JSON readers onto it one at a time, deleting their old code.
   Seed rows go in migrations so they're versioned in git, and each system
   keeps a sample response in the tests.

**Stays in Go code:** TalentBrew, which scrapes HTML instead of calling a
JSON API, and any system that needs a login token or several dependent steps.
