# Platform recipes: career platforms stored in the database

**Status:** in progress. Steps 1–4 are done: the `job_platforms` table
exists, sites we can't read are recorded in it, the shared reader reads
Greenhouse and Lever from their recipes, and Oracle works from its row alone,
with no Go code. The other systems still use their Go readers.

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
| `url_pattern` | regex that recognises the system's career URLs; named groups become placeholders (see below) | Oracle: `https://(?P<host>[A-Za-z0-9.-]+\.oraclecloud\.com)/hcmUI/CandidateExperience/[A-Za-z-]+/sites/(?P<site>[A-Za-z0-9_]+)` |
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
| `fields` | where each job field is, inside one job (JSON object; see below) | `{"id":"id","title":"text","location":["categories.allLocations","categories.location"],"url":"hostedUrl","description":"descriptionPlain"}` |
| `job_url_template` | builds the job link when the response has none | |
| `example_url` | a career URL that needs this system (waiting rows) | |
| `request_count` | how many times users added a site on it | |
| `notes` | anything a person filling in the recipe should know | |

The database refuses a `working` row without a `url_template` and a `title`
field.

### Values from the career URL

Some systems need more than one value per company. Oracle needs the
company's server and site code, and both are in its career URL. Named groups
in `url_pattern`, such as `(?P<site>...)`, become placeholders (`{site}`) in
`url_template`, `body_template` and `job_url_template`, next to `{board}`,
`{page}`, `{offset}` and `{size}`.

`url_pattern` is also how a system with a recipe is **recognised**: a career
URL that matches it is saved with that platform, and a company page whose
HTML contains a matching link is saved with the link as its `board`, so the
values are read from the link instead. If a template still has a
placeholder with no value, the reader reports `ErrMissingBoard` instead of
sending a broken request. A system with an empty `url_pattern` (Greenhouse
and Lever, for now) is recognised by Go code.

### Paths

Paths in `jobs_path`, `total_path` and `fields` are dot paths into the JSON,
such as `categories.location`.

- **Lists are walked through:** `offices.name` reads `name` from every item
  of `offices`, and a list at the end gives all its items.
- **Filters:** `metadata[name~location].value` reads `value` from the items of
  `metadata` whose `name` contains "location" (case-insensitive).
- **Several paths:** a field may be a list of paths. For `location` all their
  values are joined (duplicates dropped); for other fields the first
  non-empty one is used.
- `fields` keys: `title` (required; jobs without one are skipped), `id`
  (falls back to the job link), `url` (falls back to `job_url_template`, with
  `{id}` and `{board}`), `location`, and `description` (used only to look for
  a stated experience range).

### Paging

With `paging` set to `page` or `offset` and a `page_size`, pages are read
until one comes back empty, `total_path` says all jobs are read, or the page
cap is hit (the caller's, at most 200). Without a `total_path`, a short page
also ends it; with one, a short page doesn't, because Oracle sometimes returns
98 of 100 mid-way. `{page}` starts at
`first_page`; `{offset}` starts at 0 and grows by `page_size`.

## How it will work

1. **A user adds a company we can't read** (or changes a company's career
   URL to one). The generic readers (JSON-LD, then Firecrawl if it's
   configured) are tried first. If they find nothing, the server records the site in `job_platforms` as `waiting`: the
   vendor name if it recognised one (such as `oracle`), otherwise the site's
   host without `www.` (such as `careers.acme.com`). If the row exists, it adds
   1 to `request_count`; the first `example_url` is kept. The user's warning
   says the site has been noted. This happens in `checkReadable` in
   `internal/handlers/company.go`.

   Not recorded: sites a generic reader can read, sites that are only slow
   or down or that Firecrawl is still reading (they may work later),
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
3. **The shared reader** reads any system with a `working` row. Every
   company on that system then works for every user, including companies
   added while it was waiting.

   - `internal/platforms` loads the `working` rows when the server starts
     (before the first job sync) and again every 5 minutes, so a new or
     changed row takes effect without a redeploy. A row that can't be decoded
     is skipped with a warning; if loading fails altogether, the last good
     set stays in use.
   - `FetchJobs` in `internal/fetcher` uses a platform's recipe when there is
     one, and its Go reader otherwise. The reader itself is `FetchRecipeJobs`
     in `internal/fetcher/recipe.go`.
   - A 404 from the API means the company's ID is wrong (`ErrBoardNotFound`);
     a template with `{board}` and no ID gives `ErrMissingBoard`, as with the
     Go readers.

## Who can add recipes

For now only the admin fills in recipes. A recipe makes the server send
requests to addresses it names, so a careless or malicious one could point it
at addresses it shouldn't. Private and cloud-metadata addresses are already
refused for every request (`netguard.go`). Letting users submit recipes later would need:
https only, a successful test fetch,
use only for the submitter's own company until approved, and admin approval
before everyone gets it.

## Rollout

1. ~~Create the `job_platforms` table.~~ Done.
2. ~~Record unknown sites automatically when a company can't be read.~~ Done.
3. ~~Build the shared reader and move Lever and Greenhouse onto it.~~ Done.
   `migrations/012_seed_greenhouse_lever_recipes.sql` adds their rows.
   `recipe_test.go` checks the recipes give exactly what the old Go readers
   give, and a live comparison matched 989 real jobs (Cloudflare, Valtech,
   Palantir). Their Go readers stay as a fallback until step 5, and their
   detection is still in Go.
4. ~~Add Oracle as the first system that's only a row.~~ Done.
   `migrations/013_seed_oracle_recipe.sql` adds it, and `014` recognises Oracle
   sites on a company's own domain, such as Honeywell's; the only code changes were
   generic (values from the career URL, recognising systems by
   `url_pattern`). A live read of Oracle's own career site got 3,281 of its
   3,283 jobs in about 80 seconds (33 pages, read one after another).
5. Move the other JSON readers onto it one at a time, deleting their old code.
   Seed rows go in migrations so they're versioned in git, and each system
   keeps a sample response in the tests.

**Stays in Go code:** TalentBrew, which scrapes HTML instead of calling a
JSON API, and any system that needs a login token or several dependent steps.
