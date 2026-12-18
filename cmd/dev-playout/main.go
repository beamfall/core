//go:build beamfall_dev_live && !beamfall_appstore

// Command dev-playout is the private Unix-socket helper for development images.
package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/app/devlive"
)

func main() {
	const path = devlive.Socket
	// Probe before reclaiming a stale socket after an unclean container exit.
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			log.Fatal("playout already running")
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			log.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			log.Fatal(err)
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		log.Fatal(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		log.Fatal(err)
	}
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, Handler: devlive.Handler()}
	log.Fatal(server.Serve(l))
}
