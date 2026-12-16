package main

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/thinkingcow/geo-utils/internal"
)

const kmleditStoppedThresholdMPS = 0.5 / 3.6

type stringList []string

func (s *stringList) String() string {
	return strings.Join(*s, ", ")
}

func (s *stringList) Set(value string) error {
	if value == "" {
		return fmt.Errorf("delete prefix cannot be empty")
	}
	*s = append(*s, value)
	return nil
}

type nodeKind int

const (
	nodeElem nodeKind = iota
	nodeCharData
	nodeComment
	nodeProcInst
	nodeDirective
)

type xmlNode struct {
	Kind     nodeKind
	Name     xml.Name
	Attrs    []xml.Attr
	Text     string
	Target   string
	Children []*xmlNode
}

func formatXMLName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return n.Space + ":" + n.Local
}

func parseXMLTree(data []byte) ([]*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var roots []*xmlNode
	var stack []*xmlNode

	appendNode := func(n *xmlNode) {
		if len(stack) == 0 {
			roots = append(roots, n)
		} else {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, n)
		}
	}

	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			attrs := make([]xml.Attr, len(t.Attr))
			copy(attrs, t.Attr)
			node := &xmlNode{
				Kind:  nodeElem,
				Name:  t.Name,
				Attrs: attrs,
			}
			appendNode(node)
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, fmt.Errorf("unexpected closing tag </%s>", formatXMLName(t.Name))
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			appendNode(&xmlNode{
				Kind: nodeCharData,
				Text: string(t),
			})
		case xml.Comment:
			appendNode(&xmlNode{
				Kind: nodeComment,
				Text: string(t),
			})
		case xml.ProcInst:
			appendNode(&xmlNode{
				Kind:   nodeProcInst,
				Target: t.Target,
				Text:   string(t.Inst),
			})
		case xml.Directive:
			appendNode(&xmlNode{
				Kind: nodeDirective,
				Text: string(t),
			})
		}
	}

	if len(stack) != 0 {
		return nil, fmt.Errorf("unclosed XML tag <%s>", formatXMLName(stack[len(stack)-1].Name))
	}
	return roots, nil
}

func escapeXMLText(buf *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		default:
			buf.WriteByte(s[i])
		}
	}
}

func escapeXMLAttr(buf *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		case '"':
			buf.WriteString("&quot;")
		default:
			buf.WriteByte(s[i])
		}
	}
}

func writeXMLNode(buf *bytes.Buffer, n *xmlNode) error {
	switch n.Kind {
	case nodeCharData:
		escapeXMLText(buf, n.Text)
	case nodeComment:
		buf.WriteString("<!--")
		buf.WriteString(n.Text)
		buf.WriteString("-->")
	case nodeProcInst:
		buf.WriteString("<?")
		buf.WriteString(n.Target)
		if n.Text != "" {
			buf.WriteByte(' ')
			buf.WriteString(n.Text)
		}
		buf.WriteString("?>")
	case nodeDirective:
		buf.WriteString("<!")
		buf.WriteString(n.Text)
		buf.WriteString(">")
	case nodeElem:
		tag := formatXMLName(n.Name)
		buf.WriteByte('<')
		buf.WriteString(tag)
		for _, a := range n.Attrs {
			buf.WriteByte(' ')
			buf.WriteString(formatXMLName(a.Name))
			buf.WriteString(`="`)
			escapeXMLAttr(buf, a.Value)
			buf.WriteByte('"')
		}
		buf.WriteByte('>')
		for _, child := range n.Children {
			if err := writeXMLNode(buf, child); err != nil {
				return err
			}
		}
		buf.WriteString("</")
		buf.WriteString(tag)
		buf.WriteByte('>')
	}
	return nil
}

func serializeXMLTree(roots []*xmlNode) ([]byte, error) {
	var buf bytes.Buffer
	for _, r := range roots {
		if err := writeXMLNode(&buf, r); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func firstChildElement(n *xmlNode, localName string) *xmlNode {
	for _, c := range n.Children {
		if c.Kind == nodeElem && c.Name.Local == localName {
			return c
		}
	}
	return nil
}

func elementText(n *xmlNode) string {
	var b strings.Builder
	for _, c := range n.Children {
		if c.Kind == nodeCharData {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func setElementText(n *xmlNode, text string) {
	var kept []*xmlNode
	for _, c := range n.Children {
		if c.Kind != nodeCharData {
			kept = append(kept, c)
		}
	}
	n.Children = append([]*xmlNode{{Kind: nodeCharData, Text: text}}, kept...)
}

func hasDescendantElement(n *xmlNode, localName string) bool {
	for _, c := range n.Children {
		if c.Kind == nodeElem {
			if c.Name.Local == localName || hasDescendantElement(c, localName) {
				return true
			}
		}
	}
	return false
}

func isTrackPlacemark(pm *xmlNode) bool {
	return hasDescendantElement(pm, "LineString") || hasDescendantElement(pm, "Track") || hasDescendantElement(pm, "MultiTrack")
}

func isWaypointPlacemark(pm *xmlNode) bool {
	return hasDescendantElement(pm, "Point") && !isTrackPlacemark(pm)
}

func placemarkName(pm *xmlNode) string {
	if nameEl := firstChildElement(pm, "name"); nameEl != nil {
		return strings.TrimSpace(elementText(nameEl))
	}
	return ""
}

func matchingPrefix(name string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return p, true
		}
	}
	return "", false
}

func saveDeletedTrackGPX(pm *xmlNode, prefix string, savedCounts map[string]int) (string, error) {
	safePrefix := strings.NewReplacer("/", "_", "\\", "_").Replace(prefix)
	savedCounts[safePrefix]++
	count := savedCounts[safePrefix]
	filename := fmt.Sprintf("%s-deleted.gpx", safePrefix)
	if count > 1 {
		filename = fmt.Sprintf("%s-deleted-%d.gpx", safePrefix, count)
	}

	var segments [][]internal.GPXPoint
	collectSegmentsFromNode(pm, &segments)

	var desc string
	if descEl := firstChildElement(pm, "description"); descEl != nil {
		desc = cleanDescription(elementText(descEl))
	}

	gpxSegs := make([]internal.GPXTrackSegment, len(segments))
	for i, seg := range segments {
		gpxSegs[i] = internal.GPXTrackSegment{Points: seg}
	}

	doc := internal.GPXFile{
		Version: "1.1",
		Creator: "kml_edit",
		Xmlns:   "http://www.topografix.com/GPX/1/1",
		Tracks: []internal.GPXTrack{
			{
				Name:        placemarkName(pm),
				Description: desc,
				Segments:    gpxSegs,
			},
		},
	}

	xmlBytes, err := internal.MarshalGPX(&doc)
	if err != nil {
		return "", err
	}

	if err := os.WriteFile(filename, xmlBytes, 0644); err != nil {
		return "", err
	}
	return filename, nil
}

type trackStats struct {
	distanceMiles float64
	elevGainFeet  float64
	elevLossFeet  float64
	movingTime    time.Duration
	hasMovingTime bool
}

var (
	htmlBreakRe = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>`)
	htmlTagRe   = regexp.MustCompile(`<[^>]+>`)
)

func parseStatsFromDescription(desc string) (trackStats, bool) {
	cleaned := htmlBreakRe.ReplaceAllString(desc, "\n")
	cleaned = htmlTagRe.ReplaceAllString(cleaned, "")

	var st trackStats
	var hasDist, hasGain, hasLoss bool

	for _, rawLine := range strings.Split(cleaned, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "Distance:"):
			val := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "Distance:"), "mi"))
			if v, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				st.distanceMiles = v
				hasDist = true
			}
		case strings.HasPrefix(line, "Elevation Gain:"):
			val := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "Elevation Gain:"), "ft"))
			if v, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				st.elevGainFeet = v
				hasGain = true
			}
		case strings.HasPrefix(line, "Elevation Loss:"):
			val := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "Elevation Loss:"), "ft"))
			if v, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				st.elevLossFeet = v
				hasLoss = true
			}
		case strings.HasPrefix(line, "Moving Time:"):
			val := strings.TrimSpace(strings.TrimPrefix(line, "Moving Time:"))
			if val != "" && !strings.EqualFold(val, "N/A") {
				compact := strings.ReplaceAll(val, " ", "")
				if d, err := time.ParseDuration(compact); err == nil && d > 0 {
					st.movingTime = d
					st.hasMovingTime = true
				}
			}
		}
	}

	return st, hasDist && hasGain && hasLoss
}

func collectSegmentsFromNode(n *xmlNode, segments *[][]internal.GPXPoint) {
	if n.Kind != nodeElem {
		return
	}
	switch n.Name.Local {
	case "LineString":
		if coordEl := firstChildElement(n, "coordinates"); coordEl != nil {
			var pts []internal.GPXPoint
			for _, field := range strings.Fields(elementText(coordEl)) {
				parts := strings.Split(field, ",")
				if len(parts) < 2 {
					continue
				}
				lon, err1 := strconv.ParseFloat(parts[0], 64)
				lat, err2 := strconv.ParseFloat(parts[1], 64)
				if err1 != nil || err2 != nil {
					continue
				}
				pt := internal.GPXPoint{Latitude: lat, Longitude: lon}
				if len(parts) >= 3 {
					if ele, err3 := strconv.ParseFloat(parts[2], 64); err3 == nil {
						pt.Elevation = &ele
					}
				}
				pts = append(pts, pt)
			}
			if len(pts) > 0 {
				*segments = append(*segments, pts)
			}
		}
		return
	case "Track":
		var whens []time.Time
		var pts []internal.GPXPoint
		for _, c := range n.Children {
			if c.Kind != nodeElem {
				continue
			}
			switch c.Name.Local {
			case "when":
				if t, err := time.Parse(time.RFC3339, strings.TrimSpace(elementText(c))); err == nil {
					whens = append(whens, t)
				} else {
					whens = append(whens, time.Time{})
				}
			case "coord":
				fields := strings.Fields(elementText(c))
				if len(fields) < 2 {
					continue
				}
				lon, err1 := strconv.ParseFloat(fields[0], 64)
				lat, err2 := strconv.ParseFloat(fields[1], 64)
				if err1 != nil || err2 != nil {
					continue
				}
				pt := internal.GPXPoint{Latitude: lat, Longitude: lon}
				if len(fields) >= 3 {
					if ele, err3 := strconv.ParseFloat(fields[2], 64); err3 == nil {
						pt.Elevation = &ele
					}
				}
				pts = append(pts, pt)
			}
		}
		for i := range pts {
			if i < len(whens) && !whens[i].IsZero() {
				pts[i].Timestamp = whens[i]
			}
		}
		if len(pts) > 0 {
			*segments = append(*segments, pts)
		}
		return
	}

	for _, c := range n.Children {
		collectSegmentsFromNode(c, segments)
	}
}

func computeStatsFromGeometry(pm *xmlNode) trackStats {
	var segments [][]internal.GPXPoint
	collectSegmentsFromNode(pm, &segments)

	gpxSegs := make([]internal.GPXTrackSegment, len(segments))
	for i, seg := range segments {
		gpxSegs[i] = internal.GPXTrackSegment{Points: seg}
	}
	trk := internal.GPXTrack{Segments: gpxSegs}

	ud := trk.UphillDownhill(false)
	md := trk.MovingData(kmleditStoppedThresholdMPS)

	st := trackStats{
		distanceMiles: trk.LengthMiles(),
		elevGainFeet:  ud.Uphill / internal.MetersPerFoot,
		elevLossFeet:  ud.Downhill / internal.MetersPerFoot,
	}
	if md.MovingTime > 0 {
		st.movingTime = time.Duration(md.MovingTime * float64(time.Second))
		st.hasMovingTime = true
	}
	return st
}

func extractTrackStats(pm *xmlNode) trackStats {
	if descEl := firstChildElement(pm, "description"); descEl != nil {
		if st, ok := parseStatsFromDescription(elementText(descEl)); ok {
			return st
		}
	}
	return computeStatsFromGeometry(pm)
}

func formatWaypointDescription(tracks []trackStats) string {
	var totalMiles float64
	var totalGainFt float64
	var totalLossFt float64
	var totalMovingSec float64
	movingCount := 0

	for _, t := range tracks {
		totalMiles += t.distanceMiles
		totalGainFt += t.elevGainFeet
		totalLossFt += t.elevLossFeet
		if t.hasMovingTime && t.movingTime > 0 {
			totalMovingSec += t.movingTime.Seconds()
			movingCount++
		}
	}

	return internal.FormatWaypointStatsDescription(
		len(tracks), totalMiles, totalGainFt, totalLossFt, totalMovingSec, movingCount,
	)
}

func processContainer(container *xmlNode, prefixes []string, saveDeleted bool, savedCounts map[string]int) (deletedCount int, updatedWaypoints int) {
	var newChildren []*xmlNode
	var remainingTracks []trackStats
	var waypoints []*xmlNode

	for _, child := range container.Children {
		if child.Kind == nodeElem && child.Name.Local == "Placemark" {
			if isTrackPlacemark(child) {
				name := placemarkName(child)
				if prefix, ok := matchingPrefix(name, prefixes); ok {
					deletedCount++
					fmt.Printf("Deleted track: %q\n", name)
					if saveDeleted {
						savedPath, err := saveDeletedTrackGPX(child, prefix, savedCounts)
						if err != nil {
							fmt.Fprintf(os.Stderr, "Error saving deleted track %q to GPX: %v\n", name, err)
						} else {
							fmt.Printf("Saved deleted track to: %s\n", savedPath)
						}
					}
					if n := len(newChildren); n > 0 && newChildren[n-1].Kind == nodeCharData && strings.TrimSpace(newChildren[n-1].Text) == "" {
						newChildren = newChildren[:n-1]
					}
					continue
				}
				remainingTracks = append(remainingTracks, extractTrackStats(child))
			} else if isWaypointPlacemark(child) {
				waypoints = append(waypoints, child)
			}
		}
		newChildren = append(newChildren, child)
	}
	container.Children = newChildren

	if deletedCount > 0 && len(waypoints) > 0 {
		newDesc := formatWaypointDescription(remainingTracks)
		for _, wp := range waypoints {
			descEl := firstChildElement(wp, "description")
			if descEl == nil {
				descEl = &xmlNode{
					Kind: nodeElem,
					Name: xml.Name{Local: "description"},
				}
				if len(wp.Children) > 0 && wp.Children[0].Kind == nodeCharData && strings.TrimSpace(wp.Children[0].Text) == "" {
					indent := wp.Children[0].Text
					last := wp.Children[len(wp.Children)-1]
					if last.Kind == nodeCharData && strings.TrimSpace(last.Text) == "" {
						wp.Children = append(wp.Children[:len(wp.Children)-1], &xmlNode{Kind: nodeCharData, Text: indent}, descEl, last)
					} else {
						wp.Children = append(wp.Children, &xmlNode{Kind: nodeCharData, Text: indent}, descEl)
					}
				} else {
					wp.Children = append(wp.Children, descEl)
				}
			}
			formattedDesc := newDesc
			origDesc := elementText(descEl)
			switch {
			case strings.Contains(origDesc, "<br/>"):
				formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br/>")
			case strings.Contains(origDesc, "<br />"):
				formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br />")
			case strings.Contains(origDesc, "<br>"):
				formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br>")
			}
			setElementText(descEl, formattedDesc)
			updatedWaypoints++
			fmt.Printf("Updated waypoint %q (remaining tracks: %d)\n", placemarkName(wp), len(remainingTracks))
		}
	}

	for _, child := range container.Children {
		if child.Kind == nodeElem && (child.Name.Local == "Document" || child.Name.Local == "Folder") {
			d, u := processContainer(child, prefixes, saveDeleted, savedCounts)
			deletedCount += d
			updatedWaypoints += u
		}
	}

	return deletedCount, updatedWaypoints
}

func cleanDescription(desc string) string {
	cleaned := htmlBreakRe.ReplaceAllString(desc, "\n")
	cleaned = htmlTagRe.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

func listFeatures(n *xmlNode, count *int) {
	if n.Kind != nodeElem {
		return
	}
	if n.Name.Local == "Placemark" {
		name := placemarkName(n)
		if name == "" {
			name = "(unnamed)"
		}
		if isTrackPlacemark(n) {
			st := extractTrackStats(n)
			fmt.Printf("Track: %s (%.2f mi)\n", name, st.distanceMiles)
			*count++
			return
		}
		if isWaypointPlacemark(n) {
			fmt.Printf("Waypoint: %s\n", name)
			if descEl := firstChildElement(n, "description"); descEl != nil {
				if desc := cleanDescription(elementText(descEl)); desc != "" {
					fmt.Printf("%s\n", desc)
				}
			}
			*count++
			return
		}
	}
	for _, c := range n.Children {
		listFeatures(c, count)
	}
}

func computeGPXTrackStats(trk internal.GPXTrack) (trackStats, string, string) {
	totalDistM := trk.LengthMeters()
	distMiles := totalDistM / internal.MetersPerMile
	ud := trk.UphillDownhill(false)
	gainFt := ud.Uphill / internal.MetersPerFoot
	lossFt := ud.Downhill / internal.MetersPerFoot
	tb := trk.TimeBounds()
	md := trk.MovingData(kmleditStoppedThresholdMPS)

	st := trackStats{
		distanceMiles: distMiles,
		elevGainFeet:  gainFt,
		elevLossFeet:  lossFt,
	}
	if md.MovingTime > 0 {
		st.movingTime = time.Duration(md.MovingTime * float64(time.Second))
		st.hasMovingTime = true
	}

	hasTime := !tb.StartTime.IsZero()
	title := internal.FormatTrackTitle(trk.Name, tb.StartTime, hasTime, totalDistM)

	var totalTime time.Duration
	hasTotalTime := false
	if hasTime && !tb.EndTime.Before(tb.StartTime) {
		totalTime = tb.EndTime.Sub(tb.StartTime)
		hasTotalTime = true
	}

	movingDistMiles := md.MovingDistance / internal.MetersPerMile
	desc := internal.FormatTrackStatsDescription(
		distMiles, gainFt, lossFt,
		totalTime, hasTotalTime,
		st.movingTime, movingDistMiles, st.hasMovingTime,
	)

	return st, title, desc
}

func makeTextElem(name, text string) *xmlNode {
	return &xmlNode{
		Kind:     nodeElem,
		Name:     xml.Name{Local: name},
		Children: []*xmlNode{{Kind: nodeCharData, Text: text}},
	}
}

func buildTrackPlacemark(trk internal.GPXTrack, title, desc, styleURL, baseIndent string) *xmlNode {
	childIndent := baseIndent + "  "
	if strings.Contains(baseIndent, "\t") {
		childIndent = baseIndent + "\t"
	}
	grandIndent := childIndent + "  "
	if strings.Contains(baseIndent, "\t") {
		grandIndent = childIndent + "\t"
	}

	pm := &xmlNode{
		Kind: nodeElem,
		Name: xml.Name{Local: "Placemark"},
	}

	addChild := func(n *xmlNode) {
		pm.Children = append(pm.Children, &xmlNode{Kind: nodeCharData, Text: childIndent}, n)
	}

	addChild(makeTextElem("name", title))
	addChild(makeTextElem("description", desc))
	if styleURL != "" {
		addChild(makeTextElem("styleUrl", styleURL))
	}

	var nonEmptySegs []internal.GPXTrackSegment
	for _, seg := range trk.Segments {
		if len(seg.Points) > 0 {
			nonEmptySegs = append(nonEmptySegs, seg)
		}
	}

	makeLineString := func(seg internal.GPXTrackSegment, indent string) *xmlNode {
		subIndent := indent + "  "
		if strings.Contains(baseIndent, "\t") {
			subIndent = indent + "\t"
		}
		var coords strings.Builder
		coords.WriteByte('\n')
		for _, pt := range seg.Points {
			ele := 0.0
			if pt.Elevation != nil {
				ele = *pt.Elevation
			}
			coords.WriteString(fmt.Sprintf("%s  %.6f,%.6f,%.1f\n", strings.TrimPrefix(subIndent, "\n"), pt.Longitude, pt.Latitude, ele))
		}
		coords.WriteString(strings.TrimPrefix(subIndent, "\n"))

		ls := &xmlNode{
			Kind: nodeElem,
			Name: xml.Name{Local: "LineString"},
			Children: []*xmlNode{
				{Kind: nodeCharData, Text: subIndent},
				makeTextElem("tessellate", "1"),
				{Kind: nodeCharData, Text: subIndent},
				makeTextElem("coordinates", coords.String()),
				{Kind: nodeCharData, Text: indent},
			},
		}
		return ls
	}

	if len(nonEmptySegs) == 1 {
		addChild(makeLineString(nonEmptySegs[0], childIndent))
	} else if len(nonEmptySegs) > 1 {
		mg := &xmlNode{
			Kind: nodeElem,
			Name: xml.Name{Local: "MultiGeometry"},
		}
		for _, seg := range nonEmptySegs {
			mg.Children = append(mg.Children,
				&xmlNode{Kind: nodeCharData, Text: grandIndent},
				makeLineString(seg, grandIndent),
			)
		}
		mg.Children = append(mg.Children, &xmlNode{Kind: nodeCharData, Text: childIndent})
		addChild(mg)
	}

	pm.Children = append(pm.Children, &xmlNode{Kind: nodeCharData, Text: baseIndent})
	return pm
}

type waypointLocation struct {
	name      string
	waypoint  *xmlNode
	container *xmlNode
}

func findWaypointLocations(n *xmlNode, out *[]waypointLocation) {
	if n.Kind != nodeElem {
		return
	}
	if n.Name.Local == "Document" || n.Name.Local == "Folder" {
		for _, c := range n.Children {
			if c.Kind == nodeElem && c.Name.Local == "Placemark" && isWaypointPlacemark(c) {
				*out = append(*out, waypointLocation{
					name:      placemarkName(c),
					waypoint:  c,
					container: n,
				})
			}
		}
	}
	for _, c := range n.Children {
		if c.Kind == nodeElem && (c.Name.Local == "kml" || c.Name.Local == "Document" || c.Name.Local == "Folder") {
			findWaypointLocations(c, out)
		}
	}
}

func updateContainerWaypoints(container *xmlNode) int {
	var tracks []trackStats
	var waypoints []*xmlNode
	for _, child := range container.Children {
		if child.Kind == nodeElem && child.Name.Local == "Placemark" {
			if isTrackPlacemark(child) {
				tracks = append(tracks, extractTrackStats(child))
			} else if isWaypointPlacemark(child) {
				waypoints = append(waypoints, child)
			}
		}
	}
	if len(waypoints) == 0 {
		return 0
	}
	newDesc := formatWaypointDescription(tracks)
	updated := 0
	for _, wp := range waypoints {
		descEl := firstChildElement(wp, "description")
		if descEl == nil {
			descEl = &xmlNode{
				Kind: nodeElem,
				Name: xml.Name{Local: "description"},
			}
			if len(wp.Children) > 0 && wp.Children[0].Kind == nodeCharData && strings.TrimSpace(wp.Children[0].Text) == "" {
				indent := wp.Children[0].Text
				last := wp.Children[len(wp.Children)-1]
				if last.Kind == nodeCharData && strings.TrimSpace(last.Text) == "" {
					wp.Children = append(wp.Children[:len(wp.Children)-1], &xmlNode{Kind: nodeCharData, Text: indent}, descEl, last)
				} else {
					wp.Children = append(wp.Children, &xmlNode{Kind: nodeCharData, Text: indent}, descEl)
				}
			} else {
				wp.Children = append(wp.Children, descEl)
			}
		}
		formattedDesc := newDesc
		origDesc := elementText(descEl)
		switch {
		case strings.Contains(origDesc, "<br/>"):
			formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br/>")
		case strings.Contains(origDesc, "<br />"):
			formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br />")
		case strings.Contains(origDesc, "<br>"):
			formattedDesc = strings.ReplaceAll(newDesc, "\n", "<br>")
		}
		setElementText(descEl, formattedDesc)
		updated++
		fmt.Printf("Updated waypoint %q (tracks: %d)\n", placemarkName(wp), len(tracks))
	}
	return updated
}

func insertTrackIntoContainer(container *xmlNode, trk internal.GPXTrack) {
	st, title, desc := computeGPXTrackStats(trk)

	baseIndent := "\n    "
	styleURL := ""
	useBr := ""
	lastTrackIdx := -1
	insertIdx := -1

	for i, child := range container.Children {
		if child.Kind == nodeElem && child.Name.Local == "Placemark" {
			if i > 0 && container.Children[i-1].Kind == nodeCharData && strings.TrimSpace(container.Children[i-1].Text) == "" {
				baseIndent = container.Children[i-1].Text
			}
			if isTrackPlacemark(child) {
				lastTrackIdx = i
				if styleURL == "" {
					if su := firstChildElement(child, "styleUrl"); su != nil {
						styleURL = strings.TrimSpace(elementText(su))
					}
				}
				if useBr == "" {
					if dEl := firstChildElement(child, "description"); dEl != nil {
						orig := elementText(dEl)
						switch {
						case strings.Contains(orig, "<br/>"):
							useBr = "<br/>"
						case strings.Contains(orig, "<br />"):
							useBr = "<br />"
						case strings.Contains(orig, "<br>"):
							useBr = "<br>"
						}
					}
				}
				if insertIdx == -1 && extractTrackStats(child).distanceMiles > st.distanceMiles {
					insertIdx = i
				}
			}
		}
	}

	if useBr != "" {
		desc = strings.ReplaceAll(desc, "\n", useBr)
	}

	pm := buildTrackPlacemark(trk, title, desc, styleURL, baseIndent)
	indentNode := &xmlNode{Kind: nodeCharData, Text: baseIndent}

	if insertIdx != -1 {
		// Insert before the existing longer track (preserving its preceding indent)
		pos := insertIdx
		if pos > 0 && container.Children[pos-1].Kind == nodeCharData && strings.TrimSpace(container.Children[pos-1].Text) == "" {
			pos--
		}
		updated := make([]*xmlNode, 0, len(container.Children)+2)
		updated = append(updated, container.Children[:pos]...)
		updated = append(updated, indentNode, pm)
		updated = append(updated, container.Children[pos:]...)
		container.Children = updated
	} else if lastTrackIdx != -1 {
		// Insert right after the last existing track
		pos := lastTrackIdx + 1
		updated := make([]*xmlNode, 0, len(container.Children)+2)
		updated = append(updated, container.Children[:pos]...)
		updated = append(updated, indentNode, pm)
		updated = append(updated, container.Children[pos:]...)
		container.Children = updated
	} else {
		// No existing tracks in this container; append before trailing whitespace
		pos := len(container.Children)
		if pos > 0 && container.Children[pos-1].Kind == nodeCharData && strings.TrimSpace(container.Children[pos-1].Text) == "" {
			pos--
		}
		updated := make([]*xmlNode, 0, len(container.Children)+2)
		updated = append(updated, container.Children[:pos]...)
		updated = append(updated, indentNode, pm)
		updated = append(updated, container.Children[pos:]...)
		container.Children = updated
	}

	fmt.Printf("Added track: %q (%.2f mi)\n", title, st.distanceMiles)
}

func defaultOutputPath(inPath string) string {
	ext := filepath.Ext(inPath)
	base := strings.TrimSuffix(inPath, ext)
	if ext == "" {
		ext = ".kml"
	}
	return base + ".modified" + ext
}

func main() {
	inFlag := flag.String("in", "", "Input KML file path")
	outFlag := flag.String("out", "", "Output KML file path (default: <input>.modified.kml)")
	addFlag := flag.String("add", "", "GPX file whose track(s) will be added to the target waypoint layer")
	waypointFlag := flag.String("waypoint", "", "Name of the waypoint layer to add the GPX track(s) into")
	saveFlag := flag.Bool("save", false, "Save a GPX file (<prefix>-deleted.gpx) for each track deleted with -delete")
	var deletePrefixes stringList
	flag.Var(&deletePrefixes, "delete", "Delete track whose name starts with this prefix (repeatable)")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Add or Delete tracks in a KML file")
		fmt.Fprintf(os.Stderr, "Usage: %s [options] [input.kml]\n\nOptions:\n", os.Args[0])
		flag.PrintDefaults()
	}

	flag.Parse()

	inPath := *inFlag
	if inPath == "" && flag.NArg() > 0 {
		inPath = flag.Arg(0)
	}
	if inPath == "" {
		fmt.Fprintln(os.Stderr, "Error: input KML file is required (via -in or positional argument)")
		flag.Usage()
		os.Exit(1)
	}

	outPath := *outFlag
	if outPath == "" {
		outPath = defaultOutputPath(inPath)
	}

	data, err := os.ReadFile(inPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading %s: %v\n", inPath, err)
		os.Exit(1)
	}

	roots, err := parseXMLTree(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing KML %s: %v\n", inPath, err)
		os.Exit(1)
	}

	if len(deletePrefixes) == 0 && *addFlag == "" {
		featureCount := 0
		for _, root := range roots {
			listFeatures(root, &featureCount)
		}
		if featureCount == 0 {
			fmt.Println("No tracks or waypoints found.")
		}
		return
	}

	totalDeleted := 0
	totalAdded := 0
	totalWaypointsUpdated := 0

	if len(deletePrefixes) > 0 {
		savedCounts := make(map[string]int)
		for _, root := range roots {
			if root.Kind == nodeElem {
				d, u := processContainer(root, deletePrefixes, *saveFlag, savedCounts)
				totalDeleted += d
				totalWaypointsUpdated += u
			}
		}
	}

	if *addFlag != "" {
		var wpLocs []waypointLocation
		for _, root := range roots {
			findWaypointLocations(root, &wpLocs)
		}

		if *waypointFlag == "" {
			if len(wpLocs) > 1 {
				fmt.Println("Multiple waypoints found; specify one with -waypoint:")
				for _, wl := range wpLocs {
					name := wl.name
					if name == "" {
						name = "(unnamed)"
					}
					fmt.Printf("  %s\n", name)
				}
				return
			}
			if len(wpLocs) == 0 {
				fmt.Fprintln(os.Stderr, "Error: no waypoints found in KML; cannot determine target layer")
				os.Exit(1)
			}
		}

		var targetLoc *waypointLocation
		if *waypointFlag == "" {
			targetLoc = &wpLocs[0]
		} else {
			want := strings.TrimSpace(*waypointFlag)
			for i := range wpLocs {
				if wpLocs[i].name == want {
					targetLoc = &wpLocs[i]
					break
				}
			}
			if targetLoc == nil {
				for i := range wpLocs {
					if strings.EqualFold(wpLocs[i].name, want) {
						targetLoc = &wpLocs[i]
						break
					}
				}
			}
			if targetLoc == nil {
				fmt.Fprintf(os.Stderr, "Error: waypoint %q not found in KML\n", *waypointFlag)
				if len(wpLocs) == 0 {
					fmt.Fprintln(os.Stderr, "No waypoints found in KML.")
				} else {
					fmt.Fprintln(os.Stderr, "Valid waypoints:")
					for _, wl := range wpLocs {
						name := wl.name
						if name == "" {
							name = "(unnamed)"
						}
						fmt.Fprintf(os.Stderr, "  %s\n", name)
					}
				}
				os.Exit(1)
			}
		}

		gpxDoc, err := internal.ParseGPXFile(*addFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading GPX %s: %v\n", *addFlag, err)
			os.Exit(1)
		}
		if len(gpxDoc.Tracks) == 0 {
			fmt.Fprintf(os.Stderr, "Error: no tracks found in GPX %s\n", *addFlag)
			os.Exit(1)
		}

		for _, trk := range gpxDoc.Tracks {
			insertTrackIntoContainer(targetLoc.container, trk)
			totalAdded++
		}
		totalWaypointsUpdated += updateContainerWaypoints(targetLoc.container)
	}

	outData, err := serializeXMLTree(roots)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error serializing KML: %v\n", err)
		os.Exit(1)
	}

	if err := os.WriteFile(outPath, outData, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", outPath, err)
		os.Exit(1)
	}

	fmt.Printf("Wrote %s (deleted %d track(s), added %d track(s), updated %d waypoint(s))\n", outPath, totalDeleted, totalAdded, totalWaypointsUpdated)
}
