package main

import (
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const kmlNamespace = "http://www.opengis.net/kml/2.2"

type Point struct {
	XMLName     xml.Name `xml:"Point"`
	Coordinates string   `xml:"coordinates"`
}

type Icon struct {
	Href string `xml:"href,omitempty"`
}

type IconStyle struct {
	Color string `xml:"color,omitempty"`
	Scale string `xml:"scale,omitempty"`
	Icon  *Icon  `xml:"Icon,omitempty"`
}

type OutputStyle struct {
	XMLName   xml.Name   `xml:"Style"`
	ID        string     `xml:"id,attr"`
	IconStyle *IconStyle `xml:"IconStyle,omitempty"`
}

type OutputPlacemark struct {
	XMLName     xml.Name `xml:"Placemark"`
	Name        string   `xml:"name"`
	Description string   `xml:"description,omitempty"`
	StyleURL    string   `xml:"styleUrl,omitempty"`
	Point       *Point   `xml:"Point"`
}

type OutputDocument struct {
	XMLName    xml.Name          `xml:"Document"`
	Name       string            `xml:"name"`
	Styles     []OutputStyle     `xml:"Style"`
	Placemarks []OutputPlacemark `xml:"Placemark"`
}

type OutputKML struct {
	XMLName  xml.Name       `xml:"kml"`
	Xmlns    string         `xml:"xmlns,attr"`
	Document OutputDocument `xml:"Document"`
}

type rawStyle struct {
	Color string
	Scale string
	Href  string
}

type stylePair struct {
	normal    string
	highlight string
}

type parsedPlacemark struct {
	Name        string
	Description string
	StyleURL    string
	InlineStyle *rawStyle
	Coordinates string
}

type styleRegistry struct {
	styles    map[string]rawStyle
	styleMaps map[string]stylePair
}

func newStyleRegistry() *styleRegistry {
	return &styleRegistry{
		styles:    make(map[string]rawStyle),
		styleMaps: make(map[string]stylePair),
	}
}

func main() {
	outputPath := flag.String("o", "", "output KML file path (default: waypoints{-nn}.kml")
	docName := flag.String("name", "Merged Waypoints", "name for the output KML Document")
	sep := flag.String("sep", " - ", "separator between Document name and Placemark name")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Create a kml file from the placemarks of input kml files")
		fmt.Fprintf(os.Stderr, "Usage: %s [-o output.kml] [-name \"Merged Waypoints\"] [-sep \" - \"] <file1.kml> [file2.kml...]\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()

	files := flag.Args()
	if len(files) == 0 {
		flag.Usage();
		os.Exit(2)
	}

	destPath := *outputPath
	if destPath == "" {
		var err error
		destPath, err = resolveDefaultOutputPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error resolving default output filename: %v\n", err)
			os.Exit(1)
		}
	}

	var merged []OutputPlacemark
	styleOrder := make([]string, 0)
	styleDefs := make(map[string]rawStyle)
	styleKeyToID := make(map[string]string)

	for _, path := range files {
		pms, err := extractPointPlacemarks(path, *sep, &styleOrder, styleDefs, styleKeyToID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error processing %s: %v\n", path, err)
			os.Exit(1)
		}
		merged = append(merged, pms...)
	}

	outStyles := make([]OutputStyle, 0, len(styleOrder))
	for _, id := range styleOrder {
		st := styleDefs[id]
		outSt := OutputStyle{
			ID: id,
			IconStyle: &IconStyle{
				Color: st.Color,
				Scale: st.Scale,
			},
		}
		if st.Href != "" {
			outSt.IconStyle.Icon = &Icon{Href: st.Href}
		}
		outStyles = append(outStyles, outSt)
	}

	out := OutputKML{
		Xmlns: kmlNamespace,
		Document: OutputDocument{
			Name:       *docName,
			Styles:     outStyles,
			Placemarks: merged,
		},
	}

	var f *os.File
	var err error
	if *outputPath != "" {
		f, err = os.Create(destPath)
	} else {
		f, err = os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating output file %s: %v\n", destPath, err)
		os.Exit(1)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			fmt.Fprintf(os.Stderr, "error closing output file: %v\n", cerr)
		}
	}()

	if _, err := io.WriteString(f, xml.Header); err != nil {
		fmt.Fprintf(os.Stderr, "error writing XML header: %v\n", err)
		os.Exit(1)
	}

	enc := xml.NewEncoder(f)
	enc.Indent("", "  ")
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "error encoding KML: %v\n", err)
		os.Exit(1)
	}
	if err := enc.Flush(); err != nil {
		fmt.Fprintf(os.Stderr, "error flushing KML: %v\n", err)
		os.Exit(1)
	}
	_, _ = io.WriteString(f, "\n")

	fmt.Fprintf(os.Stderr, "Wrote %d point placemarks (%d styles) to %s\n", len(merged), len(outStyles), destPath)
}

func resolveDefaultOutputPath() (string, error) {
	const base = "waypoints.kml"
	exists, err := fileExists(base)
	if err != nil {
		return "", err
	}
	if !exists {
		return base, nil
	}

	for i := 1; i <= 99; i++ {
		candidate := fmt.Sprintf("waypoints-%02d.kml", i)
		exists, err := fileExists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}

	return "", errors.New("all default output names from waypoint-01.kml to waypoint-99.kml already exist")
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func extractPointPlacemarks(
	path, sep string,
	styleOrder *[]string,
	styleDefs map[string]rawStyle,
	styleKeyToID map[string]string,
) ([]OutputPlacemark, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dec := xml.NewDecoder(f)
	fallbackPrefix := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	reg := newStyleRegistry()
	var docName string
	var docNameCaptured bool
	var rawPlacemarks []parsedPlacemark

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}

		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}

		switch start.Name.Local {
		case "Document":
			if !docNameCaptured {
				docNameCaptured = true
			}
		case "name":
			if docNameCaptured && docName == "" && len(rawPlacemarks) == 0 {
				var text string
				if err := dec.DecodeElement(&text, &start); err == nil {
					docName = strings.TrimSpace(text)
				}
			}
		case "Style":
			id := attrValue(start.Attr, "id")
			st, err := decodeStyle(dec)
			if err != nil {
				return nil, err
			}
			if id != "" {
				reg.styles["#"+id] = st
				reg.styles[id] = st
			}
		case "StyleMap":
			id := attrValue(start.Attr, "id")
			pair, err := decodeStyleMap(dec)
			if err != nil {
				return nil, err
			}
			if id != "" {
				reg.styleMaps["#"+id] = pair
				reg.styleMaps[id] = pair
			}
		case "Placemark":
			pm, err := decodePlacemark(dec)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(pm.Coordinates) == "" {
				continue
			}
			rawPlacemarks = append(rawPlacemarks, pm)
		}
	}

	prefix := docName
	if prefix == "" {
		prefix = fallbackPrefix
	}

	results := make([]OutputPlacemark, 0, len(rawPlacemarks))
	for _, pm := range rawPlacemarks {
		resolved := reg.resolvePlacemarkStyle(pm)
		styleURL := ""
		if resolved != nil {
			styleID := registerStyle(*resolved, styleOrder, styleDefs, styleKeyToID)
			styleURL = "#" + styleID
		}

		results = append(results, OutputPlacemark{
			Name:        formatPlacemarkName(prefix, pm.Name, sep),
			Description: strings.TrimSpace(pm.Description),
			StyleURL:    styleURL,
			Point: &Point{
				Coordinates: strings.TrimSpace(pm.Coordinates),
			},
		})
	}

	return results, nil
}

func registerStyle(
	st rawStyle,
	styleOrder *[]string,
	styleDefs map[string]rawStyle,
	styleKeyToID map[string]string,
) string {
	color := strings.ToLower(strings.TrimSpace(st.Color))
	scale := strings.TrimSpace(st.Scale)
	href := strings.TrimSpace(st.Href)
	key := color + "|" + scale + "|" + href

	if existingID, ok := styleKeyToID[key]; ok {
		return existingID
	}

	id := fmt.Sprintf("icon-style-%d", len(*styleOrder)+1)
	*styleOrder = append(*styleOrder, id)
	styleKeyToID[key] = id
	styleDefs[id] = rawStyle{
		Color: color,
		Scale: scale,
		Href:  href,
	}
	return id
}

func (r *styleRegistry) resolvePlacemarkStyle(pm parsedPlacemark) *rawStyle {
	if pm.InlineStyle != nil && (pm.InlineStyle.Color != "" || pm.InlineStyle.Href != "" || pm.InlineStyle.Scale != "") {
		st := *pm.InlineStyle
		return &st
	}

	ref := strings.TrimSpace(pm.StyleURL)
	if ref == "" {
		return nil
	}

	if pair, ok := r.styleMaps[ref]; ok {
		target := strings.TrimSpace(pair.normal)
		if target == "" {
			target = strings.TrimSpace(pair.highlight)
		}
		if st, ok := r.styles[target]; ok {
			copySt := st
			return &copySt
		}
		ref = target
	}

	if st, ok := r.styles[ref]; ok {
		copySt := st
		return &copySt
	}
	return nil
}

func decodeStyle(dec *xml.Decoder) (rawStyle, error) {
	var st rawStyle
	depth := 1
	inIconStyle := false
	inIcon := false

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return st, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "IconStyle":
				inIconStyle = true
			case "Icon":
				if inIconStyle {
					inIcon = true
				}
			case "color":
				if inIconStyle && !inIcon {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return st, err
					}
					st.Color = strings.TrimSpace(v)
					depth--
				}
			case "scale":
				if inIconStyle && !inIcon {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return st, err
					}
					st.Scale = strings.TrimSpace(v)
					depth--
				}
			case "href":
				if inIconStyle && inIcon {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return st, err
					}
					st.Href = strings.TrimSpace(v)
					depth--
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "Icon":
				inIcon = false
			case "IconStyle":
				inIconStyle = false
			}
			depth--
		}
	}
	return st, nil
}

func decodeStyleMap(dec *xml.Decoder) (stylePair, error) {
	var pair stylePair
	depth := 1
	var currentKey string

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return pair, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "key":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					return pair, err
				}
				currentKey = strings.TrimSpace(v)
				depth--
			case "styleUrl":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					return pair, err
				}
				v = strings.TrimSpace(v)
				if currentKey == "normal" {
					pair.normal = v
				} else if currentKey == "highlight" {
					pair.highlight = v
				}
				depth--
			}
		case xml.EndElement:
			if t.Name.Local == "Pair" {
				currentKey = ""
			}
			depth--
		}
	}
	return pair, nil
}

func decodePlacemark(dec *xml.Decoder) (parsedPlacemark, error) {
	var pm parsedPlacemark
	depth := 1
	inPoint := false

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return pm, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "name":
				if depth == 2 {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return pm, err
					}
					pm.Name = v
					depth--
				}
			case "description":
				if depth == 2 {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return pm, err
					}
					pm.Description = v
					depth--
				}
			case "styleUrl":
				if depth == 2 {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return pm, err
					}
					pm.StyleURL = strings.TrimSpace(v)
					depth--
				}
			case "Style":
				if depth == 2 {
					st, err := decodeStyle(dec)
					if err != nil {
						return pm, err
					}
					pm.InlineStyle = &st
					depth--
				}
			case "Point":
				if depth == 2 {
					inPoint = true
				}
			case "coordinates":
				if inPoint {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return pm, err
					}
					if pm.Coordinates == "" {
						pm.Coordinates = v
					}
					depth--
				}
			case "LineString", "Polygon", "LinearRing", "MultiGeometry":
				if err := dec.Skip(); err != nil {
					return pm, err
				}
				depth--
			}
		case xml.EndElement:
			if t.Name.Local == "Point" {
				inPoint = false
			}
			depth--
		}
	}

	return pm, nil
}

func attrValue(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if a.Name.Local == name {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func formatPlacemarkName(prefix, name, sep string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return prefix
	}
	return prefix + sep + name
}
