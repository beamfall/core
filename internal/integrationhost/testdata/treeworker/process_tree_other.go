//go:build !unix

package main

import (
	"os"
	"time"
)

func runProcessTree(_, _, _ string, _ bool, _ time.Duration) { os.Exit(15) }

func runDescendant(_ bool, _ string, _ time.Duration) { os.Exit(15) }
