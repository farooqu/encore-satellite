package cast

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
)

// Port is the TCP port Cast senders expect on a discovered receiver.
const Port = 8009

const (
	DeviceAuthNamespace = "urn:x-cast:com.google.cast.tp.deviceauth"
	ReceiverNamespace   = "urn:x-cast:com.google.cast.receiver"
	heartbeatNamespace  = "urn:x-cast:com.google.cast.tp.heartbeat"
	discoveryNamespace  = "urn:x-cast:com.google.cast.receiver.discovery"
)

const maxMessage = 64 << 10

// Server serves authenticated Cast connections until Close or ctx is done.
type Server struct {
	bundle  *Bundle
	clockMu sync.Mutex
	clock   func() time.Time
	listen  net.Listener
	inner   net.Listener
	mu      sync.Mutex
	clients map[*sender]struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	level   float64
	muted   bool
	youtube youtubeService
	app     *youtubeSession
	serial  int64
}

type sender struct {
	net.Conn
	out      chan *CastMessage
	receiver map[string]bool
	app      map[string]bool // value is whether the sender requested MDX status
}

// Listen serves bundle's device identity on port. It stops when Close is called
// or ctx ends.
func Listen(ctx context.Context, bundle *Bundle, port int, deviceID, name string) (*Server, error) {
	return listen(ctx, bundle, port, youtubeService{
		http: youtubeHTTPClient, base: "https://music.youtube.com/api/lounge/",
		api: "https://www.youtube.com/youtubei/v1/", deviceID: deviceID, name: name,
	})
}

func listen(ctx context.Context, bundle *Bundle, port int, youtube youtubeService) (*Server, error) {
	inner, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{bundle: bundle, clock: time.Now, inner: inner,
		clients: map[*sender]struct{}{}, level: 1, ctx: ctx, cancel: cancel, youtube: youtube}
	s.listen = tls.NewListener(inner, &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The recorded response signs the certificate served in the handshake, so
		// every new connection gets the identity valid at that moment.
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			identity, err := bundle.At(s.now())
			if err != nil {
				return nil, err
			}
			cert := identity.Certificate
			return &cert, nil
		},
	})
	go func() {
		for {
			conn, err := s.listen.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	go func() {
		<-ctx.Done()
		s.Close()
	}()
	return s, nil
}

// Addr is the bound address.
func (s *Server) Addr() net.Addr { return s.inner.Addr() }

// Port is the bound port.
func (s *Server) Port() int { return s.inner.Addr().(*net.TCPAddr).Port }

// Identity is the device identity served to connections opening now.
func (s *Server) Identity() (*Identity, error) { return s.bundle.At(s.now()) }

// Close stops listening and ends every open connection.
func (s *Server) Close() {
	s.inner.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
	s.stopApp()
	for c := range s.clients {
		c.Close()
	}
}

// now is the receiver's clock.
func (s *Server) now() time.Time {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	return s.clock()
}

func (s *Server) serve(conn net.Conn) {
	c := &sender{Conn: conn, out: make(chan *CastMessage, 32), receiver: map[string]bool{}, app: map[string]bool{}}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		conn.Close()
		return
	}
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		conn.Close()
		s.mu.Lock()
		delete(s.clients, c)
		close(c.out)
		s.mu.Unlock()
	}()
	go func() {
		defer conn.Close()
		for m := range c.out {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if write(conn, m) != nil {
				return
			}
		}
	}()
	for {
		// Senders keep an idle session alive with a heartbeat about every five
		// seconds.
		conn.SetReadDeadline(time.Now().Add(time.Minute))
		message, err := read(conn)
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.ctx.Err() == nil {
			for _, m := range s.handle(c, message) {
				c.send(m)
			}
		}
		s.mu.Unlock()
	}
}

func (c *sender) send(m *CastMessage) {
	select {
	case c.out <- m:
	default:
		c.Close()
	}
}

func (s *Server) handle(c *sender, message *CastMessage) []*CastMessage {
	switch message.GetNamespace() {
	case DeviceAuthNamespace:
		var challenge DeviceAuthMessage
		if proto.Unmarshal(message.GetPayloadBinary(), &challenge) != nil {
			return nil
		}
		identity, err := s.Identity()
		if err != nil {
			return nil
		}
		response, _ := proto.Marshal(s.bundle.Response(identity, &challenge))
		return []*CastMessage{reply(message, response, "")}
	case ReceiverNamespace:
		if message.GetDestinationId() == "receiver-0" {
			return s.receiver(c, message)
		}
	case heartbeatNamespace:
		if m, ok := payload(message); ok && m.Type == "PING" {
			return []*CastMessage{reply(message, nil, `{"type":"PONG"}`)}
		}
	case discoveryNamespace:
		if m, ok := payload(message); ok && m.Type == "GET_DEVICE_INFO" && message.GetDestinationId() == "receiver-0" {
			return []*CastMessage{jsonReply(message, map[string]any{
				"type": "DEVICE_INFO", "requestId": m.RequestID, "deviceId": compactID(s.youtube.deviceID),
				"friendlyName": s.youtube.name, "deviceModel": speakerModel, "deviceCapabilities": speakerCapabilities,
				"controlNotifications": 1, "deviceIconUrl": "", "receiverMetricsId": "", "wifiProximityId": "",
			})}
		}
	default:
		return s.applicationMessage(c, message)
	}
	return nil
}

type receiverMessage struct {
	Type      string          `json:"type"`
	RequestID int64           `json:"requestId"`
	AppID     json.RawMessage `json:"appId"`
	SessionID string          `json:"sessionId"`
	MediaID   int64           `json:"mediaSessionId"`
	Volume    *volumeChange   `json:"volume"`
	Time      *float64        `json:"currentTime"`
	Jump      int             `json:"jump"`
}

type volumeChange struct {
	Level *float64 `json:"level"`
	Muted *bool    `json:"muted"`
}

// payload reads the JSON request carried by a text message.
func payload(message *CastMessage) (receiverMessage, bool) {
	var m receiverMessage
	ok := message.GetPayloadType() == CastMessage_STRING &&
		json.Unmarshal([]byte(message.GetPayloadUtf8()), &m) == nil
	return m, ok
}

func (s *Server) receiver(c *sender, message *CastMessage) []*CastMessage {
	m, ok := payload(message)
	if !ok {
		return nil
	}
	switch m.Type {
	case "GET_STATUS":
		return []*CastMessage{s.receiverStatus(message, m.RequestID)}
	case "SET_VOLUME":
		s.setVolume(m.Volume)
	case "GET_APP_AVAILABILITY":
		var ids []string
		if json.Unmarshal(m.AppID, &ids) != nil || len(ids) == 0 {
			return nil
		}
		availability := map[string]string{}
		for _, id := range ids {
			availability[id] = "APP_UNAVAILABLE"
			if id == youtubeMusicApp {
				availability[id] = "APP_AVAILABLE"
			}
		}
		return []*CastMessage{jsonReply(message, map[string]any{"type": "GET_APP_AVAILABILITY",
			"requestId": m.RequestID, "availability": availability})}
	case "LAUNCH":
		var id string
		if json.Unmarshal(m.AppID, &id) != nil || id != youtubeMusicApp {
			return []*CastMessage{jsonReply(message, map[string]any{"type": "LAUNCH_ERROR", "requestId": m.RequestID,
				"reason": "Application not available"})}
		}
		if s.app == nil {
			s.startYouTube()
		}
	case "STOP":
		if s.app == nil || (m.SessionID != "" && m.SessionID != s.app.id) {
			return []*CastMessage{jsonReply(message, map[string]any{"type": "INVALID_REQUEST", "requestId": m.RequestID, "reason": "INVALID_SESSION_ID"})}
		}
		s.stopApp()
	default:
		return nil
	}
	s.broadcastReceiver(c, message.GetSourceId())
	return []*CastMessage{s.receiverStatus(message, m.RequestID)}
}

func jsonReply(message *CastMessage, body any) *CastMessage {
	encoded, _ := json.Marshal(body)
	return reply(message, nil, string(encoded))
}

type volume struct {
	Level float64 `json:"level"`
	Muted bool    `json:"muted"`
}

// read reads one length-prefixed Cast message.
func read(conn net.Conn) (*CastMessage, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(conn, prefix[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(prefix[:])
	if size == 0 || size > maxMessage {
		return nil, errors.New("Cast message length is out of range")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}
	message := new(CastMessage)
	if err := proto.Unmarshal(body, message); err != nil {
		return nil, fmt.Errorf("Cast message: %w", err)
	}
	return message, nil
}

func write(conn net.Conn, message *CastMessage) error {
	body, err := proto.Marshal(message)
	if err != nil {
		return err
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	copy(frame[4:], body)
	_, err = conn.Write(frame)
	return err
}

// reply addresses a response to the sender on the namespace its message used.
// A nil body sends text.
func reply(message *CastMessage, body []byte, text string) *CastMessage {
	version, kind := CastMessage_CASTV2_1_0, CastMessage_STRING
	m := &CastMessage{ProtocolVersion: &version, SourceId: message.DestinationId,
		DestinationId: message.SourceId, Namespace: message.Namespace, PayloadUtf8: &text}
	if body != nil {
		kind, m.PayloadUtf8, m.PayloadBinary = CastMessage_BINARY, nil, body
	}
	m.PayloadType = &kind
	return m
}
