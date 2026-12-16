package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/thinkingcow/geo-utils/internal"
)

const (
	startPointLimit          = 3
	rdpEpsilonMeters         = 5.0
	defaultExcludeMi         = 0.1
	combinedAuthorTag        = "gpx-inspector-combined-v1"
	stoppedSpeedThresholdMPS = 1.0 / 3.6 // 1.0 km/h in m/s (matches gpxgo default)
)

type matchedTrack struct {
	filePath      string
	origName      string
	origTrack     internal.GPXTrack
	outTrack      internal.GPXTrack
	firstPoint    internal.GPXPoint
	hasFirstPoint bool
	minDistM      float64 // Closest approach to target point (in meters)
	origLengthM   float64 // Original track length along all points (in meters)
	effectiveLenM float64 // Length used for sorting and title (recomputed if simplified)
	origPoints    int     // Original number of track points across all segments
	outPoints     int     // Output number of track points across all segments
	startTime     time.Time
	hasTime       bool
}

type excludeZone struct {
	lat          float64
	lon          float64
	radiusMiles  float64
	radiusMeters float64
}

type excludeList []excludeZone

func (e *excludeList) String() string {
	if e == nil || len(*e) == 0 {
		return ""
	}
	parts := make([]string, len(*e))
	for i, ez := range *e {
		parts[i] = fmt.Sprintf("%.6f,%.6f %.2f", ez.lat, ez.lon, ez.radiusMiles)
	}
	return strings.Join(parts, "; ")
}

func (e *excludeList) Set(value string) error {
	ez, err := parseExcludeArg(value)
	if err != nil {
		return err
	}
	*e = append(*e, ez)
	return nil
}

// firstTrackPoint returns the first point across all segments of a track, if any exists.
func firstTrackPoint(track internal.GPXTrack) (internal.GPXPoint, bool) {
	for _, segment := range track.Segments {
		if len(segment.Points) > 0 {
			return segment.Points[0], true
		}
	}
	return internal.GPXPoint{}, false
}

func sameStartPoint(a, b internal.GPXPoint) bool {
	return a.Latitude == b.Latitude &&
		a.Longitude == b.Longitude &&
		a.Timestamp.Equal(b.Timestamp)
}

func trackLabel(filePath, trackName string) string {
	if strings.TrimSpace(trackName) != "" {
		return fmt.Sprintf("%s (%q)", filePath, trackName)
	}
	return filePath
}

// trackAvgMovingSpeedMph returns the track's average moving speed in mph, or false if unavailable.
func trackAvgMovingSpeedMph(track internal.GPXTrack) (float64, bool) {
	md := track.MovingData(stoppedSpeedThresholdMPS)
	if md.MovingTime <= 0 {
		return 0, false
	}
	movingHours := md.MovingTime / 3600.0
	movingMiles := md.MovingDistance / internal.MetersPerMile
	return movingMiles / movingHours, true
}

// perpendicularDistanceMeters computes the shortest distance in meters from point p
// to the segment defined by endpoints a and b in local meter coordinates.
func perpendicularDistanceMeters(p, a, b internal.GPXPoint) float64 {
	latRad := p.Latitude * (math.Pi / 180.0)
	cosLat := math.Cos(latRad)

	px := (p.Longitude - a.Longitude) * (math.Pi / 180.0) * internal.EarthRadiusMeters * cosLat
	py := (p.Latitude - a.Latitude) * (math.Pi / 180.0) * internal.EarthRadiusMeters

	bx := (b.Longitude - a.Longitude) * (math.Pi / 180.0) * internal.EarthRadiusMeters * cosLat
	by := (b.Latitude - a.Latitude) * (math.Pi / 180.0) * internal.EarthRadiusMeters

	segLenSq := bx*bx + by*by
	if segLenSq == 0 {
		return math.Hypot(px, py)
	}

	t := (px*bx + py*by) / segLenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}

	projX := t * bx
	projY := t * by
	return math.Hypot(px-projX, py-projY)
}

// ramerDouglasPeucker simplifies a slice of GPXPoints using the given epsilon in meters.
func ramerDouglasPeucker(points []internal.GPXPoint, epsilonMeters float64) []internal.GPXPoint {
	n := len(points)
	if n <= 2 {
		out := make([]internal.GPXPoint, n)
		copy(out, points)
		return out
	}

	maxDist := -1.0
	index := 0
	start := points[0]
	end := points[n-1]

	for i := 1; i < n-1; i++ {
		d := perpendicularDistanceMeters(points[i], start, end)
		if d > maxDist {
			maxDist = d
			index = i
		}
	}

	if maxDist > epsilonMeters {
		left := ramerDouglasPeucker(points[:index+1], epsilonMeters)
		right := ramerDouglasPeucker(points[index:], epsilonMeters)

		result := make([]internal.GPXPoint, 0, len(left)+len(right)-1)
		result = append(result, left[:len(left)-1]...)
		result = append(result, right...)
		return result
	}

	return []internal.GPXPoint{start, end}
}

func simplifyTrack(track internal.GPXTrack, epsilonMeters float64) internal.GPXTrack {
	simplified := track
	simplified.Segments = make([]internal.GPXTrackSegment, len(track.Segments))

	for i, seg := range track.Segments {
		newSeg := seg
		newSeg.Points = ramerDouglasPeucker(seg.Points, epsilonMeters)
		simplified.Segments[i] = newSeg
	}

	return simplified
}

// Inspects a single GPXTrack and returns its minimum distance to the target point
// (using only the first 3 points if startOnly is true), total track length in meters,
// earliest timestamp, and whether any evaluated point matched.
func inspectTrack(track internal.GPXTrack, targetLat, targetLon, radiusMeters float64, startOnly bool) (matchedTrack, bool) {
	minDist := math.Inf(1)
	var earliest time.Time
	hasTime := false
	matched := false
	checkedPoints := 0

	for _, segment := range track.Segments {
		for i := range segment.Points {
			pt := &segment.Points[i]

			if !pt.Timestamp.IsZero() {
				if !hasTime || pt.Timestamp.Before(earliest) {
					earliest = pt.Timestamp
					hasTime = true
				}
			}

			if !startOnly || checkedPoints < startPointLimit {
				d := internal.DistanceMeters(pt.Latitude, pt.Longitude, targetLat, targetLon)
				if d < minDist {
					minDist = d
				}
				if d <= radiusMeters {
					matched = true
				}
				checkedPoints++
			}
		}
	}

	origLen := track.LengthMeters()
	ptCount := track.PointCount()
	firstPt, hasFirst := firstTrackPoint(track)

	return matchedTrack{
		origName:      track.Name,
		origTrack:     track,
		outTrack:      track,
		firstPoint:    firstPt,
		hasFirstPoint: hasFirst,
		minDistM:      minDist,
		origLengthM:   origLen,
		effectiveLenM: origLen,
		origPoints:    ptCount,
		outPoints:     ptCount,
		startTime:     earliest,
		hasTime:       hasTime,
	}, matched
}

func trackPassesNearExclude(track internal.GPXTrack, excludes []excludeZone) (excludeZone, bool) {
	if len(excludes) == 0 {
		return excludeZone{}, false
	}
	for _, segment := range track.Segments {
		for i := range segment.Points {
			pt := &segment.Points[i]
			for _, ez := range excludes {
				if internal.DistanceMeters(pt.Latitude, pt.Longitude, ez.lat, ez.lon) <= ez.radiusMeters {
					return ez, true
				}
			}
		}
	}
	return excludeZone{}, false
}

func formatTrackDescription(mt matchedTrack, simplified bool) string {
	distMiles := mt.effectiveLenM / internal.MetersPerMile
	ud := mt.outTrack.UphillDownhill(true)
	elevGainFt := ud.Uphill / internal.MetersPerFoot
	elevLossFt := ud.Downhill / internal.MetersPerFoot

	tb := mt.outTrack.TimeBounds()
	var totalTime time.Duration
	hasTotalTime := false
	if !tb.StartTime.IsZero() && !tb.EndTime.IsZero() && !tb.EndTime.Before(tb.StartTime) {
		totalTime = tb.EndTime.Sub(tb.StartTime)
		hasTotalTime = true
	}

	md := mt.outTrack.MovingData(stoppedSpeedThresholdMPS)
	var movingTime time.Duration
	var movingDistMiles float64
	hasMovingTime := false
	if md.MovingTime > 0 {
		movingTime = time.Duration(md.MovingTime * float64(time.Second))
		movingDistMiles = md.MovingDistance / internal.MetersPerMile
		hasMovingTime = true
	}

	stats := internal.FormatTrackStatsDescription(
		distMiles, elevGainFt, elevLossFt,
		totalTime, hasTotalTime,
		movingTime, movingDistMiles, hasMovingTime,
	)

	if simplified {
		origMiles := mt.origLengthM / internal.MetersPerMile
		return fmt.Sprintf("%s\n\nRDP Simplified [%.1fm] track points %d -> %d, distance %.1fmi -> %.1fmi)",
			stats, rdpEpsilonMeters, mt.origPoints, mt.outPoints, origMiles, distMiles)
	}
	return stats
}

func formatWaypointDescription(matches []matchedTrack) string {
	var totalDistM float64
	var totalElevGainM float64
	var totalElevLossM float64
	var totalMovingTimeSec float64
	movingTrackCount := 0

	for _, m := range matches {
		totalDistM += m.effectiveLenM
		ud := m.outTrack.UphillDownhill(true)
		totalElevGainM += ud.Uphill
		totalElevLossM += ud.Downhill

		md := m.outTrack.MovingData(stoppedSpeedThresholdMPS)
		if md.MovingTime > 0 {
			totalMovingTimeSec += md.MovingTime
			movingTrackCount++
		}
	}

	return internal.FormatWaypointStatsDescription(
		len(matches),
		totalDistM/internal.MetersPerMile,
		totalElevGainM/internal.MetersPerFoot,
		totalElevLossM/internal.MetersPerFoot,
		totalMovingTimeSec,
		movingTrackCount,
	)
}

func hasCombinedAuthorTag(doc *internal.GPXFile) bool {
	if doc == nil {
		return false
	}
	if doc.Metadata != nil && doc.Metadata.Author != nil && strings.TrimSpace(doc.Metadata.Author.Name) == combinedAuthorTag {
		return true
	}
	return strings.TrimSpace(doc.Author) == combinedAuthorTag
}

func splitCoordFields(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == ':' || r == ','
	})
}

func parseLatLonPair(latStr, lonStr string) (float64, float64, error) {
	lat, err := strconv.ParseFloat(latStr, 64)
	if err != nil || math.IsNaN(lat) || math.IsInf(lat, 0) {
		return 0, 0, fmt.Errorf("invalid latitude %q", latStr)
	}
	if lat < -90 || lat > 90 {
		return 0, 0, fmt.Errorf("latitude %v out of range [-90, 90]", lat)
	}

	lon, err := strconv.ParseFloat(lonStr, 64)
	if err != nil || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return 0, 0, fmt.Errorf("invalid longitude %q", lonStr)
	}
	if lon < -180 || lon > 180 {
		return 0, 0, fmt.Errorf("longitude %v out of range [-180, 180]", lon)
	}

	return lat, lon, nil
}

func parseLatLonArgs(args []string) (float64, float64, string, string, error) {
	var raw string
	switch len(args) {
	case 0:
		return 0, 0, "", "", fmt.Errorf("latitude and longitude are required")
	case 1:
		raw = args[0]
	case 2:
		raw = args[0] + " " + args[1]
	default:
		return 0, 0, "", "", fmt.Errorf("expected 1 or 2 positional arguments for latitude and longitude, got %d", len(args))
	}

	parts := splitCoordFields(raw)
	if len(parts) != 2 {
		return 0, 0, "", "", fmt.Errorf("expected latitude and longitude delimited by spaces, colons, or commas, got %q", raw)
	}

	lat, lon, err := parseLatLonPair(parts[0], parts[1])
	if err != nil {
		return 0, 0, "", "", err
	}
	return lat, lon, parts[0], parts[1], nil
}

func parseExcludeArg(raw string) (excludeZone, error) {
	parts := splitCoordFields(raw)
	if len(parts) != 2 && len(parts) != 3 {
		return excludeZone{}, fmt.Errorf("expected 'lat lon [radius_miles]' delimited by spaces, colons, or commas, got %q", raw)
	}

	lat, lon, err := parseLatLonPair(parts[0], parts[1])
	if err != nil {
		return excludeZone{}, err
	}

	radiusMiles := defaultExcludeMi
	if len(parts) == 3 {
		r, err := strconv.ParseFloat(parts[2], 64)
		if err != nil || math.IsNaN(r) || math.IsInf(r, 0) || r < 0 {
			return excludeZone{}, fmt.Errorf("invalid exclude radius %q", parts[2])
		}
		radiusMiles = r
	}

	return excludeZone{
		lat:          lat,
		lon:          lon,
		radiusMiles:  radiusMiles,
		radiusMeters: radiusMiles * internal.MetersPerMile,
	}, nil
}

func parseDateArg(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	t, err := time.Parse("2Jan06", trimmed)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q (expected format like 11JUN24 or 1jun24)", raw)
	}
	return dateOnlyUTC(t), nil
}

func parseMovingSpeedArg(raw string) (float64, float64, error) {
	parts := strings.Split(raw, "-")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("expected 'min - max', '-max', or 'min-' range, got %q", raw)
	}

	minStr := strings.TrimSpace(parts[0])
	maxStr := strings.TrimSpace(parts[1])

	minSpeed := 0.0
	if minStr != "" {
		v, err := strconv.ParseFloat(minStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, 0, fmt.Errorf("invalid minimum moving speed %q", minStr)
		}
		minSpeed = v
	}

	maxSpeed := 100.0
	if maxStr != "" {
		v, err := strconv.ParseFloat(maxStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, 0, fmt.Errorf("invalid maximum moving speed %q", maxStr)
		}
		maxSpeed = v
	}

	if minSpeed > maxSpeed {
		return 0, 0, fmt.Errorf("minimum moving speed (%.2f) exceeds maximum (%.2f)", minSpeed, maxSpeed)
	}

	return minSpeed, maxSpeed, nil
}

func dateOnlyUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func initialDigitsCoord(raw string, maxDigits int) string {
	var b strings.Builder
	digits := 0
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			if digits >= maxDigits {
				break
			}
			digits++
			b.WriteRune(r)
		} else if (r == '-' || r == '+') && digits == 0 {
			b.WriteRune(r)
		} else if r == '.' {
			b.WriteRune(r)
		}
	}
	return strings.TrimSuffix(b.String(), ".")
}

func nextAvailableOutFile(latStr, lonStr string) (string, error) {
	latPart := initialDigitsCoord(latStr, 6)
	lonPart := initialDigitsCoord(lonStr, 6)
	for n := 1; n <= 99; n++ {
		candidate := fmt.Sprintf("%s,%s.%02d.gpx", latPart, lonPart, n)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not find an available output filename for %s,%s.nn.gpx (01-99 all exist)", latPart, lonPart)
}

func main() {
	radiusMilesFlag := flag.Float64("radius", 0.1, "Search radius in miles")
	minMilesFlag := flag.Float64("min", 0.5, "Minimum track length in miles to include in combined output")
	maxMilesFlag := flag.Float64("max", 20.0, "Maximum track length in miles to include in combined output")
	startFlag := flag.Bool("start", false, "Only check the first 3 coordinates of each track for proximity to target")
	simplifyFlag := flag.Bool("simplify", true, "Simplify tracks using Ramer-Douglas-Peucker")
	waypointNameFlag := flag.String("waypoint", "target location", "Name of the target location waypoint added to combined output")
	dirFlag := flag.String("dir", ".", "Directory to recursively inspect")
	outFlag := flag.String("out", "", "Path to save combined GPX file containing matching tracks (default: lat,lon.nn.gpx)")
	beforeFlag := flag.String("before", "", "Exclude tracks whose starting timestamp is on or after this date (e.g. 11JUN24)")
	afterFlag := flag.String("after", "", "Exclude tracks whose starting timestamp is on or before this date (e.g. 11JUN24)")
	movingSpeedFlag := flag.String("moving-speed", "", "Range of average moving speed in mph (e.g. '1.8 - 3.2', '-3.5', '7.0-')")

	var excludes excludeList
	flag.Var(&excludes, "exclude", "Exclude tracks passing near 'lat lon [radius_mi]' (default radius 0.1mi; repeatable)")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Find, summarize, and combine  all GPX files with tracks passing specified location")
		fmt.Fprintf(os.Stderr, "Usage: %s [options] latitude longitude\n\nOptions:\n", os.Args[0])
		flag.PrintDefaults()
	}

	flag.Parse()

	if *minMilesFlag < 0 || *maxMilesFlag < 0 || *minMilesFlag > *maxMilesFlag {
		fmt.Fprintf(os.Stderr, "Error: invalid -min (%.2f) / -max (%.2f) range\n", *minMilesFlag, *maxMilesFlag)
		flag.Usage()
		os.Exit(1)
	}

	var beforeDate, afterDate time.Time
	hasBefore := *beforeFlag != ""
	if hasBefore {
		var err error
		beforeDate, err = parseDateArg(*beforeFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid -before date: %v\n", err)
			flag.Usage()
			os.Exit(1)
		}
	}

	hasAfter := *afterFlag != ""
	if hasAfter {
		var err error
		afterDate, err = parseDateArg(*afterFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid -after date: %v\n", err)
			flag.Usage()
			os.Exit(1)
		}
	}

	var minMovingSpeed, maxMovingSpeed float64
	hasMovingSpeed := *movingSpeedFlag != ""
	if hasMovingSpeed {
		var err error
		minMovingSpeed, maxMovingSpeed, err = parseMovingSpeedArg(*movingSpeedFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid -moving-speed range: %v\n", err)
			flag.Usage()
			os.Exit(1)
		}
	}

	targetLat, targetLon, latStr, lonStr, err := parseLatLonArgs(flag.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		flag.Usage()
		os.Exit(1)
	}

	radiusMeters := *radiusMilesFlag * internal.MetersPerMile

	if *startFlag {
		fmt.Printf("Searching for GPX tracks whose first %d points are within %.2f mi of (%.6f, %.6f) starting from '%s'...\n\n",
			startPointLimit, *radiusMilesFlag, targetLat, targetLon, *dirFlag)
	} else {
		fmt.Printf("Searching for GPX tracks within %.2f mi of (%.6f, %.6f) starting from '%s'...\n\n",
			*radiusMilesFlag, targetLat, targetLon, *dirFlag)
	}

	var matches []matchedTrack

	err = filepath.WalkDir(*dirFlag, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".gpx") {
			doc, parseErr := internal.ParseGPXFile(path)
			if parseErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to parse %s: %v\n", path, parseErr)
				return nil
			}

			if hasCombinedAuthorTag(doc) {
				fmt.Printf("[SKIP] %s (already generated with author tag %q)\n", path, combinedAuthorTag)
				return nil
			}

			for _, trk := range doc.Tracks {
				if mt, ok := inspectTrack(trk, targetLat, targetLon, radiusMeters, *startFlag); ok {
					mt.filePath = path

					var duplicateOf *matchedTrack
					if mt.hasFirstPoint {
						for i := range matches {
							if matches[i].hasFirstPoint && sameStartPoint(mt.firstPoint, matches[i].firstPoint) {
								duplicateOf = &matches[i]
								break
							}
						}
					}

					if duplicateOf != nil {
						fmt.Printf("[DUPLICATE REJECTED] %s duplicates %s (start point: %.6f, %.6f @ %s)\n",
							trackLabel(mt.filePath, mt.origName),
							trackLabel(duplicateOf.filePath, duplicateOf.origName),
							mt.firstPoint.Latitude, mt.firstPoint.Longitude,
							mt.firstPoint.Timestamp.UTC().Format(time.RFC3339))
						continue
					}

					if *simplifyFlag {
						mt.outTrack = simplifyTrack(mt.origTrack, rdpEpsilonMeters)
						mt.effectiveLenM = mt.outTrack.LengthMeters()
						mt.outPoints = mt.outTrack.PointCount()
					}
					mt.outTrack.Description = formatTrackDescription(mt, *simplifyFlag)
					mt.outTrack.Name = internal.FormatTrackTitle(mt.origTrack.Name, mt.startTime, mt.hasTime, mt.effectiveLenM)
					matches = append(matches, mt)
				}
			}
		}
		return nil
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error walking directory: %v\n", err)
		os.Exit(1)
	}

	// Sort matching tracks from shortest to longest track length
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].effectiveLenM < matches[j].effectiveLenM
	})

	seenFiles := make(map[string]bool)
	var combinedTracks []internal.GPXTrack
	var combinedMatches []matchedTrack
	excludedByFilter := 0
	excludedByDate := 0
	excludedBySpeed := 0

	for _, m := range matches {
		origMiles := m.origLengthM / internal.MetersPerMile
		recomputedMiles := m.effectiveLenM / internal.MetersPerMile
		closestMiles := m.minDistM / internal.MetersPerMile
		inRange := recomputedMiles >= *minMilesFlag && recomputedMiles <= *maxMilesFlag
		excludedZone, isExcluded := trackPassesNearExclude(m.origTrack, excludes)

		excludedByBefore := false
		excludedByAfter := false
		if m.hasTime {
			trackDate := dateOnlyUTC(m.startTime)
			if hasBefore && !trackDate.Before(beforeDate) {
				excludedByBefore = true
			}
			if hasAfter && !trackDate.After(afterDate) {
				excludedByAfter = true
			}
		}

		var filterReasons []string
		if !inRange {
			filterReasons = append(filterReasons, fmt.Sprintf("outside %.1f-%.1fmi", *minMilesFlag, *maxMilesFlag))
		}
		if isExcluded {
			excludedByFilter++
			filterReasons = append(filterReasons, fmt.Sprintf("excluded by -exclude (%.6f, %.6f within %.2fmi)", excludedZone.lat, excludedZone.lon, excludedZone.radiusMiles))
		}
		if excludedByBefore {
			filterReasons = append(filterReasons, fmt.Sprintf("excluded by -before (%s)", beforeDate.Format("02Jan06")))
		}
		if excludedByAfter {
			filterReasons = append(filterReasons, fmt.Sprintf("excluded by -after (%s)", afterDate.Format("02Jan06")))
		}
		if excludedByBefore || excludedByAfter {
			excludedByDate++
		}

		excludedByMovingSpeed := false
		if hasMovingSpeed && inRange && !isExcluded && !excludedByBefore && !excludedByAfter {
			avgSpeed, hasSpeed := trackAvgMovingSpeedMph(m.outTrack)
			if !hasSpeed {
				excludedByMovingSpeed = true
				excludedBySpeed++
				filterReasons = append(filterReasons, fmt.Sprintf("excluded by -moving-speed (N/A; outside %.1f-%.1fmph)", minMovingSpeed, maxMovingSpeed))
			} else if avgSpeed < minMovingSpeed || avgSpeed > maxMovingSpeed {
				excludedByMovingSpeed = true
				excludedBySpeed++
				filterReasons = append(filterReasons, fmt.Sprintf("excluded by -moving-speed (%.1fmph; outside %.1f-%.1fmph)", avgSpeed, minMovingSpeed, maxMovingSpeed))
			}
		}

		filterNote := ""
		if len(filterReasons) > 0 {
			filterNote = ", excluded from combined output: " + strings.Join(filterReasons, "; ")
		}

		if !seenFiles[m.filePath] {
			seenFiles[m.filePath] = true
			fmt.Printf("[MATCH] %s (orig length: %.1fmi, simplified length: %.1fmi, closest: %.2fmi, title: %q%s)\n",
				m.filePath, origMiles, recomputedMiles, closestMiles, m.outTrack.Name, filterNote)
		} else {
			fmt.Printf("        ↳ additional track in %s (orig length: %.1fmi, simplified length: %.1fmi, closest: %.2fmi, title: %q%s)\n",
				m.filePath, origMiles, recomputedMiles, closestMiles, m.outTrack.Name, filterNote)
		}

		if inRange && !isExcluded && !excludedByBefore && !excludedByAfter && !excludedByMovingSpeed {
			combinedTracks = append(combinedTracks, m.outTrack)
			combinedMatches = append(combinedMatches, m)
		}
	}

	fmt.Printf("\nSummary: Found %d matching track(s) across %d GPX file(s) (%d included, %d excluded by -exclude, %d excluded by -before/-after, %d excluded by -moving-speed).\n",
		len(matches), len(seenFiles), len(combinedTracks), excludedByFilter, excludedByDate, excludedBySpeed)

	if len(combinedTracks) > 0 {
		outPath := *outFlag
		if outPath == "" {
			outPath, err = nextAvailableOutFile(latStr, lonStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		}

		targetWaypoint := internal.GPXPoint{
			Latitude:    targetLat,
			Longitude:   targetLon,
			Name:        *waypointNameFlag,
			Description: formatWaypointDescription(combinedMatches),
		}

		newGPX := internal.GPXFile{
			Version:   "1.1",
			Creator:   "gpx-inspector",
			Xmlns:     "http://www.topografix.com/GPX/1/1",
			Metadata:  &internal.GPXMetadata{Author: &internal.GPXAuthor{Name: combinedAuthorTag}},
			Waypoints: []internal.GPXPoint{targetWaypoint},
			Tracks:    combinedTracks,
		}

		xmlData, err := internal.MarshalGPX(&newGPX)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error generating combined GPX XML: %v\n", err)
			os.Exit(1)
		}

		if err := os.WriteFile(outPath, xmlData, 0644); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing combined GPX file to %s: %v\n", outPath, err)
			os.Exit(1)
		}

		fmt.Printf("Combined GPX file successfully written to: %s (tracks=%d, waypoint=%q, author=%q, simplify=%v)\n",
			outPath, len(combinedTracks), *waypointNameFlag, combinedAuthorTag, *simplifyFlag)
	}
}
