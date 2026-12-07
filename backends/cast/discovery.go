package cast

import (
	"crypto/md5"
	"encoding/hex"
	"strconv"
	"strings"
)

const (
	speakerModel        = "Audio Speaker"
	speakerCapabilities = 199428
)

func compactID(id string) string { return strings.ReplaceAll(id, "-", "") }

// Advertisement is the DNS-SD record that lists this device as a Cast audio
// speaker.
type Advertisement struct {
	Instance string
	Port     int
	TXT      []TXTRecord
}

// TXTRecord is one advertised key and value.
type TXTRecord struct {
	Key, Value string
}

// Advertise describes a receiver whose certificate digest changes with its
// served identity. The model and capability mask are the ones the Cast Audio
// Receiver Lab observed senders presenting as a speaker rather than a display.
func Advertise(name, id string, port int, digest string) Advertisement {
	sum := md5.Sum([]byte(id)) // The discovery format defines this digest
	id = compactID(id)
	instance := "encore-" + id
	if len(instance) > 63 {
		instance = instance[:63]
	}
	return Advertisement{Instance: instance, Port: port, TXT: []TXTRecord{
		{"ve", "05"}, {"md", speakerModel}, {"fn", name}, {"id", id},
		{"cd", strings.ToUpper(digest)}, {"ca", strconv.Itoa(speakerCapabilities)},
		{"bs", strings.ToUpper(hex.EncodeToString(sum[:6]))}, {"st", "0"}, {"nf", "1"},
		{"ic", "/setup/icon.png"}, {"rs", ""}, {"rm", ""},
	}}
}
