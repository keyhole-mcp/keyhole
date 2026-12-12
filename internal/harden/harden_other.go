//go:build !linux && !darwin

package harden

import "errors"

// Process is unsupported on this platform.
func Process() error { return errors.ErrUnsupported }
