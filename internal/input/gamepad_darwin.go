package input

import "errors"

// macOS'ta sanal oyun kolu (henüz) yok.

const PadSupported = false

var (
	ErrNoPadDriver = errors.New("Oyun kolu bu bilgisayarda desteklenmiyor (yalnızca Windows)")
	ErrTooManyPads = ErrNoPadDriver
)

var PadDir string

func PadDriverInstalled() bool       { return false }
func PadDLLInfo() (path, sha string) { return "", "" }
func NewPad() (*Pad, error)          { return nil, ErrNoPadDriver }

type Pad struct{}

func (p *Pad) Update(PadState) error           { return ErrNoPadDriver }
func (p *Pad) OnRumble(func(big, small uint8)) {}
func (p *Pad) Close()                          {}
