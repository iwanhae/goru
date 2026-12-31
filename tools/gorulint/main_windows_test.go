//go:build windows

package main

import (
	"errors"
	"strings"
	"syscall"
)

func unreadableArchitectureDocError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "read ") && strings.Contains(err.Error(), architectureDocName+":")
}

func symlinkNeedsPrivileges(err error) bool {
	return errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD)
}
