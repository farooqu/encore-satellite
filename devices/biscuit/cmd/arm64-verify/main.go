// arm64-verify runs from the immutable ARM64 recovery ramdisk before extraction.
package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	"github.com/farooqu/encore-satellite/devices/biscuit/internal/nativeab"
	"github.com/farooqu/encore-satellite/platforms/linuxupdate"
	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "reboot-recovery" {
		if len(os.Args) != 4 || os.Args[2] != "--execute" {
			fmt.Fprintln(os.Stderr, "usage: arm64-verify reboot-recovery --execute TWRP_SHA256")
			os.Exit(2)
		}
		if _, err := os.Stat("/run/encore/native-ab"); err != nil {
			fmt.Fprintln(os.Stderr, "recovery reboot requires a running native A/B Encore install")
			os.Exit(1)
		}
		if err := nativeab.Device().ArmRecovery(os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("TWRP verified and recovery request armed; restarting")
		unix.Sync()
		if err := unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART); err != nil {
			fmt.Fprintln(os.Stderr, "automatic restart failed; recovery is armed for the next reboot:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 {
		device := nativeab.Device()
		var err error
		switch os.Args[1] {
		case "native-trial":
			var trial bool
			if trial, err = device.Trial(); err == nil {
				fmt.Println(trial)
			} else {
				nativeab.LogTrial("trial_detection_failed: " + err.Error())
			}
		case "native-watchdog":
			if err = nativeab.GuardTrial(); err != nil {
				nativeab.LogTrial("watchdog_start_failed: " + err.Error())
			}
		case "native-confirm":
			_, trialErr := os.Stat("/run/encore/native-watchdog-armed")
			if err = device.Confirm(); err != nil {
				nativeab.LogTrial("slot_confirmation_failed: " + err.Error())
				break
			}
			if trialErr == nil {
				nativeab.LogTrial("slot_confirmed")
			}
			if err = os.WriteFile("/run/encore/native-confirmed", nil, 0600); err != nil {
				nativeab.LogTrial("confirmation_marker_failed: " + err.Error())
			}
		default:
			os.Exit(2)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 6 && len(os.Args) != 7 {
		os.Exit(2)
	}
	revision, err := strconv.ParseInt(os.Args[5], 10, 64)
	if err != nil {
		os.Exit(2)
	}
	store := linuxupdate.ARM64Store{Directory: os.Args[1]}
	seed := linuxupdate.BiscuitARM64Identity(os.Args[4], revision)
	if len(os.Args) == 7 {
		if value, err := hex.DecodeString(os.Args[6]); err != nil || len(value) != 32 {
			os.Exit(2)
		}
		seed.BaseSHA256 = os.Args[6]
	}
	m, err := store.VerifyBoot(os.Args[2], os.Args[3], seed, linuxupdate.BiscuitARM64Root())
	if err == nil {
		// A runtime from OTA can also run under pre-channel recovery. Only
		// advertise Dev selection when this boot's verifier supports it.
		err = json.NewEncoder(os.Stdout).Encode(struct {
			linuxupdate.Manifest
			UpdateChannels bool `json:"update_channels"`
		}{m, true})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
