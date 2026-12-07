package mobile

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/farooqu/encore-satellite/backends/cast/casttest"
)

type castOutput struct{}

func (castOutput) WriteVoice([]byte, int64) bool { return true }
func (castOutput) DrainVoice(int64) bool         { return true }
func (castOutput) FlushVoice(int64)              {}

func TestCastReceiverServesAnImportedBundleOnlyWhileRunning(t *testing.T) {
	data, _ := casttest.Bundle(t, 2)
	path := filepath.Join(t.TempDir(), "cast.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	port := castReceiverPort
	castReceiverPort = 0
	t.Cleanup(func() { castReceiverPort = port })
	r, err := Open(t.TempDir(), castOutput{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.StartCastReceiver(path); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("Cast served before the runtime started: %v", err)
	}
	r.Start()
	if _, err := r.CastReceiverAdvertisement("Encore"); err == nil {
		t.Fatal("a receiver without an authorization bundle was advertised")
	}
	if err := r.StartCastReceiver(path); err != nil {
		t.Fatal(err)
	}
	if err := r.StartCastReceiver(path); err == nil {
		t.Fatal("the Cast port was bound twice")
	}
	ad, err := r.CastReceiverAdvertisement("Encore")
	if err != nil {
		t.Fatal(err)
	}
	txt := map[string]string{}
	for i := range ad.AttributeCount() {
		r := ad.Attribute(i)
		txt[r.Key] = r.Value
	}
	if ad.Port == 0 || txt["fn"] != "Encore" || txt["md"] != "Audio Speaker" || txt["ca"] != "199428" ||
		len(txt["cd"]) != 32 || len(txt["id"]) != 32 || ad.Expires == 0 || !strings.HasPrefix(ad.Instance, "encore-") {
		t.Fatalf("unexpected advertisement: %+v", ad)
	}
	if conn, err := net.Dial("tcp", ad.Addr()); err != nil {
		t.Fatal("the advertised port does not accept Cast connections")
	} else {
		conn.Close()
	}
	r.StopCastReceiver()
	if _, err := r.CastReceiverAdvertisement("Encore"); err == nil {
		t.Fatal("a stopped receiver was advertised")
	}
	if conn, err := net.Dial("tcp", ad.Addr()); err == nil {
		conn.Close()
		t.Fatal("the stopped receiver still accepts connections")
	}
}
