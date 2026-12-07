package cast

import (
	"bytes"
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/farooqu/encore-satellite/backends/cast/casttest"

	"google.golang.org/protobuf/proto"
)

// serving listens with data at the receiver clock's first day.
func serving(t *testing.T, data []byte) *Server {
	t.Helper()
	bundle, err := LoadBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server, err := Listen(ctx, bundle, 0, "test-device", "Test speaker")
	if err != nil {
		t.Fatal(err)
	}
	server.at(0)
	return server
}

// at moves the receiver clock to a day of the bundle.
func (s *Server) at(day int) {
	s.clockMu.Lock()
	s.clock = func() time.Time { return casttest.Start.Add(time.Duration(day)*24*time.Hour + time.Hour) }
	s.clockMu.Unlock()
}

func textMessage(source, destination, namespace, body string) *CastMessage {
	kind, version := CastMessage_STRING, CastMessage_CASTV2_1_0
	return &CastMessage{ProtocolVersion: &version, SourceId: &source, DestinationId: &destination,
		Namespace: &namespace, PayloadType: &kind, PayloadUtf8: &body}
}

func send(t *testing.T, conn net.Conn, message *CastMessage) {
	t.Helper()
	if err := write(conn, message); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, conn net.Conn) *CastMessage {
	t.Helper()
	message, err := read(conn)
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func connect(t *testing.T, server *Server) *tls.Conn {
	t.Helper()
	conn, err := tls.Dial("tcp", server.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// authenticate performs the device-auth exchange a sender opens on a new TLS
// connection and returns the certificate the receiver presented.
func authenticate(t *testing.T, server *Server, hash HashAlgorithm, algorithm SignatureAlgorithm) ([]byte, *DeviceAuthMessage) {
	t.Helper()
	conn := connect(t, server)
	peer := conn.ConnectionState().PeerCertificates[0].Raw
	body, err := proto.Marshal(&DeviceAuthMessage{Challenge: &AuthChallenge{
		SignatureAlgorithm: &algorithm, HashAlgorithm: &hash, SenderNonce: bytes.Repeat([]byte{7}, 16)}})
	if err != nil {
		t.Fatal(err)
	}
	// Device-auth challenges are binary messages.
	kind := CastMessage_BINARY
	request := textMessage("sender-0", "receiver-0", DeviceAuthNamespace, "")
	request.PayloadType, request.PayloadUtf8, request.PayloadBinary = &kind, nil, body
	send(t, conn, request)
	reply := receive(t, conn)
	response := new(DeviceAuthMessage)
	if reply.GetNamespace() != DeviceAuthNamespace || proto.Unmarshal(reply.GetPayloadBinary(), response) != nil {
		t.Fatalf("no device-auth reply: %+v", reply)
	}
	return peer, response
}

func TestRecordedResponseSignsTheCertificateTheSenderSees(t *testing.T) {
	data, device := casttest.Bundle(t, 3)
	server := serving(t, data)
	peer, response := authenticate(t, server, HashAlgorithm_SHA256, SignatureAlgorithm_RSASSA_PKCS1v15)
	got := response.GetResponse()
	// A sender checks the response with the device key over its exact TLS peer certificate.
	sum := sha256.Sum256(peer)
	if err := rsa.VerifyPKCS1v15(&device.PublicKey, crypto.SHA256, sum[:], got.GetSignature()); err != nil {
		t.Fatal("the response does not sign the certificate the sender saw")
	}
	if !bytes.Equal(got.GetClientAuthCertificate(), server.bundle.device.Raw) || got.GetSenderNonce() != nil ||
		len(got.GetIntermediateCertificate()) != 1 || got.GetHashAlgorithm() != HashAlgorithm_SHA256 {
		t.Fatalf("unexpected response: %+v", got)
	}
	peer, response = authenticate(t, server, HashAlgorithm_SHA1, SignatureAlgorithm_RSASSA_PKCS1v15)
	h := crypto.SHA1.New()
	h.Write(peer)
	if err := rsa.VerifyPKCS1v15(&device.PublicKey, crypto.SHA1, h.Sum(nil), response.GetResponse().GetSignature()); err != nil {
		t.Fatal("the SHA-1 response does not sign the certificate the sender saw")
	}
	if _, response = authenticate(t, server, HashAlgorithm_SHA256, SignatureAlgorithm_RSASSA_PSS); response.GetError().GetErrorType() != AuthError_SIGNATURE_ALGORITHM_UNAVAILABLE {
		t.Fatal("only the recorded PKCS#1 v1.5 responses exist")
	}
}

func TestEachConnectionGetsTheIdentityValidThen(t *testing.T) {
	data, _ := casttest.Bundle(t, 3)
	server := serving(t, data)
	first, _ := authenticate(t, server, HashAlgorithm_SHA256, SignatureAlgorithm_RSASSA_PKCS1v15)
	server.at(2)
	second, _ := authenticate(t, server, HashAlgorithm_SHA256, SignatureAlgorithm_RSASSA_PKCS1v15)
	serving, err := server.identity()
	if bytes.Equal(first, second) || err != nil || !bytes.Equal(second, serving.Certificate.Certificate[0]) {
		t.Fatal("the receiver did not move on from an expired identity")
	}
	server.at(4)
	if _, err := server.identity(); !errors.Is(err, ErrNoIdentity) {
		t.Fatal("a time beyond the bundle must have no identity")
	}
	conn, err := tls.Dial("tcp", server.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err == nil {
		conn.Close()
		t.Fatal("the receiver answered without a valid identity")
	}
}

// identity is what the receiver serves at its clock.
func (s *Server) identity() (*Identity, error) {
	s.clockMu.Lock()
	clock := s.clock
	s.clockMu.Unlock()
	return s.bundle.At(clock())
}

func TestBundleRejectsResponsesThatDoNotSignTheirIdentity(t *testing.T) {
	data, _ := casttest.Bundle(t, 1)
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	signature, err := base64.StdEncoding.DecodeString(m.Certs[0].SHA256)
	if err != nil {
		t.Fatal(err)
	}
	signature[0] ^= 1
	m.Certs[0].SHA256 = base64.StdEncoding.EncodeToString(signature)
	if rejected(t, m) == false {
		t.Fatal("an edited response was accepted")
	}
	m.Certs[0].PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(casttest.Key(t))}))
	if !rejected(t, m) {
		t.Fatal("an identity whose key does not match its certificate was accepted")
	}
}

func rejected(t *testing.T, m manifest) bool {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadBundle(data)
	return err != nil
}

func TestSenderKeepsAnAuthenticatedSessionWithoutAnApplication(t *testing.T) {
	data, _ := casttest.Bundle(t, 1)
	server := serving(t, data)
	conn := connect(t, server)
	send(t, conn, textMessage("sender-0", "receiver-0", "urn:x-cast:com.google.cast.tp.connection", `{"type":"CONNECT"}`))
	send(t, conn, textMessage("sender-0", "receiver-0", "urn:x-cast:com.google.cast.tp.heartbeat", `{"type":"PING"}`))
	if reply := receive(t, conn); reply.GetPayloadUtf8() != `{"type":"PONG"}` || reply.GetSourceId() != "receiver-0" || reply.GetDestinationId() != "sender-0" {
		t.Fatalf("wrong heartbeat reply: %+v", reply)
	}
	send(t, conn, textMessage("sender-0", "receiver-0", ReceiverNamespace, `{"type":"GET_STATUS","requestId":12}`))
	if reply := receive(t, conn); reply.GetPayloadUtf8() != `{"type":"RECEIVER_STATUS","requestId":12,"status":{"applications":[],"volume":{"level":1,"muted":false}}}` {
		t.Fatalf("wrong receiver status: %s", reply.GetPayloadUtf8())
	}
	send(t, conn, textMessage("sender-0", "receiver-0", ReceiverNamespace, `{"type":"SET_VOLUME","requestId":13,"volume":{"level":0.4,"muted":true}}`))
	if reply := receive(t, conn); reply.GetPayloadUtf8() != `{"type":"RECEIVER_STATUS","requestId":13,"status":{"applications":[],"volume":{"level":0.4,"muted":true}}}` {
		t.Fatalf("volume was not applied: %s", reply.GetPayloadUtf8())
	}
	send(t, conn, textMessage("sender-0", "receiver-0", ReceiverNamespace, `{"type":"GET_APP_AVAILABILITY","requestId":14,"appId":["233637DE"]}`))
	if reply := receive(t, conn); reply.GetPayloadUtf8() != `{"availability":{"233637DE":"APP_UNAVAILABLE"},"requestId":14,"type":"GET_APP_AVAILABILITY"}` {
		t.Fatalf("wrong availability: %s", reply.GetPayloadUtf8())
	}
	send(t, conn, textMessage("sender-0", "receiver-0", ReceiverNamespace, `{"type":"LAUNCH","requestId":15,"appId":"233637DE"}`))
	if reply := receive(t, conn); reply.GetPayloadUtf8() != `{"reason":"Application not available","requestId":15,"type":"LAUNCH_ERROR"}` || reply.GetDestinationId() != "sender-0" {
		t.Fatalf("wrong launch reply: %+v", reply)
	}
}

func TestAdvertisementMatchesTheObservedSpeakerProfile(t *testing.T) {
	id := "0fa1b2c3-d4e5-f6a7-b8c9-d0e1f2a3b4c5"
	// The discovery hash covers the id as written, before its dashes are removed.
	sum := md5.Sum([]byte(id))
	ad := Advertise("Kitchen", id, 8009, "ab12")
	want := []TXTRecord{{"ve", "05"}, {"md", "Audio Speaker"}, {"fn", "Kitchen"},
		{"id", strings.ReplaceAll(id, "-", "")}, {"cd", "AB12"}, {"ca", "199428"},
		{"bs", strings.ToUpper(hex.EncodeToString(sum[:6]))}, {"st", "0"}, {"nf", "1"},
		{"ic", "/setup/icon.png"}, {"rs", ""}, {"rm", ""}}
	if ad.Instance != "encore-0fa1b2c3d4e5f6a7b8c9d0e1f2a3b4c5" || ad.Port != 8009 || !reflect.DeepEqual(ad.TXT, want) {
		t.Fatalf("unexpected advertisement: %+v", ad)
	}
}
