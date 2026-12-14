package audio_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"testing/iotest"

	"github.com/farooqu/encore-satellite/core/audio"
)

func TestReadWAVStreamsKnownAndPipeLengths(t *testing.T) {
	for _, rate := range []uint32{16000, 24000, 48000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) { testReadWAV(t, rate) })
	}
}

func testReadWAV(t *testing.T, rate uint32) {
	block := int(rate / 50)
	want := make([]int16, 2*block+7)
	for i := range want {
		want[i] = int16(i*193 - 29001)
	}
	wav := make([]byte, 44+2*len(want))
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], rate)
	binary.LittleEndian.PutUint32(wav[28:], rate*2)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], uint32(2*len(want)))
	for i, sample := range want {
		binary.LittleEndian.PutUint16(wav[44+2*i:], uint16(sample))
	}
	for _, pipe := range []bool{false, true} {
		b := slices.Clone(wav)
		if pipe {
			binary.LittleEndian.PutUint32(b[4:], 0xffffffff)
			binary.LittleEndian.PutUint32(b[40:], 0xffffffff)
		}
		// Odd-length ancillary chunks have one pad byte. They are common in
		// WAV output, and must never be decoded as samples or shift fmt/data.
		b = append(append(append([]byte{}, b[:12]...), []byte{'J', 'U', 'N', 'K', 3, 0, 0, 0, 11, 72, 39, 0}...), b[12:]...)
		var got []int16
		err := audio.ReadWAV(iotest.OneByteReader(bytes.NewReader(b)), func(hz int, pcm []int16) error {
			if hz != int(rate) || len(pcm) != min(block, len(want)-len(got)) {
				t.Fatalf("wrong rate or block size: %d Hz, %d samples after %d", hz, len(pcm), len(got))
			}
			got = append(got, pcm...)
			return nil
		})
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("pipe=%v: wrong decoded PCM: length%d/%d, err%v", pipe, len(got), len(want), err)
		}
		if pipe {
			// A truncated HTTP body can return ErrUnexpectedEOF alongside its
			// last bytes. Unlike clean EOF, that does not complete a pipe WAV.
			dataOffset := len(b) - 2*len(want)
			for _, samples := range []int{2 * block, 2*block + 3} {
				body := iotest.DataErrReader(io.MultiReader(bytes.NewReader(b[:dataOffset+2*samples]), iotest.ErrReader(io.ErrUnexpectedEOF)))
				if err := audio.ReadWAV(body, func(int, []int16) error { return nil }); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("accepted truncated transport after %d samples: %v", samples, err)
				}
			}
		}
	}
	for name, change := range map[string]func([]byte) []byte{
		"compressed": func(b []byte) []byte { b[20] = 3; return b },
		"stereo":     func(b []byte) []byte { b[22] = 2; return b },
		"wrong rate": func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[24:], 44100)
			binary.LittleEndian.PutUint32(b[28:], 88200)
			return b
		},
		"wrong byte rate": func(b []byte) []byte { binary.LittleEndian.PutUint32(b[28:], rate); return b },
		"wrong bits":      func(b []byte) []byte { b[34] = 24; return b },
		"not WAV":         func(b []byte) []byte { b[0] = 'X'; return b },
		"truncated":       func(b []byte) []byte { return b[:len(b)-2] },
		"odd PCM":         func(b []byte) []byte { binary.LittleEndian.PutUint32(b[40:], 3); return b },
		"huge metadata": func(b []byte) []byte {
			copy(b[12:], "JUNK")
			binary.LittleEndian.PutUint32(b[16:], 65536)
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := audio.ReadWAV(bytes.NewReader(change(slices.Clone(wav))), func(int, []int16) error { return nil }); err == nil {
				t.Fatal("accepted invalid WAV")
			}
		})
	}
	stop := errors.New("cancel output")
	// Only a prefix has arrived. The exact three-minute bound should stream
	// immediately; a declaration one sample longer should not reach playback.
	maxBytes := 180 * rate * 2
	binary.LittleEndian.PutUint32(wav[4:], 36+maxBytes)
	binary.LittleEndian.PutUint32(wav[40:], maxBytes)
	if err := audio.ReadWAV(bytes.NewReader(wav), func(int, []int16) error { return stop }); !errors.Is(err, stop) {
		t.Fatal("did not stream a WAV declared at the duration limit", err)
	}
	binary.LittleEndian.PutUint32(wav[4:], 36+maxBytes+2)
	binary.LittleEndian.PutUint32(wav[40:], maxBytes+2)
	if err := audio.ReadWAV(bytes.NewReader(wav), func(int, []int16) error { return stop }); err == nil || errors.Is(err, stop) {
		t.Fatal("WAV longer than the duration limit reached playback", err)
	}
}
