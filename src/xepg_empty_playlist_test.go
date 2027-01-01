package src

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// An outage at the provider can look like a successful download of an empty
// playlist. It used to replace the local copy, and the database cleanup then
// deleted every channel with the user's changes.
func TestEmptyDownloadKeepsChannels(t *testing.T) {

	var m3uList = "#EXTM3U\n"
	var hdhrList []string
	for i := 0; i < 3; i++ {
		m3uList += fmt.Sprintf("#EXTINF:-1 tvg-id=\"c%d\" tvg-name=\"Channel %d\" group-title=\"G\",Channel %d\nhttp://p/%d\n", i, i, i, i)
		hdhrList = append(hdhrList, fmt.Sprintf(`{"GuideNumber":"%d","GuideName":"Channel %d","URL":"http://p/%d"}`, i, i, i))
	}

	for _, test := range []struct {
		name, fileType, good, empty string
	}{
		{"m3u header only", "m3u", m3uList, "#EXTM3U\n"},
		{"m3u entry without URL", "m3u", m3uList, "#EXTM3U\n#EXTINF:-1,Account expired\n"},
		{"hdhr empty list", "hdhr", "[" + strings.Join(hdhrList, ",") + "]", "[]"},
		{"hdhr null", "hdhr", "[" + strings.Join(hdhrList, ",") + "]", "null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupXEPGDatabase(t)

			var body atomic.Value
			body.Store(test.good)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(body.Load().(string)))
			}))
			defer srv.Close()

			provider := map[string]interface{}{"name": "P", "file.source": srv.URL}
			files := map[string]interface{}{"M1": provider}
			Settings.IgnoreFilters = true
			Settings.Files.M3U, Settings.Files.HDHR, Settings.Files.XMLTV = map[string]interface{}{}, map[string]interface{}{}, map[string]interface{}{}
			if test.fileType == "m3u" {
				Settings.Files.M3U = files
			} else {
				provider["file.source"] = strings.TrimPrefix(srv.URL, "http://")
				Settings.Files.HDHR = files
			}

			refresh := func() error {
				err := getProviderData(test.fileType, "")
				if e := buildDatabaseDVR(); e != nil {
					t.Fatal(e)
				}
				if e := createXEPGDatabase(); e != nil {
					t.Fatal(e)
				}
				cleanupXEPG()
				return err
			}
			numbers := func() (out string) {
				db := xepgDatabase(t)
				for i := 0; i < len(db); i++ {
					out += db[fmt.Sprintf("x-ID.%d", i)].XChannelID + " "
				}
				return
			}

			if err := refresh(); err != nil {
				t.Fatal(err)
			}
			db, _ := loadJSONFileToMap(System.File.XEPG)
			for id, c := range db {
				c.(map[string]interface{})["x-channelID"] = "5" + id[len("x-ID."):]
			}
			if err := saveMapToJSONFile(System.File.XEPG, db); err != nil {
				t.Fatal(err)
			}

			body.Store(test.empty)
			if err := refresh(); err == nil || !strings.Contains(err.Error(), "no channels") {
				t.Errorf("empty download: err = %v, want it reported", err)
			}
			if got := numbers(); got != "50 51 52 " {
				t.Errorf("after the empty download: channel numbers %q, want 50 51 52", got)
			}

			body.Store(test.good)
			if err := refresh(); err != nil {
				t.Errorf("after the outage: %v", err)
			}
			if got := numbers(); got != "50 51 52 " {
				t.Errorf("after the outage: channel numbers %q, want 50 51 52", got)
			}
		})
	}
}

// A playlist that never had channels may be empty.
func TestEmptyNewPlaylistIsAccepted(t *testing.T) {
	setupXEPGDatabase(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("#EXTM3U\n")) }))
	defer srv.Close()

	Settings.Files.M3U = map[string]interface{}{"M1": map[string]interface{}{"name": "P", "file.source": srv.URL, "new": true}}
	for i := 0; i < 2; i++ {
		if err := getProviderData("m3u", "M1"); err != nil {
			t.Fatalf("download %d: %v", i, err)
		}
	}
}
