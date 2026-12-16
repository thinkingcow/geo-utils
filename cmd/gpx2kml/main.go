package main

import (
	"encoding/xml"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/thinkingcow/geo-utils/internal"
)

// KML XML structures
type KML struct {
	XMLName  xml.Name    `xml:"kml"`
	Xmlns    string      `xml:"xmlns,attr"`
	Document KMLDocument `xml:"Document"`
}

type KMLDocument struct {
	Name    string      `xml:"name"`
	Styles  []KMLStyle  `xml:"Style"`
	Folders []KMLFolder `xml:"Folder"`
}

type KMLStyle struct {
	ID        string       `xml:"id,attr"`
	IconStyle KMLIconStyle `xml:"IconStyle"`
	LineStyle KMLLineStyle `xml:"LineStyle"`
}

type KMLIconStyle struct {
	Color string  `xml:"color"`
	Scale float64 `xml:"scale,omitempty"`
	Icon  KMLIcon `xml:"Icon"`
}

type KMLIcon struct {
	Href string `xml:"href"`
}

type KMLLineStyle struct {
	Color string `xml:"color"`
	Width string `xml:"width"`
}

type KMLFolder struct {
	Name       string         `xml:"name"`
	Placemarks []KMLPlacemark `xml:"Placemark"`
}

type KMLPlacemark struct {
	Name          string            `xml:"name,omitempty"`
	Description   string            `xml:"description,omitempty"`
	StyleURL      string            `xml:"styleUrl,omitempty"`
	Point         *KMLPoint         `xml:"Point,omitempty"`
	LineString    *KMLLineString    `xml:"LineString,omitempty"`
	MultiGeometry *KMLMultiGeometry `xml:"MultiGeometry,omitempty"`
}

type KMLPoint struct {
	Coordinates string `xml:"coordinates"`
}

type KMLLineString struct {
	Tessellate  int    `xml:"tessellate,omitempty"`
	Coordinates string `xml:"coordinates"`
}

type KMLMultiGeometry struct {
	LineStrings []KMLLineString `xml:"LineString"`
}

type layerColor struct {
	Name string
	KML  string // KML hex format: AABBGGRR
}

// Primary colors in KML AABBGGRR format (alpha = ff):
// Red, Blue, Lime, Cyan, Magenta, Yellow, Black, White
var primaryColors = []layerColor{
	{Name: "Red", KML: "ff0000ff"},
	{Name: "Blue", KML: "ffff0000"},
	{Name: "Lime", KML: "ff00ff00"},
	{Name: "Cyan", KML: "ffffff00"},
	{Name: "Magenta", KML: "ffff00ff"},
	{Name: "Yellow", KML: "ff00ffff"},
	{Name: "Black", KML: "ff000000"},
	{Name: "White", KML: "ffffffff"},
}

const whiteMarkerIconURL = "https://www.gstatic.com/mapspro/images/stock/503-wht-blank_maps.png"

func main() {
	outputPath := flag.String("o", "output.kml", "Output KML file path")
	lineWidth := flag.Float64("width", 1.0, "Track line width in pixels")
	minLengthMiles := flag.Float64("min-length", 0.4, "Minimum track length in miles to include in output")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Convert GPX files to a multi-layer KML file")
		fmt.Fprintf(os.Stderr, "Usage: %s [options] <file1.gpx> [file2.gpx ...]\n\nOptions:\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()

	inputFiles := flag.Args()
	if len(inputFiles) == 0 {
		fmt.Fprintln(os.Stderr, "Error: at least one GPX input file is required.")
		flag.Usage()
		os.Exit(1)
	}

	if *lineWidth <= 0 {
		fmt.Fprintln(os.Stderr, "Error: line width must be greater than 0.")
		os.Exit(1)
	}

	if *minLengthMiles < 0 {
		fmt.Fprintln(os.Stderr, "Error: minimum track length must be 0 or greater.")
		os.Exit(1)
	}

	widthStr := strconv.FormatFloat(*lineWidth, 'f', -1, 64)

	doc := KMLDocument{
		Name: "GPX Tracks",
	}

	for i, gpxPath := range inputFiles {
		gpxData, err := internal.ParseGPXFile(gpxPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading %s: %v\n", gpxPath, err)
			os.Exit(1)
		}

		color := primaryColors[i%len(primaryColors)]
		styleID := fmt.Sprintf("layer-style-%d", i)

		doc.Styles = append(doc.Styles, KMLStyle{
			ID: styleID,
			IconStyle: KMLIconStyle{
				Color: color.KML,
				Scale: 1.0,
				Icon: KMLIcon{
					Href: whiteMarkerIconURL,
				},
			},
			LineStyle: KMLLineStyle{
				Color: color.KML,
				Width: widthStr,
			},
		})

		folderName := layerName(gpxPath, gpxData)
		folder := KMLFolder{
			Name: folderName,
		}

		// Preserve waypoints first in each layer with a marker color matching the layer's line color.
		for wptIdx, wpt := range gpxData.Waypoints {
			name := strings.TrimSpace(wpt.Name)
			if name == "" {
				name = fmt.Sprintf("Waypoint %d", wptIdx+1)
			}
			folder.Placemarks = append(folder.Placemarks, KMLPlacemark{
				Name:        name,
				Description: strings.TrimSpace(wpt.Description),
				StyleURL:    "#" + styleID,
				Point: &KMLPoint{
					Coordinates: formatCoord(wpt),
				},
			})
		}

		// Add tracks meeting the minimum length after waypoints as line-only Placemarks (no start/end markers).
		for trkIdx, trk := range gpxData.Tracks {
			if trk.LengthMiles() < *minLengthMiles {
				continue
			}
			pm, ok := trackToPlacemark(trk, trkIdx, "#"+styleID)
			if ok {
				folder.Placemarks = append(folder.Placemarks, pm)
			}
		}

		doc.Folders = append(doc.Folders, folder)
	}

	kmlOut := KML{
		Xmlns:    "http://www.opengis.net/kml/2.2",
		Document: doc,
	}

	encoded, err := xml.MarshalIndent(kmlOut, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding KML: %v\n", err)
		os.Exit(1)
	}

	finalBytes := append([]byte(xml.Header), encoded...)
	finalBytes = append(finalBytes, '\n')

	if err := os.WriteFile(*outputPath, finalBytes, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", *outputPath, err)
		os.Exit(1)
	}

	fmt.Printf("Wrote %d layer(s) to %s\n", len(doc.Folders), *outputPath)
}

func layerName(path string, gpx *internal.GPXFile) string {
	if gpx.Metadata != nil {
		if name := strings.TrimSpace(gpx.Metadata.Name); name != "" {
			return name
		}
	}
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	if ext != "" {
		return strings.TrimSuffix(base, ext)
	}
	return base
}

func trackToPlacemark(trk internal.GPXTrack, index int, styleURL string) (KMLPlacemark, bool) {
	var lineStrings []KMLLineString
	for _, seg := range trk.Segments {
		if len(seg.Points) == 0 {
			continue
		}
		coords := make([]string, 0, len(seg.Points))
		for _, pt := range seg.Points {
			coords = append(coords, formatCoord(pt))
		}
		lineStrings = append(lineStrings, KMLLineString{
			Tessellate:  1,
			Coordinates: strings.Join(coords, " "),
		})
	}

	if len(lineStrings) == 0 {
		return KMLPlacemark{}, false
	}

	name := strings.TrimSpace(trk.Name)
	if name == "" {
		name = fmt.Sprintf("Track %d", index+1)
	}

	pm := KMLPlacemark{
		Name:        name,
		Description: strings.TrimSpace(trk.Description),
		StyleURL:    styleURL,
	}

	if len(lineStrings) == 1 {
		pm.LineString = &lineStrings[0]
	} else {
		pm.MultiGeometry = &KMLMultiGeometry{
			LineStrings: lineStrings,
		}
	}

	return pm, true
}

func formatCoord(pt internal.GPXPoint) string {
	if pt.Elevation != nil {
		return fmt.Sprintf("%.7f,%.7f,%.2f", pt.Longitude, pt.Latitude, *pt.Elevation)
	}
	return fmt.Sprintf("%.7f,%.7f", pt.Longitude, pt.Latitude)
}
