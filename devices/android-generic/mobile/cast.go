package mobile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/farooqu/encore-satellite/backends/cast"
)

// CastAdvertisement is the DNS-SD record of the running Cast receiver. The host
// registers it under _googlecast._tcp and registers it again once Expires passes.
type CastAdvertisement struct {
	Instance   string
	Port       int
	attributes []CastTXT
	// Expires is when the advertised certificate identity ends, in Unix seconds.
	Expires int64
}

// CastTXT is one advertised key and value.
type CastTXT struct{ Key, Value string }

// AttributeCount and Attribute expose the records to gomobile, which cannot
// bind slices of structs.
func (a *CastAdvertisement) AttributeCount() int { return len(a.attributes) }

func (a *CastAdvertisement) Attribute(index int) *CastTXT {
	if index < 0 || index >= len(a.attributes) {
		return nil
	}
	return &a.attributes[index]
}

// castReceiverPort is the port the receiver binds; tests choose a free one.
var castReceiverPort = cast.Port

// PrepareCastReceiver loads and checks the authorization bundle at path so
// that starting the receiver on the host's main thread only has to bind its port.
func (r *Runtime) PrepareCastReceiver(path string) error {
	_, err := r.castBundle(path)
	return err
}

// castBundle is the bundle at path, reusing the prepared one while the file is unchanged.
func (r *Runtime) castBundle(path string) (*cast.Bundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	r.mu.Lock()
	bundle, prepared := r.preparedCast, r.preparedCastSum == sum
	r.mu.Unlock()
	if prepared {
		return bundle, nil
	}
	if bundle, err = cast.LoadBundle(data); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.preparedCast, r.preparedCastSum = bundle, sum
	r.mu.Unlock()
	return bundle, nil
}

// StartCastReceiver serves the Cast channel with the authorization bundle at
// path. It ends when the runtime stops or StopCastReceiver is called.
func (r *Runtime) StartCastReceiver(path string) error {
	bundle, err := r.castBundle(path)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil {
		return errors.New("Cast receiver needs a running runtime")
	}
	if r.cast != nil {
		return errors.New("Cast receiver is already running")
	}
	server, err := cast.Listen(r.running, bundle, castReceiverPort, castID(r.mac), r.ESPHomeFriendlyName())
	if err != nil {
		return err
	}
	r.cast = server
	return nil
}

// StopCastReceiver stops serving Cast connections.
func (r *Runtime) StopCastReceiver() {
	r.mu.Lock()
	server := r.cast
	r.cast = nil
	r.mu.Unlock()
	if server != nil {
		server.Close()
	}
}

// CastPlayback returns the latest local decoder intent, not the sender's private session data.
func (r *Runtime) CastPlayback() string {
	s := r.castServer()
	if s == nil {
		return "{}"
	}
	b, _ := json.Marshal(s.Playback())
	return string(b)
}

func (r *Runtime) ReportCastPlayback(generation, seek int64, state string, positionMS int64) {
	if s := r.castServer(); s != nil {
		s.ReportPlayback(generation, seek, state, positionMS)
	}
}

func (r *Runtime) ControlCastPlayback(command string) {
	if s := r.castServer(); s != nil {
		s.ControlPlayback(command)
	}
}

func (r *Runtime) castServer() *cast.Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cast
}

// CastReceiverAdvertisement describes the running receiver to senders by name.
// It fails when the bundle has no identity for the current time.
func (r *Runtime) CastReceiverAdvertisement(name string) (*CastAdvertisement, error) {
	r.mu.Lock()
	server, mac := r.cast, r.mac
	r.mu.Unlock()
	if server == nil {
		return nil, errors.New("Cast receiver is not running")
	}
	identity, err := server.Identity()
	if err != nil {
		return nil, err
	}
	id := castID(mac)
	record := cast.Advertise(name, id, server.Port(), identity.Digest())
	return &CastAdvertisement{Instance: record.Instance, Port: record.Port,
		attributes: castTXT(record.TXT), Expires: identity.End().Unix()}, nil
}

func castTXT(records []cast.TXTRecord) []CastTXT {
	txt := make([]CastTXT, len(records))
	for i, r := range records {
		txt[i] = CastTXT{r.Key, r.Value}
	}
	return txt
}

// Addr is the loopback address that accepts the advertised port's connections.
func (a *CastAdvertisement) Addr() string { return fmt.Sprintf("127.0.0.1:%d", a.Port) }

// castID is the stable Cast device id derived from the unit's ESPHome identity.
func castID(mac string) string {
	sum := sha256.Sum256([]byte("Encore Cast " + mac))
	digits := hex.EncodeToString(sum[:16])
	return fmt.Sprintf("%s-%s-%s-%s-%s", digits[:8], digits[8:12], digits[12:16], digits[16:20], digits[20:])
}
