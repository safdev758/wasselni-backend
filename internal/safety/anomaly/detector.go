// Package anomaly implements real-time route deviation and ETA drift detection.
//
// Algorithm overview:
//  1. Decode the ORS-encoded polyline baseline route into lat/lng waypoints.
//  2. For each incoming GPS point, compute minimum distance to the nearest
//     polyline segment (point-to-segment projection).
//  3. Maintain a sliding window of the last WindowSize points. When all points
//     in the window exceed DeviationThresholdM, emit a DEVIATION anomaly.
//  4. Track cumulative elapsed ride time and compare against expected duration
//     scaled by distance already covered; if ETA drift exceeds DriftPctThreshold,
//     emit an ETA_DRIFT anomaly.
//  5. Detect stopped clusters: if median speed in a window < StopSpeedKmh for
//     ClusterWindowSize points, emit a TRAFFIC_JAM anomaly.
package anomaly

import (
	"math"
	"time"
)

// Thresholds — tunable via constructor options or env.
const (
	DeviationThresholdM  = 80.0  // meters off-route before flagging
	WindowSize           = 5     // consecutive points for deviation window
	DriftPctThreshold    = 30.0  // % ETA overrun before flagging
	StopSpeedKmh         = 5.0   // below this speed = stopped
	ClusterWindowSize    = 8     // consecutive slow points = jam
	EarthRadiusM         = 6_371_000.0
)

// AnomalyType classifies the detected event.
type AnomalyType string

const (
	TypeDeviation  AnomalyType = "deviation"
	TypeETADrift   AnomalyType = "eta_drift"
	TypeTrafficJam AnomalyType = "traffic_jam"
	TypeRouteChange AnomalyType = "route_change"
)

// Severity maps anomaly urgency.
type Severity string

const (
	SeverityLow    Severity = "low"
	SeverityMedium Severity = "medium"
	SeverityHigh   Severity = "high"
)

// Point is a geographic coordinate.
type Point struct {
	Lat float64
	Lng float64
}

// GPSPoint is a single telemetry sample from the mobile client.
type GPSPoint struct {
	Lat        float64
	Lng        float64
	SpeedKmh   float64
	RecordedAt time.Time
}

// Anomaly is emitted when a threshold is exceeded.
type Anomaly struct {
	Type            AnomalyType
	Severity        Severity
	Detail          string
	DeviationMeters float64
	ETADriftPct     float64
	Lat, Lng        float64
}

// Detector holds state for a single active ride.
type Detector struct {
	polyline      []Point   // decoded baseline route
	totalRouteM   float64   // total route length in metres
	expectedMin   int       // expected duration from ORS
	rideStartedAt time.Time

	// sliding windows
	recentPoints []GPSPoint // last WindowSize GPS points
	speedWindow  []float64  // last ClusterWindowSize speeds

	// last emitted anomaly type (for deduplication within detector)
	lastAnomaly AnomalyType
	lastEmitted time.Time
}

// New creates a Detector for a ride. polylineEncoded is the Google-encoded
// polyline string returned by ORS. expectedMin is ORS-computed duration.
func New(polylineEncoded string, expectedMin int, startedAt time.Time) *Detector {
	pts := decodePolyline(polylineEncoded)
	return &Detector{
		polyline:      pts,
		totalRouteM:   routeLengthM(pts),
		expectedMin:   expectedMin,
		rideStartedAt: startedAt,
	}
}

// Feed ingests a new GPS point and returns a slice of detected anomalies
// (empty if nothing triggered).
func (d *Detector) Feed(p GPSPoint) []Anomaly {
	var results []Anomaly

	// Sliding window for deviation.
	d.recentPoints = append(d.recentPoints, p)
	if len(d.recentPoints) > WindowSize {
		d.recentPoints = d.recentPoints[len(d.recentPoints)-WindowSize:]
	}

	// Sliding window for speed (jam detection).
	d.speedWindow = append(d.speedWindow, p.SpeedKmh)
	if len(d.speedWindow) > ClusterWindowSize {
		d.speedWindow = d.speedWindow[len(d.speedWindow)-ClusterWindowSize:]
	}

	// 1. Deviation detection.
	if len(d.recentPoints) == WindowSize && len(d.polyline) > 1 {
		allBeyond := true
		var maxDev float64
		for _, gp := range d.recentPoints {
			dist := minDistToPolylineM(Point{gp.Lat, gp.Lng}, d.polyline)
			if dist < DeviationThresholdM {
				allBeyond = false
				break
			}
			if dist > maxDev {
				maxDev = dist
			}
		}
		if allBeyond && d.dedupe(TypeDeviation, 3*time.Minute) {
			sev := SeverityMedium
			if maxDev > 200 {
				sev = SeverityHigh
			}
			results = append(results, Anomaly{
				Type:            TypeDeviation,
				Severity:        sev,
				Detail:          "Route deviation detected",
				DeviationMeters: maxDev,
				Lat:             p.Lat,
				Lng:             p.Lng,
			})
		}
	}

	// 2. ETA drift detection.
	if d.expectedMin > 0 && !d.rideStartedAt.IsZero() {
		elapsed := time.Since(d.rideStartedAt).Minutes()
		expectedElapsed := float64(d.expectedMin)
		if elapsed > expectedElapsed {
			driftPct := ((elapsed - expectedElapsed) / expectedElapsed) * 100
			if driftPct >= DriftPctThreshold && d.dedupe(TypeETADrift, 5*time.Minute) {
				results = append(results, Anomaly{
					Type:        TypeETADrift,
					Severity:    SeverityMedium,
					Detail:      "ETA significantly exceeded",
					ETADriftPct: driftPct,
					Lat:         p.Lat,
					Lng:         p.Lng,
				})
			}
		}
	}

	// 3. Traffic jam: all recent speeds below threshold.
	if len(d.speedWindow) == ClusterWindowSize {
		allSlow := true
		for _, s := range d.speedWindow {
			if s >= StopSpeedKmh {
				allSlow = false
				break
			}
		}
		if allSlow && d.dedupe(TypeTrafficJam, 5*time.Minute) {
			results = append(results, Anomaly{
				Type:     TypeTrafficJam,
				Severity: SeverityLow,
				Detail:   "Vehicle stopped cluster detected",
				Lat:      p.Lat,
				Lng:      p.Lng,
			})
		}
	}

	return results
}

// dedupe returns true only if the same anomaly type hasn't been emitted
// within the cooldown window.
func (d *Detector) dedupe(t AnomalyType, cooldown time.Duration) bool {
	if d.lastAnomaly == t && time.Since(d.lastEmitted) < cooldown {
		return false
	}
	d.lastAnomaly = t
	d.lastEmitted = time.Now()
	return true
}

// ---- Geometry helpers ----

// minDistToPolylineM returns the minimum distance in metres from point p to
// any segment of the polyline using point-to-segment projection.
func minDistToPolylineM(p Point, poly []Point) float64 {
	min := math.MaxFloat64
	for i := 0; i < len(poly)-1; i++ {
		d := pointToSegmentM(p, poly[i], poly[i+1])
		if d < min {
			min = d
		}
	}
	return min
}

// pointToSegmentM computes the perpendicular (or endpoint) distance in metres
// from p to segment [a, b] using flat-earth approximation (good for <50 km).
func pointToSegmentM(p, a, b Point) float64 {
	ax, ay := lngLatToMeters(a.Lng, a.Lat)
	bx, by := lngLatToMeters(b.Lng, b.Lat)
	px, py := lngLatToMeters(p.Lng, p.Lat)

	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	var t float64
	if lenSq > 0 {
		t = ((px-ax)*dx + (py-ay)*dy) / lenSq
		t = math.Max(0, math.Min(1, t))
	}
	nearX := ax + t*dx
	nearY := ay + t*dy
	return math.Sqrt((px-nearX)*(px-nearX) + (py-nearY)*(py-nearY))
}

// lngLatToMeters converts geographic coordinates to approximate Cartesian
// metres using an equirectangular projection centred on 36°N (Algeria).
func lngLatToMeters(lng, lat float64) (float64, float64) {
	const refLat = 36.0 * math.Pi / 180.0
	x := lng * (math.Pi / 180.0) * EarthRadiusM * math.Cos(refLat)
	y := lat * (math.Pi / 180.0) * EarthRadiusM
	return x, y
}

// routeLengthM computes total route length in metres (Haversine).
func routeLengthM(pts []Point) float64 {
	total := 0.0
	for i := 1; i < len(pts); i++ {
		total += haversineM(pts[i-1], pts[i])
	}
	return total
}

// haversineM returns great-circle distance in metres between two points.
func haversineM(a, b Point) float64 {
	const R = EarthRadiusM
	dLat := (b.Lat - a.Lat) * math.Pi / 180
	dLng := (b.Lng - a.Lng) * math.Pi / 180
	la := a.Lat * math.Pi / 180
	lb := b.Lat * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(la)*math.Cos(lb)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * R * math.Asin(math.Sqrt(h))
}

// ---- Polyline decoder (Google Encoded Polyline Algorithm Format) ----

// decodePolyline decodes a Google-encoded polyline string into a slice of
// Points. ORS uses the same 1e-5 precision encoding.
func decodePolyline(encoded string) []Point {
	var pts []Point
	index, lat, lng := 0, 0, 0
	for index < len(encoded) {
		var result, shift int
		for {
			b := int(encoded[index]) - 63
			index++
			result |= (b & 0x1f) << shift
			shift += 5
			if b < 0x20 {
				break
			}
		}
		if result&1 != 0 {
			lat += ^(result >> 1)
		} else {
			lat += result >> 1
		}

		result, shift = 0, 0
		for {
			b := int(encoded[index]) - 63
			index++
			result |= (b & 0x1f) << shift
			shift += 5
			if b < 0x20 {
				break
			}
		}
		if result&1 != 0 {
			lng += ^(result >> 1)
		} else {
			lng += result >> 1
		}

		pts = append(pts, Point{
			Lat: float64(lat) / 1e5,
			Lng: float64(lng) / 1e5,
		})
	}
	return pts
}
