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
	"net/http"
	"net/url"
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
// 15s the shared client allows.
var firecrawlClient = &http.Client{Timeout: 75 * time.Second, Transport: httpClient.Transport}

var firecrawl struct {
	sync.RWMutex
	key         string
	base        string // server root, no trailing slash or /v2
	minInterval time.Duration
}

// SetFirecrawl stores the Firecrawl settings. An empty key disables it. baseURL
// is the server root; blanks, a trailing "/" and a trailing "/v2" are dropped.
// minInterval is not used yet.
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
}

func firecrawlEnabled() bool {
	firecrawl.RLock()
	defer firecrawl.RUnlock()
	return firecrawl.key != ""
}

// firecrawlJobID names a job from its link. Step 3 replaces only this body
// with a normalizing version.
func firecrawlJobID(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return "fc:" + hex.EncodeToString(sum[:])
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
		link := u.String()
		if len(link) > maxFirecrawlURL {
			continue
		}
		if strings.TrimRight(link, "/") == strings.TrimRight(page.String(), "/") {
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
		return nil, errors.New("firecrawl found no jobs")
	}
	return jobs, nil
}
