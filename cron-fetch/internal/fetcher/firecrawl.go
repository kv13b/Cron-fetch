package fetcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultFirecrawlBase = "https://api.firecrawl.dev"
	maxFirecrawlJobs     = 500
	maxFirecrawlText     = 300  // runes, title and location
	maxFirecrawlURL      = 2048 // bytes; longer links are dropped
	maxServerMessage     = 200  // runes

	// FirecrawlIDPrefix starts the ID of every job read by Firecrawl.
	FirecrawlIDPrefix = "fc:"
)

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// serverMessage makes a server-supplied error text safe to log: the key is
// redacted first, so a key straddling the cut can't survive, then it is capped.
func serverMessage(s, key string) string {
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	return truncateRunes(s, maxServerMessage)
}

// firecrawlClient has its own timeout: a scrape can take far longer than the
// 15s the shared client allows. Its address comes from our own settings, so a
// self-hosted Firecrawl may be on a private one.
var firecrawlClient = &http.Client{Timeout: 75 * time.Second}

var firecrawl struct {
	sync.RWMutex
	key         string
	base        string // server root, no trailing slash or /v2
	minInterval time.Duration
	reads       map[string]*firecrawlRead // by normalized career URL
	store       FirecrawlStore            // nil keeps reads in memory only
}

var errFirecrawlNoJobs = errors.New("firecrawl found no jobs")

// FirecrawlStore keeps paid reads across restarts. No jobs means Firecrawl
// found none; a zero time means the page has no saved read.
type FirecrawlStore interface {
	Load(ctx context.Context, careerURL string) (jobs []Job, readAt time.Time, err error)
	Save(ctx context.Context, careerURL string, jobs []Job) error
}

// SetFirecrawlStore sets where paid reads are kept.
func SetFirecrawlStore(s FirecrawlStore) {
	firecrawl.Lock()
	defer firecrawl.Unlock()
	firecrawl.store = s
}

// firecrawlRead is one paid read of a career page. jobs and err may only be
// read once done is closed.
type firecrawlRead struct {
	started time.Time
	done    chan struct{}
	jobs    []Job
	err     error
}

// SetFirecrawl stores the Firecrawl settings. An empty key disables it. baseURL
// is the server root; blanks, a trailing "/" and a trailing "/v2" are dropped.
// A career page is read at most once per minInterval.
func SetFirecrawl(key, baseURL string, minInterval time.Duration) {
	base := strings.TrimSpace(baseURL)
	base = strings.TrimSuffix(strings.TrimRight(base, "/"), "/v2")
	base = strings.TrimRight(base, "/")
	if base == "" {
		base = defaultFirecrawlBase
	}
	firecrawl.Lock()
	defer firecrawl.Unlock()
	firecrawl.key, firecrawl.base, firecrawl.minInterval = strings.TrimSpace(key), base, minInterval
	firecrawl.reads = map[string]*firecrawlRead{}
}

func firecrawlEnabled() bool {
	firecrawl.RLock()
	defer firecrawl.RUnlock()
	return firecrawl.key != ""
}

// firecrawlJobs returns the page's jobs from Firecrawl, reusing a read younger
// than minInterval. Failed reads are reused too, since they can cost credits.
// The read outlives ctx, so a caller that gives up doesn't waste it.
func firecrawlJobs(ctx context.Context, careerURL string) ([]Job, error) {
	key, ok := normalizeJobURL(careerURL)
	if !ok {
		key = careerURL
	}

	firecrawl.Lock()
	for k, r := range firecrawl.reads {
		if time.Since(r.started) >= firecrawl.minInterval {
			delete(firecrawl.reads, k)
		}
	}
	r := firecrawl.reads[key]
	if r == nil {
		r = &firecrawlRead{started: time.Now(), done: make(chan struct{})}
		firecrawl.reads[key] = r
		store, minInterval := firecrawl.store, firecrawl.minInterval
		go func() {
			defer close(r.done)
			ctx := context.WithoutCancel(ctx)
			if store != nil {
				jobs, readAt, err := store.Load(ctx, key)
				if err != nil {
					slog.Warn("firecrawl: loading saved read", "error", err, "career_url", careerURL)
				} else if time.Since(readAt) < minInterval {
					firecrawl.Lock()
					r.started = readAt // expires with the saved read
					firecrawl.Unlock()
					if r.jobs = jobs; len(jobs) == 0 {
						r.err = errFirecrawlNoJobs
					}
					slog.Info("firecrawl: using saved read", "career_url", careerURL, "jobs", len(jobs), "read_at", readAt)
					return
				}
			}
			r.jobs, r.err = fetchFirecrawlJobs(ctx, careerURL)
			// Other failures aren't saved, so a restart after fixing the cause tries again.
			if store != nil && (r.err == nil || errors.Is(r.err, errFirecrawlNoJobs)) {
				if err := store.Save(ctx, key, r.jobs); err != nil {
					slog.Warn("firecrawl: saving read", "error", err, "career_url", careerURL)
				}
			}
			if r.err != nil {
				slog.Warn("firecrawl: reading career page", "error", r.err, "career_url", careerURL)
			} else {
				slog.Info("firecrawl: read career page", "career_url", careerURL, "jobs", len(r.jobs))
			}
		}()
	}
	firecrawl.Unlock()

	select {
	case <-r.done:
		return slices.Clone(r.jobs), r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// FromFirecrawl reports whether jobs were read by Firecrawl, whose job IDs
// never match the ones other readers give the same jobs.
func FromFirecrawl(jobs []Job) bool {
	return len(jobs) > 0 && strings.HasPrefix(jobs[0].ID, FirecrawlIDPrefix)
}

// trackingParams are query keys that never identify a job; utm_* is matched by prefix.
var trackingParams = []string{"gclid", "fbclid", "mc_cid", "mc_eid", "gh_src", "lever-source", "_hsenc", "_hsmi"}

// normalizeJobURL gives a link a canonical form for comparing and hashing only
// (never for display). ok is false when raw does not parse.
func normalizeJobURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if p := u.Port(); (p == "80" && u.Scheme == "http") || (p == "443" && u.Scheme == "https") {
		u.Host = strings.TrimSuffix(u.Host, ":"+p)
	}
	u.User = nil
	dropAnchor(u)
	u.Path, u.RawPath = strings.TrimRight(u.Path, "/"), strings.TrimRight(u.RawPath, "/")
	// A query that does not parse is left exactly as written, so distinct jobs stay distinct.
	if q, err := url.ParseQuery(u.RawQuery); err == nil {
		for k, v := range q {
			drop := strings.HasPrefix(strings.ToLower(k), "utm_")
			for _, t := range trackingParams {
				drop = drop || strings.EqualFold(k, t)
			}
			if drop {
				delete(q, k)
			} else {
				sort.Strings(v)
			}
		}
		u.RawQuery = q.Encode() // sorted by key
	}
	return u.String(), true
}

// dropAnchor keeps a fragment that looks like a route ("#/..." or "#!...") and has
// content after the "!" and slashes, because on hash-routed sites it can be the
// job's identity. Anchors (#top) and empty routes (#/, #!, #!/) are dropped.
func dropAnchor(u *url.URL) {
	route := strings.HasPrefix(u.Fragment, "/") || strings.HasPrefix(u.Fragment, "!")
	if !route || strings.Trim(strings.TrimPrefix(u.Fragment, "!"), "/") == "" {
		u.Fragment, u.RawFragment = "", ""
	}
}

// firecrawlJobID names a job from its normalized link, so cosmetic changes
// (case, fragment, tracking params) keep the same ID. An unparsable link is
// hashed as trimmed.
func firecrawlJobID(rawURL string) string {
	norm, ok := normalizeJobURL(rawURL)
	if !ok {
		norm = strings.TrimSpace(rawURL)
	}
	sum := sha256.Sum256([]byte(norm))
	return FirecrawlIDPrefix + hex.EncodeToString(sum[:])
}

const firecrawlPrompt = "List every open job on this page with its title, location and the link to its own posting. Use null when unknown. Do not invent anything."

var firecrawlSchema = map[string]any{
	"type":     "object",
	"required": []string{"jobs"},
	"properties": map[string]any{
		"jobs": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]any{
					"title":    map[string]any{"type": "string"},
					"location": map[string]any{"type": []string{"string", "null"}},
					"url":      map[string]any{"type": []string{"string", "null"}},
				},
			},
		},
	},
}

// fetchFirecrawlJobs asks Firecrawl to read the career page. It never returns
// an empty list with a nil error.
func fetchFirecrawlJobs(ctx context.Context, careerURL string) ([]Job, error) {
	firecrawl.RLock()
	key, base := firecrawl.key, firecrawl.base
	firecrawl.RUnlock()
	if key == "" {
		return nil, errors.New("firecrawl is not configured")
	}
	// Checked here, not in SetFirecrawl, which has no error return. Never echo the value: it may hold userinfo.
	if b, err := url.Parse(base); err != nil || (b.Scheme != "http" && b.Scheme != "https") || b.Host == "" {
		return nil, errors.New("firecrawl base URL must start with http:// or https://")
	}
	page, err := url.Parse(careerURL)
	if err != nil {
		return nil, fmt.Errorf("parsing career URL: %w", err)
	}

	body, err := json.Marshal(map[string]any{
		"url": careerURL,
		"formats": []any{map[string]any{
			"type": "json", "schema": firecrawlSchema, "prompt": firecrawlPrompt,
		}},
		"onlyMainContent": true,
		"timeout":         60000,
		"timeoutBehavior": "fail",
	})
	if err != nil {
		return nil, fmt.Errorf("building firecrawl request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v2/scrape", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("building firecrawl request failed")
	}
	host := req.URL.Host // only the host goes in errors: no userinfo, no key
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")

	resp, err := firecrawlClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drops the URL
		}
		return nil, fmt.Errorf("calling firecrawl at %s: %w", host, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRecipeBody))
	if err != nil {
		return nil, fmt.Errorf("reading firecrawl response from %s: %w", host, err)
	}
	var out struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Data    struct {
			JSON struct {
				Jobs []json.RawMessage `json:"jobs"`
			} `json:"json"`
		} `json:"data"`
	}
	decodeErr := json.Unmarshal(raw, &out)

	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("firecrawl returned status %d", resp.StatusCode)
		if decodeErr == nil && out.Error != "" {
			msg += ": " + serverMessage(out.Error, key)
		}
		return nil, errors.New(msg)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decoding firecrawl response: %w", decodeErr)
	}
	if !out.Success {
		msg := "firecrawl reported failure"
		if out.Error != "" {
			msg += ": " + serverMessage(out.Error, key)
		}
		return nil, errors.New(msg)
	}

	pageNorm, _ := normalizeJobURL(page.String()) // page parsed above, so ok
	var jobs []Job
	seen := map[string]bool{}
	for _, rawJob := range out.Data.JSON.Jobs {
		var it struct {
			Title    string  `json:"title"`
			Location *string `json:"location"`
			URL      *string `json:"url"`
		}
		// A wrongly typed field only costs that one job.
		if json.Unmarshal(rawJob, &it) != nil {
			continue
		}
		title := truncateRunes(strings.TrimSpace(it.Title), maxFirecrawlText)
		if title == "" || it.URL == nil {
			continue
		}
		ref, err := url.Parse(strings.TrimSpace(*it.URL))
		if err != nil {
			continue
		}
		u := page.ResolveReference(ref)
		if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		u.User = nil // keep the real link, minus credentials and anchor fragment
		dropAnchor(u)
		link := u.String()
		if len(link) > maxFirecrawlURL {
			continue
		}
		if n, ok := normalizeJobURL(link); ok && n == pageNorm {
			continue
		}
		id := firecrawlJobID(link)
		if seen[id] {
			continue
		}
		seen[id] = true
		loc := ""
		if it.Location != nil {
			loc = truncateRunes(strings.TrimSpace(*it.Location), maxFirecrawlText)
		}
		jobs = append(jobs, Job{ID: id, Title: title, Location: loc, URL: link})
		if len(jobs) >= maxFirecrawlJobs {
			break
		}
	}
	if len(jobs) == 0 {
		return nil, errFirecrawlNoJobs
	}
	return jobs, nil
}
