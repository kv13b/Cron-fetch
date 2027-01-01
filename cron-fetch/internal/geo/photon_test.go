package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPhoton_Fetch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if len(r.URL.Query()["osm_tag"]) == 0 {
			t.Error("osm_tag filter missing")
		}
		if strings.HasPrefix(r.URL.Path, "/reverse") {
			w.Write([]byte(`{"features":[{"geometry":{"coordinates":[77.6060,12.9750]},
				"properties":{"name":"Cisco","osm_type":"W","osm_id":7,"osm_value":"company","street":"Outer Ring Rd","district":"Panathur","city":"Bengaluru"}}]}`))
			return
		}
		if r.URL.Query().Get("bbox") == "" {
			t.Error("search must be limited to the area's bbox")
		}
		w.Write([]byte(`{"features":[{"geometry":{"coordinates":[77.6245,12.9352]},
			"properties":{"name":"Thoughtworks","osm_type":"N","osm_id":9,"osm_value":"company"}}]}`))
	}))
	defer srv.Close()

	p := NewPhoton()
	p.BaseURL = srv.URL

	got, err := p.Fetch(context.Background(), 12.9716, 77.5946, 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := int32(1 + len(photonKeywords)); calls.Load() != want {
		t.Errorf("made %d requests, want %d (nearest + one per keyword)", calls.Load(), want)
	}

	var cisco *OSMPlace
	for i := range got {
		if got[i].Name == "Cisco" {
			cisco = &got[i]
		}
	}
	if cisco == nil {
		t.Fatal("Cisco from the nearest lookup is missing")
	}
	if cisco.ID != "osm:way/7" || cisco.Lat != 12.9750 || cisco.Lng != 77.6060 || cisco.Address != "Outer Ring Rd, Panathur, Bengaluru" {
		t.Errorf("Cisco not mapped: %+v", *cisco)
	}
}

func TestPhoton_Suggest(t *testing.T) {
	var asked url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query()
		w.Write([]byte(`{"features":[
			{"geometry":{"coordinates":[74.7473,13.3419]},"properties":{"name":"Udupi","osm_value":"city","county":"Udupi taluku","state":"Karnataka","country":"India"}},
			{"geometry":{"coordinates":[75.03,12.44]},"properties":{"name":"Uduma","osm_value":"village","county":"Hosdurg","state":"Kerala","country":"India"}},
			{"geometry":{"coordinates":[75.04,12.45]},"properties":{"name":"Uduma","osm_value":"village","county":"Hosdurg","state":"Kerala","country":"India"}},
			{"geometry":{},"properties":{"name":"No coordinates","osm_value":"city"}}]}`))
	}))
	defer srv.Close()
	p := NewPhoton()
	p.BaseURL = srv.URL

	got, err := p.Suggest(context.Background(), "udu", 12.9716, 77.5946)
	if err != nil {
		t.Fatal(err)
	}
	want := []AreaSuggestion{
		{Name: "Udupi", Region: "Karnataka, India", Lat: 13.3419, Lng: 74.7473},
		{Name: "Uduma", Region: "Hosdurg, Kerala, India", Lat: 12.44, Lng: 75.03},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Suggest() = %+v, want %+v", got, want)
	}
	if asked.Get("q") != "udu" || asked.Get("lat") != "13" || asked.Get("lon") != "78" {
		t.Errorf("asked Photon %v, want the text and only a rough position", asked)
	}

	if _, err := p.Suggest(context.Background(), "udu", 0, 0); err != nil || asked.Has("lat") {
		t.Errorf("without a position: error %v, asked %v", err, asked)
	}

	srv.Close()
	if _, err := p.Suggest(context.Background(), "udu", 0, 0); err == nil || strings.Contains(err.Error(), "udu") {
		t.Errorf("error = %v, want one without the typed text", err)
	}
}

func TestPhoton_FailsWhenNearestLookupFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	p := NewPhoton()
	p.BaseURL = srv.URL
	if _, err := p.Fetch(context.Background(), 12.97, 77.59, 10); err == nil {
		t.Error("Fetch() should fail when the nearest lookup fails")
	}
}
