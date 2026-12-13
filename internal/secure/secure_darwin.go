//go:build darwin

package secure

import "errors"

func Main([]string) bool                 { return false }
func GetStatus() Status                  { return Status{} }
func Setup(bool) error                   { return errors.New("Bu özellik yalnızca Windows'ta var.") }
func Ready() bool                        { return false }
func Active() bool                       { return false }
func Grab(_, _, _, _ int, _ []byte) bool { return false }
func Send([]byte) bool                   { return false }
