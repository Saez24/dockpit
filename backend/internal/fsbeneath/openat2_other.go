//go:build !linux || mips || mipsle || mips64 || mips64le

// Package fsbeneath opens files below a directory descriptor with openat2(2).
package fsbeneath

import "syscall"

// Open fails on ports without the generic openat2 number (fail closed).
func Open(int, string, int) (int, error) { return -1, syscall.ENOSYS }

// Rmdir fails like [Open].
func Rmdir(int, string) error { return syscall.ENOSYS }
