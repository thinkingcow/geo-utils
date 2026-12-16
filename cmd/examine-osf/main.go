package main

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/thinkingcow/geo-utils/internal"
)

type trackStart struct {
	FileEntry string
	TrackName string
	StartTime time.Time
}

func main() {
	useUTC := flag.Bool("utc", false, "Display times in UTC instead of local timezone")
	verbose := flag.Bool("v", false, "Print the start time of every GPX track found")
	pattern := flag.String("pattern", "", "Glob pattern that must match a track name (non-matching tracks are ignored)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Summarize contents of OSMAND backup files")
		fmt.Fprintf(os.Stderr, "Usage: %s [options] <file1.osf> [file2.osf ...]\n\n", filepath.Base(os.Args[0]))
		fmt.Fprintln(os.Stderr, "Examines OsmAnd .osf backup/package files and displays the starting date and time")
		fmt.Fprintln(os.Stderr, "of the earliest and latest GPX tracks contained in each file.")
		fmt.Fprintln(os.Stderr, "\nOptions:")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *pattern != "" {
		if _, err := path.Match(*pattern, ""); err != nil {
			fmt.Fprintf(os.Stderr, "Invalid glob pattern %q: %v\n", *pattern, err)
			os.Exit(1)
		}
	}

	files := flag.Args()
	if len(files) == 0 {
		flag.Usage()
		os.Exit(1)
	}

	hasError := false
	for i, osfPath := range files {
		if i > 0 {
			fmt.Println()
		}
		if err := processOSF(osfPath, *pattern, *useUTC, *verbose); err != nil {
			fmt.Fprintf(os.Stderr, "Error processing %s: %v\n", osfPath, err)
			hasError = true
		}
	}

	if hasError {
		os.Exit(1)
	}
}

func processOSF(osfPath, pattern string, useUTC, verbose bool) error {
	zr, err := zip.OpenReader(osfPath)
	if err != nil {
		return fmt.Errorf("cannot open as zip/.osf archive: %w", err)
	}
	defer zr.Close()

	var tracks []trackStart
	gpxCount := 0

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(f.Name), ".gpx") {
			continue
		}
		gpxCount++

		rc, err := f.Open()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: %s: failed to open %s: %v\n", osfPath, f.Name, err)
			continue
		}

		fileTracks, err := extractTrackStarts(f.Name, rc)
		rc.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: %s: failed to parse %s: %v\n", osfPath, f.Name, err)
			continue
		}

		for _, t := range fileTracks {
			if pattern != "" {
				matched, err := path.Match(pattern, t.TrackName)
				if err != nil || !matched {
					continue
				}
			}
			tracks = append(tracks, t)
		}
	}

	fmt.Printf("File: %s\n", osfPath)
	if gpxCount == 0 {
		fmt.Println("  No .gpx files found.")
		return nil
	}
	if len(tracks) == 0 {
		if pattern != "" {
			fmt.Printf("  Found %d .gpx file(s), but no GPX tracks matching %q with valid timestamps.\n", gpxCount, pattern)
		} else {
			fmt.Printf("  Found %d .gpx file(s), but no GPX tracks with valid timestamps.\n", gpxCount)
		}
		return nil
	}

	earliest := tracks[0]
	latest := tracks[0]
	for _, t := range tracks[1:] {
		if t.StartTime.Before(earliest.StartTime) {
			earliest = t
		}
		if t.StartTime.After(latest.StartTime) {
			latest = t
		}
	}

	if verbose {
		fmt.Printf("  All matching tracks (%d):\n", len(tracks))
		for _, t := range tracks {
			fmt.Printf("    - %s (%s): %s\n", formatTrackLabel(t), t.FileEntry, formatTime(t.StartTime, useUTC))
		}
	}

	fmt.Printf("  Tracks with timestamps: %d (across %d .gpx file(s))\n", len(tracks), gpxCount)
	fmt.Printf("  Earliest track start:   %s  [%s]\n", formatTime(earliest.StartTime, useUTC), formatTrackLabel(earliest))
	fmt.Printf("  Latest track start:     %s  [%s]\n", formatTime(latest.StartTime, useUTC), formatTrackLabel(latest))

	return nil
}

func extractTrackStarts(entryName string, r io.Reader) ([]trackStart, error) {
	doc, err := internal.ParseGPXReader(r)
	if err != nil {
		return nil, err
	}

	var results []trackStart
	for idx, trk := range doc.Tracks {
		var earliestPt time.Time
		found := false

		for _, seg := range trk.Segments {
			for _, pt := range seg.Points {
				if pt.Timestamp.IsZero() {
					continue
				}
				if !found || pt.Timestamp.Before(earliestPt) {
					earliestPt = pt.Timestamp
					found = true
				}
			}
		}

		// Fall back to <metadata><time> only if the track has no point timestamps.
		if !found && doc.Metadata != nil && strings.TrimSpace(doc.Metadata.Time) != "" {
			if t, err := internal.ParseGPXTime(doc.Metadata.Time); err == nil {
				earliestPt = t
				found = true
			}
		}

		if found {
			name := strings.TrimSpace(trk.Name)
			if name == "" {
				if len(doc.Tracks) == 1 {
					name = filepath.Base(entryName)
				} else {
					name = fmt.Sprintf("%s (track #%d)", filepath.Base(entryName), idx+1)
				}
			}
			results = append(results, trackStart{
				FileEntry: entryName,
				TrackName: name,
				StartTime: earliestPt,
			})
		}
	}

	return results, nil
}

func formatTime(t time.Time, useUTC bool) string {
	if useUTC {
		t = t.UTC()
	} else {
		t = t.Local()
	}
	return t.Format("2006-01-02 15:04:05 MST (Z07:00)")
}

func formatTrackLabel(t trackStart) string {
	if t.TrackName != "" {
		return t.TrackName
	}
	return t.FileEntry
}
