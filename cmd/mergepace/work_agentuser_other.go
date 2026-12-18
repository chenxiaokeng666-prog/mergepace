//go:build !linux

package main

// dieWithParent: agent users are Linux only (setup.go).
func dieWithParent() {}
