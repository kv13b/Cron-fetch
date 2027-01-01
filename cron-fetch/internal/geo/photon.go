package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// photonKeywords are words common in company names. Photon caps every
// lookup at 50 results, and its "nearest" lookup only reaches a kilometre or
// two in a dense area, so these searches across the whole area fill in the rest.
var photonKeywords = []string{
	"technologies", "technology", "software", "solutions", "systems", "labs",
	"services", "consulting", "india", "infotech", "private", "limited",
	"tech", "digital", "global", "networks", "engineering", "analytics",
}

// Photon looks up offices with komoot's free Photon search over
// OpenStreetMap data. It's fast and usually up, but less complete than
// Overpass, so it's the fallback.
type Photon struct {
	BaseURL     string
	UserAgent   string
	Client      *http.Client
	Concurrency int
}

// NewPhoton returns a client for the public photon.komoot.io server.
func NewPhoton() *Photon {
	return &Photon{
		BaseURL:     "https://photon.komoot.io",
		UserAgent:   userAgent,
		Client:      &http.Client{Timeout: 15 * time.Second},
		Concurrency: 2,
	}
}

func (p *Photon) Name() string { return "photon" }

// Fetch runs the nearest-offices lookup plus one search per keyword, limited
// to the area's bounding box, and merges the results. It fails if the
// nearest lookup fails; a failed keyword search just leaves its results out.
func (p *Photon) Fetch(ctx context.Context, lat, lng, radiusKm float64) ([]OSMPlace, error) {
	dLat := radiusKm / 111.0
	dLng := radiusKm / (111.0 * math.Cos(lat*math.Pi/180))
	bbox := fmt.Sprintf("%f,%f,%f,%f", lng-dLng, lat-dLat, lng+dLng, lat+dLat)

	tags := url.Values{}
	for _, t := range OfficeTypes {
		tags.Add("osm_tag", "office:"+t)
	}

	// Nearest offices first, on its own: if Photon is down or throttling us,
	// give up now instead of waiting out a timeout for every keyword.
	reverse := url.Values{"lat": {ftoa(lat)}, "lon": {ftoa(lng)}, "radius": {ftoa(radiusKm)}, "limit": {"50"}}
	places, err := p.get(ctx, p.BaseURL+"/reverse?"+merge(reverse, tags).Encode())
	if err != nil {
		return nil, err
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, max(1, p.Concurrency))
	)
	for _, kw := range photonKeywords {
		search := url.Values{"q": {kw}, "bbox": {bbox}, "limit": {"50"}}
		u := p.BaseURL + "/api/?" + merge(search, tags).Encode()
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			got, err := p.get(ctx, u)
			if err != nil {
				slog.Warn("photon: search failed", "keyword", kw, "error", err)
				return
			}
			mu.Lock()
			places = append(places, got...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return places, nil
}

// AreaSuggestion is a town or neighbourhood offered while a user types.
type AreaSuggestion struct {
	Name   string  `json:"name"`
	Region string  `json:"region"` // tells same-named places apart, e.g. "Karnataka, India"
	Lat    float64 `json:"lat"`
	Lng    float64 `json:"lng"`
}

// Suggest returns up to 6 places whose name starts like q, favouring big ones
// and ones near lat/lng (0,0 for no preference). The point is rounded to a
// whole degree (~100 km), so Photon never learns where the user is.
//
// shortcut: all users share Photon's fair-use limit, and nothing is cached
// here. Cache by query if suggestions start failing under real traffic.
func (p *Photon) Suggest(ctx context.Context, q string, lat, lng float64) ([]AreaSuggestion, error) {
	query := url.Values{"q": {q}, "lang": {"en"}, "limit": {"6"}, "osm_tag": {
		"place:city", "place:town", "place:village", "place:suburb", "place:neighbourhood",
	}}
	if lat != 0 || lng != 0 {
		query.Set("lat", ftoa(math.Round(lat)))
		query.Set("lon", ftoa(math.Round(lng)))
		// Tried by hand: "udu" gives Udupi and "mang" Mangaluru, while
		// "mumb" still finds Mumbai. The defaults put tiny villages first.
		query.Set("zoom", "7")
		query.Set("location_bias_scale", "0.4")
	}
	features, err := p.search(ctx, p.BaseURL+"/api/?"+query.Encode())
	if err != nil {
		return nil, err
	}

	out := make([]AreaSuggestion, 0, len(features))
	seen := make(map[string]bool)
	for _, f := range features {
		pr := f.Properties
		region := joinNonEmpty(pr.State, pr.Country)
		if pr.OSMValue != "city" {
			region = joinNonEmpty(firstNonEmpty(pr.City, pr.County), region)
		}
		if key := pr.Name + "|" + region; pr.Name != "" && !seen[key] {
			seen[key] = true
			out = append(out, AreaSuggestion{Name: pr.Name, Region: region, Lat: f.lat(), Lng: f.lng()})
		}
	}
	return out, nil
}

func (p *Photon) get(ctx context.Context, u string) ([]OSMPlace, error) {
	features, err := p.search(ctx, u)
	if err != nil {
		return nil, err
	}
	places := make([]OSMPlace, 0, len(features))
	for _, f := range features {
		pr := f.Properties
		places = append(places, OSMPlace{
			ID:      fmt.Sprintf("osm:%s/%d", photonOSMType(pr.OSMType), pr.OSMID),
			Name:    pr.Name,
			Kind:    pr.OSMValue,
			Address: joinNonEmpty(pr.HouseNumber, pr.Street, firstNonEmpty(pr.District, pr.Locality), pr.City),
			Lat:     f.lat(),
			Lng:     f.lng(),
		})
	}
	return places, nil
}

type photonFeature struct {
	Geometry struct {
		Coordinates []float64 `json:"coordinates"` // [lng, lat]
	} `json:"geometry"`
	Properties struct {
		Name        string `json:"name"`
		OSMType     string `json:"osm_type"`
		OSMID       int64  `json:"osm_id"`
		OSMValue    string `json:"osm_value"`
		HouseNumber string `json:"housenumber"`
		Street      string `json:"street"`
		District    string `json:"district"`
		Locality    string `json:"locality"`
		City        string `json:"city"`
		County      string `json:"county"`
		State       string `json:"state"`
		Country     string `json:"country"`
	} `json:"properties"`
}

func (f photonFeature) lat() float64 { return f.Geometry.Coordinates[1] }
func (f photonFeature) lng() float64 { return f.Geometry.Coordinates[0] }

// search runs one Photon request, leaving out results without coordinates.
func (p *Photon) search(ctx context.Context, u string) ([]photonFeature, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", p.UserAgent)

	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	var body struct {
		Features []photonFeature `json:"features"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	features := body.Features[:0]
	for _, f := range body.Features {
		if len(f.Geometry.Coordinates) == 2 {
			features = append(features, f)
		}
	}
	return features, nil
}

// photonOSMType maps Photon's N/W/R to the names Overpass uses, so the same
// office gets the same ID from either source.
func photonOSMType(t string) string {
	switch t {
	case "N":
		return "node"
	case "W":
		return "way"
	case "R":
		return "relation"
	}
	return t
}

func merge(a, b url.Values) url.Values {
	out := url.Values{}
	for k, v := range a {
		out[k] = append(out[k], v...)
	}
	for k, v := range b {
		out[k] = append(out[k], v...)
	}
	return out
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
