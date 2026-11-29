package audio

import (
	"context"
	"errors"
)

// Supported: macOS'ta sistem sesi yakalama (henüz) yok.
const Supported = false

func Capture(ctx context.Context, onFormat func(Format) error, onData func([]byte) error) error {
	return errors.New("ses yakalama bu sistemde yok")
}
