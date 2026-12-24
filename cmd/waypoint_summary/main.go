package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MapEntry represents one entry from the input JSON file.
// Name and Description are optional.
type MapEntry struct {
	URL         string `json:"url"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// waypointLogRow holds one CSV summary row for -log.
type waypointLogRow struct {
	MapID             string
	Longitude         string
	Latitude          string
	DocumentName      string
	WaypointName      string
	NumTracks         int
	EarliestTrackDate string
	LatestTrackDate   string
}

type trackStats struct {
	Count         int
	DistanceMiles float64
	ElevGainFeet  float64
	ElevLossFeet  float64
	HasElevation  bool
	Earliest      time.Time
	Latest        time.Time
	HasDates      bool
}

// --- Input KML structures ---

type inKML struct {
	XMLName  xml.Name   `xml:"kml"`
	Document inDocument `xml:"Document"`
}

type inDocument struct {
	Name       string        `xml:"name"`
	Styles     []inStyle     `xml:"Style"`
	StyleMaps  []inStyleMap  `xml:"StyleMap"`
	Folders    []inFolder    `xml:"Folder"`
	Placemarks []inPlacemark `xml:"Placemark"`
}

type inFolder struct {
	Name       string        `xml:"name"`
	Folders    []inFolder    `xml:"Folder"`
	Placemarks []inPlacemark `xml:"Placemark"`
}

type inPlacemark struct {
	Name          string           `xml:"name"`
	Description   string           `xml:"description"`
	StyleURL      string           `xml:"styleUrl"`
	Style         *inStyle         `xml:"Style"`
	Point         *inPoint         `xml:"Point"`
	LineString    *inLineString    `xml:"LineString"`
	MultiGeometry *inMultiGeometry `xml:"MultiGeometry"`
	TimeSpan      *inTimeSpan      `xml:"TimeSpan"`
	TimeStamp     *inTimeStamp     `xml:"TimeStamp"`
}

type inLineString struct {
	Coordinates string `xml:"coordinates"`
}

type inMultiGeometry struct {
	Points      []inPoint      `xml:"Point"`
	LineStrings []inLineString `xml:"LineString"`
}

type inTimeSpan struct {
	Begin string `xml:"begin"`
	End   string `xml:"end"`
}

type inTimeStamp struct {
	When string `xml:"when"`
}

type inPoint struct {
	Coordinates string `xml:"coordinates"`
}

type inStyle struct {
	ID           string          `xml:"id,attr"`
	IconStyle    *inIconStyle    `xml:"IconStyle"`
	LabelStyle   *inLabelStyle   `xml:"LabelStyle"`
	BalloonStyle *inBalloonStyle `xml:"BalloonStyle"`
}

type inIconStyle struct {
	Color     string     `xml:"color"`
	ColorMode string     `xml:"colorMode"`
	Scale     string     `xml:"scale"`
	Heading   string     `xml:"heading"`
	Icon      *inIcon    `xml:"Icon"`
	HotSpot   *inHotSpot `xml:"hotSpot"`
}

type inIcon struct {
	Href string `xml:"href"`
}

type inHotSpot struct {
	X      string `xml:"x,attr"`
	Y      string `xml:"y,attr"`
	XUnits string `xml:"xunits,attr"`
	YUnits string `xml:"yunits,attr"`
}

type inLabelStyle struct {
	Color     string `xml:"color"`
	ColorMode string `xml:"colorMode"`
	Scale     string `xml:"scale"`
}

type inBalloonStyle struct {
	BgColor   string `xml:"bgColor"`
	TextColor string `xml:"textColor"`
	Text      string `xml:"text"`
}

type inStyleMap struct {
	ID    string   `xml:"id,attr"`
	Pairs []inPair `xml:"Pair"`
}

type inPair struct {
	Key      string `xml:"key"`
	StyleURL string `xml:"styleUrl"`
}

// --- Output KML structures ---

type cdata struct {
	Value string `xml:",cdata"`
}

type outKML struct {
	XMLName  xml.Name    `xml:"kml"`
	Xmlns    string      `xml:"xmlns,attr"`
	Document outDocument `xml:"Document"`
}

// All placemarks sit directly inside Document (no Folder elements) so every
// waypoint imports into a single layer.
type outDocument struct {
	Name       string         `xml:"name"`
	Styles     []outStyle     `xml:"Style"`
	StyleMaps  []outStyleMap  `xml:"StyleMap"`
	Placemarks []outPlacemark `xml:"Placemark"`
}

type outPlacemark struct {
	Name        string    `xml:"name,omitempty"`
	Description *cdata    `xml:"description,omitempty"`
	StyleURL    string    `xml:"styleUrl,omitempty"`
	Style       *outStyle `xml:"Style,omitempty"`
	Point       *outPoint `xml:"Point"`
}

type outPoint struct {
	Coordinates string `xml:"coordinates"`
}

type outStyle struct {
	ID           string           `xml:"id,attr,omitempty"`
	IconStyle    *outIconStyle    `xml:"IconStyle,omitempty"`
	LabelStyle   *outLabelStyle   `xml:"LabelStyle,omitempty"`
	BalloonStyle *outBalloonStyle `xml:"BalloonStyle,omitempty"`
}

type outIconStyle struct {
	Color     string      `xml:"color,omitempty"`
	ColorMode string      `xml:"colorMode,omitempty"`
	Scale     string      `xml:"scale,omitempty"`
	Heading   string      `xml:"heading,omitempty"`
	Icon      *outIcon    `xml:"Icon,omitempty"`
	HotSpot   *outHotSpot `xml:"hotSpot,omitempty"`
}

type outIcon struct {
	Href string `xml:"href"`
}

type outHotSpot struct {
	X      string `xml:"x,attr,omitempty"`
	Y      string `xml:"y,attr,omitempty"`
	XUnits string `xml:"xunits,attr,omitempty"`
	YUnits string `xml:"yunits,attr,omitempty"`
}

type outLabelStyle struct {
	Color     string `xml:"color,omitempty"`
	ColorMode string `xml:"colorMode,omitempty"`
	Scale     string `xml:"scale,omitempty"`
}

type outBalloonStyle struct {
	BgColor   string `xml:"bgColor,omitempty"`
	TextColor string `xml:"textColor,omitempty"`
	Text      string `xml:"text,omitempty"`
}

type outStyleMap struct {
	ID    string    `xml:"id,attr"`
	Pairs []outPair `xml:"Pair"`
}

type outPair struct {
	Key      string `xml:"key"`
	StyleURL string `xml:"styleUrl"`
}

const (
	defaultLinkTemplate = "https://www.google.com/maps/d/viewer?mid=<mid>"
	earthRadiusMiles    = 3958.7613
	metersToFeet        = 3.280839895013123
)

var (
	reISODate     = regexp.MustCompile(`\b(19\d{2}|20\d{2})-(\d{2})-(\d{2})\b`)
	reSlashDate   = regexp.MustCompile(`\b(\d{1,2})/(\d{1,2})/(\d{2}|\d{4})\b`)
	reCompactMon  = regexp.MustCompile(`(?i)\b(\d{1,2})(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)(\d{2}|\d{4})\b`)
	reMonthDayYr  = regexp.MustCompile(`(?i)\b(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?\s+(\d{1,2}),?\s+(19\d{2}|20\d{2}|\d{2})\b`)
	reDayMonthYr  = regexp.MustCompile(`(?i)\b(\d{1,2})\s+(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?,?\s+(19\d{2}|20\d{2}|\d{2})\b`)
	reCompactYMD  = regexp.MustCompile(`\b(19\d{2}|20\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])\b`)
	monthNameNums = map[string]time.Month{
		"jan": time.January, "january": time.January,
		"feb": time.February, "february": time.February,
		"mar": time.March, "march": time.March,
		"apr": time.April, "april": time.April,
		"may": time.May,
		"jun": time.June, "june": time.June,
		"jul": time.July, "july": time.July,
		"aug": time.August, "august": time.August,
		"sep": time.September, "sept": time.September, "september": time.September,
		"oct": time.October, "october": time.October,
		"nov": time.November, "november": time.November,
		"dec": time.December, "december": time.December,
	}
)

func main() {
	inPath := flag.String("in", "", "Path to input JSON file containing Google My Maps URLs (can also be passed as the first positional argument)")
	outPath := flag.String("out", "combined.kml", "Path to output KML file")
	logPath := flag.String("log", "", "Optional path to write a CSV summary of all waypoints")
	summary := flag.Bool("summary", false, "Output total tracks, distance (mi), elevation gain/loss (ft), and earliest/latest start dates")
	timeout := flag.Duration("timeout", 30*time.Second, "HTTP request timeout per map")
	docName := flag.String("name", "Combined Google My Maps Placemarks", "Name for the output KML Document")
	sep := flag.String("sep", " - ", "Separator between document name and placemark name")
	linkTmpl := flag.String("link-template", defaultLinkTemplate, "URL template for the link appended to each placemark description (<mid> is replaced with the map's mid parameter)")
	flag.Parse()

	inputFile := strings.TrimSpace(*inPath)
	if inputFile == "" && flag.NArg() > 0 {
		inputFile = flag.Arg(0)
	}
	if inputFile == "" {
		fmt.Fprintf(os.Stderr, "Usage: %s [-in input.json] [-out combined.kml] [-log summary.csv] [-summary] [-timeout 30s] [-name \"Layer Name\"] [-sep \" - \"] [-link-template %q] [input.json]\n", os.Args[0], defaultLinkTemplate)
		flag.PrintDefaults()
		os.Exit(2)
	}

	if !strings.Contains(*linkTmpl, "<mid>") {
		log.Printf("WARNING: -link-template %q does not contain \"<mid>\"", *linkTmpl)
	}

	entries, err := loadEntries(inputFile)
	if err != nil {
		log.Fatalf("failed to load %s: %v", inputFile, err)
	}

	client := &http.Client{Timeout: *timeout}

	out := outKML{
		Xmlns: "http://www.opengis.net/kml/2.2",
		Document: outDocument{
			Name: *docName,
		},
	}

	var logRows []waypointLogRow
	var totalStats trackStats
	downloadedMaps := 0

	for i, entry := range entries {
		if strings.TrimSpace(entry.URL) == "" {
			continue
		}

		mid, err := extractMID(entry.URL)
		if err != nil {
			log.Printf("[%d/%d] skipping %q: %v", i+1, len(entries), entry.URL, err)
			continue
		}
		kmlURL := buildKMLExportURL(mid)
		mapLinkURL := buildMapLinkURL(*linkTmpl, mid)

		label := entry.Name
		if label == "" {
			label = entry.URL
		}
		log.Printf("[%d/%d] downloading %q ...", i+1, len(entries), label)

		data, err := fetchKML(client, kmlURL)
		if err != nil {
			log.Printf("  ERROR downloading %q (%s): %v", label, kmlURL, err)
			continue
		}

		var doc inKML
		if err := xml.Unmarshal(data, &doc); err != nil {
			log.Printf("  ERROR parsing KML for %q: %v", label, err)
			continue
		}

		// Fall back to the downloaded KML document title if the JSON entry omits "name".
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = strings.TrimSpace(doc.Document.Name)
		}

		prefix := fmt.Sprintf("m%d_", i)
		styles, styleMaps, placemarks, rows, docStats := processMap(doc.Document, mid, entry.Name, mapLinkURL, prefix, *sep)
		totalStats.merge(docStats)
		if len(placemarks) == 0 {
			log.Printf("  WARNING: %q contained no point placemarks", label)
			continue
		}

		out.Document.Styles = append(out.Document.Styles, styles...)
		out.Document.StyleMaps = append(out.Document.StyleMaps, styleMaps...)
		out.Document.Placemarks = append(out.Document.Placemarks, placemarks...)
		logRows = append(logRows, rows...)

		downloadedMaps++
		log.Printf("  kept %d placemark(s)", len(placemarks))
	}

	if downloadedMaps == 0 {
		if *summary && totalStats.Count > 0 {
			printSummary(os.Stdout, totalStats)
		}
		log.Fatal("no maps produced any placemarks; output file not written")
	}

	if err := writeKML(*outPath, out); err != nil {
		log.Fatalf("failed to write %s: %v", *outPath, err)
	}

	log.Printf("wrote %d placemark(s) from %d map(s) into a single layer in %s", len(out.Document.Placemarks), downloadedMaps, *outPath)

	if strings.TrimSpace(*logPath) != "" {
		if err := writeCSVLog(*logPath, logRows); err != nil {
			log.Fatalf("failed to write CSV log %s: %v", *logPath, err)
		}
		log.Printf("wrote %d waypoint summary row(s) to %s", len(logRows), *logPath)
	}

	if *summary {
		printSummary(os.Stdout, totalStats)
	}
}

// loadEntries accepts either:
//  1. A JSON array of objects containing a "url" field (and optional "name"/"description"), or
//  2. A JSON array of URL strings.
func loadEntries(path string) ([]MapEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var entries []MapEntry
	if err := json.Unmarshal(raw, &entries); err == nil {
		return entries, nil
	}

	var urls []string
	if err := json.Unmarshal(raw, &urls); err == nil {
		entries = make([]MapEntry, 0, len(urls))
		for _, u := range urls {
			entries = append(entries, MapEntry{URL: u})
		}
		return entries, nil
	}

	return nil, fmt.Errorf("expected a JSON array of objects with a \"url\" key or a JSON array of URL strings")
}

// extractMID extracts the "mid" query parameter from a Google My Maps
// viewer/embed/edit URL.
func extractMID(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	mid := u.Query().Get("mid")
	if mid == "" {
		return "", fmt.Errorf("missing 'mid' query parameter in URL %q", rawURL)
	}
	return mid, nil
}

func buildKMLExportURL(mid string) string {
	return "https://www.google.com/maps/d/u/0/kml?forcekml=1&mid=" + url.QueryEscape(mid)
}

func buildMapLinkURL(tmpl, mid string) string {
	return strings.ReplaceAll(tmpl, "<mid>", url.QueryEscape(mid))
}

func fetchKML(client *http.Client, kmlURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, kmlURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; mymaps-kml-merger/1.0)")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty response body")
	}
	if bytes.HasPrefix(bytes.ToLower(trimmed), []byte("<!doctype html")) ||
		bytes.HasPrefix(bytes.ToLower(trimmed), []byte("<html")) {
		return nil, fmt.Errorf("received HTML instead of KML (map may require sign-in or is not public)")
	}
	return body, nil
}

// scopedPlacemark pairs a placemark with the track stats of its enclosing folder
// (falling back to document-level stats when the folder has no tracks).
type scopedPlacemark struct {
	pm    inPlacemark
	stats trackStats
}

// processMap collects all Point placemarks (recursively across folders),
// strips LineString elements, prefixes each placemark name with the document
// name using sep, appends the originating map link to each description,
// namespaces only the referenced Style and StyleMap IDs so icon colors and
// symbols never collide across merged maps, builds CSV summary rows, and
// returns the document's aggregate track stats.
func processMap(doc inDocument, mid, mapName, mapLinkURL, prefix, sep string) ([]outStyle, []outStyleMap, []outPlacemark, []waypointLogRow, trackStats) {
	styleByID := make(map[string]inStyle, len(doc.Styles))
	for _, s := range doc.Styles {
		if s.ID != "" {
			styleByID[s.ID] = s
		}
	}
	styleMapByID := make(map[string]inStyleMap, len(doc.StyleMaps))
	for _, sm := range doc.StyleMaps {
		if sm.ID != "" {
			styleMapByID[sm.ID] = sm
		}
	}

	docStats := computeDocumentTrackStats(doc)

	var allPlacemarks []scopedPlacemark
	for _, pm := range doc.Placemarks {
		allPlacemarks = append(allPlacemarks, scopedPlacemark{pm: pm, stats: docStats})
	}
	for _, f := range doc.Folders {
		collectScopedPlacemarks(f, docStats, &allPlacemarks)
	}

	usedStyleIDs := make(map[string]bool)
	usedStyleMapIDs := make(map[string]bool)

	var outPlacemarks []outPlacemark
	var logRows []waypointLogRow
	for _, sp := range allPlacemarks {
		pm := sp.pm
		points := extractPoints(pm)
		if len(points) == 0 {
			// Elide LineString-only (and any other non-Point) placemarks.
			continue
		}

		// Record referenced Style or StyleMap and rewrite its ID with the map prefix.
		newStyleURL := ""
		if rawRef := strings.TrimSpace(pm.StyleURL); rawRef != "" {
			if id, ok := strings.CutPrefix(rawRef, "#"); ok {
				if _, isMap := styleMapByID[id]; isMap {
					usedStyleMapIDs[id] = true
					newStyleURL = "#" + prefix + id
				} else if _, isStyle := styleByID[id]; isStyle {
					usedStyleIDs[id] = true
					newStyleURL = "#" + prefix + id
				}
			} else {
				// Keep external style URLs unchanged.
				newStyleURL = rawRef
			}
		}

		var inlineStyle *outStyle
		if pm.Style != nil {
			converted := convertStyle(*pm.Style, "")
			inlineStyle = &converted
		}

		origName := strings.TrimSpace(pm.Name)
		name := formatPlacemarkName(mapName, origName, sep)
		desc := appendMapLink(pm.Description, mapName, mapLinkURL)

		earliestStr := ""
		latestStr := ""
		if sp.stats.HasDates {
			earliestStr = formatShortDate(sp.stats.Earliest)
			latestStr = formatShortDate(sp.stats.Latest)
		}

		for _, pt := range points {
			coords := strings.TrimSpace(pt.Coordinates)
			if coords == "" {
				continue
			}
			lon, lat := parseLonLat(coords)
			outPlacemarks = append(outPlacemarks, outPlacemark{
				Name:        name,
				Description: &cdata{Value: escapeCDATA(desc)},
				StyleURL:    newStyleURL,
				Style:       inlineStyle,
				Point:       &outPoint{Coordinates: coords},
			})
			logRows = append(logRows, waypointLogRow{
				MapID:             mid,
				Longitude:         lon,
				Latitude:          lat,
				DocumentName:      strings.TrimSpace(mapName),
				WaypointName:      origName,
				NumTracks:         sp.stats.Count,
				EarliestTrackDate: earliestStr,
				LatestTrackDate:   latestStr,
			})
		}
	}

	// Collect all StyleMaps referenced by kept placemarks, and any Styles they point to.
	var outStyleMaps []outStyleMap
	for _, sm := range doc.StyleMaps {
		if !usedStyleMapIDs[sm.ID] {
			continue
		}
		var pairs []outPair
		for _, pair := range sm.Pairs {
			pairURL := strings.TrimSpace(pair.StyleURL)
			if id, ok := strings.CutPrefix(pairURL, "#"); ok {
				if _, exists := styleByID[id]; exists {
					usedStyleIDs[id] = true
					pairURL = "#" + prefix + id
				}
			}
			pairs = append(pairs, outPair{
				Key:      pair.Key,
				StyleURL: pairURL,
			})
		}
		outStyleMaps = append(outStyleMaps, outStyleMap{
			ID:    prefix + sm.ID,
			Pairs: pairs,
		})
	}

	// Emit only Styles that are actually referenced by kept placemarks or StyleMaps.
	var outStyles []outStyle
	for _, s := range doc.Styles {
		if !usedStyleIDs[s.ID] {
			continue
		}
		outStyles = append(outStyles, convertStyle(s, prefix+s.ID))
	}

	return outStyles, outStyleMaps, outPlacemarks, logRows, docStats
}

func collectScopedPlacemarks(folder inFolder, fallback trackStats, dst *[]scopedPlacemark) {
	stats := computeFolderTrackStats(folder)
	if stats.Count == 0 {
		stats = fallback
	}
	for _, pm := range folder.Placemarks {
		*dst = append(*dst, scopedPlacemark{pm: pm, stats: stats})
	}
	for _, sub := range folder.Folders {
		collectScopedPlacemarks(sub, stats, dst)
	}
}

func computeDocumentTrackStats(doc inDocument) trackStats {
	var stats trackStats
	for _, pm := range doc.Placemarks {
		stats.addPlacemark(pm)
	}
	for _, f := range doc.Folders {
		stats.merge(computeFolderTrackStats(f))
	}
	return stats
}

func computeFolderTrackStats(folder inFolder) trackStats {
	var stats trackStats
	for _, pm := range folder.Placemarks {
		stats.addPlacemark(pm)
	}
	for _, sub := range folder.Folders {
		stats.merge(computeFolderTrackStats(sub))
	}
	return stats
}

func (ts *trackStats) addPlacemark(pm inPlacemark) {
	lines := extractLineStrings(pm)
	if len(lines) == 0 {
		return
	}
	ts.Count += len(lines)
	for _, ls := range lines {
		distMiles, gainFeet, lossFeet, hasElev := computeLineStringMetrics(ls.Coordinates)
		ts.DistanceMiles += distMiles
		if hasElev {
			ts.ElevGainFeet += gainFeet
			ts.ElevLossFeet += lossFeet
			ts.HasElevation = true
		}
	}
	if t, ok := extractTrackStartDate(pm); ok {
		if !ts.HasDates {
			ts.Earliest = t
			ts.Latest = t
			ts.HasDates = true
		} else {
			if t.Before(ts.Earliest) {
				ts.Earliest = t
			}
			if t.After(ts.Latest) {
				ts.Latest = t
			}
		}
	}
}

func (ts *trackStats) merge(other trackStats) {
	ts.Count += other.Count
	ts.DistanceMiles += other.DistanceMiles
	ts.ElevGainFeet += other.ElevGainFeet
	ts.ElevLossFeet += other.ElevLossFeet
	if other.HasElevation {
		ts.HasElevation = true
	}
	if !other.HasDates {
		return
	}
	if !ts.HasDates {
		ts.Earliest = other.Earliest
		ts.Latest = other.Latest
		ts.HasDates = true
		return
	}
	if other.Earliest.Before(ts.Earliest) {
		ts.Earliest = other.Earliest
	}
	if other.Latest.After(ts.Latest) {
		ts.Latest = other.Latest
	}
}

func extractLineStrings(pm inPlacemark) []inLineString {
	if pm.LineString != nil {
		return []inLineString{*pm.LineString}
	}
	if pm.MultiGeometry != nil && len(pm.MultiGeometry.LineStrings) > 0 {
		return pm.MultiGeometry.LineStrings
	}
	return nil
}

// computeLineStringMetrics calculates total distance (in miles) using the
// Haversine formula and cumulative elevation gain/loss (in feet) from KML
// coordinates of the form "lon,lat[,alt]".
func computeLineStringMetrics(coordStr string) (distMiles, gainFeet, lossFeet float64, hasElev bool) {
	tokens := strings.Fields(coordStr)
	var hasPrev, prevHasAlt bool
	var prevLat, prevLon, prevAlt float64

	for _, tok := range tokens {
		parts := strings.Split(tok, ",")
		if len(parts) < 2 {
			continue
		}
		lon, errLon := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		lat, errLat := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if errLon != nil || errLat != nil {
			continue
		}

		var alt float64
		var gotAlt bool
		if len(parts) >= 3 {
			if a, err := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64); err == nil {
				alt = a
				gotAlt = true
			}
		}

		if hasPrev {
			distMiles += haversineMiles(prevLat, prevLon, lat, lon)
			if prevHasAlt && gotAlt {
				hasElev = true
				delta := alt - prevAlt
				if delta > 0 {
					gainFeet += delta * metersToFeet
				} else if delta < 0 {
					lossFeet += -delta * metersToFeet
				}
			}
		}

		prevLat = lat
		prevLon = lon
		prevAlt = alt
		prevHasAlt = gotAlt
		hasPrev = true
	}

	return distMiles, gainFeet, lossFeet, hasElev
}

func haversineMiles(lat1, lon1, lat2, lon2 float64) float64 {
	const degToRad = math.Pi / 180.0
	dLat := (lat2 - lat1) * degToRad
	dLon := (lon2 - lon1) * degToRad
	lat1Rad := lat1 * degToRad
	lat2Rad := lat2 * degToRad

	sinDLat := math.Sin(dLat / 2)
	sinDLon := math.Sin(dLon / 2)
	a := sinDLat*sinDLat + math.Cos(lat1Rad)*math.Cos(lat2Rad)*sinDLon*sinDLon
	if a > 1 {
		a = 1
	} else if a < 0 {
		a = 0
	}
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusMiles * c
}

func printSummary(w io.Writer, stats trackStats) {
	earliest := "N/A"
	latest := "N/A"
	if stats.HasDates {
		earliest = formatShortDate(stats.Earliest)
		latest = formatShortDate(stats.Latest)
	}

	gainStr := "N/A"
	lossStr := "N/A"
	if stats.HasElevation {
		gainStr = fmt.Sprintf("%.0f ft", stats.ElevGainFeet)
		lossStr = fmt.Sprintf("%.0f ft", stats.ElevLossFeet)
	}

	fmt.Fprintf(w, "Summary:\n")
	fmt.Fprintf(w, "  Tracks:              %d\n", stats.Count)
	fmt.Fprintf(w, "  Distance:            %.1f mi\n", stats.DistanceMiles)
	fmt.Fprintf(w, "  Elevation gain:      %s\n", gainStr)
	fmt.Fprintf(w, "  Elevation loss:      %s\n", lossStr)
	fmt.Fprintf(w, "  Date range:          %s - %s\n", earliest, latest)
}

// extractTrackStartDate checks KML TimeSpan/TimeStamp first, then falls back
// to parsing common date formats from the track placemark's name or description.
func extractTrackStartDate(pm inPlacemark) (time.Time, bool) {
	if pm.TimeSpan != nil {
		if t, ok := parseKMLTime(pm.TimeSpan.Begin); ok {
			return t, true
		}
	}
	if pm.TimeStamp != nil {
		if t, ok := parseKMLTime(pm.TimeStamp.When); ok {
			return t, true
		}
	}
	if t, ok := findDateInText(pm.Name); ok {
		return t, true
	}
	if t, ok := findDateInText(pm.Description); ok {
		return t, true
	}
	return time.Time{}, false
}

func parseKMLTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func findDateInText(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}

	if m := reISODate.FindStringSubmatch(s); m != nil {
		return makeValidDate(m[1], m[2], m[3])
	}
	if m := reCompactMon.FindStringSubmatch(s); m != nil {
		mon, ok := monthNameNums[strings.ToLower(m[2])]
		if ok {
			return makeValidDateFromMonth(m[3], mon, m[1])
		}
	}
	if m := reMonthDayYr.FindStringSubmatch(s); m != nil {
		mon, ok := monthNameNums[strings.ToLower(m[1])]
		if ok {
			return makeValidDateFromMonth(m[3], mon, m[2])
		}
	}
	if m := reDayMonthYr.FindStringSubmatch(s); m != nil {
		mon, ok := monthNameNums[strings.ToLower(m[2])]
		if ok {
			return makeValidDateFromMonth(m[3], mon, m[1])
		}
	}
	if m := reSlashDate.FindStringSubmatch(s); m != nil {
		return makeValidDate(m[3], m[1], m[2])
	}
	if m := reCompactYMD.FindStringSubmatch(s); m != nil {
		return makeValidDate(m[1], m[2], m[3])
	}

	return time.Time{}, false
}

func makeValidDate(yearStr, monthStr, dayStr string) (time.Time, bool) {
	m, err := strconv.Atoi(monthStr)
	if err != nil || m < 1 || m > 12 {
		return time.Time{}, false
	}
	return makeValidDateFromMonth(yearStr, time.Month(m), dayStr)
}

func makeValidDateFromMonth(yearStr string, month time.Month, dayStr string) (time.Time, bool) {
	y, err := strconv.Atoi(yearStr)
	if err != nil {
		return time.Time{}, false
	}
	if len(yearStr) == 2 {
		if y >= 70 {
			y += 1900
		} else {
			y += 2000
		}
	}
	d, err := strconv.Atoi(dayStr)
	if err != nil || d < 1 || d > 31 {
		return time.Time{}, false
	}
	t := time.Date(y, month, d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || t.Month() != month || t.Day() != d {
		return time.Time{}, false
	}
	return t, true
}

// formatShortDate formats a date in DDMMMYY uppercase form (e.g., 12DEC25).
func formatShortDate(t time.Time) string {
	return strings.ToUpper(t.Format("02Jan06"))
}

// parseLonLat extracts longitude and latitude from a KML coordinates string
// of the form "lon,lat[,alt]".
func parseLonLat(coords string) (string, string) {
	parts := strings.Split(coords, ",")
	if len(parts) < 2 {
		return "", ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func formatPlacemarkName(docName, pmName, sep string) string {
	docName = strings.TrimSpace(docName)
	pmName = strings.TrimSpace(pmName)
	switch {
	case docName == "":
		return pmName
	case pmName == "":
		return docName
	default:
		return docName + sep + pmName
	}
}

// extractPoints returns Point geometries from a placemark, ignoring any
// LineString elements (both standalone and inside MultiGeometry).
func extractPoints(pm inPlacemark) []inPoint {
	if pm.Point != nil {
		return []inPoint{*pm.Point}
	}
	if pm.MultiGeometry != nil && len(pm.MultiGeometry.Points) > 0 {
		return pm.MultiGeometry.Points
	}
	return nil
}

func convertStyle(s inStyle, newID string) outStyle {
	res := outStyle{ID: newID}
	if s.IconStyle != nil {
		ois := &outIconStyle{
			Color:     s.IconStyle.Color,
			ColorMode: s.IconStyle.ColorMode,
			Scale:     s.IconStyle.Scale,
			Heading:   s.IconStyle.Heading,
		}
		if s.IconStyle.Icon != nil && strings.TrimSpace(s.IconStyle.Icon.Href) != "" {
			ois.Icon = &outIcon{Href: strings.TrimSpace(s.IconStyle.Icon.Href)}
		}
		if s.IconStyle.HotSpot != nil {
			ois.HotSpot = &outHotSpot{
				X:      s.IconStyle.HotSpot.X,
				Y:      s.IconStyle.HotSpot.Y,
				XUnits: s.IconStyle.HotSpot.XUnits,
				YUnits: s.IconStyle.HotSpot.YUnits,
			}
		}
		res.IconStyle = ois
	}
	if s.LabelStyle != nil {
		res.LabelStyle = &outLabelStyle{
			Color:     s.LabelStyle.Color,
			ColorMode: s.LabelStyle.ColorMode,
			Scale:     s.LabelStyle.Scale,
		}
	}
	if s.BalloonStyle != nil {
		res.BalloonStyle = &outBalloonStyle{
			BgColor:   s.BalloonStyle.BgColor,
			TextColor: s.BalloonStyle.TextColor,
			Text:      s.BalloonStyle.Text,
		}
	}
	return res
}

// appendMapLink appends a clickable link back to the originating Google My Map.
// The visible link text is the URL itself so it remains clickable both in
// viewers that render HTML <a> tags and in Google My Maps, which auto-linkifies
// plain https:// URLs even if it strips anchor markup during KML import.
func appendMapLink(existing, mapName, mapLinkURL string) string {
	escURL := html.EscapeString(strings.TrimSpace(mapLinkURL))
	var linkBlock string
	if name := strings.TrimSpace(mapName); name != "" {
		linkBlock = fmt.Sprintf("Map: %s<br><a href=\"%s\">%s</a>", html.EscapeString(name), escURL, escURL)
	} else {
		linkBlock = fmt.Sprintf("<a href=\"%s\">%s</a>", escURL, escURL)
	}

	existing = strings.TrimSpace(existing)
	if existing == "" {
		return linkBlock
	}
	return existing + "<br><br>" + linkBlock
}

func escapeCDATA(s string) string {
	return strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>")
}

func writeKML(path string, k outKML) error {
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	encoded, err := xml.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	buf.Write(encoded)
	buf.WriteByte('\n')
	return os.WriteFile(path, buf.Bytes(), 0644)
}

func writeCSVLog(path string, rows []waypointLogRow) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	header := []string{
		"map_id",
		"longitude",
		"latitude",
		"document_name",
		"waypoint_name",
		"num_tracks",
		"earliest_track_date",
		"latest_track_date",
	}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range rows {
		rec := []string{
			r.MapID,
			r.Longitude,
			r.Latitude,
			r.DocumentName,
			r.WaypointName,
			strconv.Itoa(r.NumTracks),
			r.EarliestTrackDate,
			r.LatestTrackDate,
		}
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
