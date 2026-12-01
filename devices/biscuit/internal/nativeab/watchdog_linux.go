package nativeab

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// LogTrial records a best-effort breadcrumb, including from initramfs.
func LogTrial(message string) {
	f, err := os.OpenFile("/dev/kmsg", os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err == nil {
		defer f.Close()
		writeTrialLog(f, message)
	}
}

func writeTrialLog(w io.Writer, message string) {
	_, _ = fmt.Fprintf(w, "<6>encore native-ota: %s\n", message)
}

// GuardTrial runs from the initramfs before mounting or extracting the new
// runtime. Keep the /run/encore descriptor across switch_root so confirmation
// is visible from the old root even after its mounts have moved away.
func GuardTrial() error {
	if trial, err := Device().Trial(); err != nil || !trial {
		return errors.New("watchdog requires an unconfirmed native slot")
	}
	state, err := os.Open("/run/encore")
	if err != nil {
		return err
	}
	defer state.Close()
	// Init moves /dev before switch_root. Keep the original descriptor so
	// breadcrumbs still reach kmsg after the old root loses that path.
	kmsg, err := os.OpenFile("/dev/kmsg", os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err == nil {
		defer kmsg.Close()
	}
	report := func(message string) {
		if kmsg != nil {
			writeTrialLog(kmsg, message)
		}
	}
	const class = "/sys/class/watchdog/watchdog0"
	parent, _ := filepath.EvalSymlinks(class + "/device")
	driver, _ := filepath.EvalSymlinks(class + "/device/driver")
	number, err := os.ReadFile(class + "/dev")
	if err != nil || filepath.Base(parent) != "10007000.toprgu" || driver != "/sys/bus/platform/drivers/mtk-wdt" {
		return errors.New("expected the built-in Biscuit MediaTek watchdog")
	}
	fd, err := unix.Open("/dev/watchdog0", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR ||
		strings.TrimSpace(string(number)) != fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)) {
		unix.Close(fd)
		return errors.New("watchdog device identity changed")
	}
	park := func(reason string) {
		report(reason)
		// Keep the descriptor open without keepalives. Exiting would let the
		// Linux watchdog core take over servicing an unexpected close.
		for {
			_ = unix.Pause()
		}
	}
	const setTimeout = 0xc0045706 // _IOWR('W', 6, int) on arm64
	pretimeout, preErr := unix.IoctlGetInt(fd, unix.WDIOC_GETPRETIMEOUT)
	setErr := unix.IoctlSetPointerInt(fd, setTimeout, 25)
	timeout, getErr := unix.IoctlGetInt(fd, unix.WDIOC_GETTIMEOUT)
	if preErr != nil || setErr != nil || getErr != nil || pretimeout != 0 || timeout != 25 {
		park("watchdog_configuration_failed")
	}
	mark, err := unix.Openat(int(state.Fd()), "native-watchdog-armed", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		park("watchdog_marker_failed")
	}
	unix.Close(mark)
	deadline := time.Now().Add(230 * time.Second)
	report("watchdog_armed timeout_s=25 confirmation_budget_s=230")
	for time.Now().Before(deadline) {
		var confirmed unix.Stat_t
		if unix.Fstatat(int(state.Fd()), "native-confirmed", &confirmed, unix.AT_SYMLINK_NOFOLLOW) == nil && confirmed.Mode&unix.S_IFMT == unix.S_IFREG {
			if err := unix.IoctlSetPointerInt(fd, unix.WDIOC_SETOPTIONS, 1); err == nil { // WDIOS_DISABLECARD
				report("watchdog_disarmed")
				return unix.Close(fd)
			}
			park("watchdog_disarm_failed") // an already-confirmed slot can boot again with the guard off
		}
		if _, err := unix.Write(fd, []byte{0}); err != nil {
			park("watchdog_keepalive_failed")
		}
		time.Sleep(5 * time.Second)
	}
	park("watchdog_confirmation_deadline_exceeded")
	return nil
}
