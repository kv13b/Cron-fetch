# API Reference — CronFetch

Practical reference for building a frontend against this API: every
endpoint's exact request body, success response, and every error shape it
can return. For how the platform-detection and background sync work
internally, see [functional-requirements.md](functional-requirements.md).

## Base URL

- Local: `http://localhost:8080`
- Deployed: `https://crontfetch.onrender.com`

## Auth

All endpoints except `POST /signup`, `POST /login`, and `GET /health`
require a header:
```
Authorization: Bearer <token>
```
The token comes from `/signup` or `/login`'s response and is a JWT valid for
**24 hours**. There's no refresh flow — when it expires, log in again. There
is currently no logout endpoint; the frontend should just discard the token
client-side.

## Conventions

- All request/response bodies are JSON; send `Content-Type: application/json`
  on any request with a body.
- **Every error response**, regardless of endpoint, has this shape:
  ```json
  { "error": "human-readable message" }
  ```
  There's no machine-readable error code field — match on the HTTP status
  code and/or the message text if you need to branch behavior.
- Timestamps are ISO 8601 (`"2026-10-01T06:58:53.045582+05:30"`).

## Data shapes

These appear nested in several responses below.

**User**
```json
{
  "id": "8527e8fc-ee1f-4995-9cad-01257ff8bed1",
  "name": "Karthik",
  "email": "karthik@example.com",
  "created_at": "2026-10-01T06:58:53.04Z",
  "updated_at": "2026-10-01T06:58:53.04Z"
}
```

**Company**
```json
{
  "id": "623ea8eb-28d1-4093-8a8a-06ae405e872f",
  "name": "Linear",
  "career_url": "https://jobs.ashbyhq.com/linear",
  "platform": "ashby",
  "board": "linear",
  "min_experience_years": 8,
  "max_experience_years": null,
  "roles": ["engineer"],
  "locations": [],
  "office_address": "Koramangala, Bengaluru",
  "lat": 12.9357366,
  "lng": 77.624081,
  "created_at": "2026-10-01T06:58:53.04Z",
  "updated_at": "2026-10-01T06:58:53.04Z"
}
```
- `platform`/`board` are set automatically on create if detectable from
  `career_url` (and will be `""` if not detected — not an error, just means
  the jobs endpoint will 422 later; see below).
- `min_experience_years`/`max_experience_years` are `null` when unset — an
  open range on that side, not zero.
- `roles`/`locations` are `[]` when unset, meaning "no constraint" (every
  job matches), not "matches nothing."
- `office_address` is `""` and `lat`/`lng` are `null` until a location is
  set with `PUT /companies/{id}/location`.

**Job** (only appears inside a jobs response, never has its own endpoint)
```json
{
  "id": "d3bc1ced-3ce4-4086-a050-555055dbb1ff",
  "title": "Senior / Staff Fullstack Engineer",
  "location": "Europe; Remote",
  "url": "https://jobs.ashbyhq.com/linear/d3bc1ced-3ce4-4086-a050-555055dbb1ff",
  "experience": "5+ years"
}
```
`experience` is omitted entirely (not even `""`) when no stated range could
be found in that listing — check for the key's absence, not an empty string.

---

## `POST /signup`

Auth: none.

**Request**
```json
{ "name": "Karthik", "email": "karthik@example.com", "password": "atleast8chars" }
```

**Success — `201`**
```json
{ "token": "eyJhbGciOi...", "user": { "...User object..." } }
```

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body"}` | malformed JSON |
| 400 | `{"error":"name, email and password are required"}` | any field blank |
| 400 | `{"error":"password must be at least 8 characters"}` | |
| 409 | `{"error":"email is already registered"}` | |

## `POST /login`

Auth: none.

**Request**
```json
{ "email": "karthik@example.com", "password": "atleast8chars" }
```

**Success — `200`** — same shape as signup: `{ "token": "...", "user": {...} }`

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body"}` | |
| 400 | `{"error":"email and password are required"}` | |
| 401 | `{"error":"invalid email or password"}` | wrong password **or** unknown email — deliberately the same message for both, so the frontend can't be used to enumerate registered emails |

## `GET /me`

Auth: required.

**Success — `200`** — a `User` object.

**Errors**
| Status | Body | When |
|---|---|---|
| 401 | `{"error":"missing or invalid authorization token"}` | missing header, bad signature, or expired |
| 404 | `{"error":"user not found"}` | token valid but the account no longer exists |

## `GET /me/preferences`

Auth: required. What the caller is looking for, used to fill the job filters.

**Success — `200`**
```json
{
  "locations": ["Bangalore", "Remote"],
  "roles": ["Backend developer"],
  "interests": ["Go", "React"],
  "min_experience_years": 2,
  "max_experience_years": null
}
```
A new account gets empty lists and `null` experience.

**Errors:** `401` (bad token), `404` `{"error":"user not found"}`.

## `PUT /me/preferences`

Auth: required. Replaces all preferences, so send every field; an omitted
list is cleared and an omitted experience becomes `null`. Blank list entries
are dropped and the rest trimmed. Unknown keys are rejected.

**Success — `200`** — the saved preferences, same shape as `GET`.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body: ..."}` | bad JSON or an unknown key |
| 400 | `{"error":"min_experience_years cannot be negative"}` | same for `max_experience_years` |
| 400 | `{"error":"min_experience_years cannot be greater than max_experience_years"}` | |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 404 | `{"error":"user not found"}` | |

## `GET /me/telegram`

Auth: required. Whether the caller has connected a Telegram chat for alerts.

**Success — `200`** — `{"connected": true}`

**Errors:** `401` (bad token), `404` `{"error":"user not found"}`.

## `POST /me/telegram/link`

Auth: required. Makes a fresh one-time code (valid 10 minutes) and returns
the link that opens the bot with it. Tapping **Start** in Telegram sends the
bot `/start <code>`, which is how the server learns the user's chat. Any
older code for this user stops working.

**Success — `200`**
```json
{ "url": "https://t.me/CronFetchBot?start=Xk2...", "expires_at": "2026-11-27T10:20:00Z" }
```

**Errors**
| Status | Body | When |
|---|---|---|
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 502 | `{"error":"could not reach Telegram, please try again"}` | looking up the bot's username failed |
| 503 | `{"error":"job alerts are not configured on the server"}` | `TELEGRAM_BOT_TOKEN` isn't set |

## `DELETE /me/telegram`

Auth: required. Stops sending the caller's alerts to Telegram.

**Success — `204`**, no body.

## `POST /run-now`

Auth: required. Checks all of the caller's companies for new matching jobs
right away, exactly like the background sync: new jobs are recorded and sent
to Telegram, and a company's first sync records a silent baseline (counted
as 0 new). Companies run one after another, so this can take a minute or
more; a company that fails is listed and the rest still run.

**Success — `200`**
```json
{
  "companies": 6,
  "new_jobs": 3,
  "failed": [
    { "company_id": "…", "name": "Palo Alto Networks", "error": "fetching jobs: career page returned status 403" }
  ]
}
```

**Errors**
| Status | Body | When |
|---|---|---|
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 409 | `{"error":"connect Telegram on the Notifications page first, so new jobs can reach you"}` | the caller hasn't connected Telegram; checked before the cooldown |
| 429 | `{"error":"please wait a minute before syncing again"}` | the same user synced less than a minute ago |
| 503 | `{"error":"job alerts are not configured on the server"}` | `TELEGRAM_BOT_TOKEN` isn't set |

---

## `POST /companies`

Auth: required. Adds a career page to track.

**Request** — only `name` and `career_url` are required; everything else is optional.
```json
{
  "name": "Linear",
  "career_url": "https://jobs.ashbyhq.com/linear",
  "platform": "ashby",
  "board": "linear",
  "min_experience_years": 2,
  "max_experience_years": 6,
  "roles": ["software engineer", "developer"],
  "locations": ["Bangalore, India", "Remote"]
}
```
`platform`/`board`: omit both to auto-detect from `career_url`. Supported
platform values: `talentbrew`, `greenhouse`, `workday`, `lever`, `ashby`,
`smartrecruiters`, `workable`, `recruitee`, `beesite`, `spire2grow`. Most platforms need
`board` (the company's slug on that platform) unless `career_url` itself is
a direct link on that platform (e.g. `boards.greenhouse.io/<board>`).
TalentBrew and Workday never need `board`. `beesite`'s `board` must be an
`https://` API URL, not a slug. `spire2grow`'s `board` is the workspace ID
(e.g. `MYNTRA-93as3`); Myntra's career links fill it in automatically.

**Success — `201`** — the created `Company` object.

If the career page can't be read (no supported platform, no schema.org
`JobPosting` data on the page, and nothing from Firecrawl if configured), the company is still saved and the response
adds a `warning` the app shows, e.g. `"Saved, but this career site uses
teamtailor, which we can't read yet, so you won't get alerts for it. We've
noted this site so support for it can be added."`. The site is recorded in
the `job_platforms` table (see `platform-recipes.md`).
`PATCH` returns the same field when `career_url` changes. A site that is
just slow or unreachable gives no warning.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body"}` | malformed JSON |
| 400 | `{"error":"name and career_url are required"}` | |
| 400 | `{"error":"career_url must start with http:// or https://"}` | |
| 400 | `{"error":"platform must be one of: talentbrew, greenhouse, workday, lever, ashby, smartrecruiters, workable, recruitee, beesite, spire2grow"}` | unknown value sent |
| 400 | `{"error":"career_url must be a *.myworkdayjobs.com link for workday"}` | `platform` is `workday`, and neither `board` nor `career_url` is such a link |
| 400 | `{"error":"platform is required when board is set"}` | |
| 400 | `{"error":"board must be the BeeSite API address, e.g. https://jobs.api.example.com"}` | |
| 400 | `{"error":"board is required for <platform> unless career_url is that platform's own job board link"}` | |
| 400 | `{"error":"min_experience_years cannot be negative"}` | |
| 400 | `{"error":"max_experience_years cannot be negative"}` | |
| 400 | `{"error":"min_experience_years cannot be greater than max_experience_years"}` | |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 409 | `{"error":"you're already tracking this career page"}` | same `career_url` already saved by this user |

## `GET /companies`

Auth: required. Returns the caller's own companies, newest first.

**Success — `200`**
```json
[ { "...Company..." }, { "...Company..." } ]
```
`[]` (empty array, not `null`) if the user has none yet. No pagination —
all of them come back in one response.

**Errors:** only `401` (missing/invalid token).

## `PATCH /companies/{id}`

Auth: required. Partial update — send only the fields you want to change.
Runs the exact same validation as create (see the table above; all those
400 messages can also happen here).

**Request** — any subset of the create fields, e.g.:
```json
{ "min_experience_years": 5 }
```
Behavior specific to update:
- Omitted fields are left unchanged.
- `roles`/`locations`: sending `[]` clears it; sending the field at all
  **replaces** the whole list (never merges with the existing one). On Workday,
  new `locations` also delete the company's saved jobs, as only jobs in its
  locations are read.
- `null` for `min_experience_years`/`max_experience_years` clears that
  bound; omitting the field leaves it as-is.
- Sending `career_url` without also sending `platform`/`board` re-runs
  platform auto-detection against the new URL and overwrites both.
- Unknown JSON keys in the body are rejected outright (see 400 below) —
  useful for catching a typo'd field name on the frontend during development.

**Success — `200`** — the updated `Company` object.

**Errors** (in addition to the create-validation table)
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body: json: unknown field \"...\""}` | a key not in the Company shape |
| 400 | `{"error":"no fields to update"}` | empty body `{}` |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 404 | `{"error":"company not found"}` | wrong id, malformed id, or belongs to another user — same response for all three, so this can't be used to probe which ids exist |
| 409 | `{"error":"you're already tracking this career page"}` | the new `career_url` collides with another company this user already has |

## `DELETE /companies/{id}`

Auth: required. Stops tracking the company.

**Success — `204`**, no body.

**Errors**
| Status | Body | When |
|---|---|---|
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 404 | `{"error":"company not found"}` | wrong id, malformed id, or another user's company |

## `GET /companies/{id}/jobs`

Auth: required. Returns the company's open jobs that match its saved filters.

- **Quick** when the background sync read the whole career site in the last 24
  hours: the jobs it saved are returned.
- **Slow (up to about 30 seconds)** otherwise, or with `?refresh=true`: the career
  site is read live, so show a loading state. If it can't be read and there are
  saved jobs, those are returned with a `warnings` entry instead of an error.

A live read isn't saved, so the next request without `refresh` returns the last
sync's jobs again.

**Success — `200`**
```json
{
  "company": "Linear",
  "total_scanned": 30,
  "total_matched": 9,
  "updated_at": "2026-12-24T06:58:53Z",
  "warnings": [
    "experience filters are applied on a best-effort basis: a job whose listing doesn't clearly state a required range is included rather than excluded"
  ],
  "jobs": [ { "...Job..." } ]
}
```
- `updated_at` is when the career site was read. It's `null` for jobs read by
  Firecrawl on request, which may be a few hours old.
- `warnings` is omitted entirely when there's nothing to say. When present,
  possible strings are:
  - `"we couldn't read the career site just now, so these are the jobs from the last sync"`
  - `"this career site limits how much we can read at once, so only the first <n> jobs were checked"`
  - `"experience filters are applied on a best-effort basis: ..."` — filter
    is active; platform supports reading experience from descriptions
    (Greenhouse, Lever, Ashby, Workable, Recruitee).
  - `"experience filters are saved but not applied for this platform — its job listings don't include enough detail to check"` — filter is set, but the
    platform (Workday, SmartRecruiters, TalentBrew, BeeSite) can't support
    it; the experience filter is silently ignored for this company's results.
- `jobs` is `[]` if nothing currently matches — not an error.

**Errors**
| Status | Body | When |
|---|---|---|
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 404 | `{"error":"company not found"}` | |
| 422 | `{"error":"this career site uses <platform>, which isn't supported yet — supported: ..."}` | site recognized but not fetchable (e.g. Taleo, iCIMS) |
| 422 | `{"error":"couldn't find jobs on this page — edit the company and use the link to the page that lists its jobs, not the careers home page"}` | nothing recognized, no `JobPosting` data on the page, and nothing from Firecrawl if configured |
| 422 | `{"error":"this link leads to a private network address, so we can't open it — edit the company and use its public careers page"}` | the link, or a redirect from it, leads to an address that isn't on the public internet |
| 422 | `{"error":"no workday career site found at the saved career_url"}` | |
| 422 | `{"error":"this site's job board name couldn't be worked out — save the company with its platform and board name"}` | |
| 422 | `{"error":"no job board found with the saved board name"}` | wrong `board` value |
| 503 | `{"error":"this career site is limiting how often we can read it — try again in a minute"}` | nothing could be read; if some jobs were, the response is `200` with a `warnings` entry |
| 502 | `{"error":"could not fetch jobs from the career page"}` | the career site itself errored or timed out |

---

## `PUT /companies/{id}/location`

Auth: required. Sets the company's office location.

**Request** — either a pin:
```json
{ "office_address": "MG Road", "lat": 12.9756, "lng": 77.6066 }
```
or just an address, which the server looks up (Nominatim, OpenStreetMap):
```json
{ "office_address": "Koramangala, Bengaluru" }
```
`{}` clears the location. An address lookup can take a second or two.

**Success — `200`** — the updated `Company` object.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"invalid request body"}` | malformed JSON |
| 400 | `{"error":"lat and lng must be sent together"}` | |
| 400 | `{"error":"lat must be -90..90 and lng -180..180"}` | |
| 400 | `{"error":"couldn't find that address; try a fuller address or drop a pin on the map"}` | no geocoding result |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 404 | `{"error":"company not found"}` | |
| 502 | `{"error":"address lookup failed, try again or drop a pin on the map"}` | Nominatim errored or timed out |

## `GET /geocode`

Auth: required. `GET /geocode?address=Udupi, Karnataka` (URL-encoded)

Finds a place by name, so a user can set their own location by hand when the
browser gets it wrong. Nothing is saved. Can take a second or two.

**Success — `200`**
```json
{ "name": "Udupi, Udupi taluk, Udupi, Karnataka, India", "lat": 13.3419, "lng": 74.7473 }
```

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"address is required"}` | missing or blank |
| 400 | `{"error":"couldn't find that address; try a fuller address or drop a pin on the map"}` | no geocoding result |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 502 | `{"error":"address lookup failed, try again or drop a pin on the map"}` | Nominatim errored or timed out |

## `GET /geocode/suggest`

Auth: required. `GET /geocode/suggest?q=udu&lat=12.97&lng=77.59`

Suggests cities, towns, villages and neighbourhoods while a user types.
Wait for a short pause in typing before calling it. `lat` and `lng` are
optional: places around there come first.

**Success — `200`** — up to 6 places, `[]` if none:
```json
[ { "name": "Udupi", "region": "Karnataka, India", "lat": 13.3419, "lng": 74.7473 } ]
```

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"q must be 1 to 100 characters"}` | missing, blank or too long |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 502 | `{"error":"suggestions aren't available right now"}` | Photon errored or took over 5 seconds. `GET /geocode` still works |

## `GET /nearby`

Auth: required. `GET /nearby?lat=12.9716&lng=77.5946&radius_km=10`

`radius_km` is optional (default `10`, max `50`).

**Success — `200`** — the caller's companies with a location inside the
radius, closest first: each is a `Company` object plus `distance_km`.
```json
[ { "...Company...", "distance_km": 1.37 } ]
```
`[]` if none.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"lat and lng query parameters are required"}` | missing, not numbers, or out of range |
| 400 | `{"error":"radius_km must be between 0 and 50"}` | |
| 401 | `{"error":"missing or invalid authorization token"}` | |

## `GET /nearby/places`

Auth: required. Same query parameters as `/nearby`. Returns named offices
from OpenStreetMap around the point, tracked or not, closest first.

Instant where the offices have been imported into the database
(`cmd/importplaces`). Elsewhere it falls back to public map servers, which
**can take up to a minute** on the first request for an area (then cached
for 24 hours per ~5 km area). Show a loading state.

**Success — `200`**
```json
[
  {
    "id": "osm:node/123456",
    "name": "Example Software Pvt Ltd",
    "kind": "it",
    "website": "https://example.com",
    "address": "80 Feet Rd, Bengaluru",
    "lat": 12.9352,
    "lng": 77.6245,
    "distance_km": 4.9,
    "source": "database"
  }
]
```
- `website` and `address` are `""` when OSM has no value.
- `source` is where the list came from: `database`, `overpass` or `photon`.
- `[]` if no source knows of any offices in the area.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | same as `/nearby` | |
| 401 | `{"error":"missing or invalid authorization token"}` | |
| 502 | `{"error":"map data service is busy, try again in a minute"}` | nothing imported for this area and both public servers failed |

## `GET /career-page`

Auth: required. Suggests a career page for a company the user is about to
track (the Track button on Jobs around me). Nothing is saved.

`GET /career-page?name=Exponent%20Energy&website=`

- `name` (required, up to 200 characters): the company name.
- `website` (optional): its website, if known. Bare domains like
  `example.com` are accepted.

Usually answers in under a second; **can take up to 20 seconds** when a
company website is slow. Show a loading state.

**Success — `200`** (always, even when nothing is found)
```json
{
  "career_url": "https://apply.workable.com/exponent-energy/",
  "platform": "workable",
  "board": "exponent-energy",
  "found": true,
  "how": "Workable board \"exponent-energy\" (registered as \"Exponent Energy\")"
}
```
- `found: true` means a job board CronFetch can read. `career_url` is then
  that board's public page, which `POST /companies` recognises without
  re-detecting the platform.
- `found: false` with a `career_url`: the company's website or a careers
  page on it; the job board wasn't recognised.
- `found: false` with `career_url: ""`: nothing found.
- `how` is a plain-English note to show the user, so they can judge whether
  it's the right company.

**Errors**
| Status | Body | When |
|---|---|---|
| 400 | `{"error":"name is required (up to 200 characters)"}` | |
| 401 | `{"error":"missing or invalid authorization token"}` | |

---

## `GET /health`

Auth: none. For monitoring/uptime checks, not really a frontend-facing endpoint.

**Success — `200`**
```json
{ "status": "online", "db": "online" }
```
`db` can be `"unreachable"` while `status` stays `"online"` and the HTTP
status is still `200` — check the `db` field itself, not just the status code.

---

## Things the frontend should know that aren't in any single response

- **No real-time push.** New-job notifications are sent to a fixed Telegram
  chat server-side, not to the frontend. There's no websocket/SSE endpoint —
  if you want "new job" UI state, you'd poll `GET /companies/{id}/jobs` and
  diff client-side.
- **No pagination anywhere** (`GET /companies`, the `jobs` array). Fine at
  current scale; will need addressing if a user tracks many companies or a
  company has very long job lists.
- **Rate limiting:** none exists yet, on any endpoint including `/signup`/`/login`.
