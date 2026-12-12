//go:build !linux && !darwin

package approval

import (
	"context"
	"errors"
)

func (GUI) Ask(context.Context, Request) (bool, error) { return false, errors.ErrUnsupported }
