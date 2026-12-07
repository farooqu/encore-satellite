package cast

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/farooqu/encore-satellite/backends/cast/casttest"
)

func TestYouTubeMusicCastFollowsLoungeAndReportsLocalPlayback(t *testing.T) {
	const slow, playing, last, autoplay = "aaaaaaaaaa1", "bbbbbbbbbb2", "cccccccccc3", "dddddddddd4"
	commands := make(chan string, 10)
	feedback := make(chan url.Values, 64)
	resolved := make(chan struct{ id, credential string }, 4)
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pairing/generate_screen_id":
			fmt.Fprint(w, `{"screenId":"screen-id","screenIdSecret":"screen-secret"}`)
		case "/pairing/get_lounge_token_batch":
			if r.FormValue("screen_ids") != "screen-id" {
				t.Error("token requested for the wrong screen")
			}
			fmt.Fprint(w, `{"screens":[{"screenId":"other","loungeToken":"wrong"},{"screenId":"screen-id","loungeToken":"token"}]}`)
		case "/bc/bind":
			q := r.URL.Query()
			if q.Get("theme") != "m" || q.Get("loungeIdToken") != "token" || q.Get("screenIdSecret") != "screen-secret" {
				t.Error("incorrect Music Lounge identity")
			}
			switch {
			case q.Get("RID") == "1":
				frame(w, `[[0,["c","sid"]],[1,["S","gsession"]]]`)
			case q.Get("TYPE") == "terminate":
			case q.Get("RID") == "rpc":
				if q.Get("SID") != "sid" || q.Get("gsessionid") != "gsession" {
					t.Error("back channel omitted bind credentials")
				}
				w.(http.Flusher).Flush()
				seq, _ := strconv.Atoi(q.Get("AID"))
				for {
					select {
					case <-r.Context().Done():
						return
					case command := <-commands:
						seq++
						frame(w, fmt.Sprintf(`[[%d,%s]]`, seq, command))
						w.(http.Flusher).Flush()
					}
				}
			default:
				if r.ParseForm() != nil {
					t.Error("invalid feedback form")
				}
				feedback <- r.PostForm
			}
		case "/player":
			var body struct {
				VideoID string
				Context struct {
					User struct{ CredentialTransferTokens []struct{ Token string } }
				}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid player request")
			}
			var token string
			if tokens := body.Context.User.CredentialTransferTokens; len(tokens) != 0 {
				token = tokens[0].Token
			}
			resolved <- struct{ id, credential string }{body.VideoID, token}
			if body.VideoID == slow {
				<-r.Context().Done() // cancellation must not report an error for the new selection
				return
			}
			fmt.Fprintf(w, `{"playabilityStatus":{"status":"OK"},"videoDetails":{"title":"Track %s","author":"Artist","lengthSeconds":"195"},
				"streamingData":{"adaptiveFormats":[{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":999999,"url":"https://not-googlevideo.com/videoplayback"},
				{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":128000,"url":"https://r.googlevideo.com/videoplayback?id=%s"}]}}`, body.VideoID, body.VideoID)
		case "/next":
			var body struct {
				VideoID, PlaylistID string
				PlaylistIndex       int
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.VideoID != last || body.PlaylistID != "PL-test" || body.PlaylistIndex != 6 {
				t.Error("autoplay lost the selected video's playlist position")
			}
			fmt.Fprintf(w, `{"contents":{"singleColumnWatchNextResults":{"autoplay":{"autoplay":{"sets":[{"nextVideoRenderer":{
				"autoplayEndpointRenderer":{"endpoint":{"watchEndpoint":{"videoId":"%s","index":8,"watchEndpointSupportedAuthorizationTokenConfig":{
				"videoAuthorizationToken":{"credentialTransferTokens":[{"scope":"VIDEO","token":"next-token"}]}}}}}}}]}}}}}`, autoplay)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(cloud.Close)
	data, _ := casttest.Bundle(t, 1)
	bundle, err := LoadBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	y := youtubeService{http: cloud.Client(), base: cloud.URL + "/", api: cloud.URL + "/",
		deviceID: "0fa1b2c3-d4e5-f6a7-b8c9-d0e1f2a3b4c5", name: "Tablet"}
	s, err := listen(context.Background(), bundle, 0, y)
	if err != nil {
		t.Fatal(err)
	}
	s.at(0)
	t.Cleanup(s.Close)
	c := connect(t, s)
	c.SetDeadline(time.Now().Add(5 * time.Second))
	request := func(conn net.Conn, transport, ns, body string) {
		send(t, conn, textMessage("phone", transport, ns, body))
	}
	request(c, "receiver-0", connectionNamespace, `{"type":"CONNECT"}`)
	request(c, "receiver-0", discoveryNamespace, `{"type":"GET_DEVICE_INFO","requestId":1}`)
	if info := castResponse(t, c, "DEVICE_INFO", 1); info["deviceId"] != "0fa1b2c3d4e5f6a7b8c9d0e1f2a3b4c5" || info["friendlyName"] != "Tablet" {
		t.Fatalf("discovery did not match mDNS: %v", info)
	}
	request(c, "receiver-0", ReceiverNamespace, `{"type":"GET_APP_AVAILABILITY","requestId":2,"appId":["2DB7CC49","233637DE","CC1AD845"]}`)
	availability := castResponse(t, c, "GET_APP_AVAILABILITY", 2)["availability"].(map[string]any)
	if availability[youtubeMusicApp] != "APP_AVAILABLE" || availability["233637DE"] != "APP_UNAVAILABLE" || availability["CC1AD845"] != "APP_UNAVAILABLE" {
		t.Fatalf("wrong apps: %v", availability)
	}
	request(c, "receiver-0", ReceiverNamespace, `{"type":"LAUNCH","requestId":3,"appId":"2DB7CC49"}`)
	app := castResponse(t, c, "RECEIVER_STATUS", 3)["status"].(map[string]any)["applications"].([]any)[0].(map[string]any)
	transport := app["transportId"].(string)
	request(c, transport, connectionNamespace, `{"type":"CONNECT"}`)
	request(c, transport, mdxNamespace, `{"type":"getMdxSessionStatus","requestId":4}`)
	mdx := castResponse(t, c, "mdxSessionStatus", 4)["data"].(map[string]any)
	if mdx["screenId"] != "screen-id" || mdx["deviceId"] == "" {
		t.Fatalf("wrong MDX status: %v", mdx)
	}

	commands <- `["setPlaylist",{"videoId":"` + slow + `","ctt":"selection-token"}]`
	if first := receiveBy(t, resolved); first.id != slow || first.credential != "selection-token" {
		t.Fatalf("initial selection did not retain its credential: %v", first)
	}
	commands <- `["setPlaylist",{"videoIds":"` + slow + "," + playing + "," + last + `","videoId":"` + slow + `","currentIndex":"1","currentTime":"6.25","ctt":"stale-token"}]`
	if second := receiveBy(t, resolved); second.id != playing || second.credential != "" {
		t.Fatalf("queue index or credential scope was lost: %v", second)
	}
	p := waitPlayback(t, s, func(p Playback) bool { return p.URL == "https://r.googlevideo.com/videoplayback?id="+playing })
	if !p.Playing || p.PositionMS != 6250 || p.Title != "Track "+playing {
		t.Fatalf("wrong decoder input: %+v", p)
	}
	s.ReportPlayback(p.Generation, p.Seek, "PLAYING", 7412)
	request(c, transport, mediaNamespace, `{"type":"GET_STATUS","requestId":5}`)
	state := castResponse(t, c, "MEDIA_STATUS", 5)["status"].([]any)[0].(map[string]any)
	if state["playerState"] != "PLAYING" || state["currentTime"] != 7.412 {
		t.Fatalf("Cast did not report decoder state: %v", state)
	}
	commands <- `["pause",{}]`
	waitPlayback(t, s, func(p Playback) bool { return !p.Playing && p.URL != "" })
	s.ReportPlayback(p.Generation, p.Seek, "PAUSED", 7512)
	commands <- `["seekTo",{"newTime":"13.5"}]`
	waitPlayback(t, s, func(p Playback) bool { return p.Seek != 0 && p.PositionMS == 13500 })
	commands <- `["play",{}]`
	waitPlayback(t, s, func(p Playback) bool { return p.Playing })

	request(c, "receiver-0", ReceiverNamespace, `{"type":"SET_VOLUME","requestId":6,"volume":{"level":0.63}}`)
	castResponse(t, c, "RECEIVER_STATUS", 6)
	awaitLoungeVolume(t, feedback, "63")
	c.Close()
	// A TCP disconnect is not a stop. A new socket can reattach to the same screen.
	other := connect(t, s)
	other.SetDeadline(time.Now().Add(5 * time.Second))
	request(other, "receiver-0", ReceiverNamespace, `{"type":"LAUNCH","requestId":7,"appId":"2DB7CC49"}`)
	reopened := castResponse(t, other, "RECEIVER_STATUS", 7)["status"].(map[string]any)["applications"].([]any)[0].(map[string]any)
	if reopened["transportId"] != transport || !s.Playback().Playing {
		t.Fatal("returning sender replaced the active session")
	}
	request(other, transport, connectionNamespace, `{"type":"CONNECT"}`)
	request(other, transport, mdxNamespace, `{"type":"getMdxSessionStatus","requestId":8}`)
	if rejoined := castResponse(t, other, "mdxSessionStatus", 8)["data"].(map[string]any); rejoined["screenId"] != mdx["screenId"] {
		t.Fatalf("returning sender received a new screen: %v", rejoined)
	}
	commands <- `["getVolume",{}]`
	awaitLoungeVolume(t, feedback, "63")
	if got := s.Playback().Volume; got != 0.63 {
		t.Fatalf("feedback overrode volume: %v", got)
	}

	commands <- `["next",{}]`
	if third := receiveBy(t, resolved); third.id != last || third.credential != "" {
		t.Fatalf("skip selected the wrong item: %v", third)
	}
	next := waitPlayback(t, s, func(p Playback) bool { return p.URL == "https://r.googlevideo.com/videoplayback?id="+last })
	s.ReportPlayback(p.Generation, p.Seek, "ENDED", 195000)
	if got := s.Playback(); got != next {
		t.Fatalf("obsolete decoder completion replaced the track: %+v", got)
	}
	commands <- `["setPlaylist",{"videoId":"` + last + `","listId":"PL-test","currentIndex":6}]`
	if playing := receiveBy(t, resolved); playing.id != last {
		t.Fatalf("wrong selection: %v", playing)
	}
	p = waitPlayback(t, s, func(p Playback) bool { return p.Generation != next.Generation && p.URL != "" })
	s.ReportPlayback(p.Generation, p.Seek, "ENDED", 195000)
	if auto := receiveBy(t, resolved); auto.id != autoplay || auto.credential != "next-token" {
		t.Fatalf("autoplay lost the MDX selection: %v", auto)
	}
	waitPlayback(t, s, func(p Playback) bool { return p.URL == "https://r.googlevideo.com/videoplayback?id="+autoplay })
	request(other, "receiver-0", ReceiverNamespace, `{"type":"STOP","requestId":9,"sessionId":"`+transport+`"}`)
	if status := castResponse(t, other, "RECEIVER_STATUS", 9)["status"].(map[string]any); len(status["applications"].([]any)) != 0 || s.Playback().URL != "" {
		t.Fatalf("stopped session still had output: %v", status)
	}
}

func frame(w http.ResponseWriter, value string) { fmt.Fprintf(w, "%d\n%s", len(value), value) }

func castResponse(t *testing.T, c net.Conn, kind string, request int) map[string]any {
	t.Helper()
	for {
		var value map[string]any
		if err := json.Unmarshal([]byte(receive(t, c).GetPayloadUtf8()), &value); err != nil {
			t.Fatal(err)
		}
		if value["type"] == kind && value["requestId"] == float64(request) {
			return value
		}
	}
}

func receiveBy[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for YouTube request")
		var zero T
		return zero
	}
}

func awaitLoungeVolume(t *testing.T, ch <-chan url.Values, want string) {
	t.Helper()
	for {
		form := receiveBy(t, ch)
		count, _ := strconv.Atoi(form.Get("count"))
		for i := range count {
			prefix := fmt.Sprintf("req%d_", i)
			if form.Get(prefix+"_sc") == "onVolumeChanged" && form.Get(prefix+"volume") == want {
				return
			}
		}
	}
}

func waitPlayback(t *testing.T, s *Server, test func(Playback) bool) Playback {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if p := s.Playback(); test(p) {
			return p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("unexpected playback intent: %+v", s.Playback())
	return Playback{}
}
