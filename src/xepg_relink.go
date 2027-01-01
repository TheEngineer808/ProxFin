package src

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// relinkChannels points the database channels at the current URLs of their
// streams before the playlist is compared with the database, for providers
// that change their URLs (e.g. a new token in every download).
//
// Channels and streams are compared within one playlist and one tvg-id. A
// tvg-id names a guide channel, not a stream: playlists usually give the HD,
// FHD and SD variants of a channel the same one. So every stream is given to
// one channel at most. (All channels with a tvg-id used to get the URL of the
// last stream that had it, so all variants played the same stream.)
//
// A channel keeps the stream it has. If its URL is gone, it gets the stream
// with its tvg-name, or the only stream left if it is the only channel left.
//
// Databases in which channels already share a URL are repaired: there the
// tvg-name decides before the URL does. Of several channels for one stream the
// one the user renamed is kept, or else the oldest. The others were added by
// earlier refreshes and are removed.
func relinkChannels() {

	type group struct {
		channels []string // XEPG IDs
		streams  []string // URLs, in playlist order
	}

	var groups = make(map[string]*group)
	var streamName = make(map[string]string) // group + URL -> tvg-name
	var urlKey = func(key, url string) string { return key + "\x00" + url }

	for _, stream := range Data.Streams.Active {
		key, name, url := relinkFields(stream)
		if _, ok := streamName[urlKey(key, url)]; ok || url == "" {
			continue // listed twice
		}
		streamName[urlKey(key, url)] = name

		if groups[key] == nil {
			groups[key] = &group{}
		}
		groups[key].streams = append(groups[key].streams, url)
	}

	var inactive = make(map[string]bool, len(Data.Streams.Inactive))
	for _, stream := range Data.Streams.Inactive {
		inactive[streamField(stream, "url")] = true
	}

	for id, channel := range Data.XEPG.Channels {
		key, _, _ := relinkFields(channel)
		if g := groups[key]; g != nil {
			g.channels = append(g.channels, id)
		}
	}

	var relinked, removed int

	for key, g := range groups {

		sort.Slice(g.channels, func(i, j int) bool { return xepgIDLess(g.channels[i], g.channels[j]) })

		var streamOf = make(map[string]string, len(g.channels)) // XEPG ID -> URL
		var takenBy = make(map[string]string, len(g.streams))   // URL -> XEPG ID
		var namedOwner = make(map[string]bool)                  // URLs given out by name
		var extra = make(map[string]bool)                       // channels whose stream has another one

		var take = func(id, url string) {
			streamOf[id] = url
			takenBy[url] = id
		}

		var holders = make(map[string]int, len(g.channels))
		var merged = false
		for _, id := range g.channels {
			_, _, url := relinkFields(Data.XEPG.Channels[id])
			holders[url]++
			merged = merged || holders[url] > 1
		}

		if merged {
			sort.SliceStable(g.channels, func(i, j int) bool {
				return isRenamed(g.channels[i]) && !isRenamed(g.channels[j])
			})
		}

		var byURL = func() {
			for _, id := range g.channels {
				_, _, url := relinkFields(Data.XEPG.Channels[id])
				_, current := streamName[urlKey(key, url)]
				if _, done := streamOf[id]; !done && !extra[id] && current && takenBy[url] == "" {
					take(id, url)
				}
			}
		}

		var byName = func() {
			var free = make(map[string][]string) // tvg-name -> URLs
			for _, url := range g.streams {
				if takenBy[url] == "" {
					name := streamName[urlKey(key, url)]
					free[name] = append(free[name], url)
				}
			}
			for _, id := range g.channels {
				_, name, url := relinkFields(Data.XEPG.Channels[id])
				if _, done := streamOf[id]; done || len(free[name]) == 0 {
					continue
				}
				// The channel belongs to a stream that is filtered out now
				if !merged && inactive[url] {
					continue
				}
				// Several streams can have the same name: keep its own
				var i = max(indexOfString(url, free[name]), 0)
				namedOwner[free[name][i]] = true
				take(id, free[name][i])
				free[name] = append(free[name][:i:i], free[name][i+1:]...)
			}
		}

		if merged {
			byName()

			var names = make(map[string]bool, len(g.streams))
			for _, url := range g.streams {
				names[streamName[urlKey(key, url)]] = true
			}
			for _, id := range g.channels {
				_, name, url := relinkFields(Data.XEPG.Channels[id])
				if _, done := streamOf[id]; !done && (names[name] || namedOwner[url]) {
					extra[id] = true
				}
			}

			byURL()
		} else {
			byURL()
			byName()
		}

		// One channel whose stream is gone and one stream without a channel:
		// the provider renamed the channel and changed its URL.
		var lostChannels, freeStreams []string
		for _, id := range g.channels {
			_, _, url := relinkFields(Data.XEPG.Channels[id])
			if _, done := streamOf[id]; !done && !extra[id] && takenBy[url] == "" && !inactive[url] {
				lostChannels = append(lostChannels, id)
			}
		}
		for _, url := range g.streams {
			if takenBy[url] == "" {
				freeStreams = append(freeStreams, url)
			}
		}
		if len(lostChannels) == 1 && len(freeStreams) == 1 {
			take(lostChannels[0], freeStreams[0])
		}

		for _, id := range g.channels {
			_, _, oldURL := relinkFields(Data.XEPG.Channels[id])
			url, ok := streamOf[id]

			switch {
			case ok && url != oldURL:
				setChannelURL(id, url)
				relinked++
			case extra[id]:
				delete(Data.XEPG.Channels, id)
				removed++
			}
		}
	}

	if relinked > 0 || removed > 0 {
		showInfo(fmt.Sprintf("XEPG:Updated the URL of %d channels, removed %d channels of streams that have one already", relinked, removed))
	}
}

// relinkFields returns what relinkChannels compares of a stream or a
// database channel: playlist and tvg-id, tvg-name, and URL.
func relinkFields(stream interface{}) (key, name, url string) {

	name = streamField(stream, "tvg-name")
	if name == "" {
		name = streamField(stream, "name")
	}

	var tvgID = streamField(stream, "tvg-id")
	if tvgID == "" {
		tvgID = "\x00" + name // no tvg-id: the name identifies the channel
	}

	return streamField(stream, "_file.m3u.id") + "\x00" + tvgID, name, streamField(stream, "url")
}

// streamField returns a value of a stream or of a database channel as it is
// loaded from xepg.json.
func streamField(stream interface{}, key string) string {
	switch s := stream.(type) {
	case map[string]string:
		return s[key]
	case map[string]interface{}:
		value, _ := s[key].(string)
		return value
	}
	return ""
}

// isRenamed reports whether the user gave the channel another name.
func isRenamed(id string) bool {
	var channel = Data.XEPG.Channels[id]
	var name = streamField(channel, "x-name")
	return name != "" && name != streamField(channel, "name")
}

func setChannelURL(id, url string) {
	if channel, ok := Data.XEPG.Channels[id].(map[string]interface{}); ok {
		channel["url"] = url
	}
}

// xepgIDLess orders XEPG IDs ("x-ID.<n>") by their number, i.e. by age.
func xepgIDLess(a, b string) bool {
	numA, errA := strconv.ParseInt(strings.TrimPrefix(a, "x-ID."), 10, 64)
	numB, errB := strconv.ParseInt(strings.TrimPrefix(b, "x-ID."), 10, 64)
	if errA == nil && errB == nil && numA != numB {
		return numA < numB
	}
	return a < b
}
