//go:build unix

package main

import (
	"fmt"
	"os"
	"syscall"
)

func refuseRootOnForeignDir(euid int, dataDir string) error {
	if euid != 0 {
		return nil
	}
	info, err := os.Stat(dataDir) // #nosec G703 -- operator-chosen data directory
	if err != nil {
		return err
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); ok && owner.Uid != 0 {
		return fmt.Errorf("data directory %s belongs to user id %d; run this command as that user, for example with `sudo -u '#%d'`", dataDir, owner.Uid, owner.Uid)
	}
	return nil
}
