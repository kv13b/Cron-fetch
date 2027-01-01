# Functional Requirements — CronFetch

This document lists every route, the services behind them, and what each is
responsible for. For how to run the project and try these yourself, see the
main [README.md](../README.md).

## Auth

All tokens are JWTs signed with `JWT_SECRET`, valid for 24 hours.

### `POST /signup`
Creates a user account and returns a token.

- **Body:** `{name, email, password}` — password must be at least 8 characters.
- **Response (201):** `{token, user: {id, name, email, created_at, updated_at}}`
- **Errors:** `400` missing/invalid fields, `409` email already registered.

### `POST /login`
Verifies credentials and returns a token.

- **Body:** `{email, password}`
- **Response (200):** `{token, user}`
- **Errors:** `400` missing fields, `401` invalid email or password (the same
  message for both cases, so a caller can't tell which one is wrong).

### `GET /me` (requires `Authorization: Bearer <token>`)
Returns the authenticated caller's own profile, looked up fresh from the
database by the user ID embedded in the token.

- **Response (200):** the `user` object.
- **Errors:** `401` missing/invalid/expired token.

## Companies

A company is a career page a user tracks, together with the filters that
decide which of its jobs are relevant. All company routes require
`Authorization: Bearer <token>` and are scoped to the caller — one user can
never see, edit, or fetch jobs for another user's company.

### `POST /companies`
Adds a career page to track.

- **Body:**
  ```json
  {
    "name": "Cloudflare",
    "career_url": "https://www.cloudflare.com/careers/jobs/",
    "platform": "greenhouse",
    "board": "cloudflare",
    "min_experience_years": 2,
    "max_experience_years": 6,
    "roles": ["software engineer", "developer"],
    "locations": ["Bangalore, India", "Remote"]
  }
  ```
  Only `name` and `career_url` are required. `platform`/`board` are optional —
  see **Platform detection** below. Every filter field is optional; an absent
  or empty one means "no constraint" on that dimension.
- **Response (201):** the saved company, including the detected/validated
  `platform` and `board`.
- **Errors:** `400` invalid input (see validation rules below), `409` this
  user already tracks this `career_url`.

### `GET /companies`
Lists the caller's tracked companies, most recently created first.

### `PATCH /companies/{id}`
Partially updates a company — only the fields present in the body change.

- **Body:** any subset of the `POST /companies` fields.
- Sending `career_url` without also sending `platform`/`board` re-runs
  platform detection against the new URL.
- Sending `null` for `min_experience_years`/`max_experience_years` clears
  that limit; omitting the field leaves it unchanged.
- `roles`/`locations` are replaced wholesale, not merged — send `[]` to
  clear one.
- Unknown JSON fields are rejected (`400`), so a typo doesn't silently no-op.
- **Errors:** `400` empty body / no fields / same validation as create,
  `404` no such company (or it belongs to someone else), `409` the new
  `career_url` collides with another company this user already tracks.

### `GET /companies/{id}/jobs`
Returns the company's open jobs that match its saved filters: the ones saved by
the last sync if that finished in the last 24 hours, otherwise read live from the
career site. `?refresh=true` always reads live; if that fails, the saved jobs are
returned with a warning. A live read isn't saved, because the sync would then
never alert about its new jobs.

- **Response (200):**
  ```json
  {
    "company": "Cloudflare",
    "total_scanned": 395,
    "total_matched": 38,
    "updated_at": "2026-12-24T06:58:53Z",
    "warnings": ["experience filters are saved but not applied yet: ..."],
    "jobs": [{"id": "...", "title": "...", "location": "...", "url": "..."}]
  }
  ```
  `warnings` appears when experience filters are set, since they are stored
  but not yet used to filter (see [non-functional-requirements.md](non-functional-requirements.md)).
- **Errors:** `404` no such company, `422` the career site's platform
  couldn't be read (unrecognised, or a recognised-but-unsupported vendor
  such as Taleo), `422` a saved board name doesn't exist on that platform.

### `DELETE /companies/{id}`
Stops tracking a company. Returns `204`, or `404` if it doesn't exist or
belongs to someone else.

### Validation rules (create and update)
- `name`, `career_url` required (create only — update requires at least one field).
- `career_url` must start with `http://` or `https://`.
- `platform`, if set, must be one of the supported platforms (below).
- `board` requires `platform` to be set alongside it.
- Platforms that need a board name (all except TalentBrew and Workday)
  require one, unless `career_url` itself reveals it (e.g. a
  `boards.greenhouse.io/<board>` link).
- `beesite`'s `board` must be an `https://` URL (the platform's own job API address).
- `workday`'s `career_url` must be a `*.myworkdayjobs.com` link.
- `min_experience_years`/`max_experience_years`, if set, must be non-negative,
  and min can't exceed max.

## Job fetching and platform detection

`GET /companies/{id}/jobs` and the background sync (below) both go through
the same fetch pipeline:

1. **Detect the platform**, if not already saved — from the `career_url`
   directly (e.g. `boards.greenhouse.io`, `*.myworkdayjobs.com`), or by
   fetching the page and looking for markers in its HTML (embed scripts,
   job links, a platform's tracking parameters), or — for Greenhouse only —
   by guessing a board name from the domain and confirming it against the
   board's own registered company name.
2. **Fetch jobs** from that platform using its native API where one exists,
   or by scraping (TalentBrew).
3. **Filter** the results by the company's saved `roles` and `locations`:
   - A role matches a job title that contains it as written, or all its words
     in any order: "Backend Engineer" finds "Software Engineer (Backend)".
     Case is ignored, and "full stack"/"fullstack", "back end"/"backend",
     "front end"/"frontend" and "engr"/"engineer" count as the same.
   - A location must appear in the job's location. "Remote" may also be in the
     title. Bangalore, Bengaluru and the misspelling "Banglore" are one city.

### Supported platforms
TalentBrew, Greenhouse, Workday, Lever, Ashby, SmartRecruiters, Workable,
Recruitee, BeeSite, Spire2Grow (Myntra; other spire2grow sites need the
workspace ID saved as `board`), Oracle Recruiting Cloud (from its recipe in
`job_platforms`; needs migrations 013 and 014).

A handful of other platforms (Taleo, iCIMS, SuccessFactors, Teamtailor,
Personio, Jobvite) are *recognised* by their markers
but not yet fetchable — the API reports which one by name instead of a
generic failure.

### Firecrawl fallback (optional)
With `FIRECRAWL_API_KEY` set, a career page on no supported platform and
without `JobPosting` data, or one that blocks us, is read by [Firecrawl](https://firecrawl.dev), an
outside service that receives the career URL and picks out the jobs with AI.

- Each career page is read at most once per `FIRECRAWL_MIN_INTERVAL_HOURS`
  (default 6), shared by every user tracking it. Reads that
  find no jobs count too. They're saved in `firecrawl_reads` (migration 015),
  so a restart doesn't pay again. Other failures, such as a network error, are
  remembered only until a restart.
- It runs only when a user adds a company, opens its jobs or presses Sync now.
  The background sync skips it to save credits, so companies only Firecrawl can
  read get no automatic alerts.
- A company with a saved platform never uses it.
- It reads one page, up to 500 jobs, with no experience details. Jobs without
  their own link are skipped.
- When a company switches between Firecrawl and another reader, the next sync
  records a silent baseline, because the job IDs differ.

### Workday: only the company's locations
Workday lists at most 2,000 jobs of a career site (Target has over 10,000) and
blocks an address for about a minute after a burst of requests (about 9 pages
of 20 jobs, counting all companies on Workday together). So when a company has
`locations`, only the jobs in them are read, using the career site's own
location filters.

- Its saved jobs are therefore only those in its locations. Changing
  `locations` deletes them, so the next sync records a new silent baseline.
- Jobs listed as "2 Locations", or marked remote apart from their location, are
  shown with the matching place added.
- Without `locations`, or on a site without location filters, the whole list is
  read.

If we're blocked midway, a live read shows the saved jobs, or what was read if
there are none, with a warning. The background sync waits and continues. A
partial list is never recorded, so Sync now reports a failure for these
companies and leaves them to the background sync.

### Platforms stored in the database (in progress)
Job systems are moving from one Go reader each to "recipes" stored in the
`job_platforms` table, and career sites we can't read will be recorded there
automatically. The table exists, unreadable sites are recorded in it, and
Greenhouse, Lever and Oracle are read from their recipes (Oracle has no Go
reader at all); the other systems still use Go readers. See
[platform-recipes.md](platform-recipes.md).

## Background job sync and notifications

A background loop (started with the API server) runs on a timer
(`FETCH_INTERVAL_HOURS`, default 1 hour) and, for every tracked company
across all users:

1. Fetches and filters its jobs, same as `GET /companies/{id}/jobs`.
2. Compares them against a `jobs` table recording every job ever seen for
   that company.
3. **First sync for a company:** records its current matches as a baseline,
   without notifying — otherwise tracking a company with an existing
   backlog of matches would immediately flood Telegram.
4. **Every sync after that:** sends a Telegram message for each job that
   wasn't recorded before, then records it.
5. Every job seen again has its details and `last_seen_at` refreshed (and
   `closed_at` cleared). Jobs no longer listed get `closed_at` set, which hides
   them from the Jobs page. They aren't deleted, so one that comes back isn't
   alerted again.
6. `companies.jobs_synced_at` records when this last finished. Only a complete
   read is saved, all in one transaction.

Changing a company's `career_url` deletes its saved jobs, so the next sync
records a new silent baseline for the new link.

Notifications are per user: each company's alerts go to the Telegram chat
its owner connected (`users.telegram_chat_id`, set when they tap Start on a
Connect link). The background sync skips companies whose owner hasn't
connected, so their jobs aren't recorded as seen without an alert.

## Locations and nearby companies

Free OpenStreetMap data only: Nominatim for address lookup, and for
finding offices an import of an OpenStreetMap extract into our own database,
with the public Overpass and Photon servers as fallbacks. All routes below
require `Authorization: Bearer <token>`.

### `PUT /companies/{id}/location`
Sets where a tracked company's office is.

- **Body:** `{office_address?, lat?, lng?}`
  - `lat` + `lng` sent (e.g. a pin dropped on the map): saved as-is.
  - Only `office_address` sent: looked up with Nominatim, and the result's
    coordinates are saved along with the address.
  - Neither: the location is cleared.
- **Response (200):** the updated company, now including `office_address`,
  `lat`, `lng`.
- **Errors:** `400` only one of `lat`/`lng`, out-of-range coordinates, or an
  address Nominatim can't find; `404` no such company; `502` the address
  lookup service failed.
- Nominatim allows one request per second, so lookups are queued and spaced
  out server-side.

### `GET /geocode?address=`
Finds a place by name (e.g. "Udupi, Karnataka") and returns its full name,
`lat` and `lng`. Used when a user sets their own location by hand. Uses the
same Nominatim lookup and queue as company addresses. Nothing is saved.

- **Errors:** `400` no address, or one Nominatim can't find; `502` the
  address lookup service failed.

### `GET /geocode/suggest?q=&lat=&lng=`
Up to 6 cities, towns, villages and neighbourhoods matching what the user has
typed so far, from OpenStreetMap's free Photon search. Each has a name,
region, `lat` and `lng`. With `lat` and `lng`, places around there come first.

- **Errors:** `400` no text, or over 100 characters; `502` Photon failed or
  took over 5 seconds.

### `GET /nearby?lat=&lng=&radius_km=`
The caller's tracked companies whose office is within `radius_km` (default
10, max 50) of the given point, closest first, each with `distance_km`.
Companies without a location are left out. Distance is the straight-line
(haversine) distance.

### `GET /nearby/places?lat=&lng=&radius_km=`
Named offices from OpenStreetMap near the point (`office` = company, it,
software, telecommunication, engineering, consulting, research, financial),
whether or not the user tracks them, closest first. Each has a name, kind,
`source`, and, when OSM has them, a website and address. Coverage depends on
what OSM volunteers have mapped.

Sources are tried in order until one has data for the area:

1. **`database`**: the `osm_places` table, filled by `cmd/importplaces`
   (below). Instant, and needs no outside server. Not cached, so a new
   import shows up straight away.
2. **`overpass`**: the public Overpass API, trying four mirrors in turn
   (starting with whichever answered last), within 25 seconds in total.
3. **`photon`**: komoot's public Photon search: the 50 nearest offices plus
   one search per common company-name word ("technologies", "software", …)
   across the area. Gives up at once if the nearest lookup fails.

Results from the public servers are cached for 24 hours per ~5 km grid cell,
and only one upstream lookup runs at a time. A public source that fails is
skipped for 10 minutes. Returns `502` only if every source fails.

### `GET /career-page?name=&website=`
Suggests a career page for a company before it's tracked. Two searches run
at once, and the best evidence wins:

1. **The company's website** (or, with none on record, `www.<name>.com`):
   job-board links on the home page, then on `/careers`, `/jobs`, `/career`
   and `/join-us`, using the same platform detection as `POST /companies`.
2. **The job boards themselves**, trying board names made from the company
   name ("Altisource Business Solutions Pvt Ltd" -> `altisource`).
   Greenhouse, Workable, SmartRecruiters and Recruitee report the company's
   name, which must match. Lever and Ashby don't, so they're only tried with
   the whole name and rank lower.

A board only counts if it has at least one open job: Workable keeps empty
accounts under many big brand names ("IBM", "Deloitte"). Order of
preference: a board linked from the company's own website; a board whose
registered name matches; a board linked from a guessed `www.<name>.com`; a
Lever/Ashby board with the exact name; a careers page on the company's site
whose platform isn't recognised. The search stops early once nothing still
running could beat what it has. Nothing is saved; the result fills the Add
Jobs form for the user to check.

### Importing offices (`cmd/importplaces`)
A command, not a route. Reads an `.osm.pbf` extract (e.g. OpenStreetMap
France's `karnataka.osm.pbf`, which covers Bangalore), keeps named offices of the types
above, places building outlines at their centre, and replaces the contents
of `osm_places` in one transaction. An optional `-bbox` limits the import
(and the replacement) to one area. See the README for how to run it.

## `GET /health`
Liveness/readiness check. Returns `{"status": "online", "db": "online"|"unreachable"}`,
pinging the database on every call.
