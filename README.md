## Introduction

I've been hiking around Francisco Bay for a few years now, and I usually
track the hikes on my phone using the OsmAnd app. After the hike I note
the distance and elevation, often comparing my stats with my hiking
companions. Every so often, when I remember, I copy all of the tracks
somewhere on my computer for safekeeping. This is an attempt to organize
those hikes in a useful way. So far I've found about half of the tracks;
there are lots of hikes still missing.

I often get asked:

> Remember that hike we did about a year and a half ago that was about 11 miles and went by that interesting rock?
>  Could you send me the track so I can do it again?

Or more commonly:

> Can you recommend a hike at El Corte De Madera Creek that is about 11 miles, but no more than 2000' of elevation?
In the past, I'd manually peruse saved tracks, not helpfully named by date, and try to find one.

 This is an attempt to answer those questions more easily.

To make this easier, I had Gemini write some command line utlilties to
process my hiking tracks, with the goal of displaying them in a useful
way on Google "MyMaps".
 Here is a sample [map](https://www.google.com/maps/d/viewer?mid=10oDoflhGh2scxRTjDVw0n6kxJPWjMM4) as an illustration.

I am making the source code available mostly for my future self.  I don't intend to ever edit the code
by hand; If I want a new or modified feature, or have a use case that exposes a bug, I'll supply the existing
code as "context" and have an "AI" make the changes for me.

## Utilities
### examine-osf 
Examines the "osf" backup files produced by the OSMAND app, summarizing their content.
### extract-gpx 
Recursively examines "gpx" files that meet specific criterion, and combines them into a single GPX file.
Typically used for finding all hikes starting at a particular trailhead, or passing by a landmark.  The hikes
are sorted by distance with an overview provided.  This has lots of ways of choosing tracks to group together, and
can simplify the tracks to reduce their size.  Useful (to me) statistics are computed for
each track and included in the track description. This is the workhorse of these utilities.
### gpx2kml 
Google Mymaps native format is "KML", although OSMAND (and all of my other navigation programs) prefer GPX.
This utility combines one or more GPX files, generated with `extract-gpx`, into a KML file suitable for uploading directly to MyMaps.
### kmledit
Once a kml file is uploaded to MyMaps (or downloaded from it), `kmledit` allows selected tracks to be deleted from or added to the kml file, with all of the track statistics recomputed properly.  This is useful to add a new track to an existing "mymap" KML file without recreating it from scratch, or removing a track from the MyMaps KML file that snuck into the map in error (e.g. a bike ride by a landmark when only hikes are desired).
### waypoint-summary
This creates a KML file summarizing the waypoints for all of the uploaded Google Mymaps.  The input is a json file containing an
array of map entries, with the "url" key containing the map id (mid parameter).  The kml of the maps are downloaded, the placemarks extracked, and a link back to the map added to each waypoint description.
## Workflow
1)  Use `examine-osf` to examine the "osf" backup files from OSMAND.  As they are zip files containing tracks, all
of the relevant "osf" files should be unzipped into a common directory
2)  With a browser open to Google maps, locate a starting point or landmark of interest: alt-clicking on a specific
point will display the "longitude, latitude" of the location.
3) invoke `extract-gpx "longitude, latitude"` to consolidate all of the appropriate tracks into a combined "GPX"
   file.
4) optionally invoke `extract-gpx "new-lon, new-lat"` to generate additional gpx files to be displayed on the same map.
I generate a separate consolidated "gpx" file for all trailheads of a given park, then:
5) Convert the consolidated "gpx" file (or files) into a "kml" file using `gpx2kml`.
6) Upload the resultant "output.kml" file to Google Mymaps.  Since MyMaps
   ignores the embedded Document description, the "-verbose"
   option will emit statistics suitable for pasting into
   the map description.
7) Download a "KML file from an existing MyMap, typically just the map layer that needs updating, 
   Update the downloaded layer "kml" file with a new track using `kmledit', then
   replace the exising MyMaps layer with the new one.
8) Generate a maps "table of contents" by providing a JSON file with all of the Google MyMaps, and running
   `waypoint-summary maps.json`, and uploading the resultant `combined.kml` file as the table-of-contents map.
   This optionally generates a CSV file summarizing the data, which can be useful for reconstructing the
   maps from the origtinal GPX tracks.
## TODO
* There isn't an easy way to update the maps with new tracks.  Since MyMaps doesn't retain any timestamps when tracks
  are uploaded, it isn't possible to recalculate any time based summary information when adding a new track.   Although
  `kmledit` will modify a map layer to add a new GPX track, but without accurate timing info. The "-log" option to 
  `waypoint-summary` can be used to retrieve much of the information required to rerun the `extract-gpx` and `gpx2kml`
  from the original GPX data, but significant manual effort is still required.
* Augment `extract-gpx` to sort the tracks other than by distance.
  
