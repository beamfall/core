//go:build !darwin

package main

import "context"

func nativeEventSink(context.Context, string) func(byte) { return nil }
