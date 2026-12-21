package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const fcKey = "test-key-123"

// fcServer answers every request with status and body, recording the last one.
func fcServer(t *testing.T, status int, body string) (*httptest.Server, *http.Request, *map[string]any) {
	t.Helper()
	var got http.Request
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r
		json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &got, &sent
}

func fcSetup(t *testing.T, base string) {
	t.Helper()
	SetFirecrawl(fcKey, base, 0)
	t.Cleanup(func() { SetFirecrawl("", "", 0) })
}

func fcRun(t *testing.T, status int, body string) ([]Job, error) {
	t.Helper()
	srv, _, _ := fcServer(t, status, body)
	fcSetup(t, srv.URL)
	return fetchFirecrawlJobs(context.Background(), "https://acme.example/careers")
}

func fcWrap(jobs string) string {
	return `{"success":true,"data":{"json":{"jobs":` + jobs + `}}}`
}

func TestFirecrawlValid(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":" Engineer ","location":" Pune ","url":"https://acme.example/jobs/1"},
		{"title":"Rel","location":null,"url":"/jobs/2"}]`))
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs=%v err=%v", jobs, err)
	}
	if jobs[0].Title != "Engineer" || jobs[0].Location != "Pune" || jobs[0].URL != "https://acme.example/jobs/1" || jobs[0].Experience != "" {
		t.Errorf("job 0 = %+v", jobs[0])
	}
	if jobs[1].URL != "https://acme.example/jobs/2" || jobs[1].Location != "" {
		t.Errorf("job 1 = %+v", jobs[1])
	}
}

func TestFirecrawlFiltering(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"","url":"https://acme.example/a"},
		{"title":"  ","url":"https://acme.example/b"},
		{"title":"No url"},
		{"title":"Null url","url":null},
		{"title":"JS","url":"javascript:void(0)"},
		{"title":"Mail","url":"mailto:a@b.c"},
		{"title":"Empty","url":""},
		{"title":"Self","url":"https://acme.example/careers"},
		{"title":"Self rel","url":"/careers/"},
		{"title":"Keep","url":"https://acme.example/jobs/9"},
		{"title":"Dup","url":"https://acme.example/jobs/9"},
		{"title":"Dup rel","url":"/jobs/9"}]`))
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Keep" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"malformed":   {200, `{not json`},
		"success":     {200, `{"success":false,"error":"nope"}`},
		"empty list":  {200, fcWrap(`[]`)},
		"all dropped": {200, fcWrap(`[{"title":"x"}]`)},
		"402":         {402, `{"error":"payment required"}`},
		"429":         {429, `rate limited`},
		"500":         {500, ``},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			jobs, err := fcRun(t, c.status, c.body)
			if err == nil || jobs != nil {
				t.Fatalf("jobs=%v err=%v, want error", jobs, err)
			}
			if strings.Contains(err.Error(), fcKey) {
				t.Errorf("error leaks key: %v", err)
			}
		})
	}
	for _, st := range []int{402, 429} {
		_, err := fcRun(t, st, ``)
		if err == nil {
			t.Fatalf("status %d: want error", st)
		}
		if want := fmt.Sprintf("status %d", st); !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func fcErrBody(msg string) string {
	b, _ := json.Marshal(map[string]any{"success": false, "error": msg})
	return string(b)
}

func TestFirecrawlRedactsKey(t *testing.T) {
	msg := "bad token " + fcKey
	for name, c := range map[string]struct {
		status int
		body   string
	}{"non-200": {401, fcErrBody(msg)}, "success false": {200, fcErrBody(msg)}} {
		t.Run(name, func(t *testing.T) {
			_, err := fcRun(t, c.status, c.body)
			if err == nil {
				t.Fatal("want error")
			}
			if strings.Contains(err.Error(), fcKey) || !strings.Contains(err.Error(), "[redacted]") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestFirecrawlServerMessageCap(t *testing.T) {
	// Key straddles the 200 cut: redaction must happen first.
	straddle := strings.Repeat("a", 195) + fcKey
	multi := strings.Repeat("é", 500) // 2 bytes per rune
	for name, c := range map[string]struct {
		status int
		msg    string
	}{
		"long non-200":  {500, strings.Repeat("x", 5000)},
		"long 200":      {200, strings.Repeat("x", 5000)},
		"straddle":      {200, straddle},
		"multibyte 500": {500, multi},
		"multibyte 200": {200, multi},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := fcRun(t, c.status, fcErrBody(c.msg))
			if err == nil {
				t.Fatal("want error")
			}
			s := err.Error()
			if !utf8.ValidString(s) || strings.Contains(s, fcKey) || strings.Contains(s, fcKey[:6]) {
				t.Errorf("bad message: %q", s)
			}
			if i := strings.Index(s, ": "); utf8.RuneCountInString(s[i+2:]) > 200 {
				t.Errorf("message not capped: %d runes", utf8.RuneCountInString(s[i+2:]))
			}
		})
	}
}

func TestFirecrawlOneBadJobKeepsOthers(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":123,"url":"https://acme.example/a"},
		{"title":"Obj url","url":{"x":1}},
		"just a string",
		{"title":"Good","url":"https://acme.example/jobs/1"}]`))
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Good" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlFieldCaps(t *testing.T) {
	long := strings.Repeat("é", 400)
	longURL := "https://acme.example/" + strings.Repeat("a", 2100)
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"`+long+`","location":"`+long+`","url":"https://acme.example/jobs/1"},
		{"title":"Too long url","url":"`+longURL+`"}]`))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
	if n := utf8.RuneCountInString(jobs[0].Title); n != 300 || !utf8.ValidString(jobs[0].Title) {
		t.Errorf("title runes = %d", n)
	}
	if n := utf8.RuneCountInString(jobs[0].Location); n != 300 || !utf8.ValidString(jobs[0].Location) {
		t.Errorf("location runes = %d", n)
	}
}

func TestFirecrawlBadBaseURL(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	for _, base := range []string{"api.firecrawl.dev", strings.TrimPrefix(srv.URL, "http://"), "ftp://host", "user:secretpw@host"} {
		fcSetup(t, base)
		_, err := fetchFirecrawlJobs(context.Background(), "https://acme.example/careers")
		if err == nil || !strings.Contains(err.Error(), "firecrawl base URL must start with http:// or https://") {
			t.Errorf("base %q: err = %v", base, err)
		}
		if err != nil && strings.Contains(err.Error(), "secretpw") {
			t.Errorf("error leaks userinfo: %v", err)
		}
	}
	if hits != 0 {
		t.Errorf("made %d requests", hits)
	}
}

func TestFirecrawlBaseUserinfoNotInError(t *testing.T) {
	fcSetup(t, "http://user:secretpw@127.0.0.1:1") // connection refused
	_, err := fetchFirecrawlJobs(context.Background(), "https://acme.example/careers")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "secretpw") || strings.Contains(err.Error(), "user:") || !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("err = %v", err)
	}
}

func TestFirecrawlJobCap(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("[")
	for i := 0; i < 600; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"title":"J%d","url":"https://acme.example/jobs/%d"}`, i, i)
	}
	sb.WriteString("]")
	jobs, err := fcRun(t, 200, fcWrap(sb.String()))
	if err != nil || len(jobs) != 500 {
		t.Fatalf("len=%d err=%v", len(jobs), err)
	}
}

func TestFirecrawlProtocolRelativeURL(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[{"title":"A","url":"//other.example/x"}]`))
	if err != nil || len(jobs) != 1 || jobs[0].URL != "https://other.example/x" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlNullData(t *testing.T) {
	for name, body := range map[string]string{
		"data null": `{"success":true,"data":null}`,
		"json null": `{"success":true,"data":{"json":null}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := fcRun(t, 200, body)
			if err == nil || !strings.Contains(err.Error(), "found no jobs") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestFirecrawlOversizedBody(t *testing.T) {
	body := `{"success":true,"pad":"` + strings.Repeat("a", maxRecipeBody+1024) + `"}`
	jobs, err := fcRun(t, 200, body)
	if err == nil || jobs != nil {
		t.Fatalf("jobs=%v err=%v, want error", jobs, err)
	}
}

func TestFirecrawlRequestShape(t *testing.T) {
	srv, got, sent := fcServer(t, 200, fcWrap(`[{"title":"A","url":"https://acme.example/jobs/1"}]`))
	fcSetup(t, srv.URL)
	if _, err := fetchFirecrawlJobs(context.Background(), "https://acme.example/careers"); err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.URL.Path != "/v2/scrape" {
		t.Errorf("request = %s %s", got.Method, got.URL.Path)
	}
	if got.Header.Get("Authorization") != "Bearer "+fcKey || got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", got.Header)
	}
	formats, _ := (*sent)["formats"].([]any)
	if len(formats) != 1 {
		t.Fatalf("body = %v", *sent)
	}
	f, _ := formats[0].(map[string]any)
	if f["type"] != "json" || f["schema"] == nil || f["prompt"] == nil || (*sent)["url"] != "https://acme.example/careers" {
		t.Errorf("format = %v", f)
	}
	if (*sent)["onlyMainContent"] != true || (*sent)["timeout"] != float64(60000) || (*sent)["timeoutBehavior"] != "fail" {
		t.Errorf("options = %v", *sent)
	}
	schema, _ := f["schema"].(map[string]any)
	if req, _ := schema["required"].([]any); len(req) != 1 || req[0] != "jobs" {
		t.Errorf("schema required = %v", schema["required"])
	}
	props, _ := schema["properties"].(map[string]any)
	jobsProp, _ := props["jobs"].(map[string]any)
	items, _ := jobsProp["items"].(map[string]any)
	itemProps, _ := items["properties"].(map[string]any)
	if jobsProp["type"] != "array" {
		t.Errorf("jobs type = %v", jobsProp["type"])
	}
	for _, k := range []string{"title", "location", "url"} {
		if itemProps[k] == nil {
			t.Errorf("schema item missing %q", k)
		}
	}
}

func TestFirecrawlBaseURLForms(t *testing.T) {
	for _, suffix := range []string{"", "/", "/v2", "/v2/", " "} {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			w.Write([]byte(fcWrap(`[{"title":"A","url":"https://acme.example/jobs/1"}]`)))
		}))
		fcSetup(t, srv.URL+suffix)
		_, err := fetchFirecrawlJobs(context.Background(), "https://acme.example/careers")
		srv.Close()
		if err != nil || path != "/v2/scrape" {
			t.Errorf("suffix %q: path=%q err=%v", suffix, path, err)
		}
	}
}

func TestFirecrawlEnabled(t *testing.T) {
	SetFirecrawl("", "", 0)
	if firecrawlEnabled() {
		t.Error("enabled without key")
	}
	fcSetup(t, "")
	if !firecrawlEnabled() {
		t.Error("not enabled with key")
	}
}

func TestFirecrawlContextCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release) // runs first, so Close isn't blocked by the handler
	fcSetup(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := fetchFirecrawlJobs(ctx, "https://acme.example/careers")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), fcKey) {
		t.Errorf("error leaks key: %v", err)
	}
}

func TestFirecrawlJobID(t *testing.T) {
	a, b := firecrawlJobID("https://x.example/1"), firecrawlJobID("https://x.example/2")
	if a != firecrawlJobID("https://x.example/1") || a == b {
		t.Errorf("ids: %s %s", a, b)
	}
}

func TestFirecrawlJobIDNormalizes(t *testing.T) {
	base := firecrawlJobID("https://x.example/jobs/1?jobId=7&b=2")
	same := []string{
		"HTTPS://X.Example/jobs/1?jobId=7&b=2",
		"https://x.example/jobs/1/?jobId=7&b=2",
		"https://x.example/jobs/1?jobId=7&b=2#apply",
		"https://x.example:443/jobs/1?jobId=7&b=2",
		"https://user:pw@x.example/jobs/1?jobId=7&b=2",
		"https://x.example/jobs/1?utm_source=a&jobId=7&b=2&gclid=z&UTM_Medium=m",
		"https://x.example/jobs/1?b=2&jobId=7",
		" https://x.example/jobs/1?jobId=7&b=2 ",
	}
	for _, s := range same {
		if got := firecrawlJobID(s); got != base {
			t.Errorf("%q: id differs", s)
		}
	}
	if firecrawlJobID("http://x.example:80/a") != firecrawlJobID("http://x.example/a") {
		t.Error("http :80 not dropped")
	}
	if firecrawlJobID("https://x.example:8443/a") == firecrawlJobID("https://x.example/a") {
		t.Error("non-default port dropped")
	}
	for _, s := range []string{
		"https://x.example/jobs/1?jobId=8&b=2",
		"https://x.example/jobs/2?jobId=7&b=2",
		"https://x.example/Jobs/1?jobId=7&b=2", // path stays case-sensitive
	} {
		if firecrawlJobID(s) == base {
			t.Errorf("%q: id should differ", s)
		}
	}
	if firecrawlJobID("https://x.example") != firecrawlJobID("https://x.example/") {
		t.Error("bare root differs")
	}
}

func TestFirecrawlJobIDUnparsable(t *testing.T) {
	bad := "http://[bad/jobs"
	id := firecrawlJobID(bad)
	if id != firecrawlJobID("  "+bad+" ") || !strings.HasPrefix(id, "fc:") {
		t.Errorf("id = %s", id)
	}
}

func TestFirecrawlIDStableAcrossTitleChange(t *testing.T) {
	a, err := fcRun(t, 200, fcWrap(`[{"title":"Engineer","location":"Pune","url":"https://acme.example/jobs/1?utm_source=x"}]`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := fcRun(t, 200, fcWrap(`[{"title":"Senior Engineer","location":"Remote","url":"https://ACME.example/jobs/1/#top"}]`))
	if err != nil || a[0].ID != b[0].ID {
		t.Fatalf("a=%+v b=%+v err=%v", a, b, err)
	}
}

func TestFirecrawlUserinfoStripped(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[{"title":"A","url":"https://user:pass@acme.example/jobs/1#x"}]`))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
	if jobs[0].URL != "https://acme.example/jobs/1" || strings.Contains(jobs[0].URL, "pass") {
		t.Errorf("URL = %q", jobs[0].URL)
	}
	if jobs[0].ID != firecrawlJobID("https://acme.example/jobs/1") {
		t.Error("credentials affect ID")
	}
}

func TestFirecrawlCareerPageVariantsDropped(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"a","url":"https://acme.example/careers#top"},
		{"title":"b","url":"https://ACME.example/careers"},
		{"title":"c","url":"https://acme.example:443/careers"},
		{"title":"d","url":"https://acme.example/careers/"},
		{"title":"e","url":"https://u:p@acme.example/careers"},
		{"title":"Keep","url":"https://acme.example/careers/1"}]`))
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Keep" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlCosmeticDuplicatesCollapse(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"First","url":"https://acme.example/jobs/5?utm_source=a"},
		{"title":"Second","url":"https://ACME.example/jobs/5/#x"},
		{"title":"Other","url":"https://acme.example/jobs/5?jobId=1"}]`))
	if err != nil || len(jobs) != 2 || jobs[0].Title != "First" || jobs[0].URL != "https://acme.example/jobs/5?utm_source=a" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlMalformedQueryKeepsJobsDistinct(t *testing.T) {
	for _, p := range [][2]string{
		{"https://x.example/jobs?id=1;a", "https://x.example/jobs?id=2;b"},
		{"https://x.example/jobs?id=%zz1", "https://x.example/jobs?id=%zz2"},
	} {
		if firecrawlJobID(p[0]) == firecrawlJobID(p[1]) {
			t.Errorf("%q and %q share an ID", p[0], p[1])
		}
		if firecrawlJobID(p[0]) != firecrawlJobID(p[0]) {
			t.Errorf("%q: ID not stable", p[0])
		}
	}
}

func TestFirecrawlMalformedQueryJobKept(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"A","url":"https://acme.example/careers?id=1;a"},
		{"title":"B","url":"https://acme.example/careers?id=1;a"},
		{"title":"C","url":"https://acme.example/careers?id=2;b"}]`))
	if err != nil || len(jobs) != 2 || jobs[0].Title != "A" || jobs[1].Title != "C" || jobs[0].ID == jobs[1].ID {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlRouteFragments(t *testing.T) {
	if firecrawlJobID("https://x.example/#/jobs/1") == firecrawlJobID("https://x.example/#/jobs/2") {
		t.Error("#/ routes collapse")
	}
	if firecrawlJobID("https://x.example/#!/jobs/1") == firecrawlJobID("https://x.example/#!/jobs/2") {
		t.Error("#!/ routes collapse")
	}
	plain := firecrawlJobID("https://x.example/jobs")
	for _, f := range []string{"#top", "#apply", "#section", "#"} {
		if firecrawlJobID("https://x.example/jobs"+f) != plain {
			t.Errorf("%q not dropped", f)
		}
	}
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"One","url":"https://acme.example/#/jobs/1"},
		{"title":"Two","url":"https://acme.example/#!/jobs/1"},
		{"title":"Three","url":"https://acme.example/jobs/3#apply"}]`))
	if err != nil || len(jobs) != 3 || jobs[0].URL != "https://acme.example/#/jobs/1" ||
		jobs[1].URL != "https://acme.example/#!/jobs/1" || jobs[2].URL != "https://acme.example/jobs/3" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlHashCareerPage(t *testing.T) {
	srv, _, _ := fcServer(t, 200, fcWrap(`[
		{"title":"Self","url":"https://site.example/#/careers"},
		{"title":"Job","url":"https://site.example/#/jobs/9"}]`))
	fcSetup(t, srv.URL)
	jobs, err := fetchFirecrawlJobs(context.Background(), "https://site.example/#/careers")
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Job" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func fcRunCareer(t *testing.T, career, jobsJSON string) ([]Job, error) {
	t.Helper()
	srv, _, _ := fcServer(t, 200, fcWrap(jobsJSON))
	fcSetup(t, srv.URL)
	return fetchFirecrawlJobs(context.Background(), career)
}

func TestFirecrawlEmptyRouteOnHashCareerPage(t *testing.T) {
	jobs, err := fcRunCareer(t, "https://site.example/#/", `[
		{"title":"Self","url":"https://site.example/"},
		{"title":"Job","url":"https://site.example/#/jobs/9"}]`)
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Job" || jobs[0].URL != "https://site.example/#/jobs/9" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlEmptyRouteLinksDropped(t *testing.T) {
	jobs, err := fcRunCareer(t, "https://site.example/", `[
		{"title":"a","url":"https://site.example/#/"},
		{"title":"b","url":"https://site.example/#!/"},
		{"title":"c","url":"https://site.example/#!"},
		{"title":"Job","url":"https://site.example/#/jobs/9"}]`)
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Job" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlEmptyRouteIDsAndURL(t *testing.T) {
	plain := firecrawlJobID("https://x/jobs/1")
	for _, f := range []string{"#/", "#!", "#!/"} {
		if firecrawlJobID("https://x/jobs/1"+f) != plain {
			t.Errorf("%q changes the ID", f)
		}
	}
	if firecrawlJobID("https://x/#/jobs/1") == firecrawlJobID("https://x/#/jobs/2") {
		t.Error("#/jobs/1 and #/jobs/2 collapse")
	}
	jobs, err := fcRun(t, 200, fcWrap(`[
		{"title":"Empty","url":"https://acme.example/jobs/1#/"},
		{"title":"Route","url":"https://acme.example/jobs/2#/jobs/9"}]`))
	if err != nil || len(jobs) != 2 || jobs[0].URL != "https://acme.example/jobs/1" || jobs[1].URL != "https://acme.example/jobs/2#/jobs/9" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestFirecrawlMalformedQueryURLVerbatim(t *testing.T) {
	jobs, err := fcRun(t, 200, fcWrap(`[{"title":"A","url":"https://acme.example/jobs?id=1;a"}]`))
	if err != nil || len(jobs) != 1 || jobs[0].URL != "https://acme.example/jobs?id=1;a" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}
