package cast

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"
)

const (
	youtubeMusicApp     = "2DB7CC49"
	connectionNamespace = "urn:x-cast:com.google.cast.tp.connection"
	mdxNamespace        = "urn:x-cast:com.google.youtube.mdx"
	mediaNamespace      = "urn:x-cast:com.google.cast.media"
	customNamespace     = "urn:x-cast:com.google.cast.customdata"
)

// Receiver and application state are serialized by Server.mu. Cloud requests
// never run under it. In particular a Cast socket is not the playback lifetime.
func (s *Server) startYouTube() {
	ctx, cancel := context.WithCancel(s.ctx)
	a := &youtubeSession{id: randomID(), ctx: ctx, cancel: cancel, ready: make(chan struct{}),
		feedback: make(chan struct{}, 1), index: -1, state: "IDLE"}
	s.app = a
	go s.runLounge(a)
}

func (s *Server) stopApp() {
	if s.app == nil {
		return
	}
	s.app.cancel()
	s.app = nil
	for c := range s.clients {
		clear(c.app)
	}
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (s *Server) receiverStatus(message *CastMessage, requestID int64) *CastMessage {
	apps := []any{}
	if a := s.app; a != nil {
		connected := false
		for c := range s.clients {
			connected = connected || len(c.app) != 0
		}
		apps = append(apps, map[string]any{
			"appId": youtubeMusicApp, "universalAppId": youtubeMusicApp,
			"sessionId": a.id, "transportId": a.id, "appType": "WEB",
			"displayName": "YouTube Music", "statusText": "YouTube Music",
			"isIdleScreen": false, "launchedFromCloud": false, "senderConnected": connected,
			"namespaces": []map[string]string{{"name": mdxNamespace}, {"name": mediaNamespace}, {"name": customNamespace}},
		})
	}
	type receiverState struct {
		Applications []any  `json:"applications"`
		Volume       volume `json:"volume"`
	}
	return jsonReply(message, struct {
		Type      string        `json:"type"`
		RequestID int64         `json:"requestId"`
		Status    receiverState `json:"status"`
	}{"RECEIVER_STATUS", requestID, receiverState{apps, volume{s.level, s.muted}}})
}

func (s *Server) broadcastReceiver(except *sender, source string) {
	for c := range s.clients {
		for id := range c.receiver {
			if c != except || id != source {
				c.send(s.receiverStatus(address(id, "receiver-0", ReceiverNamespace), 0))
			}
		}
	}
}

func address(to, from, namespace string) *CastMessage {
	return &CastMessage{SourceId: &to, DestinationId: &from, Namespace: &namespace}
}

func (s *Server) applicationMessage(c *sender, message *CastMessage) []*CastMessage {
	m, ok := payload(message)
	if !ok {
		return nil
	}
	source, destination := message.GetSourceId(), message.GetDestinationId()
	a := s.app
	if message.GetNamespace() == connectionNamespace {
		switch {
		case destination == "receiver-0":
			if m.Type == "CONNECT" {
				c.receiver[source] = true
			} else if m.Type == "CLOSE" {
				delete(c.receiver, source)
			}
		case a != nil && destination == a.id:
			if _, joined := c.app[source]; m.Type == "CONNECT" && !joined {
				c.app[source] = false
				// Some mobile senders wait for unsolicited status at CONNECT.
				go s.sendMDX(a, c, message, 0, true)
			} else if m.Type == "CLOSE" {
				delete(c.app, source)
			}
		}
		return nil
	}
	_, joined := c.app[source]
	if !joined || a == nil || destination != a.id {
		return nil
	}
	switch message.GetNamespace() {
	case mdxNamespace:
		if m.Type == "getMdxSessionStatus" {
			c.app[source] = true
			go s.sendMDX(a, c, message, m.RequestID, false)
		}
	case mediaNamespace:
		if m.Type == "GET_STATUS" {
			return []*CastMessage{s.mediaStatus(message, m.RequestID)}
		}
		if m.Type == "QUEUE_GET_ITEM_IDS" {
			ids := make([]int, len(a.queue))
			for i := range ids {
				ids[i] = a.queueBase + i + 1
			}
			return []*CastMessage{jsonReply(message, map[string]any{
				"type": "QUEUE_ITEM_IDS", "requestId": m.RequestID, "mediaSessionId": a.output.Generation, "itemIds": ids})}
		}
		if m.MediaID != 0 && m.MediaID != a.output.Generation {
			return []*CastMessage{jsonReply(message, map[string]any{"type": "INVALID_PLAYER_STATE", "requestId": m.RequestID})}
		}
		switch m.Type {
		case "PLAY", "PAUSE", "STOP":
			s.control(a, m.Type)
		case "SEEK":
			if m.Time != nil {
				s.seek(a, *m.Time)
			}
		case "QUEUE_UPDATE":
			if m.Jump > 0 {
				s.navigate(a, 1, false)
			} else if m.Jump < 0 {
				s.navigate(a, -1, false)
			}
		case "SET_VOLUME":
			s.setVolume(m.Volume)
			s.broadcastReceiver(nil, "")
		default:
			return []*CastMessage{jsonReply(message, map[string]any{"type": "INVALID_REQUEST", "requestId": m.RequestID})}
		}
		return []*CastMessage{s.mediaStatus(message, m.RequestID)}
	}
	return nil
}

func (s *Server) sendMDX(a *youtubeSession, c *sender, message *CastMessage, requestID int64, fallback bool) {
	if fallback {
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-a.ctx.Done():
			return
		}
	}
	select {
	case <-a.ready:
	case <-a.ctx.Done():
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	requested, joined := c.app[message.GetSourceId()]
	if _, live := s.clients[c]; !live || s.app != a || !joined || (fallback && requested) {
		return
	}
	body := map[string]any{"type": "mdxSessionStatus", "data": map[string]string{"screenId": a.screenID, "deviceId": a.id}}
	if !fallback {
		body["requestId"] = requestID
	}
	c.send(jsonReply(address(message.GetSourceId(), a.id, mdxNamespace), body))
}

func (s *Server) setVolume(change *volumeChange) {
	if change == nil {
		return
	}
	if change.Level != nil && *change.Level >= 0 && *change.Level <= 1 {
		s.level = *change.Level
	}
	if change.Muted != nil {
		s.muted = *change.Muted
	}
	if a := s.app; a != nil {
		a.dirty(loungeVolume)
		s.broadcastMedia(a)
	}
}

func (s *Server) mediaStatus(message *CastMessage, requestID int64) *CastMessage {
	status := []any{}
	if a := s.app; a != nil && a.output.Generation != 0 {
		m := map[string]any{
			"mediaSessionId": a.output.Generation, "playerState": a.state, "currentTime": a.position,
			"playbackRate": 1, "supportedMediaCommands": 1 | 2 | 4 | 8 | 16 | 64 | 128,
			"volume": volume{s.level, s.muted},
		}
		if a.item.videoID != "" {
			metadata := map[string]any{"metadataType": 3, "title": a.output.Title, "artist": a.output.Artist}
			m["media"] = map[string]any{"contentId": a.item.videoID, "contentType": "audio/mp4", "streamType": "BUFFERED",
				"duration": a.duration, "metadata": metadata}
			m["currentItemId"] = a.index + 1
		}
		if a.idleReason != "" {
			m["idleReason"] = a.idleReason
		}
		status = append(status, m)
	}
	return jsonReply(message, map[string]any{"type": "MEDIA_STATUS", "requestId": requestID, "status": status})
}

func (s *Server) broadcastMedia(a *youtubeSession) {
	for c := range s.clients {
		for id := range c.app {
			c.send(s.mediaStatus(address(id, a.id, mediaNamespace), 0))
		}
	}
}

func seconds(value float64) string { return strconv.FormatFloat(value, 'f', 3, 64) }
