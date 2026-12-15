package internal

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"
)

const (
	EarthRadiusMeters = 6371000.0
	MetersPerMile     = 1609.344
	MetersPerFoot     = 0.3048
)

// GPXAuthor represents the <author> element inside GPX 1.1 <metadata>.
type GPXAuthor struct {
	Name string `xml:"name,omitempty"`
}

// GPXMetadata represents the <metadata> element in a GPX document.
type GPXMetadata struct {
	Name   string     `xml:"name,omitempty"`
	Time   string     `xml:"time,omitempty"`
	Author *GPXAuthor `xml:"author,omitempty"`
}

// GPXPoint represents a GPX waypoint (<wpt>) or track point (<trkpt>).
type GPXPoint struct {
	Latitude    float64   `xml:"lat,attr"`
	Longitude   float64   `xml:"lon,attr"`
	Elevation   *float64  `xml:"ele,omitempty"`
	TimeRaw     string    `xml:"time,omitempty"`
	Timestamp   time.Time `xml:"-"`
	Name        string    `xml:"name,omitempty"`
	Description string    `xml:"desc,omitempty"`
	Comment     string    `xml:"cmt,omitempty"`
	Symbol      string    `xml:"sym,omitempty"`
	Type        string    `xml:"type,omitempty"`
}

// GPXTrackSegment represents a <trkseg> element.
type GPXTrackSegment struct {
	Points []GPXPoint `xml:"trkpt"`
}

// GPXTrack represents a <trk> element.
type GPXTrack struct {
	Name        string            `xml:"name,omitempty"`
	Description string            `xml:"desc,omitempty"`
	Comment     string            `xml:"cmt,omitempty"`
	Type        string            `xml:"type,omitempty"`
	Segments    []GPXTrackSegment `xml:"trkseg"`
}

// GPXFile represents a GPX 1.0 or 1.1 document.
type GPXFile struct {
	XMLName   xml.Name     `xml:"gpx"`
	Version   string       `xml:"version,attr"`
	Creator   string       `xml:"creator,attr,omitempty"`
	Xmlns     string       `xml:"xmlns,attr,omitempty"`
	Metadata  *GPXMetadata `xml:"metadata,omitempty"`
	Author    string       `xml:"author,omitempty"` // GPX 1.0 fallback
	Waypoints []GPXPoint   `xml:"wpt"`
	Tracks    []GPXTrack   `xml:"trk"`
}

// UphillDownhill holds cumulative elevation gain and loss in meters.
type UphillDownhill struct {
	Uphill   float64
	Downhill float64
}

// TimeBounds holds the earliest and latest timestamps of a track.
type TimeBounds struct {
	StartTime time.Time
	EndTime   time.Time
}

// MovingData holds moving and stopped time (seconds) and distance (meters).
type MovingData struct {
	MovingTime      float64
	StoppedTime     float64
	MovingDistance  float64
	StoppedDistance float64
}

// ParseGPXTime parses common ISO 8601 / RFC 3339 GPX timestamps.
func ParseGPXTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", raw)
}

func populatePointTimestamps(pts []GPXPoint) {
	for i := range pts {
		if t, err := ParseGPXTime(pts[i].TimeRaw); err == nil {
			pts[i].Timestamp = t
		}
	}
}

// ParseGPXReader decodes a GPX document from an io.Reader.
func ParseGPXReader(r io.Reader) (*GPXFile, error) {
	var doc GPXFile
	dec := xml.NewDecoder(r)
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	populatePointTimestamps(doc.Waypoints)
	for i := range doc.Tracks {
		for j := range doc.Tracks[i].Segments {
			populatePointTimestamps(doc.Tracks[i].Segments[j].Points)
		}
	}
	return &doc, nil
}

// ParseGPXFile reads and parses a GPX file from disk.
func ParseGPXFile(path string) (*GPXFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseGPXReader(f)
}

func preparePointsForXML(pts []GPXPoint) {
	for i := range pts {
		if !pts[i].Timestamp.IsZero() {
			pts[i].TimeRaw = pts[i].Timestamp.UTC().Format(time.RFC3339)
		} else {
			pts[i].TimeRaw = ""
		}
	}
}

// MarshalGPX encodes a GPXFile as indented XML with an XML declaration header.
func MarshalGPX(doc *GPXFile) ([]byte, error) {
	preparePointsForXML(doc.Waypoints)
	for i := range doc.Tracks {
		for j := range doc.Tracks[i].Segments {
			preparePointsForXML(doc.Tracks[i].Segments[j].Points)
		}
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(xml.Header)+len(body)+1)
	out = append(out, []byte(xml.Header)...)
	out = append(out, body...)
	out = append(out, '\n')
	return out, nil
}

// DistanceMeters computes the Haversine distance in meters between two lat/lon coordinates.
func DistanceMeters(lat1, lon1, lat2, lon2 float64) float64 {
	dLat := (lat2 - lat1) * (math.Pi / 180.0)
	dLon := (lon2 - lon1) * (math.Pi / 180.0)

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*(math.Pi/180.0))*math.Cos(lat2*(math.Pi/180.0))*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return EarthRadiusMeters * c
}

// LengthMeters computes total distance in meters across all segments and points in a track.
func (t GPXTrack) LengthMeters() float64 {
	total := 0.0
	for _, seg := range t.Segments {
		for i := 1; i < len(seg.Points); i++ {
			prev := seg.Points[i-1]
			curr := seg.Points[i]
			total += DistanceMeters(prev.Latitude, prev.Longitude, curr.Latitude, curr.Longitude)
		}
	}
	return total
}

// LengthMiles computes total distance in miles across all segments and points in a track.
func (t GPXTrack) LengthMiles() float64 {
	return t.LengthMeters() / MetersPerMile
}

// PointCount returns the total number of points across all segments in a track.
func (t GPXTrack) PointCount() int {
	total := 0
	for _, seg := range t.Segments {
		total += len(seg.Points)
	}
	return total
}

// TimeBounds returns the earliest and latest non-zero timestamps in a track.
func (t GPXTrack) TimeBounds() TimeBounds {
	var tb TimeBounds
	for _, seg := range t.Segments {
		for i := range seg.Points {
			ts := seg.Points[i].Timestamp
			if ts.IsZero() {
				continue
			}
			if tb.StartTime.IsZero() || ts.Before(tb.StartTime) {
				tb.StartTime = ts
			}
			if tb.EndTime.IsZero() || ts.After(tb.EndTime) {
				tb.EndTime = ts
			}
		}
	}
	return tb
}

// UphillDownhill computes cumulative elevation gain and loss in meters.
// When smooth is true, a 3-point weighted smoothing filter (0.3/0.4/0.3) is applied.
func (t GPXTrack) UphillDownhill(smooth bool) UphillDownhill {
	var res UphillDownhill
	for _, seg := range t.Segments {
		if !smooth {
			for i := 1; i < len(seg.Points); i++ {
				prev := seg.Points[i-1]
				curr := seg.Points[i]
				if prev.Elevation != nil && curr.Elevation != nil {
					diff := *curr.Elevation - *prev.Elevation
					if diff > 0 {
						res.Uphill += diff
					} else if diff < 0 {
						res.Downhill += -diff
					}
				}
			}
			continue
		}

		elevs := make([]float64, 0, len(seg.Points))
		for i := range seg.Points {
			if seg.Points[i].Elevation != nil {
				elevs = append(elevs, *seg.Points[i].Elevation)
			}
		}
		if len(elevs) < 2 {
			continue
		}
		smoothed := make([]float64, len(elevs))
		smoothed[0] = elevs[0]
		smoothed[len(elevs)-1] = elevs[len(elevs)-1]
		for i := 1; i < len(elevs)-1; i++ {
			smoothed[i] = 0.3*elevs[i-1] + 0.4*elevs[i] + 0.3*elevs[i+1]
		}
		for i := 1; i < len(smoothed); i++ {
			diff := smoothed[i] - smoothed[i-1]
			if diff > 0 {
				res.Uphill += diff
			} else if diff < 0 {
				res.Downhill += -diff
			}
		}
	}
	return res
}

// MovingData computes moving and stopped time/distance using the given speed threshold in m/s.
func (t GPXTrack) MovingData(stoppedThresholdMPS float64) MovingData {
	var md MovingData
	for _, seg := range t.Segments {
		for i := 1; i < len(seg.Points); i++ {
			prev := seg.Points[i-1]
			curr := seg.Points[i]
			if prev.Timestamp.IsZero() || curr.Timestamp.IsZero() {
				continue
			}
			dt := curr.Timestamp.Sub(prev.Timestamp).Seconds()
			if dt <= 0 {
				continue
			}
			dist := DistanceMeters(prev.Latitude, prev.Longitude, curr.Latitude, curr.Longitude)
			speed := dist / dt
			if speed > stoppedThresholdMPS {
				md.MovingTime += dt
				md.MovingDistance += dist
			} else {
				md.StoppedTime += dt
				md.StoppedDistance += dist
			}
		}
	}
	return md
}

// FormatDuration formats a duration as "Xh YYm ZZs" or "Ym ZZs".
func FormatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second
	if h > 0 {
		return fmt.Sprintf("%dh %02dm %02ds", h, m, s)
	}
	return fmt.Sprintf("%dm %02ds", m, s)
}

// FormatTrackTitle formats a track title using its start date (or name) and length in miles.
func FormatTrackTitle(trackName string, startTime time.Time, hasTime bool, lengthMeters float64) string {
	miles := lengthMeters / MetersPerMile
	distPart := fmt.Sprintf("%.1fmi", miles)
	if hasTime {
		return fmt.Sprintf("%s %s", startTime.Format("02Jan06"), distPart)
	}
	if strings.TrimSpace(trackName) != "" {
		return fmt.Sprintf("%s %s", strings.TrimSpace(trackName), distPart)
	}
	return fmt.Sprintf("Track %s", distPart)
}

// FormatTrackStatsDescription formats the standard multi-line track statistics block.
func FormatTrackStatsDescription(
	distMiles, elevGainFt, elevLossFt float64,
	totalTime time.Duration, hasTotalTime bool,
	movingTime time.Duration, movingDistMiles float64, hasMovingTime bool,
) string {
	totalTimeStr := "N/A"
	if hasTotalTime {
		totalTimeStr = FormatDuration(totalTime)
	}
	movingTimeStr := "N/A"
	avgMovingSpeedStr := "N/A"
	if hasMovingTime && movingTime > 0 {
		movingTimeStr = FormatDuration(movingTime)
		movingHours := movingTime.Seconds() / 3600.0
		avgMovingSpeedStr = fmt.Sprintf("%.1f mph", movingDistMiles/movingHours)
	}

	return fmt.Sprintf(
		"Distance: %.2f mi\nElevation Gain: %.0f ft\nElevation Loss: %.0f ft\nTotal Time: %s\nMoving Time: %s\nAvg Moving Speed: %s",
		distMiles, elevGainFt, elevLossFt, totalTimeStr, movingTimeStr, avgMovingSpeedStr,
	)
}

// FormatWaypointStatsDescription formats the summary description for a waypoint layer.
func FormatWaypointStatsDescription(trackCount int, totalMiles, totalGainFt, totalLossFt, totalMovingSec float64, movingTrackCount int) string {
	avgMovingTimeStr := "N/A"
	if movingTrackCount > 0 {
		avgMovingSec := totalMovingSec / float64(movingTrackCount)
		avgMovingTime := time.Duration(avgMovingSec * float64(time.Second))
		avgMovingTimeStr = FormatDuration(avgMovingTime)
	}

	return fmt.Sprintf(
		"Tracks: %d\nTotal Distance: %.2f mi\nTotal Elevation Gain: %.0f ft\nTotal Elevation Loss: %.0f ft\nAvg Moving Time: %s",
		trackCount, totalMiles, totalGainFt, totalLossFt, avgMovingTimeStr,
	)
}
