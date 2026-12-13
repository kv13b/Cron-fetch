package fetcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// Recipe describes how to read a job system's JSON API, so a system can be
// added as a row in the job_platforms table instead of Go code. See
// docs/platform-recipes.md for what each field means.
type Recipe struct {
	Name string
	// URLPattern recognises a career URL on this system. Its named groups,
	// e.g. (?P<site>...), become placeholders such as {site} in the
	// templates. It's also looked for in a career page's HTML, for company
	// pages that link to the system.
	URLPattern   string
	Method       string            // GET or POST
	URLTemplate  string            // may use {board}, {page}, {offset}, {size}
	Headers      map[string]string // extra request headers
	BodyTemplate string            // POST body, same placeholders
	Paging       string            // none, page or offset
	PageSize     int
	FirstPage    int
	JobsPath     string // where the list of jobs is; "" if the response is the list
	TotalPath    string // where the total job count is, if given
	// Fields maps id, title, location, url and description to paths inside
	// one job. Location may list several paths; their values are joined.
	Fields         map[string]Paths
	JobURLTemplate string // builds the link from {id}, {board} and named values when there's no url field
}

// placeholderRe finds a template placeholder that had no value.
var placeholderRe = regexp.MustCompile(`\{[A-Za-z_]+\}`)

// values returns the placeholders for a company: {board}, plus the named
// groups of URLPattern, read from the career URL or, failing that, from the
// board (which holds the system's URL when a company page linked to it).
func (r Recipe) values(careerURL, board string) map[string]string {
	vals := map[string]string{"board": board}
	if r.URLPattern == "" {
		return vals
	}
	re, err := regexp.Compile(r.URLPattern)
	if err != nil {
		return vals
	}
	m := re.FindStringSubmatch(careerURL)
	if m == nil {
		m = re.FindStringSubmatch(board)
	}
	for i, name := range re.SubexpNames() {
		if name != "" && m != nil {
			vals[name] = m[i]
		}
	}
	return vals
}

// fill replaces the placeholders in a template; escape path-escapes the
// values, for URLs.
func fill(tmpl string, vals map[string]string, escape bool) string {
	pairs := make([]string, 0, 2*len(vals))
	for k, v := range vals {
		if escape {
			v = url.PathEscape(v)
		}
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// recipeMatching returns the recipe whose URLPattern matches s, if any.
func recipeMatching(s string) (Recipe, string, bool) {
	m := recipes.Load()
	if m == nil {
		return Recipe{}, "", false
	}
	for _, r := range *m {
		if r.URLPattern == "" {
			continue
		}
		if re, err := regexp.Compile(r.URLPattern); err == nil {
			if found := re.FindString(s); found != "" {
				return r, found, true
			}
		}
	}
	return Recipe{}, "", false
}

// Paths is one or more JSON paths. In the database it's either a string or
// a list of strings.
type Paths []string

func (p *Paths) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*p = Paths{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("a field must be a path or a list of paths: %w", err)
	}
	*p = many
	return nil
}

// recipes holds the working recipes by name, loaded from the database.
var recipes atomic.Pointer[map[string]Recipe]

// SetRecipes replaces the recipes FetchJobs uses. A platform with a recipe
// is read through it; others keep their Go reader.
func SetRecipes(rs []Recipe) {
	m := make(map[string]Recipe, len(rs))
	for _, r := range rs {
		m[r.Name] = r
	}
	recipes.Store(&m)
}

func recipeFor(platform string) (Recipe, bool) {
	m := recipes.Load()
	if m == nil || platform == "" {
		return Recipe{}, false
	}
	r, ok := (*m)[platform]
	return r, ok
}

// maxRecipeBody bounds one API response, and maxRecipePages the pages read
// when no cap is given, so a misbehaving site can't keep the server reading.
const (
	maxRecipeBody  = 20 << 20
	maxRecipePages = 200
)

// FetchRecipeJobs reads a company's jobs through a recipe. board is the
// company's ID on the system. maxPages caps how many pages are read when
// the recipe pages (0 means no cap).
func FetchRecipeJobs(ctx context.Context, r Recipe, careerURL, board string, maxPages int) ([]Job, error) {
	vals := r.values(careerURL, board)
	if board == "" {
		delete(vals, "board") // so a template needing one is reported as missing it
	}

	paged := (r.Paging == "page" || r.Paging == "offset") && r.PageSize > 0
	if maxPages <= 0 || maxPages > maxRecipePages {
		maxPages = maxRecipePages
	}

	var jobs []Job
	for i := 0; ; i++ {
		page := r.FirstPage + i
		vals["page"], vals["offset"], vals["size"] = strconv.Itoa(page), strconv.Itoa(i*r.PageSize), strconv.Itoa(r.PageSize)
		data, err := r.request(ctx, vals)
		if err != nil {
			return nil, err
		}

		list := lookup(data, r.JobsPath)
		for _, item := range list {
			if job, ok := r.job(item, vals); ok {
				jobs = append(jobs, job)
			}
		}

		if !paged || len(list) == 0 || i+1 >= maxPages {
			break
		}
		// With a total, trust it: some APIs (Oracle) return a few less than a
		// full page mid-way. Without one, a short page is the last one.
		if total, err := strconv.Atoi(firstValue(data, r.TotalPath)); err == nil {
			if (i+1)*r.PageSize >= total {
				break
			}
		} else if len(list) < r.PageSize {
			break
		}
	}
	return jobs, nil
}

// request sends one page's request and decodes the JSON response.
func (r Recipe) request(ctx context.Context, vals map[string]string) (any, error) {
	reqURL, reqBody := fill(r.URLTemplate, vals, true), fill(r.BodyTemplate, vals, false)
	if placeholderRe.MatchString(reqURL) || placeholderRe.MatchString(reqBody) {
		return nil, ErrMissingBoard // the company's ID on the system couldn't be worked out
	}

	var body io.Reader
	if reqBody != "" {
		body = strings.NewReader(reqBody)
	}
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return nil, fmt.Errorf("building %s request: %w", r.Name, err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching %s jobs: %w", r.Name, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrBoardNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s returned status %d", r.Name, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRecipeBody))
	if err != nil {
		return nil, fmt.Errorf("reading %s response: %w", r.Name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keeps long numeric job IDs exact
	var data any
	if err := dec.Decode(&data); err != nil {
		return nil, fmt.Errorf("decoding %s response: %w", r.Name, err)
	}
	return data, nil
}

// job builds a Job from one item of the list. Items without a title are
// skipped.
func (r Recipe) job(item any, vals map[string]string) (Job, bool) {
	field := func(name string) string {
		for _, p := range r.Fields[name] {
			if s := firstValue(item, p); s != "" {
				return s
			}
		}
		return ""
	}

	title := field("title")
	if title == "" {
		return Job{}, false
	}
	id := field("id")
	link := field("url")
	if link == "" && r.JobURLTemplate != "" {
		withID := map[string]string{"id": id}
		for k, v := range vals {
			withID[k] = v
		}
		link = fill(r.JobURLTemplate, withID, true)
	}
	if id == "" {
		id = link
	}

	var locations []string
	for _, p := range r.Fields["location"] {
		for _, v := range lookup(item, p) {
			locations = append(locations, jsonText(v))
		}
	}

	return Job{ID: id, Title: title, Location: joinUnique(locations), URL: link}.withExperience(field("description")), true
}

// lookup follows a dot path ("categories.location") into decoded JSON and
// returns every value it reaches: lists along the way are walked through,
// and a list at the end is returned item by item. A segment may filter a
// list by a field containing some text, case-insensitively:
// "metadata[name~location].value" reads value from the metadata items whose
// name contains "location". An empty path returns the value itself (as its
// items if it's a list).
func lookup(v any, path string) []any {
	current := []any{v}
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			key, filterKey, filterText := parseSegment(seg)
			var next []any
			for _, c := range spread(current) {
				m, ok := c.(map[string]any)
				if !ok {
					continue
				}
				val, ok := m[key]
				if !ok {
					continue
				}
				if filterKey == "" {
					next = append(next, val)
					continue
				}
				for _, e := range spread([]any{val}) {
					em, _ := e.(map[string]any)
					if strings.Contains(strings.ToLower(jsonText(em[filterKey])), filterText) {
						next = append(next, e)
					}
				}
			}
			current = next
		}
	}
	var out []any
	for _, c := range spread(current) {
		if c != nil {
			out = append(out, c)
		}
	}
	return out
}

// spread replaces each list in values with its items.
func spread(values []any) []any {
	var out []any
	for _, v := range values {
		if list, ok := v.([]any); ok {
			out = append(out, list...)
		} else {
			out = append(out, v)
		}
	}
	return out
}

// parseSegment splits "metadata[name~location]" into its key and filter.
func parseSegment(seg string) (key, filterKey, filterText string) {
	open := strings.IndexByte(seg, '[')
	if open < 0 || !strings.HasSuffix(seg, "]") {
		return seg, "", ""
	}
	filterKey, filterText, ok := strings.Cut(seg[open+1:len(seg)-1], "~")
	if !ok {
		return seg, "", ""
	}
	return seg[:open], filterKey, strings.ToLower(filterText)
}

// firstValue is the first non-empty text at a path, or "".
func firstValue(v any, path string) string {
	if path == "" {
		return ""
	}
	for _, x := range lookup(v, path) {
		if s := jsonText(x); s != "" {
			return s
		}
	}
	return ""
}

// ParseRecipeFields decodes a job_platforms fields column.
func ParseRecipeFields(raw []byte) (map[string]Paths, error) {
	fields := map[string]Paths{}
	if len(raw) == 0 {
		return fields, nil
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if len(fields["title"]) == 0 {
		return nil, errors.New("fields has no title path")
	}
	return fields, nil
}
