//go:build biscuitdevssh

package main

import "github.com/farooqu/encore-satellite/devices/biscuit"

func init() { debugWorker = biscuit.RunDebugSSHWorker }
