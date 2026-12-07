// Package cast serves the Cast V2 channel that a sender opens before it can
// launch an application on this device.
package cast

import (
	"crypto"
	"crypto/md5"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// Bundle is imported Cast device authorization: one Google-issued device
// certificate and the device-authentication responses recorded for a series
// of short-lived TLS identities.
//
// A recorded response signs only the TLS certificate it was recorded with, so
// each identity carries that certificate's private key and validity window.
type Bundle struct {
	device  *x509.Certificate
	key     *rsa.PublicKey
	chain   [][]byte
	crl     []byte
	windows []Identity
}

// Identity is one TLS certificate and the responses recorded for it.
type Identity struct {
	// Certificate is the leaf and its matching private key. Its DER bytes are
	// part of the recorded response and must not be re-encoded.
	Certificate tls.Certificate
	sha1        []byte
	sha256      []byte
	start, end  time.Time
}

// ErrNoIdentity reports that the bundle has no identity valid at the requested time.
var ErrNoIdentity = errors.New("no Cast identity is valid at this time")

type manifest struct {
	CPU   string   `json:"cpu"`
	ICA   string   `json:"ica"`
	Certs []record `json:"certs"`
	CRL   string   `json:"crl,omitempty"`
}

type record struct {
	PublicKey  string `json:"pu"`
	PrivateKey string `json:"pr"`
	SHA1       string `json:"sig_sha1"`
	SHA256     string `json:"sig_sha256"`
}

// LoadBundleFile reads an authorization bundle from path.
func LoadBundleFile(path string) (*Bundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadBundle(data)
}

// LoadBundle reads the Cast Audio Receiver Lab's authentication bundle and
// checks every recorded response before offering any of them to a sender.
func LoadBundle(data []byte) (*Bundle, error) {
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("Cast authorization is not a bundle: %w", err)
	}
	b := &Bundle{}
	var err error
	if b.device, err = certificate(m.CPU, "cpu"); err != nil {
		return nil, err
	}
	if b.key, _ = b.device.PublicKey.(*rsa.PublicKey); b.key == nil {
		return nil, errors.New("Cast authorization cpu does not hold an RSA device identity")
	}
	for rest := []byte(m.ICA); len(rest) > 0; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil || !strings.HasSuffix(block.Type, "CERTIFICATE") {
			return nil, errors.New("Cast authorization ica is not a certificate list")
		}
		b.chain = append(b.chain, block.Bytes)
	}
	if len(b.chain) == 0 {
		return nil, errors.New("Cast authorization ica has no certificates")
	}
	if m.CRL != "" {
		if b.crl, err = base64.StdEncoding.DecodeString(m.CRL); err != nil {
			return nil, errors.New("Cast authorization crl is not base64")
		}
	}
	if len(m.Certs) == 0 {
		return nil, errors.New("Cast authorization has no identities")
	}
	for _, r := range m.Certs {
		identity, err := b.identity(r)
		if err != nil {
			return nil, err
		}
		b.windows = append(b.windows, identity)
	}
	sort.Slice(b.windows, func(i, j int) bool { return b.windows[i].start.Before(b.windows[j].start) })
	for i := 1; i < len(b.windows); i++ {
		if !b.windows[i].start.After(b.windows[i-1].start) {
			return nil, fmt.Errorf("Cast authorization repeats an identity starting %s", b.windows[i].start)
		}
	}
	return b, nil
}

func certificate(pemText, field string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil || !strings.HasSuffix(block.Type, "CERTIFICATE") {
		return nil, fmt.Errorf("Cast authorization %s is not a certificate", field)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("Cast authorization %s: %w", field, err)
	}
	return cert, nil
}

// identity loads one recorded window and proves that its key, certificate and
// responses describe the same TLS identity before it can be served.
func (b *Bundle) identity(r record) (Identity, error) {
	cert, err := certificate(r.PublicKey, "pu")
	if err != nil {
		return Identity{}, err
	}
	pair, err := tls.X509KeyPair([]byte(r.PublicKey), []byte(r.PrivateKey))
	if err != nil {
		return Identity{}, fmt.Errorf("Cast authorization identity has no matching key: %w", err)
	}
	if len(pair.Certificate) != 1 || string(pair.Certificate[0]) != string(cert.Raw) {
		return Identity{}, errors.New("Cast authorization pu must hold the identity's own certificate")
	}
	identity := Identity{Certificate: pair, start: cert.NotBefore, end: cert.NotAfter}
	if identity.sha1, err = b.response(r.SHA1, cert.Raw, crypto.SHA1); err != nil {
		return Identity{}, fmt.Errorf("Cast authorization sig_sha1 %w", err)
	}
	if identity.sha256, err = b.response(r.SHA256, cert.Raw, crypto.SHA256); err != nil {
		return Identity{}, fmt.Errorf("Cast authorization sig_sha256 %w", err)
	}
	return identity, nil
}

// response verifies a recorded signature over the DER bytes of the identity's
// TLS certificate, which is what the sender checks against this device's key.
func (b *Bundle) response(encoded string, cert []byte, hash crypto.Hash) ([]byte, error) {
	signature, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("is not base64")
	}
	h := hash.New()
	h.Write(cert)
	sum := h.Sum(nil)
	if rsa.VerifyPKCS1v15(b.key, hash, sum, signature) != nil {
		return nil, errors.New("does not sign its identity")
	}
	return signature, nil
}

// At returns the identity whose TLS certificate is valid at now.
func (b *Bundle) At(now time.Time) (*Identity, error) {
	for i := range b.windows {
		if w := &b.windows[i]; !w.start.After(now) && !w.end.Before(now) {
			return w, nil
		}
	}
	return nil, ErrNoIdentity
}

// Digest is the MD5 certificate digest that Cast discovery advertises for this
// identity.
func (i *Identity) Digest() string {
	sum := md5.Sum(i.Certificate.Certificate[0])
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// Response answers a device-authentication challenge with the response recorded
// for identity. It signs identity's TLS certificate alone and does not echo the
// challenge nonce, so a sender that binds the response to its nonce rejects it.
func (b *Bundle) Response(identity *Identity, challenge *DeviceAuthMessage) *DeviceAuthMessage {
	c := challenge.GetChallenge()
	signature := identity.sha256
	switch {
	case c.GetSignatureAlgorithm() != SignatureAlgorithm_RSASSA_PKCS1v15, c.GetHashAlgorithm() != HashAlgorithm_SHA1 && c.GetHashAlgorithm() != HashAlgorithm_SHA256:
		return &DeviceAuthMessage{Error: &AuthError{ErrorType: &unavailable}}
	case c.GetHashAlgorithm() == HashAlgorithm_SHA1:
		signature = identity.sha1
	}
	pkcs1v15, hash := SignatureAlgorithm_RSASSA_PKCS1v15, c.GetHashAlgorithm()
	return &DeviceAuthMessage{Response: &AuthResponse{
		Signature:               signature,
		ClientAuthCertificate:   b.device.Raw,
		IntermediateCertificate: b.chain,
		SignatureAlgorithm:      &pkcs1v15,
		HashAlgorithm:           &hash,
		Crl:                     b.crl,
	}}
}

var unavailable = AuthError_SIGNATURE_ALGORITHM_UNAVAILABLE

// End is when this identity's certificate stops being valid.
func (i *Identity) End() time.Time { return i.end }
