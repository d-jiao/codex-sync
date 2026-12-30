//go:build !windows

package main

// enableANSI is a no-op: these terminals interpret color codes already.
func enableANSI() {}
