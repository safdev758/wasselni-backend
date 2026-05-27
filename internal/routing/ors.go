// Package routing provides a client for OpenRouteService directions.
//
// The free tier supports 2,000 driving-car requests/day with rich
// metadata: distance (m), duration (s), encoded polyline geometry,
// and bbox. We expose a high-level Route() helper that returns
// SI-friendly units (km, minutes) plus the polyline and bbox so the
// frontend can draw the path on the map.
package routing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	sin   = math.Sin
	cos   = math.Cos
	sqrt  = math.Sqrt
	atan2 = math.Atan2
)

const (
	orsBase    = "https://api.openrouteservice.org"
	orsTimeout = 5 * time.Second
)

// Client is a thin OpenRouteService HTTP client.
type Client struct {
	apiKey string
	http   *http.Client
}

func NewClient(apiKey string) *Client {
	return &Client{
		apiKey: apiKey,
		http:   &http.Client{Timeout: orsTimeout},
	}
}

// HasAPIKey reports whether ORS-backed geocoding/routing is configured.
func (c *Client) HasAPIKey() bool {
	return c != nil && c.apiKey != ""
}

// RouteResult is what we return to handlers — a normalised summary.
type RouteResult struct {
	DistanceKm  float64    `json:"distance_km"`
	DurationMin int        `json:"duration_minutes"`
	Polyline    string     `json:"polyline"` // encoded polyline (precision 5)
	BBox        [4]float64 `json:"bbox"`     // [minLng, minLat, maxLng, maxLat]
	Provider    string     `json:"provider"`
}

// Route calls the ORS GET directions endpoint for "driving-car".
// pickup/dropoff are (lat, lng) pairs.
//
// We use the GET endpoint because it returns an encoded polyline by
// default which is the most efficient format to ship to mobile clients.
func (c *Client) Route(ctx context.Context, pickupLat, pickupLng, dropoffLat, dropoffLng float64) (*RouteResult, error) {
	if c == nil || c.apiKey == "" {
		return nil, fmt.Errorf("ors: missing api key")
	}

	url := fmt.Sprintf(
		"%s/v2/directions/driving-car?api_key=%s&start=%f,%f&end=%f,%f",
		orsBase, c.apiKey, pickupLng, pickupLat, dropoffLng, dropoffLat,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, application/geo+json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ors: %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	// GeoJSON-style response from /v2/directions/driving-car.
	var raw struct {
		Features []struct {
			BBox       [4]float64 `json:"bbox"`
			Properties struct {
				Summary struct {
					Distance float64 `json:"distance"` // meters
					Duration float64 `json:"duration"` // seconds
				} `json:"summary"`
			} `json:"properties"`
			Geometry struct {
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
		BBox [4]float64 `json:"bbox"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ors: decode: %w", err)
	}
	if len(raw.Features) == 0 {
		return nil, fmt.Errorf("ors: no route returned")
	}

	feat := raw.Features[0]
	polyline := encodePolyline(feat.Geometry.Coordinates)
	bbox := raw.BBox
	if bbox == ([4]float64{}) {
		bbox = feat.BBox
	}

	durationSecs := feat.Properties.Summary.Duration
	durationMin := int(durationSecs / 60)
	if durationMin < 1 {
		durationMin = 1
	}

	return &RouteResult{
		DistanceKm:  feat.Properties.Summary.Distance / 1000.0,
		DurationMin: durationMin,
		Polyline:    polyline,
		BBox:        bbox,
		Provider:    "ors",
	}, nil
}

// encodePolyline converts ORS [lng,lat] coordinates into Google's encoded
// polyline algorithm (precision 5). React-native-maps and most map SDKs
// can decode this format directly.
func encodePolyline(coords [][]float64) string {
	var sb strings.Builder
	prevLat, prevLng := 0, 0
	for _, c := range coords {
		if len(c) < 2 {
			continue
		}
		lng := int(round(c[0] * 1e5))
		lat := int(round(c[1] * 1e5))
		dLat := lat - prevLat
		dLng := lng - prevLng
		writeEncoded(&sb, dLat)
		writeEncoded(&sb, dLng)
		prevLat = lat
		prevLng = lng
	}
	return sb.String()
}

func writeEncoded(sb *strings.Builder, v int) {
	v = v << 1
	if v < 0 {
		v = ^v
	}
	for v >= 0x20 {
		sb.WriteByte(byte((0x20 | (v & 0x1f)) + 63))
		v >>= 5
	}
	sb.WriteByte(byte(v + 63))
}

func round(f float64) float64 {
	if f < 0 {
		return -round(-f)
	}
	return float64(int(f + 0.5))
}

// RouteWithFallback calls Route and, if ORS fails or times out, returns a
// haversine-based straight-line estimate as fallback so callers always get
// a usable result.
func (c *Client) RouteWithFallback(ctx context.Context, pickupLat, pickupLng, dropoffLat, dropoffLng float64) (*RouteResult, error) {
	result, err := c.Route(ctx, pickupLat, pickupLng, dropoffLat, dropoffLng)
	if err == nil {
		return result, nil
	}
	// Single retry.
	result, retryErr := c.Route(ctx, pickupLat, pickupLng, dropoffLat, dropoffLng)
	if retryErr == nil {
		return result, nil
	}
	// Haversine fallback — straight-line distance, ~40 km/h average speed.
	result = haversineFallback(pickupLat, pickupLng, dropoffLat, dropoffLng)
	slog.Warn("ors unavailable, using haversine fallback", "ors_error", err)
	return result, nil
}

func haversineFallback(pickupLat, pickupLng, dropoffLat, dropoffLng float64) *RouteResult {
	const earthRadius = 6371.0
	dLat := (dropoffLat - pickupLat) * (3.141592653589793 / 180.0)
	dLng := (dropoffLng - pickupLng) * (3.141592653589793 / 180.0)
	a := sinSq(dLat/2) + cos(pickupLat)*cos(dropoffLat)*sinSq(dLng/2)
	c := 2 * atan2(sqrt(a), sqrt(1-a))
	distKm := earthRadius * c
	durationMin := int(distKm/40.0*60) + 1 // 40 km/h average
	return &RouteResult{
		DistanceKm:  distKm,
		DurationMin: durationMin,
		Polyline:    "",
		BBox:        [4]float64{},
		Provider:    "haversine_fallback",
	}
}

func sinSq(x float64) float64 { s := sin(x); return s * s }

// GeocodeResult is a normalized forward-geocode hit (Pelias search).
type GeocodeResult struct {
	PlaceID  string  `json:"place_id"`
	Label    string  `json:"label"`
	Name     string  `json:"name"`
	Locality string  `json:"locality"`
	Region   string  `json:"region"`
	Country  string  `json:"country"`
	Lat      float64 `json:"lat"`
	Lng      float64 `json:"lng"`
}

// GeocodeSearch finds places in Algeria via ORS Pelias.
func (c *Client) GeocodeSearch(ctx context.Context, query string, size int) ([]GeocodeResult, error) {
	if c == nil || c.apiKey == "" {
		return nil, fmt.Errorf("ors: missing api key")
	}
	if size < 1 {
		size = 10
	}
	if size > 40 {
		size = 40
	}

	url := fmt.Sprintf(
		"%s/geocode/search?api_key=%s&text=%s&boundary.country=DZA&size=%d",
		orsBase, c.apiKey, url.QueryEscape(strings.TrimSpace(query)), size,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ors geocode: %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw struct {
		Features []struct {
			Geometry struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
			Properties struct {
				ID       string `json:"id"`
				Label    string `json:"label"`
				Name     string `json:"name"`
				Locality string `json:"locality"`
				Region   string `json:"region"`
				County   string `json:"county"`
				Country  string `json:"country"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ors geocode: decode: %w", err)
	}

	var results []GeocodeResult
	for _, feat := range raw.Features {
		if len(feat.Geometry.Coordinates) < 2 {
			continue
		}
		p := feat.Properties
		region := p.Region
		if region == "" {
			region = p.County
		}
		name := p.Name
		if name == "" && p.Label != "" {
			if idx := strings.Index(p.Label, ","); idx > 0 {
				name = strings.TrimSpace(p.Label[:idx])
			} else {
				name = p.Label
			}
		}
		placeID := p.ID
		if placeID == "" {
			placeID = fmt.Sprintf("%.6f,%.6f", feat.Geometry.Coordinates[1], feat.Geometry.Coordinates[0])
		}
		results = append(results, GeocodeResult{
			PlaceID:  placeID,
			Label:    p.Label,
			Name:     name,
			Locality: p.Locality,
			Region:   region,
			Country:  p.Country,
			Lat:      feat.Geometry.Coordinates[1],
			Lng:      feat.Geometry.Coordinates[0],
		})
	}
	if results == nil {
		results = []GeocodeResult{}
	}
	return results, nil
}

// ReverseResult is the structured info we need from a reverse-geocode.
// "Region" maps to the Algerian wilaya (administrative division).
type ReverseResult struct {
	Label    string `json:"label"`    // full human-readable address
	Name     string `json:"name"`     // POI / street name only
	Locality string `json:"locality"` // city / town
	Region   string `json:"region"`   // wilaya in English (e.g. "Algiers")
	Country  string `json:"country"`
}

// ReverseGeocode resolves a (lat, lng) into a structured address using
// the ORS Pelias geocoder. We use `boundary.country=DZA` to bias results
// to Algeria and `size=1` because we only need the closest match.
func (c *Client) ReverseGeocode(ctx context.Context, lat, lng float64) (*ReverseResult, error) {
	if c == nil || c.apiKey == "" {
		return nil, fmt.Errorf("ors: missing api key")
	}

	url := fmt.Sprintf(
		"%s/geocode/reverse?api_key=%s&point.lon=%f&point.lat=%f&boundary.country=DZA&size=1",
		orsBase, c.apiKey, lng, lat,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ors reverse: %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw struct {
		Features []struct {
			Properties struct {
				Label    string `json:"label"`
				Name     string `json:"name"`
				Locality string `json:"locality"`
				Region   string `json:"region"`
				County   string `json:"county"`
				Country  string `json:"country"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ors reverse: decode: %w", err)
	}
	if len(raw.Features) == 0 {
		return nil, fmt.Errorf("ors reverse: no result")
	}

	p := raw.Features[0].Properties
	region := p.Region
	if region == "" {
		region = p.County
	}
	return &ReverseResult{
		Label:    p.Label,
		Name:     p.Name,
		Locality: p.Locality,
		Region:   region,
		Country:  p.Country,
	}, nil
}
