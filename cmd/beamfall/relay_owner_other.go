//go:build !unix

package main

func refuseRootOnForeignDir(string) error { return nil }
