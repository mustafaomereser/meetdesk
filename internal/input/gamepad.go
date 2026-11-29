package input

// PadState, bir oyun kolunun anlık durumudur (XInput / XUSB_REPORT düzeninde, 12 bayt).
type PadState struct {
	Buttons        uint16 // XInput düğme maskesi
	LT, RT         uint8  // tetikler 0-255
	LX, LY, RX, RY int16  // çubuklar -32768..32767 (yukarı pozitif)
}

// MaxPads, aynı anda takılabilecek sanal kol sayısıdır (XInput en fazla 4 kol görür).
const MaxPads = 4
