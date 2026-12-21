//go:build !linux

package hostservice

import (
	"context"
	"errors"
)

const runtimeDirectorySync = false

func Serve(context.Context, []string, bool) error { return errors.New("host service requires Linux") }
