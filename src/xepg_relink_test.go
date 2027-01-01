package src

import (
	"fmt"
	"reflect"
	"testing"
)

type relinkStream struct{ file, tvgID, name, url string }

func relinkStreams(streams ...relinkStream) (out []interface{}) {
	for _, s := range streams {
		if s.file == "" {
			s.file = "M1"
		}
		out = append(out, map[string]string{
			"_file.m3u.id": s.file, "_file.m3u.name": s.file, "_file.m3u.path": "/tmp/" + s.file + ".m3u",
			"group-title": "Sports", "name": s.name, "tvg-name": s.name, "tvg-id": s.tvgID, "url": s.url,
			"_uuid.key": "tvg-name", "_uuid.value": s.name, "_values": s.name, "liveEvent": "false",
		})
	}
	return
}

func setupRelink(t *testing.T) {
	setupXEPGDatabase(t)
	Data.Streams.Inactive = nil
	Settings.Files.M3U = map[string]interface{}{"M1": map[string]interface{}{}, "M2": map[string]interface{}{}}
	if err := saveSettings(Settings); err != nil {
		t.Fatal(err)
	}
}

// refreshXEPG updates the database as a playlist refresh does.
func refreshXEPG(t *testing.T) {
	t.Helper()
	if err := createXEPGDatabase(); err != nil {
		t.Fatal(err)
	}
	cleanupXEPG()
}

// editXEPG changes channels in the database, as the mapping editor does.
func editXEPG(t *testing.T, edit func(id string, channel map[string]interface{})) {
	t.Helper()
	db, err := loadJSONFileToMap(System.File.XEPG)
	if err != nil {
		t.Fatal(err)
	}
	for id, v := range db {
		edit(id, v.(map[string]interface{}))
	}
	if err := saveMapToJSONFile(System.File.XEPG, db); err != nil {
		t.Fatal(err)
	}
}

// customize gives every channel a number and name of the user.
func customize(t *testing.T, active bool) {
	editXEPG(t, func(id string, channel map[string]interface{}) {
		channel["x-name"] = "My " + channel["name"].(string)
		channel["x-channelID"] = "5" + id[len("x-ID."):]
		channel["x-active"] = active
	})
}

// wantXEPG compares the database: XEPG ID -> "number name URL".
func wantXEPG(t *testing.T, when string, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for id, ch := range xepgDatabase(t) {
		got[id] = fmt.Sprintf("%s %s %s", ch.XChannelID, ch.XName, ch.URL)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %v\nwant %v", when, got, want)
	}
}

// The variants of a channel usually share a tvg-id. A refresh of the
// unchanged playlist gave all of them the URL of the last one and added new
// channels for the others.
func TestRefreshKeepsVariantsWithTheSameTvgID(t *testing.T) {
	for name, streams := range map[string][]relinkStream{
		"different names": {{tvgID: "espn.us", name: "ESPN HD", url: "http://p/hd"}, {tvgID: "espn.us", name: "ESPN FHD", url: "http://p/fhd"}, {tvgID: "espn.us", name: "ESPN SD", url: "http://p/sd"}},
		"same name":       {{tvgID: "espn.us", name: "ESPN", url: "http://p/hd"}, {tvgID: "espn.us", name: "ESPN", url: "http://p/fhd"}, {tvgID: "espn.us", name: "ESPN", url: "http://p/sd"}},
	} {
		for _, active := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/active=%v", name, active), func(t *testing.T) {
				setupRelink(t)
				Data.Streams.Active = relinkStreams(streams...)
				refreshXEPG(t)
				customize(t, active)

				want := map[string]string{}
				for i, s := range streams {
					want[fmt.Sprintf("x-ID.%d", i)] = fmt.Sprintf("5%d My %s %s", i, s.name, s.url)
				}
				for run := 1; run <= 3; run++ {
					refreshXEPG(t)
					wantXEPG(t, fmt.Sprintf("refresh %d", run), want)
				}
			})
		}
	}
}

// Providers that put a token into their URLs change all of them at once.
func TestRefreshFollowsChangedURLs(t *testing.T) {
	streams := func(token string) []interface{} {
		return relinkStreams(
			relinkStream{tvgID: "espn.us", name: "ESPN HD", url: "http://p/hd?" + token},
			relinkStream{tvgID: "espn.us", name: "ESPN SD", url: "http://p/sd?" + token},
			relinkStream{tvgID: "cnn.us", name: "CNN", url: "http://p/cnn?" + token},
			relinkStream{file: "M2", tvgID: "cnn.us", name: "CNN", url: "http://q/cnn?" + token},
		)
	}
	for _, active := range []bool{true, false} {
		t.Run(fmt.Sprintf("active=%v", active), func(t *testing.T) {
			setupRelink(t)
			Data.Streams.Active = streams("1")
			refreshXEPG(t)
			customize(t, active)
			for _, token := range []string{"2", "3"} {
				Data.Streams.Active = streams(token)
				refreshXEPG(t)
				wantXEPG(t, "token "+token, map[string]string{
					"x-ID.0": "50 My ESPN HD http://p/hd?" + token,
					"x-ID.1": "51 My ESPN SD http://p/sd?" + token,
					"x-ID.2": "52 My CNN http://p/cnn?" + token,
					"x-ID.3": "53 My CNN http://q/cnn?" + token,
				})
			}
		})
	}
}

// The tvg-id still identifies a channel whose name and URL both changed, if
// no other stream or channel has it.
func TestRefreshFollowsRenamedChannel(t *testing.T) {
	setupRelink(t)
	Data.Streams.Active = relinkStreams(relinkStream{tvgID: "cnn.us", name: "CNN", url: "http://p/1"})
	refreshXEPG(t)
	customize(t, true)

	Data.Streams.Active = relinkStreams(relinkStream{tvgID: "cnn.us", name: "CNN HD", url: "http://p/2"})
	refreshXEPG(t)
	wantXEPG(t, "renamed", map[string]string{"x-ID.0": "50 My CNN http://p/2"})
}

// A new variant gets a channel of its own, and a filtered-out one does not
// hand its channel to another stream.
func TestRefreshAddsAndRemovesVariants(t *testing.T) {
	hd := relinkStream{tvgID: "espn.us", name: "ESPN HD", url: "http://p/hd"}
	sd := relinkStream{tvgID: "espn.us", name: "ESPN SD", url: "http://p/sd"}
	uhd := relinkStream{tvgID: "espn.us", name: "ESPN 4K", url: "http://p/4k"}

	setupRelink(t)
	Data.Streams.Active = relinkStreams(hd, sd)
	refreshXEPG(t)
	customize(t, true)

	Data.Streams.Active, Data.Streams.Inactive = relinkStreams(hd, uhd), relinkStreams(sd)
	refreshXEPG(t)
	db := xepgDatabase(t)
	if len(db) != 2 || db["x-ID.0"].URL != hd.url || db["x-ID.2"].URL != uhd.url || db["x-ID.2"].XName != "ESPN 4K" {
		t.Fatalf("got %+v", db)
	}
}

// Databases already damaged by the old refresh, as it leaves them: every
// variant has the URL of the last one, and later refreshes added channels.
func TestRefreshRepairsMergedChannels(t *testing.T) {
	streams := relinkStreams(
		relinkStream{tvgID: "espn.us", name: "ESPN HD", url: "http://p/hd"},
		relinkStream{tvgID: "espn.us", name: "ESPN FHD", url: "http://p/fhd"},
		relinkStream{tvgID: "espn.us", name: "ESPN SD", url: "http://p/sd"},
	)
	want := map[string]string{
		"x-ID.0": "50 My ESPN HD http://p/hd",
		"x-ID.1": "51 My ESPN FHD http://p/fhd",
		"x-ID.2": "52 My ESPN SD http://p/sd",
	}

	setupRelink(t)
	Data.Streams.Active = streams
	refreshXEPG(t)
	customize(t, true)
	editXEPG(t, func(id string, channel map[string]interface{}) { channel["url"] = "http://p/sd" })

	// two channels the old refresh added
	db, _ := loadJSONFileToMap(System.File.XEPG)
	for id, url := range map[string]string{"x-ID.4": "http://p/sd", "x-ID.5": "http://p/fhd"} {
		added := jsonToMap(mapToJSON(db["x-ID.1"]))
		added["x-epg"], added["x-name"], added["x-channelID"], added["url"] = id, "ESPN FHD", "100"+id[len("x-ID."):], url
		db[id] = added
	}
	if err := saveMapToJSONFile(System.File.XEPG, db); err != nil {
		t.Fatal(err)
	}

	for run := 1; run <= 2; run++ {
		refreshXEPG(t)
		wantXEPG(t, fmt.Sprintf("refresh %d", run), want)
	}
}

// After several refreshes with the old code a variant can be gone, with more
// than one channel for another. The channel the user renamed is kept even if
// it is not the oldest, and the missing variant is added again under its own
// name.
func TestRefreshRepairsLostVariant(t *testing.T) {
	setupRelink(t)
	Data.Streams.Active = relinkStreams(
		relinkStream{tvgID: "espn.us", name: "ESPN HD", url: "http://p/hd"},
		relinkStream{tvgID: "espn.us", name: "ESPN FHD", url: "http://p/fhd"},
		relinkStream{tvgID: "espn.us", name: "ESPN SD", url: "http://p/sd"},
	)
	refreshXEPG(t)

	db, _ := loadJSONFileToMap(System.File.XEPG)
	hd := mapToJSON(db["x-ID.0"])
	fhd := mapToJSON(db["x-ID.1"])
	var damaged = make(map[string]interface{})
	for _, c := range []struct{ id, from, name, number, url string }{
		{"x-ID.0", hd, "ESPN HD", "60", "http://p/sd"},
		{"x-ID.3", fhd, "ESPN FHD", "61", "http://p/sd"},
		{"x-ID.4", hd, "My HD", "62", "http://p/sd"},
		{"x-ID.5", fhd, "ESPN FHD", "63", "http://p/sd"},
	} {
		channel := jsonToMap(c.from)
		channel["x-epg"], channel["x-name"], channel["x-channelID"], channel["url"] = c.id, c.name, c.number, c.url
		damaged[c.id] = channel
	}
	if err := saveMapToJSONFile(System.File.XEPG, damaged); err != nil {
		t.Fatal(err)
	}

	for run := 1; run <= 2; run++ {
		refreshXEPG(t)
		got := make(map[string]string)
		db, _ := loadJSONFileToMap(System.File.XEPG)
		for _, c := range db {
			got[streamField(c, "url")] = streamField(c, "name") + ", " + streamField(c, "x-name")
		}
		want := map[string]string{
			"http://p/hd":  "ESPN HD, My HD",
			"http://p/fhd": "ESPN FHD, ESPN FHD",
			"http://p/sd":  "ESPN SD, ESPN SD",
		}
		if len(db) != 3 || !reflect.DeepEqual(got, want) {
			t.Fatalf("refresh %d: %d channels %v, want %v", run, len(db), got, want)
		}
	}
}
