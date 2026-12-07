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
	clients map[net.Conn]struct{}
	level   float64
	muted   bool
}

// Listen serves bundle's device identity on port. It stops when Close is called
// or ctx ends.
func Listen(ctx context.Context, bundle *Bundle, port int) (*Server, error) {
	inner, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, err
	}
	s := &Server{bundle: bundle, clock: time.Now, inner: inner,
		clients: map[net.Conn]struct{}{}, level: 1}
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
	for conn := range s.clients {
		conn.Close()
	}
}

// now is the receiver's clock.
func (s *Server) now() time.Time {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	return s.clock()
}

func (s *Server) serve(conn net.Conn) {
	s.mu.Lock()
	s.clients[conn] = struct{}{}
	s.mu.Unlock()
	defer func() {
		conn.Close()
		s.mu.Lock()
		delete(s.clients, conn)
		s.mu.Unlock()
	}()
	for {
		// Senders keep an idle session alive with a heartbeat about every five
		// seconds.
		conn.SetReadDeadline(time.Now().Add(time.Minute))
		message, err := read(conn)
		if err != nil {
			return
		}
		for _, reply := range s.handle(message) {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := write(conn, reply); err != nil {
				return
			}
		}
	}
}

// handle answers the parts of the channel every receiver serves locally.
// No application is registered yet, so a sender can authenticate and learn the
// receiver's state, but every application launch is refused.
func (s *Server) handle(message *CastMessage) []*CastMessage {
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
		return s.receiver(message)
	case heartbeatNamespace:
		if m, ok := payload(message); ok && m.Type == "PING" {
			return []*CastMessage{reply(message, nil, `{"type":"PONG"}`)}
		}
	}
	return nil
}

type receiverMessage struct {
	Type      string          `json:"type"`
	RequestID int64           `json:"requestId"`
	AppID     json.RawMessage `json:"appId"`
	Volume    *struct {
		Level *float64 `json:"level"`
		Muted *bool    `json:"muted"`
	} `json:"volume"`
}

// payload reads the JSON request carried by a text message.
func payload(message *CastMessage) (receiverMessage, bool) {
	var m receiverMessage
	ok := message.GetPayloadType() == CastMessage_STRING &&
		json.Unmarshal([]byte(message.GetPayloadUtf8()), &m) == nil
	return m, ok
}

// receiver answers the receiver namespace. Only volume is held here; it is
// reported back and no application or output follows it yet.
func (s *Server) receiver(message *CastMessage) []*CastMessage {
	m, ok := payload(message)
	if !ok {
		return nil
	}
	if m.Type == "SET_VOLUME" && m.Volume != nil {
		s.mu.Lock()
		if m.Volume.Level != nil && *m.Volume.Level >= 0 && *m.Volume.Level <= 1 {
			s.level = *m.Volume.Level
		}
		if m.Volume.Muted != nil {
			s.muted = *m.Volume.Muted
		}
		s.mu.Unlock()
	}
	switch m.Type {
	case "GET_STATUS", "SET_VOLUME":
		s.mu.Lock()
		level, muted := s.level, s.muted
		s.mu.Unlock()
		body, _ := json.Marshal(struct {
			Type      string `json:"type"`
			RequestID int64  `json:"requestId"`
			Status    status `json:"status"`
		}{"RECEIVER_STATUS", m.RequestID, status{Applications: []struct{}{}, Volume: volume{level, muted}}})
		return []*CastMessage{reply(message, nil, string(body))}
	case "GET_APP_AVAILABILITY":
		var ids []string
		if json.Unmarshal(m.AppID, &ids) != nil || len(ids) == 0 {
			return nil
		}
		availability := map[string]string{}
		for _, id := range ids {
			availability[id] = "APP_UNAVAILABLE"
		}
		body, _ := json.Marshal(map[string]any{"type": "GET_APP_AVAILABILITY",
			"requestId": m.RequestID, "availability": availability})
		return []*CastMessage{reply(message, nil, string(body))}
	case "LAUNCH":
		body, _ := json.Marshal(map[string]any{"type": "LAUNCH_ERROR", "requestId": m.RequestID,
			"reason": "Application not available"})
		return []*CastMessage{reply(message, nil, string(body))}
	}
	return nil
}

type status struct {
	Applications []struct{} `json:"applications"`
	Volume       volume     `json:"volume"`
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
