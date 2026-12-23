//go:build !unix

package main

func refuseRootOnForeignDir(int, string) error { return nil }
