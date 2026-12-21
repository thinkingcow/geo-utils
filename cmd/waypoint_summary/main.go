package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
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
	MultiGeometry *inMultiGeometry `xml:"MultiGeometry"`
}

type inMultiGeometry struct {
	Points []inPoint `xml:"Point"`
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

const defaultLinkTemplate = "https://www.google.com/maps/d/viewer?mid=<mid>"

func main() {
	inPath := flag.String("in", "", "Path to input JSON file containing Google My Maps URLs (can also be passed as the first positional argument)")
	outPath := flag.String("out", "combined.kml", "Path to output KML file")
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
		fmt.Fprintf(os.Stderr, "Usage: %s [-in input.json] [-out combined.kml] [-timeout 30s] [-name \"Layer Name\"] [-sep \" - \"] [-link-template %q] [input.json]\n", os.Args[0], defaultLinkTemplate)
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
		styles, styleMaps, placemarks := processMap(doc.Document, entry.Name, mapLinkURL, prefix, *sep)
		if len(placemarks) == 0 {
			log.Printf("  WARNING: %q contained no point placemarks", label)
			continue
		}

		out.Document.Styles = append(out.Document.Styles, styles...)
		out.Document.StyleMaps = append(out.Document.StyleMaps, styleMaps...)
		out.Document.Placemarks = append(out.Document.Placemarks, placemarks...)

		downloadedMaps++
		log.Printf("  kept %d placemark(s)", len(placemarks))
	}

	if downloadedMaps == 0 {
		log.Fatal("no maps produced any placemarks; output file not written")
	}

	if err := writeKML(*outPath, out); err != nil {
		log.Fatalf("failed to write %s: %v", *outPath, err)
	}

	log.Printf("wrote %d placemark(s) from %d map(s) into a single layer in %s", len(out.Document.Placemarks), downloadedMaps, *outPath)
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

// processMap collects all Point placemarks (recursively across folders),
// strips LineString elements, prefixes each placemark name with the document
// name using sep, appends the originating map link to each description, and
// namespaces only the referenced Style and StyleMap IDs so icon colors and
// symbols never collide across merged maps.
func processMap(doc inDocument, mapName, mapLinkURL, prefix, sep string) ([]outStyle, []outStyleMap, []outPlacemark) {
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

	var allPlacemarks []inPlacemark
	allPlacemarks = append(allPlacemarks, doc.Placemarks...)
	for _, f := range doc.Folders {
		collectPlacemarks(f, &allPlacemarks)
	}

	usedStyleIDs := make(map[string]bool)
	usedStyleMapIDs := make(map[string]bool)

	var outPlacemarks []outPlacemark
	for _, pm := range allPlacemarks {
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

		name := formatPlacemarkName(mapName, pm.Name, sep)
		desc := appendMapLink(pm.Description, mapName, mapLinkURL)

		for _, pt := range points {
			coords := strings.TrimSpace(pt.Coordinates)
			if coords == "" {
				continue
			}
			outPlacemarks = append(outPlacemarks, outPlacemark{
				Name:        name,
				Description: &cdata{Value: escapeCDATA(desc)},
				StyleURL:    newStyleURL,
				Style:       inlineStyle,
				Point:       &outPoint{Coordinates: coords},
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

	return outStyles, outStyleMaps, outPlacemarks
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

func collectPlacemarks(folder inFolder, dst *[]inPlacemark) {
	*dst = append(*dst, folder.Placemarks...)
	for _, sub := range folder.Folders {
		collectPlacemarks(sub, dst)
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