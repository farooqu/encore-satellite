package cast

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const formType = "application/x-www-form-urlencoded"

type loungeChannel struct {
	address       url.URL
	sid, gsession string
	aid           atomic.Int64
	rid, offset   int // only the feedback worker owns the outbound sequence
}

type loungeMessage struct {
	sequence int64
	name     string
	data     json.RawMessage
}

func (y youtubeService) bindLounge(ctx context.Context, deviceID string) (*loungeChannel, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var screen struct{ ScreenID, ScreenIDSecret string }
	if err := y.json(ctx, http.MethodGet, y.base+"pairing/generate_screen_id?enable_screen_id_secret_generation=true",
		loungeAgent, "", "", &screen); err != nil {
		return nil, "", err
	}
	if screen.ScreenID == "" || screen.ScreenIDSecret == "" {
		return nil, "", errors.New("YouTube Lounge omitted screen identity")
	}
	var token struct {
		Screens []struct{ ScreenID, LoungeToken string }
	}
	form := url.Values{"screen_ids": {screen.ScreenID}}
	if err := y.json(ctx, http.MethodPost, y.base+"pairing/get_lounge_token_batch", loungeAgent, formType, form.Encode(), &token); err != nil {
		return nil, "", err
	}
	var loungeToken string
	for _, t := range token.Screens {
		if t.ScreenID == screen.ScreenID {
			loungeToken = t.LoungeToken
			break
		}
	}
	if loungeToken == "" {
		return nil, "", errors.New("YouTube Lounge omitted screen token")
	}
	address, err := url.Parse(y.base + "bc/bind")
	if err != nil {
		return nil, "", errors.New("invalid YouTube Lounge endpoint")
	}
	q := url.Values{
		"device": {"LOUNGE_SCREEN"}, "id": {deviceID}, "name": {"YouTube on TV"}, "app": {"lb-v4"}, "theme": {"m"},
		"capabilities": {"dsp,dpa,mic,ntb,vsp,ads,pas,dcn,dcp,drq,sads,que,mlm"}, "cst": {"m"}, "mdxVersion": {"2"},
		"screenIdSecret": {screen.ScreenIDSecret}, "loungeIdToken": {loungeToken}, "VER": {"8"}, "v": {"2"}, "t": {"1"},
		"deviceInfo": {`{"brand":"Encore","model":"Audio Speaker","year":0,"os":"Android","osVersion":"1","chipset":"","clientName":"TVHTML5","dialAdditionalDataSupportLevel":"unsupported","mdxDialServerType":"MDX_DIAL_SERVER_TYPE_UNKNOWN"}`},
	}
	address.RawQuery = q.Encode()
	c := &loungeChannel{address: *address, rid: 1}
	q.Set("RID", "1")
	q.Set("CVER", "1")
	q.Set("TYPE", "xmlhttp")
	q.Set("zx", randomID())
	address.RawQuery = q.Encode()
	res, err := y.request(ctx, http.MethodPost, address.String(), loungeAgent, formType, "count=0")
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	err = readLounge(res.Body, func(m loungeMessage) {
		c.aid.Store(max(c.aid.Load(), m.sequence))
		switch m.name {
		case "c":
			json.Unmarshal(m.data, &c.sid)
		case "S":
			json.Unmarshal(m.data, &c.gsession)
		}
	})
	if err != nil || c.sid == "" || c.gsession == "" {
		return nil, "", errors.New("YouTube Lounge bind failed")
	}
	return c, screen.ScreenID, nil
}

func (c *loungeChannel) endpoint(rid, kind string) string {
	u := c.address
	q := u.Query()
	q.Set("RID", rid)
	q.Set("SID", c.sid)
	q.Set("AID", strconv.FormatInt(c.aid.Load(), 10))
	q.Set("gsessionid", c.gsession)
	q.Set("zx", randomID())
	if kind != "" {
		q.Set("TYPE", kind)
	}
	if rid == "rpc" {
		q.Set("CI", "1")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// BrowserChannel sends length-prefixed JSON arrays, possibly split across reads.
func readLounge(r io.Reader, receive func(loungeMessage)) error {
	b := bufio.NewReader(r)
	for {
		line, err := b.ReadSlice('\n')
		if err == io.EOF && len(strings.TrimSpace(string(line))) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		line = []byte(strings.TrimSpace(string(line)))
		if len(line) == 0 {
			continue
		}
		n, err := strconv.Atoi(string(line))
		if err != nil || n < 1 || n > 1<<20 {
			return errors.New("invalid YouTube Lounge frame size")
		}
		block := make([]byte, n)
		if _, err := io.ReadFull(b, block); err != nil {
			return err
		}
		var entries [][]json.RawMessage
		if err := json.Unmarshal(block, &entries); err != nil {
			return errors.New("invalid YouTube Lounge frame")
		}
		for _, e := range entries {
			var m loungeMessage
			var command []json.RawMessage
			if len(e) < 2 || json.Unmarshal(e[0], &m.sequence) != nil || json.Unmarshal(e[1], &command) != nil || len(command) == 0 {
				continue
			}
			json.Unmarshal(command[0], &m.name)
			if len(command) > 1 {
				m.data = command[1]
			}
			receive(m)
		}
	}
}

func (s *Server) runLounge(a *youtubeSession) {
	c, screen, err := s.youtube.bindLounge(a.ctx, a.id)
	if err == nil {
		done := make(chan struct{})
		s.mu.Lock()
		if s.app == a {
			a.screenID = screen
			close(a.ready)
		}
		s.mu.Unlock()
		go func() { defer close(done); s.sendLoungeFeedback(a, c) }()
		err = s.pollLounge(a, c)
		a.cancel()
		<-done
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if res, _ := s.youtube.request(ctx, http.MethodGet, c.endpoint(strconv.Itoa(c.rid+1), "terminate"), loungeAgent, "", ""); res != nil {
			res.Body.Close()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.app == a {
		if err != nil {
			slog.Warn("Cast YouTube Music session ended", "error", err)
		}
		s.stopApp()
		s.broadcastReceiver(nil, "")
	}
}

func (s *Server) pollLounge(a *youtubeSession, c *loungeChannel) error {
	for failures := 0; ; {
		ctx, cancel := context.WithTimeout(a.ctx, 65*time.Second)
		res, err := s.youtube.request(ctx, http.MethodGet, c.endpoint("rpc", "xmlhttp"), loungeAgent, "", "")
		if err == nil {
			err = readLounge(res.Body, func(m loungeMessage) {
				if m.sequence <= c.aid.Load() {
					return
				}
				c.aid.Store(m.sequence)
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.app == a && a.ctx.Err() == nil {
					s.loungeCommand(a, m)
				}
			})
			res.Body.Close()
		}
		timedOut := ctx.Err() == context.DeadlineExceeded
		cancel()
		if a.ctx.Err() != nil {
			return nil
		}
		if err != nil && !timedOut {
			failures++
			if failures == 3 {
				return errors.New("YouTube Lounge polling failed")
			}
		} else {
			failures = 0
		}
		// Normally a poll blocks. Pace immediate failed or empty replies.
		timer := time.NewTimer(time.Duration(failures+1) * 150 * time.Millisecond)
		select {
		case <-a.ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func (s *Server) loungeCommand(a *youtubeSession, m loungeMessage) {
	var p struct {
		VideoID, VideoIDs, ListID, Params, CTT, LoopMode, EventDetails, Devices string
		CurrentIndex, CurrentTime, NewTime                                      json.RawMessage
	}
	if len(m.data) != 0 && json.Unmarshal(m.data, &p) != nil {
		return
	}
	switch m.name {
	case "setPlaylist", "updatePlaylist":
		var event struct{ EventType, VideoID string }
		json.Unmarshal([]byte(p.EventDetails), &event)
		queue := strings.Split(p.VideoIDs, ",")
		selected := p.VideoID
		if selected == "" && event.EventType != "VIDEO_ADDED" {
			selected = event.VideoID
		}
		index, base := int(loungeNumber(p.CurrentIndex)), 0
		if p.VideoIDs == "" && selected != "" {
			queue, base = []string{selected}, index
		} else if len(p.CurrentIndex) == 0 && selected != "" {
			for i, id := range queue {
				if id == selected {
					index = i
					break
				}
			}
		}
		if p.LoopMode != "" {
			a.loop = p.LoopMode
		}
		if m.name == "updatePlaylist" || event.EventType == "VIDEO_ADDED" {
			if p.VideoIDs == "" {
				if validVideoID(event.VideoID) {
					a.queue = append(a.queue, event.VideoID)
				}
				return
			}
			for i, id := range queue {
				if id == a.item.videoID {
					a.queue, a.index, a.queueBase = queue, i, 0
					if p.ListID != "" {
						a.list = p.ListID
					}
					if p.Params != "" {
						a.params = p.Params
					}
					a.dirty(loungeNowPlaying)
					return
				}
			}
			return
		}
		slot := index - base
		if slot >= len(queue) || !validVideoID(queue[slot]) {
			return
		}
		if (selected != "" && selected != queue[slot]) || (event.VideoID != "" && event.VideoID != queue[slot]) {
			p.CTT = "" // never forward a credential for a different selection
		}
		a.queue, a.queueBase, a.list, a.params = queue, base, p.ListID, p.Params
		s.selectItem(a, youtubeItem{queue[slot], p.CTT}, index, loungeNumber(p.CurrentTime))
	case "loungeStatus":
		var devices []struct{ ID, Type string }
		if json.Unmarshal([]byte(p.Devices), &devices) == nil {
			a.remote = nil
			for _, d := range devices {
				if d.Type == "REMOTE_CONTROL" && d.ID != "" && len(a.remote) < 16 {
					a.remote = append(a.remote, d.ID)
				}
			}
		}
	case "play", "pause", "stop", "stopVideo":
		if m.name == "stopVideo" {
			m.name = "stop"
		}
		s.control(a, strings.ToUpper(m.name))
	case "seekTo":
		s.seek(a, loungeNumber(p.NewTime))
	case "next":
		s.navigate(a, 1, false)
	case "previous":
		s.navigate(a, -1, false)
	case "getNowPlaying":
		a.dirty(loungeNowPlaying | loungeLoop)
	case "getVolume":
		a.dirty(loungeVolume)
	case "getDiscoveryDeviceId":
		a.dirty(loungeDiscovery)
	case "getPlaybackSpeed":
		a.dirty(loungeSpeed)
	case "setLoopMode":
		a.loop = p.LoopMode
		a.dirty(loungeLoop)
	case "getLoopMode":
		a.dirty(loungeLoop)
	case "stopLounge", "loungeScreenDisconnected", "stopWait":
		a.cancel()
	}
}

func loungeNumber(raw json.RawMessage) float64 {
	v, err := strconv.ParseFloat(strings.Trim(string(raw), `"`), 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > maxMediaTime {
		return 0
	}
	return v
}

type loungeFeedback uint8

const (
	loungeNowPlaying loungeFeedback = 1 << iota
	loungeState
	loungeVolume
	loungeDiscovery
	loungeSpeed
	loungeLoop
)

func (a *youtubeSession) dirty(flags loungeFeedback) {
	a.pending |= flags
	select {
	case a.feedback <- struct{}{}:
	default:
	}
}

func (s *Server) sendLoungeFeedback(a *youtubeSession, c *loungeChannel) {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.feedback:
		}
		s.mu.Lock()
		if s.app != a || a.ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		flags := a.pending
		a.pending = 0
		form, count := s.loungeFeedback(a, flags, c.offset)
		s.mu.Unlock()
		if count == 0 {
			continue
		}
		c.rid++
		c.offset += count
		address, body := c.endpoint(strconv.Itoa(c.rid), ""), form.Encode()
		// Retry the identical BrowserChannel request (RID/offset included) once.
		for attempt := 0; attempt < 2 && a.ctx.Err() == nil; attempt++ {
			ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
			res, err := s.youtube.request(ctx, http.MethodPost, address, loungeAgent, formType, body)
			if err == nil {
				_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
				res.Body.Close()
			}
			cancel()
			if err == nil {
				break
			}
		}
	}
}

func (s *Server) loungeFeedback(a *youtubeSession, flags loungeFeedback, offset int) (url.Values, int) {
	form := url.Values{"ofs": {strconv.Itoa(offset)}}
	count := 0
	appendMessage := func(name string, values map[string]string) {
		prefix := "req" + strconv.Itoa(count) + "_"
		form.Set(prefix+"_sc", name)
		for k, v := range values {
			form.Set(prefix+k, v)
		}
		count++
	}
	state := map[string]string{"IDLE": "0", "PLAYING": "1", "PAUSED": "2", "BUFFERING": "3"}[a.state]
	availability := "OK"
	if a.idleReason == "ERROR" {
		state, availability = "-1", "ERROR"
	}
	fields := map[string]string{"state": state, "currentTime": seconds(a.position), "duration": seconds(a.duration),
		"loadedTime": seconds(a.position), "seekableStartTime": "0", "seekableEndTime": seconds(a.duration)}
	if flags&loungeState != 0 {
		fields["playabilityStatus"] = availability
		appendMessage("onStateChange", fields)
	}
	if flags&loungeNowPlaying != 0 {
		if a.item.videoID != "" {
			fields["videoId"], fields["currentIndex"] = a.item.videoID, strconv.Itoa(a.index)
			for k, v := range map[string]string{"listId": a.list, "params": a.params, "ctt": a.item.credential} {
				if v != "" {
					fields[k] = v
				}
			}
		}
		appendMessage("nowPlaying", fields)
	}
	if flags&loungeVolume != 0 {
		appendMessage("onVolumeChanged", map[string]string{"volume": strconv.Itoa(int(math.Round(s.level * 100))), "muted": strconv.FormatBool(s.muted)})
	}
	if flags&loungeDiscovery != 0 {
		id := strings.ToUpper(strings.ReplaceAll(s.youtube.deviceID, "-", ""))
		appendMessage("setDiscoveryDeviceId", map[string]string{"discoveryDeviceId": id, "castCloudDeviceId": id, "loungeDeviceId": a.id})
	}
	if flags&loungeSpeed != 0 {
		appendMessage("onPlaybackSpeedChanged", map[string]string{"playbackSpeed": "1"})
	}
	if flags&loungeLoop != 0 {
		mode := a.loop
		if mode == "" {
			mode = "LOOP_MODE_OFF"
		}
		appendMessage("onLoopModeChanged", map[string]string{"loopMode": mode})
	}
	form.Set("count", strconv.Itoa(count))
	return form, count
}
