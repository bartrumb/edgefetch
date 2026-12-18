package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2cScienceTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2cScienceDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2cScienceDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2cScienceDispatchModePredicates(t *testing.T) {
	jsonModes := []string{
		"weather_gov_json",
		"noaa_ncei_cdo_json",
		"noaa_tides_json",
		"usgs_water_json",
		"nasa_apis_json",
		"epa_envirofacts_json",
		"airnow_json",
		"fema_openfema_json",
		"nps_json",
		"ridb_json",
		"usfs_blm_trails_json",
		"openstreetmap_json",
	}
	for _, m := range jsonModes {
		if !IsWave2cScienceJSONMode(m) {
			t.Fatalf("IsWave2cScienceJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2cScienceJSONMode("unknown_json") {
		t.Fatalf("IsWave2cScienceJSONMode(unknown_json) = true, want false")
	}

	if !IsWave2cScienceTextMode("usgs_water_rdb") || IsWave2cScienceTextMode("unknown_text") {
		t.Fatalf("unexpected IsWave2cScienceTextMode result")
	}

	htmlModes := []string{
		"weather_gov_html",
		"noaa_ncei_html",
		"noaa_tides_html",
		"epa_echo_html",
		"airnow_html",
		"nps_html",
		"recreation_gov_html",
		"openstreetmap_html",
	}
	for _, m := range htmlModes {
		if !IsWave2cScienceHTMLMode(m) {
			t.Fatalf("IsWave2cScienceHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2cScienceHTMLMode("unknown_html") {
		t.Fatalf("IsWave2cScienceHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2cScienceWeatherAndNoaaFormatters(t *testing.T) {
	// 1. weather.gov points, forecast (>25 cap), alerts, ProblemDetail reject, HTML
	pointsPayload := `{"properties":{"cwa":"TOP","gridId":"TOP","gridX":32,"gridY":81,"forecast":"https://api.weather.gov/gridpoints/TOP/32,81/forecast","relativeLocation":{"properties":{"city":"Linn","state":"KS"}}}}`
	if raw, ok := FormatWave2cScienceJSONMode("weather_gov_json", []byte(pointsPayload), nil, "https://api.weather.gov/points/39.7456,-97.0892"); !ok || !strings.Contains(raw, "Linn, KS") {
		t.Fatalf("weather_gov_json points failed: ok=%v raw=%s", ok, raw)
	}
	var periods []string
	for i := 1; i <= 30; i++ {
		periods = append(periods, fmt.Sprintf(`{"number":%d,"name":"Period %d","startTime":"2026-11-28T06:00:00-06:00","temperature":%d,"temperatureUnit":"F","windSpeed":"10 mph","windDirection":"NW","shortForecast":"Partly Cloudy"}`, i, i, 40+i))
	}
	fcPayload := `{"properties":{"units":"us","updated":"2026-11-28T05:00:00+00:00","periods":[` + strings.Join(periods, ",") + `]}}`
	fcRaw, fcOK := FormatWave2cScienceJSONMode("weather_gov_json", []byte(fcPayload), nil, "https://api.weather.gov/gridpoints/TOP/32,81/forecast")
	if !fcOK {
		t.Fatalf("weather_gov_json forecast failed")
	}
	fcDoc := wave2cScienceDecodeFormattedDoc(t, fcRaw)
	if len(fcDoc.Records) != 25 || fcDoc.Total == nil || *fcDoc.Total != 30 || fcDoc.Truncated == nil || !*fcDoc.Truncated || fcDoc.NextCursor != "25" {
		t.Fatalf("weather_gov_json forecast cap mismatch: len=%d total=%v trunc=%v cursor=%q", len(fcDoc.Records), fcDoc.Total, fcDoc.Truncated, fcDoc.NextCursor)
	}
	if _, errOK := FormatWave2cScienceJSONMode("weather_gov_json", []byte(`{"status":404,"type":"https://api.weather.gov/problems/NotFound","title":"Not Found"}`), nil, "https://api.weather.gov/points/0,0"); errOK {
		t.Fatalf("expected NWS ProblemDetail to be rejected")
	}
	wHTML := `<!doctype html><html><head><title>7-Day Forecast</title></head><body><div id="current-conditions"><h2 class="panel-title">Linn, KS</h2><p class="myforecast-current">Clear</p><p class="myforecast-current-lrg">42°F</p></div><ul id="seven-day-forecast-list"><li class="forecast-tombstone"><div class="tombstone-container"><p class="period-name">Today</p><p class="short-desc">Sunny</p><p class="temp">High: 50 °F</p></div></li></ul></body></html>`
	hRaw, hOK := RunWave2cScienceHTMLMode("weather_gov_html", wHTML, "https://forecast.weather.gov/MapClick.php?lat=39.7456&lon=-97.0892")
	if !hOK {
		t.Fatalf("weather_gov_html failed")
	}
	wRes := wave2cScienceDecodeHTMLResult(t, hRaw)
	if wRes.ExtractorID != "weather-gov" || !strings.Contains(wRes.Markdown, "Linn, KS") || !strings.Contains(wRes.Markdown, "Sunny") {
		t.Fatalf("weather_gov_html unexpected output: %+v", wRes)
	}

	// 2. NOAA NCEI CDO
	cdoPayload := `{"metadata":{"resultset":{"offset":1,"count":11,"limit":2}},"results":[{"id":"GHCND","name":"Daily Summaries","mindate":"1763-01-01","maxdate":"2026-11-25","datacoverage":1}]}`
	if cdoRaw, cdoOK := FormatWave2cScienceJSONMode("noaa_ncei_cdo_json", []byte(cdoPayload), nil, "https://www.ncei.noaa.gov/cdo-web/api/v2/datasets?limit=2"); !cdoOK || !strings.Contains(cdoRaw, "GHCND") {
		t.Fatalf("noaa_ncei_cdo_json failed: ok=%v raw=%s", cdoOK, cdoRaw)
	}
	if _, cdoErr := FormatWave2cScienceJSONMode("noaa_ncei_cdo_json", []byte(`{"status":"400","message":"Token parameter is required."}`), nil, "https://www.ncei.noaa.gov/cdo-web/api/v2/datasets"); cdoErr {
		t.Fatalf("expected NOAA CDO 400 token error to be rejected")
	}

	// 3. NOAA Tides & Currents
	tidesPayload := `{"metadata":{"id":"8518750","name":"The Battery","lat":"40.7006","lon":"-74.0142"},"data":[{"t":"2026-11-28 05:42","v":"3.465","s":"0.075","q":"p"}]}`
	if tRaw, tOK := FormatWave2cScienceJSONMode("noaa_tides_json", []byte(tidesPayload), nil, "https://api.tidesandcurrents.noaa.gov/api/prod/datagetter?station=8518750"); !tOK || !strings.Contains(tRaw, "The Battery") {
		t.Fatalf("noaa_tides_json failed: ok=%v raw=%s", tOK, tRaw)
	}
	if _, tErr := FormatWave2cScienceJSONMode("noaa_tides_json", []byte(`{"error":{"message":"Wrong station ID"}}`), nil, "https://api.tidesandcurrents.noaa.gov/api/prod/datagetter?station=000"); tErr {
		t.Fatalf("expected CO-OPS error JSON to be rejected")
	}
}

func TestWave2cScienceUsgsNasaEpaAirNowFormatters(t *testing.T) {
	// 1. USGS Water JSON + RDB + OGC + CloudFront 403 reject
	nwisJSON := `{"value":{"timeSeries":[{"sourceInfo":{"siteName":"POTOMAC RIVER","siteCode":[{"value":"01646500"}],"geoLocation":{"geogLocation":{"latitude":38.9498,"longitude":-77.1276}}},"variable":{"variableCode":[{"value":"00060"}],"variableName":"Streamflow","unit":{"unitCode":"ft3/s"}},"values":[{"value":[{"value":"4820","dateTime":"2026-11-28T05:30:00.000-05:00"}]}]}]}}`
	if raw, ok := FormatWave2cScienceJSONMode("usgs_water_json", []byte(nwisJSON), nil, "https://waterservices.usgs.gov/nwis/iv/?format=json&sites=01646500"); !ok || !strings.Contains(raw, "01646500") {
		t.Fatalf("usgs_water_json failed: ok=%v raw=%s", ok, raw)
	}
	ogcJSON := `{"type":"FeatureCollection","numberMatched":1,"features":[{"type":"Feature","id":"USGS-01646500","geometry":{"type":"Point","coordinates":[-77.1276,38.9498]},"properties":{"id":"USGS-01646500","monitoring_location_name":"POTOMAC RIVER","state_name":"Maryland","site_type":"Stream"}}]}`
	if raw, ok := FormatWave2cScienceJSONMode("usgs_water_json", []byte(ogcJSON), nil, "https://api.waterdata.usgs.gov/ogcapi/v0/collections/monitoring-locations/items?limit=1"); !ok || !strings.Contains(raw, "USGS-01646500") {
		t.Fatalf("usgs_water_json OGC failed: ok=%v raw=%s", ok, raw)
	}
	rdbText := "#\n# US Geological Survey\n#\nagency_cd\tsite_no\tstation_nm\tdec_lat_va\tdec_long_va\n5s\t15s\t50s\t16s\t16s\nUSGS\t01646500\tPOTOMAC RIVER NEAR WASH, DC\t38.9498\t-77.1276\n"
	rdbDoc, rdbOK := FormatWave2cScienceTextDoc("usgs_water_rdb", rdbText, nil, "https://waterservices.usgs.gov/nwis/site/?format=rdb&sites=01646500")
	if !rdbOK || rdbDoc == nil || !strings.Contains(rdbDoc.Markdown, "01646500") || len(rdbDoc.Records) != 1 {
		t.Fatalf("usgs_water_rdb failed: ok=%v doc=%+v", rdbOK, rdbDoc)
	}
	if _, cfErr := FormatWave2cScienceTextDoc("usgs_water_rdb", `<html><head><title>ERROR: The request could not be satisfied</title></head><body>403 ERROR</body></html>`, nil, "https://waterdata.usgs.gov/01646500"); cfErr {
		t.Fatalf("expected CloudFront 403 HTML to be rejected by usgs_water_rdb")
	}

	// 2. USGS Earthquakes (DSL v2: reject out-of-range mag/coords & metadata.status>=400)
	eqJSON := `{"type":"FeatureCollection","metadata":{"title":"USGS 4.5+","status":200,"count":1},"features":[{"id":"us6000ue1k","properties":{"mag":4.6,"place":"26 km NNW of Cuya, Chile","time":1764301200000,"url":"https://earthquake.usgs.gov/earthquakes/eventpage/us6000ue1k","magType":"mb","status":"reviewed"},"geometry":{"type":"Point","coordinates":[-70.2869,-18.945,78.8]}}]}`
	eqMatch, eqMatched := ResolveDeclarativeTwin("https://earthquake.usgs.gov/earthquakes/feed/v1.0/summary/4.5_day.geojson")
	if !eqMatched || eqMatch == nil {
		t.Fatalf("expected usgs-earthquakes twin match")
	}
	eqDoc, eqOK := eqMatch.Format(eqJSON)
	if !eqOK || eqDoc == nil || !strings.Contains(eqDoc.Markdown, "us6000ue1k") {
		t.Fatalf("usgs-earthquakes DSL v2 failed: ok=%v doc=%+v", eqOK, eqDoc)
	}
	if _, eqErr := eqMatch.Format(`{"metadata":{"status":404},"features":[]}`); eqErr {
		t.Fatalf("expected metadata.status=404 to be rejected")
	}

	// 3. NASA APIs (APOD, NeoWs, NASA Images + 500/403 reject)
	apodJSON := `{"date":"2024-07-04","title":"NGC 6188","explanation":"Cosmic sculpture in Ara.","media_type":"image","url":"https://apod.nasa.gov/apod/image/2407/ngc6188.jpg"}`
	if aRaw, aOK := FormatWave2cScienceJSONMode("nasa_apis_json", []byte(apodJSON), nil, "https://api.nasa.gov/planetary/apod?date=2024-07-04"); !aOK || !strings.Contains(aRaw, "NGC 6188") {
		t.Fatalf("nasa_apis_json APOD failed: ok=%v raw=%s", aOK, aRaw)
	}
	imgJSON := `{"collection":{"metadata":{"total_hits":1},"items":[{"href":"https://images-assets.nasa.gov/image/as11-40-5874/collection.json","data":[{"nasa_id":"as11-40-5874","title":"Apollo 11","media_type":"image","center":"JSC","date_created":"1969-07-20T00:00:00Z"}]}]}}`
	if iRaw, iOK := FormatWave2cScienceJSONMode("nasa_apis_json", []byte(imgJSON), nil, "https://images-api.nasa.gov/search?q=apollo+11"); !iOK || !strings.Contains(iRaw, "as11-40-5874") {
		t.Fatalf("nasa_apis_json Images failed: ok=%v raw=%s", iOK, iRaw)
	}
	if _, n500 := FormatWave2cScienceJSONMode("nasa_apis_json", []byte(`{"code":500,"msg":"Internal Service Error"}`), nil, "https://api.nasa.gov/planetary/apod"); n500 {
		t.Fatalf("expected NASA 500 JSON to be rejected")
	}

	// 4. EPA Envirofacts & ECHO
	efJSON := `[{"tri_facility_id":"20001DCWTR5000O","facility_name":"DC WATER BLUE PLAINS","city_name":"WASHINGTON","state_abbr":"DC","zip_code":"20032","pref_latitude":38.817,"pref_longitude":-77.018}]`
	if eRaw, eOK := FormatWave2cScienceJSONMode("epa_envirofacts_json", []byte(efJSON), nil, "https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON"); !eOK || !strings.Contains(eRaw, "DC WATER BLUE PLAINS") {
		t.Fatalf("epa_envirofacts_json failed: ok=%v raw=%s", eOK, eRaw)
	}
	if _, eErr := FormatWave2cScienceJSONMode("epa_envirofacts_json", []byte(`{"Results":{"Error":{"ErrorMessage":"Invalid ID"}}}`), nil, "https://echodata.epa.gov/echo/dfr_rest_services.get_facility_info"); eErr {
		t.Fatalf("expected EPA Results.Error to be rejected")
	}

	// 5. AirNow
	anJSON := `[{"DateObserved":"2026-11-28","HourObserved":5,"LocalTimeZone":"EST","ReportingArea":"Washington","StateCode":"DC","Latitude":38.919,"Longitude":-77.013,"ParameterName":"PM2.5","AQI":42,"Category":{"Number":1,"Name":"Good"}}]`
	if anRaw, anOK := FormatWave2cScienceJSONMode("airnow_json", []byte(anJSON), nil, "https://www.airnowapi.org/aq/observation/zipCode/current/?zipCode=20002"); !anOK || !strings.Contains(anRaw, "PM2.5") {
		t.Fatalf("airnow_json failed: ok=%v raw=%s", anOK, anRaw)
	}
	if _, anErr := FormatWave2cScienceJSONMode("airnow_json", []byte(`{"WebServiceError":[{"Message":"Request not authenticated."}]}`), nil, "https://www.airnowapi.org/aq/observation/zipCode/current/"); anErr {
		t.Fatalf("expected AirNow WebServiceError to be rejected")
	}
}

func TestWave2cScienceFemaNpsRidbTrailsOsmFormatters(t *testing.T) {
	// 1. FEMA OpenFEMA
	femaJSON := `{"metadata":{"entityname":"DisasterDeclarationsSummaries","count":1},"DisasterDeclarationsSummaries":[{"femaDeclarationString":"FM-5679-CA","disasterNumber":5679,"state":"CA","incidentType":"Fire","declarationTitle":"NORTE FIRE","declarationDate":"2026-10-16T00:00:00.000Z"}]}`
	if fRaw, fOK := FormatWave2cScienceJSONMode("fema_openfema_json", []byte(femaJSON), nil, "https://www.fema.gov/api/open/v2/DisasterDeclarationsSummaries"); !fOK || !strings.Contains(fRaw, "FM-5679-CA") {
		t.Fatalf("fema_openfema_json failed: ok=%v raw=%s", fOK, fRaw)
	}

	// 2. NPS JSON + HTML
	npsJSON := `{"total":"1","data":[{"id":"1","url":"https://www.nps.gov/yell/index.htm","fullName":"Yellowstone National Park","parkCode":"yell","designation":"National Park","states":"ID,MT,WY","latLong":"lat:44.5982, long:-110.5472","description":"World's first national park."}]}`
	if nRaw, nOK := FormatWave2cScienceJSONMode("nps_json", []byte(npsJSON), nil, "https://developer.nps.gov/api/v1/parks?parkCode=yell"); !nOK || !strings.Contains(nRaw, "Yellowstone National Park") {
		t.Fatalf("nps_json failed: ok=%v raw=%s", nOK, nRaw)
	}

	// 3. RIDB JSON + Recreation.gov HTML (empty recApp rejected, JSON-LD / rec-sr-content accepted)
	ridbJSON := `{"FacilityID":"232447","FacilityName":"Upper Pines Campground","FacilityTypeDescription":"Campground","FacilityDescription":"<p>Yosemite Valley campground.</p>","FacilityLatitude":37.737,"FacilityLongitude":-119.566,"Reservable":true}`
	if rRaw, rOK := FormatWave2cScienceJSONMode("ridb_json", []byte(ridbJSON), nil, "https://ridb.recreation.gov/api/v1/facilities/232447"); !rOK || !strings.Contains(rRaw, "Upper Pines Campground") {
		t.Fatalf("ridb_json failed: ok=%v raw=%s", rOK, rRaw)
	}
	if _, unauthOK := FormatWave2cScienceJSONMode("ridb_json", []byte(`{"error":"Unauthorized Access"}`), nil, "https://ridb.recreation.gov/api/v1/facilities/232447"); unauthOK {
		t.Fatalf("expected RIDB Unauthorized Access to be rejected")
	}
	if _, spaOK := RunWave2cScienceHTMLMode("recreation_gov_html", `<!doctype html><html><head><title>Recreation.gov</title></head><body><div id="recApp"></div><script src="/bundle.js"></script></body></html>`, "https://www.recreation.gov/camping/campgrounds/232447"); spaOK {
		t.Fatalf("expected empty recApp SPA shell to be rejected")
	}
	recSSR := `<!doctype html><html><head><title>Upper Pines Campground</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Campground","name":"Upper Pines Campground","description":"Located in Yosemite Valley.","geo":{"latitude":37.737,"longitude":-119.566},"makesOffer":{"price":"36.00","priceCurrency":"USD"}}</script></head><body><div id="recApp"></div><div id="rec-sr-content"><h1>Upper Pines Campground</h1><p>Reserve campsites in Yosemite Valley.</p></div></body></html>`
	recRaw, recOK := RunWave2cScienceHTMLMode("recreation_gov_html", recSSR, "https://www.recreation.gov/camping/campgrounds/232447")
	if !recOK {
		t.Fatalf("recreation_gov_html SSR+JSON-LD failed")
	}
	recRes := wave2cScienceDecodeHTMLResult(t, recRaw)
	if recRes.ExtractorID != "recreation-gov-ridb" || !strings.Contains(recRes.Markdown, "Upper Pines Campground") || !strings.Contains(recRes.Markdown, "36.00 USD") {
		t.Fatalf("recreation_gov_html unexpected output: %+v", recRes)
	}

	// 4. USFS/BLM Trails (feature query + layer metadata + ArcGIS error 404 reject)
	trailsQuery := `{"features":[{"attributes":{"trail_name":"PACIFIC CREST TRAIL","trail_no":"2000","trail_type":"TERRA","admin_org":"0516","segment_length":2.45}}]}`
	if tRaw, tOK := FormatWave2cScienceJSONMode("usfs_blm_trails_json", []byte(trailsQuery), nil, "https://apps.fs.usda.gov/arcx/rest/services/EDW/EDW_TrailNFSPublish_01/MapServer/0/query"); !tOK || !strings.Contains(tRaw, "PACIFIC CREST TRAIL") {
		t.Fatalf("usfs_blm_trails_json query failed: ok=%v raw=%s", tOK, tRaw)
	}
	if _, tErr := FormatWave2cScienceJSONMode("usfs_blm_trails_json", []byte(`{"error":{"code":404,"message":"Service not found"}}`), nil, "https://apps.fs.usda.gov/arcx/rest/services/EDW/EDW_TrailNFS_01/MapServer/0"); tErr {
		t.Fatalf("expected ArcGIS error 404 to be rejected")
	}

	// 5. OpenStreetMap Nominatim & Overpass (+ 502 busy reject)
	overpassJSON := `{"version":0.6,"elements":[{"type":"node","id":358777768,"lat":37.7456,"lon":-119.5936,"tags":{"name":"Yosemite Valley","tourism":"attraction"}}]}`
	if oRaw, oOK := FormatWave2cScienceJSONMode("openstreetmap_json", []byte(overpassJSON), nil, "https://overpass-api.de/api/interpreter"); !oOK || !strings.Contains(oRaw, "Yosemite Valley") {
		t.Fatalf("openstreetmap_json Overpass failed: ok=%v raw=%s", oOK, oRaw)
	}
	if _, busyOK := RunWave2cScienceHTMLMode("openstreetmap_html", `<html><head><title>502 Bad Gateway</title></head><body><p>All query workers are busy.</p></body></html>`, "https://www.openstreetmap.org/node/358777768"); busyOK {
		t.Fatalf("expected 502 All query workers are busy to be rejected")
	}
}

func TestWave2cScienceManifestsParseAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"weather-gov",
		"noaa-ncei-cdo",
		"noaa-tides-currents",
		"usgs-water",
		"usgs-earthquakes",
		"nasa-apis",
		"epa-envirofacts-echo",
		"airnow",
		"fema-openfema",
		"nps",
		"recreation-gov-ridb",
		"usfs-blm-trails",
		"openstreetmap",
	}
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("failed reading %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml) failed: %v", slug, err)
		}
		if m.ID != slug {
			t.Fatalf("%s.yaml ID=%q, want %q", slug, m.ID, slug)
		}

		switch slug {
		case "weather-gov":
			if m.UserAgentProfile != "weather-gov" || !m.StrictRobots {
				t.Fatalf("weather-gov must set user_agent_profile=weather-gov and strict_robots=true")
			}
		case "openstreetmap":
			if m.UserAgentProfile != "openstreetmap" || m.MinIntervalMs < 1000 || !m.StrictRobots {
				t.Fatalf("openstreetmap must set user_agent_profile=openstreetmap, min_interval_ms>=1000, strict_robots=true")
			}
		case "epa-envirofacts-echo":
			if !m.StrictRobots || m.MinIntervalMs < 10000 || !strings.Contains(m.ExampleURLs[0], "data.epa.gov") {
				t.Fatalf("epa-envirofacts-echo policy/exampleUrls mismatch: %+v", m)
			}
		case "fema-openfema":
			if !m.StrictRobots || m.MinIntervalMs < 15000 {
				t.Fatalf("fema-openfema must set strict_robots=true and min_interval_ms>=15000")
			}
		case "recreation-gov-ridb":
			if !m.StrictRobots || m.MinIntervalMs < 10000 {
				t.Fatalf("recreation-gov-ridb must set strict_robots=true and min_interval_ms>=10000")
			}
		case "nasa-apis":
			for _, ex := range m.ExampleURLs {
				if strings.HasSuffix(ex, "/planetary/apod") {
					t.Fatalf("nasa-apis must avoid undated /planetary/apod in exampleUrls: %s", ex)
				}
			}
			mKey, okKey := wave2cScienceTestResolveManifest(t, m, "https://api.nasa.gov/neo/rest/v1/feed/today?detailed=false")
			mPub, okPub := wave2cScienceTestResolveManifest(t, m, "https://images-api.nasa.gov/search?q=apollo+11")
			if !okKey || mKey.AuthMode != "key" || !okPub || mPub.AuthMode != "pub" {
				t.Fatalf("nasa-apis authMode mismatch: key=%+v pub=%+v", mKey, mPub)
			}
		case "usgs-water":
			mRDB, okRDB := wave2cScienceTestResolveManifest(t, m, "https://waterservices.usgs.gov/nwis/site/?format=rdb&sites=01646500")
			mJSON, okJSON := wave2cScienceTestResolveManifest(t, m, "https://waterservices.usgs.gov/nwis/iv/?format=json&sites=01646500")
			if !okRDB || mRDB.Accept != "text/plain" || !okJSON || mJSON.Accept != "application/json" {
				t.Fatalf("usgs-water route mismatch: rdb=%+v json=%+v", mRDB, mJSON)
			}
			for _, ex := range m.ExampleURLs {
				if strings.Contains(ex, "/items") {
					t.Fatalf("usgs-water exampleUrls must NOT contain robots-disallowed /items: %s", ex)
				}
			}
			colJSON := `{"id":"monitoring-locations","title":"Monitoring locations","description":"Location metadata for USGS monitoring stations.","itemType":"feature","keywords":["stream","groundwater"],"links":[{"rel":"self","title":"This document as JSON","href":"https://api.waterdata.usgs.gov/ogcapi/v0/collections/monitoring-locations?f=json"}]}`
			if colRaw, colOK := FormatWave2cScienceJSONMode("usgs_water_json", []byte(colJSON), nil, "https://api.waterdata.usgs.gov/ogcapi/v0/collections/monitoring-locations?f=json"); !colOK || !strings.Contains(colRaw, "Monitoring locations") || !strings.Contains(colRaw, "monitoring-locations") {
				t.Fatalf("usgs_water_json OGC single collection failed: ok=%v raw=%s", colOK, colRaw)
			}
			colsJSON := `{"collections":[{"id":"monitoring-locations","title":"Monitoring locations","description":"USGS monitoring locations","itemType":"feature","links":[{"href":"https://api.waterdata.usgs.gov/ogcapi/v0/collections/monitoring-locations?f=json"}]}]}`
			if colsRaw, colsOK := FormatWave2cScienceJSONMode("usgs_water_json", []byte(colsJSON), nil, "https://api.waterdata.usgs.gov/ogcapi/v0/collections?f=json"); !colsOK || !strings.Contains(colsRaw, "USGS Water OGC API Collections") {
				t.Fatalf("usgs_water_json OGC collections list failed: ok=%v raw=%s", colsOK, colsRaw)
			}
		case "nps":
			mPark, okPark := wave2cScienceTestResolveManifest(t, m, "https://www.nps.gov/yell/index.htm")
			if !okPark || mPark.FetchURL != "https://developer.nps.gov/api/v1/parks?parkCode=yell&limit=5" {
				t.Fatalf("nps park twin mismatch: ok=%v match=%+v", okPark, mPark)
			}
			if mRes, okRes := wave2cScienceTestResolveManifest(t, m, "https://www.nps.gov/news/index.htm"); okRes || mRes != nil {
				t.Fatalf("nps reserved segment /news/index.htm must NOT match parkCode twin")
			}
		case "usfs-blm-trails":
			for _, d := range m.Domains {
				if strings.Contains(d, "arcgis.com") {
					t.Fatalf("usfs-blm-trails must NEVER claim arcgis.com: %s", d)
				}
			}
			mQ, okQ := wave2cScienceTestResolveManifest(t, m, "https://apps.fs.usda.gov/arcx/rest/services/EDW/EDW_TrailNFSPublish_01/MapServer/0/query")
			mL, okL := wave2cScienceTestResolveManifest(t, m, "https://gis.blm.gov/arcgis/rest/services/recreation/BLM_Natl_Recs_pts/MapServer/0")
			if !okQ || !strings.Contains(mQ.FetchURL, "f=json") || !okL || !strings.Contains(mL.FetchURL, "f=json") {
				t.Fatalf("usfs-blm-trails route mismatch: q=%+v l=%+v", mQ, mL)
			}
		}
	}
}

func TestWave2cScienceAdversarialXSSAndLatency(t *testing.T) {
	hostile := `Hostile <script>alert(1)</script> [click](javascript:alert(1))`
	xssEq := fmt.Sprintf(`{"type":"FeatureCollection","metadata":{"title":"Eq","status":200,"count":1},"features":[{"id":"us1","properties":{"mag":4.5,"place":%q,"time":1764301200000},"geometry":{"type":"Point","coordinates":[-70.0,-18.0,10.0]}}]}`, hostile)
	eqXSSMatch, okXSSMatch := ResolveDeclarativeTwin("https://earthquake.usgs.gov/earthquakes/feed/v1.0/summary/4.5_day.geojson")
	if !okXSSMatch || eqXSSMatch == nil {
		t.Fatalf("expected usgs-earthquakes twin match")
	}
	xssDoc, ok := eqXSSMatch.Format(xssEq)
	if !ok || xssDoc == nil {
		t.Fatalf("expected usgs-earthquakes DSL v2 to format sanitized hostile string")
	}
	if strings.Contains(strings.ToLower(xssDoc.Markdown), "javascript:") || strings.Contains(strings.ToLower(xssDoc.Markdown), "<script>") {
		t.Fatalf("XSS payload survived in usgs-earthquakes output: %s", xssDoc.Markdown)
	}

	unclosed50k := `<p>ok</p>` + strings.Repeat("<x", 50_000)
	unclosedComments30k := strings.Repeat("<!--", 30_000)
	for _, mode := range []string{
		"weather_gov_html",
		"noaa_ncei_html",
		"noaa_tides_html",
		"epa_echo_html",
		"airnow_html",
		"nps_html",
		"recreation_gov_html",
		"openstreetmap_html",
	} {
		if _, ok1 := RunWave2cScienceHTMLMode(mode, unclosed50k, "https://example.gov/page"); ok1 {
			t.Fatalf("%s unexpectedly extracted unclosed-pseudo-tags-50k", mode)
		}
		if _, ok2 := RunWave2cScienceHTMLMode(mode, unclosedComments30k, "https://example.gov/page"); ok2 {
			t.Fatalf("%s unexpectedly extracted unclosed-comments-30k", mode)
		}
	}
}
