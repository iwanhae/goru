//go:build unix

package main

import "strings"

func unreadableArchitectureDocError(err error) bool {
	return err != nil && strings.HasSuffix(err.Error(), "ARCHITECTURE.md: is a directory")
}

func symlinkNeedsPrivileges(error) bool {
	return false
}
