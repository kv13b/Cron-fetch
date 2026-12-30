package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// spire2growAPIBase is a variable so tests can point it at a local server.
var spire2growAPIBase = "https://io.spire2grow.com/ies/v1/p/requisition/_search"

const spire2growPageSize = 50

// spire2growWorkspaces maps career-site hosts to their spire2grow workspace
// ID, the board name for this platform. The ID isn't in the site's page or
// app code, so it can't be detected.
//
// shortcut: a hand-kept list (Myntra only); find how the app looks the ID up
// from its hostname if more companies on spire2grow come along.
var spire2growWorkspaces = map[string]string{
	"jobs.myntra.com":    "MYNTRA-93as3",
	"careers.myntra.com": "MYNTRA-93as3",
}

// spire2growJobSites is where each workspace's job pages are:
// <site>/jobs/<display ID>, as the site's own Share button links to them.
var spire2growJobSites = map[string]string{
	"MYNTRA-93as3": "https://jobs.myntra.com",
}

// FetchSpire2GrowJobs reads a spire2grow workspace's open requisitions
// through the public API its career sites use. Jobs link to careerURL where
// their own page isn't known.
func FetchSpire2GrowJobs(ctx context.Context, workspace, careerURL string, maxPages int) ([]Job, error) {
	if workspace == "" {
		return nil, ErrMissingBoard
	}

	var jobs []Job
	for page := 1; maxPages <= 0 || page <= maxPages; page++ {
		var payload struct {
			Total    int `json:"total"`
			Entities []struct {
				ID          any    `json:"id"`
				DisplayID   any    `json:"displayId"`
				JobTitle    string `json:"jobTitle"`
				JobLocation []struct {
					City           string `json:"city"`
					State          string `json:"state"`
					Country        string `json:"country"`
					FQLocationName string `json:"fqLocationName"`
				} `json:"jobLocation"`
				Experience *struct {
					From *int `json:"from"`
					To   *int `json:"to"`
				} `json:"requiredExperienceInMonths"`
			} `json:"entities"`
		}
		if err := getSpire2Grow(ctx, workspace, page, &payload); err != nil {
			return nil, err
		}

		for _, e := range payload.Entities {
			var locations []string
			for _, l := range e.JobLocation {
				loc := l.FQLocationName
				if loc == "" {
					loc = joinParts(l.City, l.State, l.Country)
				}
				locations = append(locations, loc)
			}
			id, displayID := jsonText(e.ID), jsonText(e.DisplayID)
			if id == "" {
				id = displayID
			}
			link := careerURL
			if site := spire2growJobSites[workspace]; site != "" && displayID != "" {
				link = site + "/jobs/" + url.PathEscape(displayID)
			}
			job := Job{ID: id, Title: strings.TrimSpace(e.JobTitle), Location: joinUnique(locations), URL: link}
			if e.Experience != nil {
				job = job.withMonths(e.Experience.From, e.Experience.To)
			}
			jobs = append(jobs, job)
		}
		if len(payload.Entities) == 0 || len(jobs) >= payload.Total {
			break
		}
	}
	return jobs, nil
}

func getSpire2Grow(ctx context.Context, workspace string, page int, v any) error {
	q := url.Values{
		"page":              {strconv.Itoa(page)},
		"size":              {strconv.Itoa(spire2growPageSize)},
		"selectedSortOrder": {"desc"},
		"selectedSortField": {"postedOn"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spire2growAPIBase+"?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("WorkspaceId", workspace)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("language", "en")

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching spire2grow jobs: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("spire2grow returned status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decoding spire2grow response: %w", err)
	}
	return nil
}

// withMonths attaches an experience range given in months (96-144 becomes
// "8-12 years"). The upper bound rounds up so a job isn't wrongly excluded.
func (j Job) withMonths(from, to *int) Job {
	switch {
	case from != nil && to != nil:
		lo, hi := *from/12, (*to+11)/12
		j.expMin, j.expMax, j.Experience = &lo, &hi, fmt.Sprintf("%d-%d years", lo, hi)
	case from != nil:
		lo := *from / 12
		j.expMin, j.Experience = &lo, fmt.Sprintf("%d+ years", lo)
	case to != nil:
		lo, hi := 0, (*to+11)/12
		j.expMin, j.expMax, j.Experience = &lo, &hi, fmt.Sprintf("up to %d years", hi)
	}
	return j
}
