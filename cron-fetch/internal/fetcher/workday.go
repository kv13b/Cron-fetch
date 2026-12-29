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
	"slices"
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
	Facets      []workdayFacet   `json:"facets"`
}

type workdayPosting struct {
	Title         string   `json:"title"`
	ExternalPath  string   `json:"externalPath"`
	LocationsText string   `json:"locationsText"`
	BulletFields  []string `json:"bulletFields"`
}

// FetchWorkdayJobs reads a company's Workday career site through the JSON
// endpoint its own page uses. Everything needed (tenant, site) comes from
// the URL. With locations, only the jobs in them are read: Workday lists at
// most 2,000 jobs, and blocks us long before that. maxPages caps how many
// pages (20 jobs each) are read per location. If Workday limits our requests
// midway, the jobs read so far come with a *PartialError.
func FetchWorkdayJobs(ctx context.Context, careerURL string, maxPages int, locations ...string) ([]Job, error) {
	site, ok := parseWorkdayURL(careerURL)
	if !ok {
		return nil, ErrUnsupportedPlatform
	}
	endpoint := workdayAPIURL(site)

	searches := []workdaySearch{{}} // everything
	if len(locations) > 0 {
		p, err := readWorkdayPage(ctx, endpoint, workdaySearch{}, 0)
		if err != nil {
			return nil, fmt.Errorf("location list: %w", err)
		}
		if places := locationFacets(p.Facets); len(places) > 0 {
			searches = workdaySearches(places, locations)
		}
	}

	// One page at a time: Workday blocks an address for a while after a burst
	// of requests, about 9 when last measured, counting every company's site.
	var jobs []Job
	seen := make(map[string]bool) // jobs posted mid-scan shift the offsets and repeat a listing
	for _, search := range searches {
		totalPages := 1
		for page := 0; page < totalPages; page++ {
			p, err := readWorkdayPage(ctx, endpoint, search, page*workdayPageSize)
			if errors.Is(err, ErrRateLimited) && len(jobs) > 0 {
				return jobs, &PartialError{Read: len(jobs)}
			}
			if err != nil {
				return nil, fmt.Errorf("page %d: %w", page+1, err)
			}

			if page == 0 { // Workday only reports the total on the first page; later pages say 0
				totalPages = (p.Total + workdayPageSize - 1) / workdayPageSize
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

				job := Job{
					ID:       id,
					Title:    strings.TrimSpace(posting.Title),
					Location: posting.location(id),
					URL:      "https://" + site.Host + "/" + site.Site + posting.ExternalPath,
				}
				// The listing may only say "2 Locations", or not that it's remote.
				if search.place != "" && !matchesLocation(job, search.location) {
					job.Location = strings.TrimPrefix(job.Location+"; "+search.place, "; ")
				}
				jobs = append(jobs, job)
			}
		}
	}
	return jobs, nil
}

// workdayFacet is a filter on the career site, or one of its options: both
// have the same shape. Some filters hold other filters instead of options.
type workdayFacet struct {
	Parameter  string         `json:"facetParameter"`
	Descriptor string         `json:"descriptor"`
	ID         string         `json:"id"`
	Count      int            `json:"count"`
	Values     []workdayFacet `json:"values"`
}

// workdaySearch reads the jobs in one of a company's locations, by the site's
// own filter. The zero value reads every job.
type workdaySearch struct {
	param    string
	ids      []string
	location string // as saved for the company
	place    string // what the filter says about the jobs it returns
}

// locationFacets returns the filters about where a job is. Their names differ
// between companies: locations, locationHierarchy1, Location_Country, remoteType.
func locationFacets(facets []workdayFacet) []workdayFacet {
	var found []workdayFacet
	for _, f := range facets {
		if len(f.Values) > 0 && len(f.Values[0].Values) > 0 {
			found = append(found, locationFacets(f.Values)...)
			continue
		}
		name := strings.ToLower(f.Parameter)
		if strings.Contains(name, "location") || strings.Contains(name, "country") || strings.Contains(name, "remote") {
			found = append(found, f)
		}
	}
	return found
}

// workdaySearches finds the options for each location. One that no option
// matches has no jobs. "Bangalore, India" is looked for as a whole, then as
// "Bangalore": some sites filter by city and country separately.
func workdaySearches(facets []workdayFacet, locations []string) []workdaySearch {
	var searches []workdaySearch
	for _, location := range locations {
		s := searchPlace(facets, location)
		if s.ids == nil {
			city, _, _ := strings.Cut(location, ",")
			s = searchPlace(facets, city)
		}
		s.location = location
		known := slices.ContainsFunc(searches, func(o workdaySearch) bool { // Bangalore and Bengaluru
			return o.param == s.param && slices.Equal(o.ids, s.ids)
		})
		if s.ids != nil && !known {
			searches = append(searches, s)
		}
	}
	return searches
}

// searchPlace selects the options naming a place, from the filter where they
// cover the most jobs. Whole words are compared, so India isn't Indianapolis.
func searchPlace(facets []workdayFacet, place string) workdaySearch {
	placeWords := func(s string) []string { return words(sameCity.Replace(strings.ToLower(s))) }
	want := placeWords(place)
	if len(want) == 0 {
		return workdaySearch{}
	}

	var best workdaySearch
	most := -1
	for _, f := range facets {
		s, jobs := workdaySearch{param: f.Parameter, place: strings.TrimSpace(place)}, 0
		for _, option := range f.Values {
			have := placeWords(option.Descriptor)
			if slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(have, w) }) {
				continue
			}
			s.ids = append(s.ids, option.ID)
			s.place = option.Descriptor
			jobs += option.Count
		}
		if len(s.ids) > 1 { // which of them a job is in isn't known
			s.place = strings.TrimSpace(place)
		}
		if s.ids != nil && jobs > most {
			best, most = s, jobs
		}
	}
	return best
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

// readWorkdayPage reads one page, waiting out rate limits in background work.
func readWorkdayPage(ctx context.Context, endpoint string, search workdaySearch, offset int) (workdayPage, error) {
	p, err := fetchWorkdayPage(ctx, endpoint, search, offset)
	for wait := 0; errors.Is(err, ErrRateLimited) && isBackground(ctx) && wait < workdayMaxWaits; wait++ {
		select {
		case <-time.After(workdayWait):
			p, err = fetchWorkdayPage(ctx, endpoint, search, offset)
		case <-ctx.Done():
			return workdayPage{}, ctx.Err()
		}
	}
	return p, err
}

func fetchWorkdayPage(ctx context.Context, endpoint string, search workdaySearch, offset int) (workdayPage, error) {
	applied := map[string][]string{}
	if search.ids != nil {
		applied[search.param] = search.ids
	}
	body, err := json.Marshal(map[string]any{
		"appliedFacets": applied,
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
