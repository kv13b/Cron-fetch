package fetcher

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// jsonLDJobs is the fallback for career sites on no platform we know: many
// publish their openings as schema.org JobPosting data (for Google Jobs) in
// the page itself. It reads the career URL's own page only, and returns
// nothing if the page has no such data or can't be loaded.
//
// shortcut: reads one page, so no pagination and no "load more" lists, and
// sites that put JobPosting only on individual job pages give nothing; follow
// the listing's job links if that turns out to matter.
func jsonLDJobs(ctx context.Context, careerURL string) []Job {
	page, ok := fetchPage(ctx, careerURL)
	if !ok {
		return nil
	}
	return parseJSONLDJobs(page, careerURL)
}

func parseJSONLDJobs(page, careerURL string) []Job {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return nil
	}
	base, err := url.Parse(careerURL)
	if err != nil {
		return nil
	}

	var postings []map[string]any
	doc.Find(`script[type="application/ld+json"]`).Each(func(_ int, s *goquery.Selection) {
		var data any
		if json.Unmarshal([]byte(s.Text()), &data) == nil { // a broken block shouldn't hide the others
			collectPostings(data, &postings)
		}
	})

	var jobs []Job
	seen := make(map[string]bool)
	for _, p := range postings {
		title := html.UnescapeString(firstText(p["title"], p["name"]))
		if title == "" {
			continue
		}
		link := careerURL
		if u := jsonText(p["url"]); u != "" {
			if abs, err := base.Parse(u); err == nil {
				link = abs.String()
			}
		}
		location := jsonLDLocation(p)
		id := firstText(p["identifier"])
		if id == "" {
			id = link
			if link == careerURL { // no per-job link: the title is all that tells jobs apart
				id = title + "|" + location
			}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		jobs = append(jobs, Job{ID: id, Title: title, Location: location, URL: link})
	}
	return jobs
}

// collectPostings finds JobPosting objects at the top level of a JSON-LD
// block, in lists, and inside @graph and ItemList wrappers.
func collectPostings(v any, out *[]map[string]any) {
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			collectPostings(e, out)
		}
	case map[string]any:
		if hasType(t["@type"], "JobPosting") {
			*out = append(*out, t)
			return
		}
		for _, k := range []string{"@graph", "itemListElement", "item", "mainEntity"} {
			collectPostings(t[k], out)
		}
	}
}

func hasType(v any, want string) bool {
	switch t := v.(type) {
	case string:
		return t == want
	case []any:
		for _, e := range t {
			if hasType(e, want) {
				return true
			}
		}
	}
	return false
}

// jsonText reads a JSON-LD value that may be a string, a number or a
// {"value": ...} / {"name": ...} object (as "identifier" and "addressCountry" are).
func jsonText(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	case map[string]any:
		return firstText(t["value"], t["name"])
	}
	return ""
}

func firstText(values ...any) string {
	for _, v := range values {
		if s := jsonText(v); s != "" {
			return s
		}
	}
	return ""
}

// jsonLDLocation joins the posting's places ("Karkala, Karnataka, India");
// remote-only postings say so.
func jsonLDLocation(p map[string]any) string {
	var places []any
	switch t := p["jobLocation"].(type) {
	case []any:
		places = t
	case map[string]any:
		places = []any{t}
	}

	var out []string
	for _, pl := range places {
		m, _ := pl.(map[string]any)
		var parts []string
		switch a := m["address"].(type) {
		case string:
			parts = append(parts, strings.TrimSpace(a))
		case map[string]any:
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if s := jsonText(a[k]); s != "" {
					parts = append(parts, s)
				}
			}
		}
		if s := strings.Join(parts, ", "); s != "" {
			out = append(out, html.UnescapeString(s))
		}
	}
	if len(out) == 0 && jsonText(p["jobLocationType"]) == "TELECOMMUTE" {
		return "Remote"
	}
	return strings.Join(out, "; ")
}
