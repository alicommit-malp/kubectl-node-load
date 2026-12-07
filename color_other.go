//go:build !windows

package main

func enableEscapes(int) bool { return true }
