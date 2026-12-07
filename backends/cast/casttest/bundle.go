// Package casttest writes Cast authorization bundles from test-owned keys.
package casttest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// Start is the first validity instant of every bundle window. Windows cover
// the time around the test run, so a receiver on the system clock has an identity.
var Start = time.Now().Add(-time.Hour).Truncate(time.Second)

type bundle struct {
	CPU   string   `json:"cpu"`
	ICA   string   `json:"ica"`
	Certs []window `json:"certs"`
}

type window struct {
	PublicKey  string `json:"pu"`
	PrivateKey string `json:"pr"`
	SHA1       string `json:"sig_sha1"`
	SHA256     string `json:"sig_sha256"`
}

// Bundle writes an authorization bundle in the Cast Audio Receiver Lab's
// format from test-owned keys: one device identity and, for each day, a TLS
// certificate valid for two days with the responses recorded for it.
func Bundle(t testing.TB, days int) ([]byte, *rsa.PrivateKey) {
	t.Helper()
	device, deviceKey := makeCert(t, nil, nil, "Encore test device", 0, 24*time.Duration(days+2)*time.Hour)
	ca, _ := makeCert(t, device, deviceKey, "Encore test intermediate", 0, 24*time.Duration(days+2)*time.Hour)
	bundle := bundle{
		CPU: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: device.Raw})),
		ICA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})),
	}
	for day := range days {
		cert, identity := makeCert(t, nil, nil, "Encore test identity",
			time.Duration(day)*24*time.Hour, time.Duration(day+2)*24*time.Hour)
		bundle.Certs = append(bundle.Certs, window{
			PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})),
			PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY",
				Bytes: x509.MarshalPKCS1PrivateKey(identity)})),
			SHA1:   recorded(t, deviceKey, crypto.SHA1, cert.Raw),
			SHA256: recorded(t, deviceKey, crypto.SHA256, cert.Raw)})
	}
	data, err := json.Marshal(&bundle)
	if err != nil {
		t.Fatal(err)
	}
	return data, deviceKey
}

// makeCert creates a certificate for a new key, signed by parent or itself when
// parent is nil. It is valid from the earlier offset to the later one.
func makeCert(t testing.TB, parent *x509.Certificate, parentKey *rsa.PrivateKey, name string, from, until time.Duration) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	k := key(t)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: Start.Add(from - time.Hour), NotAfter: Start.Add(until - time.Second)}
	if parent == nil {
		parent, parentKey = template, k
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &k.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, k
}

func key(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// recorded signs a certificate the way the reference receiver did.
func recorded(t testing.TB, device *rsa.PrivateKey, hash crypto.Hash, cert []byte) string {
	t.Helper()
	h := hash.New()
	h.Write(cert)
	signature, err := rsa.SignPKCS1v15(rand.Reader, device, hash, h.Sum(nil))
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(signature)
}

// Key is a fresh RSA key for an identity that must not match a certificate.
func Key(t testing.TB) *rsa.PrivateKey { return key(t) }
