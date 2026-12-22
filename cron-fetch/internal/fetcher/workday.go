package fetcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// workdayPageSize is Workday's maximum: a larger limit is rejected with 400.
const workdayPageSize = 20

// workdayMaxWaits is how many times in a row background work waits
// workdayWait for a rate limit to lift. A block lasts over 40 seconds.
const workdayMaxWaits = 3

var workdayWait = time.Minute // a variable so tests don't wait

// workdayLocale matches URL segments like "en-US" so they aren't mistaken
// for the career site's name.
var workdayLocale = regexp.MustCompile(`^[a-z]{2}(-[A-Za-z]{2})?$`)

type workdaySite struct {
	Host   string // e.g. nvidia.wd5.myworkdayjobs.com
	Tenant string // e.g. nvidia
	Site   string // e.g. NVIDIAExternalCareerSite
}

// workdayAPIURL is a variable so tests can point it at a local server.
var workdayAPIURL = func(s workdaySite) string {
	return "https://" + s.Host + "/wday/cxs/" + s.Tenant + "/" + s.Site + "/jobs"
}

// parseWorkdayURL pulls the tenant and site name out of a Workday career
// URL such as https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite.
func parseWorkdayURL(careerURL string) (workdaySite, bool) {
	u, err := url.Parse(careerURL)
	if err != nil {
		return workdaySite{}, false
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".myworkdayjobs.com") {
		return workdaySite{}, false
	}

	for _, segment := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if segment == "" || workdayLocale.MatchString(segment) {
			continue
		}
		return workdaySite{Host: host, Tenant: strings.Split(host, ".")[0], Site: segment}, true
	}
	return workdaySite{}, false
}

type workdayPage struct {
	Total       int              `json:"total"`
	JobPostings []workdayPosting `json:"jobPostings"`
}

type workdayPosting struct {
	Title         string   `json:"title"`
	ExternalPath  string   `json:"externalPath"`
	LocationsText string   `json:"locationsText"`
	BulletFields  []string `json:"bulletFields"`
}

// FetchWorkdayJobs reads a company's Workday career site through the JSON
// endpoint its own page uses. Everything needed (tenant, site) comes from
// the URL. maxPages caps how many pages (20 jobs each) are read. If Workday
// limits our requests midway, the jobs read so far come with a *PartialError.
//
// Jobs with several locations only say "2 Locations" in the listing, so
// location filters can't match them without reading each job's detail page.
func FetchWorkdayJobs(ctx context.Context, careerURL string, maxPages int) ([]Job, error) {
	site, ok := parseWorkdayURL(careerURL)
	if !ok {
		return nil, ErrUnsupportedPlatform
	}
	endpoint := workdayAPIURL(site)

	// One page at a time: Workday blocks an address for a while after a burst
	// of requests, about 9 when last measured.
	var jobs []Job
	seen := make(map[string]bool) // jobs posted mid-scan shift the offsets and repeat a listing
	total, totalPages := 0, 1
	for page := 0; page < totalPages; page++ {
		p, err := fetchWorkdayPage(ctx, endpoint, page*workdayPageSize)
		for wait := 0; errors.Is(err, ErrRateLimited) && isBackground(ctx) && wait < workdayMaxWaits; wait++ {
			select {
			case <-time.After(workdayWait):
				p, err = fetchWorkdayPage(ctx, endpoint, page*workdayPageSize)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if errors.Is(err, ErrRateLimited) && len(jobs) > 0 {
			return jobs, &PartialError{Read: len(jobs), Total: total}
		}
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", page+1, err)
		}

		if page == 0 { // Workday only reports the total on the first page; later pages say 0
			total = p.Total
			totalPages = (total + workdayPageSize - 1) / workdayPageSize
			if maxPages > 0 && totalPages > maxPages {
				totalPages = maxPages
			}
		}
		for _, posting := range p.JobPostings {
			id := posting.id()
			if seen[id] {
				continue
			}
			seen[id] = true

			jobs = append(jobs, Job{
				ID:       id,
				Title:    strings.TrimSpace(posting.Title),
				Location: posting.location(id),
				URL:      "https://" + site.Host + "/" + site.Site + posting.ExternalPath,
			})
		}
	}
	return jobs, nil
}

// id is the requisition number. Which bullet holds it depends on the company
// (Thomson Reuters lists the city first), but the job's path ends with it,
// sometimes with a repost number: ".../Data-Scientist_JREQ206627-1".
func (p workdayPosting) id() string {
	suffix := p.ExternalPath[strings.LastIndex(p.ExternalPath, "_")+1:]
	for _, b := range p.BulletFields {
		if b != "" && (suffix == b || strings.HasPrefix(suffix, b+"-")) {
			return b
		}
	}
	return p.ExternalPath
}

// location is the listing's own text. Companies that leave it out show places
// as bullets instead, without the country, which is in the job's path:
// "/job/India-Hyderabad-Telangana/...".
func (p workdayPosting) location(id string) string {
	if text := strings.TrimSpace(p.LocationsText); text != "" {
		return text
	}
	var places []string
	if parts := strings.Split(p.ExternalPath, "/"); len(parts) > 3 { // "", job, place, title
		places = append(places, strings.ReplaceAll(parts[2], "-", " "))
	}
	for _, b := range p.BulletFields {
		if b == id {
			continue
		}
		for _, place := range strings.Split(b, ";") {
			place = strings.TrimSpace(place)
			if place != "" && !strings.Contains(strings.Join(places, "; "), place) {
				places = append(places, place)
			}
		}
	}
	return strings.Join(places, "; ")
}

func fetchWorkdayPage(ctx context.Context, endpoint string, offset int) (workdayPage, error) {
	body, err := json.Marshal(map[string]any{
		"appliedFacets": map[string]any{},
		"limit":         workdayPageSize,
		"offset":        offset,
		"searchText":    "",
	})
	if err != nil {
		return workdayPage{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return workdayPage{}, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := httpClient.Do(req)
	if err != nil {
		return workdayPage{}, fmt.Errorf("fetching workday jobs: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return workdayPage{}, ErrWorkdaySiteNotFound
	case resp.StatusCode == http.StatusTooManyRequests:
		return workdayPage{}, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return workdayPage{}, fmt.Errorf("workday returned status %d", resp.StatusCode)
	}

	var page workdayPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return workdayPage{}, fmt.Errorf("decoding workday response: %w", err)
	}
	return page, nil
}
