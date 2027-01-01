package src

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	m3u "proxfin/src/internal/m3u-parser"
)

// fileType: Welcher Dateityp soll aktualisiert werden (m3u, hdhr, xml) | fileID: Update einer bestimmten Datei (Provider ID)
func getProviderData(fileType, fileID string) (err error) {

	var fileExtension, serverFileName string
	var body = make([]byte, 0)
	var newProvider = false
	var dataMap = make(map[string]interface{})

	var saveDateFromProvider = func(fileSource, serverFileName, id string, body []byte) (err error) {

		var data = make(map[string]interface{})

		providerMutex.Lock()

		if value, ok := dataMap[id].(map[string]interface{}); ok {
			data = value
		} else {
			data["id.provider"] = id
			dataMap[id] = data
		}

		// Default keys für die Providerdaten
		var keys = []string{"name", "description", "type", providerFileKey, "file.source", "tuner", "http_proxy.ip", "http_proxy.port", "last.update", "compatibility", "counter.error", "counter.download", "provider.availability"}

		for _, key := range keys {

			if _, ok := data[key]; !ok {

				switch key {

				case "name":
					data[key] = serverFileName

				case "description":
					data[key] = ""

				case "type":
					data[key] = fileType

				case providerFileKey:
					data[key] = id + fileExtension

				case "file.source":
					data[key] = fileSource

				case "http_proxy.ip":
					data[key] = ""

				case "http_proxy.port":
					data[key] = ""

				case "last.update":
					data[key] = time.Now().Format("2006-01-02 15:04:05")

				case "tuner":
					if fileType == "m3u" || fileType == "hdhr" {
						if _, ok := data[key].(float64); !ok {
							data[key] = 1
						}
					}

				case "compatibility":
					data[key] = make(map[string]interface{})

				case "counter.download":
					data[key] = 0.0

				case "counter.error":
					data[key] = 0.0

				case "provider.availability":
					data[key] = 100
				}

			}

		}

		if _, ok := data["id.provider"]; !ok {
			data["id.provider"] = id
		}

		providerMutex.Unlock()

		// Datei extrahieren
		body, err = extractGZIP(body, fileSource)
		if err != nil {
			ShowError(err, 000)
			return
		}

		// Daten überprüfen
		showInfo("Check File:" + fileSource)

		switch fileType {

		case "m3u":
			newM3u, err := m3u.MakeInterfaceFromM3U(body)
			if err != nil {
				return err
			}
			if err = checkForEmptyPlaylist(data, fileType, len(newM3u)); err != nil {
				return err
			}

			var m3uContent strings.Builder
			m3uContent.WriteString("#EXTM3U\n")

			for _, channel := range newM3u {
				channelMap := channel.(map[string]string)

				extinf := fmt.Sprintf(`#EXTINF:-1 tvg-id="%s" tvg-name="%s" tvg-chno="%s" tvg-logo="%s" group-title="%s",%s`,
					channelMap["tvg-id"],
					channelMap["tvg-name"],
					channelMap["tvg-chno"],
					channelMap["tvg-logo"],
					channelMap["group-title"],
					channelMap["name"],
				)

				m3uContent.WriteString(extinf + "\n" + channelMap["url"] + "\n")
			}

			m3uBytes := []byte(m3uContent.String())
			body = m3uBytes

		case "hdhr":
			_, err = jsonToInterface(string(body))
			if err == nil {
				if channels, errParse := makeInteraceFromHDHR(body, "", id); errParse == nil {
					err = checkForEmptyPlaylist(data, fileType, len(channels))
				}
			}

		case "xmltv":
			err = checkXMLCompatibility(id, body)

		}

		if err != nil {
			return
		}

		var filePath = System.Folder.Data + data[providerFileKey].(string)

		err = writeByteToFile(filePath, body)

		if err == nil {
			withProviders(func() {
				downloads, _ := toFloat64(data["counter.download"])
				data["last.update"] = time.Now().Format("2006-01-02 15:04:05")
				data["counter.download"] = downloads + 1
			})
		}

		return

	}

	switch fileType {

	case "m3u":
		dataMap = Settings.Files.M3U
		fileExtension = ".m3u"

	case "hdhr":
		dataMap = Settings.Files.HDHR
		fileExtension = ".json"

	case "xmltv":
		dataMap = Settings.Files.XMLTV
		fileExtension = ".xml"

	}

	for dataID, d := range dataMap {

		var data = d.(map[string]interface{})
		var fileSource = data["file.source"].(string)
		var httpProxyIp = ""
		if data["http_proxy.ip"] != nil {
			httpProxyIp = data["http_proxy.ip"].(string)
		}
		var httpProxyPort = ""
		if data["http_proxy.port"] != nil {
			httpProxyPort = data["http_proxy.port"].(string)
		}
		var httpProxyUrl = ""
		if httpProxyIp != "" && httpProxyPort != "" {
			httpProxyUrl = fmt.Sprintf("http://%s:%s", httpProxyIp, httpProxyPort)
		}

		newProvider = false

		if _, ok := data["new"]; ok {
			newProvider = true
			withProviders(func() { delete(data, "new") })
		}

		// Wenn eine ID vorhanden ist und nicht mit der aus der Datanbank übereinstimmt, wird die Aktualisierung übersprungen (goto)
		if len(fileID) > 0 && newProvider == false {
			if dataID != fileID {
				goto Done
			}
		}

		switch fileType {

		case "hdhr":

			// Laden vom HDHomeRun Tuner
			showInfo("Tuner:" + fileSource)
			var tunerURL = "http://" + fileSource + "/lineup.json"
			serverFileName, body, err = downloadFileFromServer(tunerURL, httpProxyUrl)

		default:

			if strings.Contains(fileSource, "http://") || strings.Contains(fileSource, "https://") {

				// Laden vom Remote Server
				showInfo("Download:" + fileSource)
				serverFileName, body, err = downloadFileFromServer(fileSource, httpProxyUrl)

			} else {

				// Laden einer lokalen Datei
				showInfo("Open:" + fileSource)

				err = checkFile(fileSource)
				if err == nil {
					body, err = readByteFromFile(fileSource)
					serverFileName = getFilenameFromPath(fileSource)
				}

			}

		}

		if err == nil {

			err = saveDateFromProvider(fileSource, serverFileName, dataID, body)
			if err == nil {
				showInfo("Save File:" + fileSource + " [ID: " + dataID + "]")
			}

		}

		if err != nil {

			ShowError(err, 000)
			var downloadErr = err

			if newProvider == false {

				// Prüfen ob ältere Datei vorhanden ist
				var file = System.Folder.Data + dataID + fileExtension

				err = checkFile(file)
				if err == nil {

					if len(fileID) == 0 {
						showWarning(1011)
					}

					err = downloadErr
				}

				// Fehler Counter um 1 erhöhen
				var data = make(map[string]interface{})
				if value, ok := dataMap[dataID].(map[string]interface{}); ok {

					data = value
					withProviders(func() {
						errors, _ := toFloat64(data["counter.error"])
						downloads, _ := toFloat64(data["counter.download"])
						data["counter.error"] = errors + 1
						data["counter.download"] = downloads + 1
					})

				}

			} else {
				return downloadErr
			}

		}

		// Berechnen der Fehlerquote
		if newProvider == false {

			if value, ok := dataMap[dataID].(map[string]interface{}); ok {

				var data = value

				withProviders(func() {
					errors, _ := toFloat64(data["counter.error"])
					downloads, _ := toFloat64(data["counter.download"])
					if errors == 0 || downloads == 0 {
						data["provider.availability"] = 100
					} else {
						data["provider.availability"] = int(errors*100/downloads*-1 + 100)
					}
				})

			}

		}

		providerMutex.Lock()
		switch fileType {

		case "m3u":
			Settings.Files.M3U = dataMap

		case "hdhr":
			Settings.Files.HDHR = dataMap

		case "xmltv":
			Settings.Files.XMLTV = dataMap
			delete(Data.Cache.XMLTV, System.Folder.Data+dataID+fileExtension)

		}
		providerMutex.Unlock()

		saveSettings(Settings)

	Done:
	}

	return
}

// checkForEmptyPlaylist returns an error if a download without channels
// would replace a playlist that has some. Providers answer so during an
// outage or while an account is locked, with status 200 like any other
// download. Saving that empty playlist made the database cleanup delete every
// channel, with the user's numbers, names and mappings. The error is handled
// like a failed download: the previous playlist stays in use.
//
// A playlist without channels so far may be empty, e.g. a new one.
func checkForEmptyPlaylist(data map[string]interface{}, fileType string, channels int) error {

	if channels > 0 {
		return nil
	}

	filename, _ := data[providerFileKey].(string)
	previous, err := parsePlaylist(System.Folder.Data+filename, fileType)
	if err != nil || len(previous) == 0 {
		return nil
	}

	return fmt.Errorf("the download has no channels, keeping the previous playlist (%d channels)", len(previous))
}

// Timeouts for playlist and EPG downloads. They detect a server that does
// not answer or stops sending, without limiting how long a large file on a
// slow connection may take. (This used to reuse the "Timeout for new client
// connections" setting, read as seconds instead of milliseconds: 500 s by
// default.)
var (
	downloadConnectTimeout  = 30 * time.Second
	downloadResponseTimeout = 60 * time.Second
	downloadIdleTimeout     = 60 * time.Second
)

func downloadFileFromServer(providerURL string, proxyUrl string) (filename string, body []byte, err error) {
	_, err = url.ParseRequestURI(providerURL)
	if err != nil {
		return
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: downloadConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   downloadConnectTimeout,
		ResponseHeaderTimeout: downloadResponseTimeout,
		ForceAttemptHTTP2:     true,
	}
	defer transport.CloseIdleConnections()

	if proxyUrl != "" {
		proxyURL, err := url.Parse(proxyUrl)
		if err != nil {
			return "", nil, err
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}

	httpClient := &http.Client{Transport: transport}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", providerURL, nil)
	if err != nil {
		return
	}

	req.Header.Set("User-Agent", Settings.UserAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	resp.Header.Set("User-Agent", Settings.UserAgent)

	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("%d: %s %s", resp.StatusCode, providerURL, http.StatusText(resp.StatusCode))
		return
	}

	// Get filename from the header
	var index = strings.Index(resp.Header.Get("Content-Disposition"), "filename")

	if index > -1 {
		var headerFilename = resp.Header.Get("Content-Disposition")[index:]
		var value = strings.Split(headerFilename, `=`)
		var f = strings.Replace(value[1], `"`, "", -1)
		f = strings.Replace(f, `;`, "", -1)
		filename = f
		showInfo("Header filename:" + filename)
	} else {
		var cleanFilename = strings.SplitN(getFilenameFromPath(providerURL), "?", 2)
		filename = cleanFilename[0]
	}

	// Abort if the server stops sending data.
	idle := time.AfterFunc(downloadIdleTimeout, cancel)
	defer idle.Stop()

	body, err = io.ReadAll(&idleReader{r: resp.Body, timer: idle, timeout: downloadIdleTimeout})
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%s: no data received for %v", providerURL, downloadIdleTimeout)
		}
		return
	}

	return
}

// idleReader restarts timer whenever data arrives.
type idleReader struct {
	r       io.Reader
	timer   *time.Timer
	timeout time.Duration
}

func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.timer.Reset(ir.timeout)
	}
	return n, err
}
