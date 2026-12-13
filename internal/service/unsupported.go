//go:build !linux && !darwin

package service

import "errors"

// Render is unsupported on this platform.
func Render(string) (string, []byte, error) { return "", nil, errors.ErrUnsupported }

// Install is unsupported on this platform.
func Install(string, Options) error { return errors.ErrUnsupported }

// Uninstall is unsupported on this platform.
func Uninstall(Options) error { return errors.ErrUnsupported }

// Status is unsupported on this platform.
func Status(Options) (string, error) { return "", errors.ErrUnsupported }
