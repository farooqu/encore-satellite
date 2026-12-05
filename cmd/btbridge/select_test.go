//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The descriptor's bit has to land where the kernel looks for it on this build's word size. A
// descriptor past the first 32 is the one fd/32 indexing got wrong on a 64-bit build.
func TestSelectSeesTheDescriptorItWasGiven(t *testing.T) {
	var p [2]int
	if err := unix.Pipe(p[:]); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(p[0])
	defer unix.Close(p[1])
	const high = 100
	if err := unix.Dup3(p[0], high, unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(high)

	if selectRead(high, 10*time.Millisecond) {
		t.Fatal("an empty pipe was readable")
	}
	if _, err := unix.Write(p[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	if !selectRead(high, time.Second) {
		t.Fatal("a pipe with a byte in it was not readable")
	}
}

func TestNonblockingSTPForwardsBeforeTransportLoss(t *testing.T) {
	// A PTY master behaves like STP for the two read results at issue: idle
	// returns EAGAIN, then the master returns EIO when the slave closes.
	stp, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(stp)
	if err := unix.IoctlSetPointerInt(stp, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(stp, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := r.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- stpToVhci(stp, w, -1, false, true) }()
	select {
	case err := <-done:
		t.Fatalf("bridge exited on idle transport: %v", err)
	case <-time.After(60 * time.Millisecond):
	}

	want := []byte{0x04, 0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
	if _, err := peer.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("forwarded %x, want %x: %v", got, want, err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var lost stpTransportLoss
		if !errors.Is(err, unix.EIO) || !errors.As(err, &lost) {
			t.Fatalf("STP EIO must signal transport loss to the launcher: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("bridge kept retrying after EIO")
	}
}
