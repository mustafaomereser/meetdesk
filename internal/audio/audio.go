// Package audio, bilgisayarda çalan sesi yakalar ve Opus'a kodlar (oyun modunda bağlanana
// WebRTC ses kanalıyla gönderilir).
package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/pion/webrtc/v4/pkg/media/oggreader"

	"remotedesk/internal/sysutil"
)

// Format, yakalanan ham sesin biçimidir.
type Format struct {
	Rate, Channels, Bits int
	Float                bool
}

func (f Format) ffmpegFormat() (string, error) {
	switch {
	case f.Float && f.Bits == 32:
		return "f32le", nil
	case !f.Float && f.Bits == 16:
		return "s16le", nil
	case !f.Float && f.Bits == 24:
		return "s24le", nil
	case !f.Float && f.Bits == 32:
		return "s32le", nil
	}
	return "", fmt.Errorf("desteklenmeyen ses biçimi (%d bit, float=%v)", f.Bits, f.Float)
}

// FrameDur, bir Opus paketinin süresidir.
const FrameDur = 10 * time.Millisecond

var (
	encOnce sync.Once
	encName string
)

// opusEncoder: libopus varsa o, yoksa ffmpeg'in kendi (deneysel) Opus kodlayıcısı.
func opusEncoder(bin string) []string {
	encOnce.Do(func() {
		cmd := exec.Command(bin, "-hide_banner", "-encoders")
		sysutil.HideWindow(cmd)
		out, _ := cmd.Output()
		encName = "opus"
		if bytes.Contains(out, []byte(" libopus ")) {
			encName = "libopus"
		}
	})
	if encName == "libopus" {
		return []string{"-c:a", "libopus", "-b:a", "128k", "-application", "lowdelay", "-frame_duration", "10"}
	}
	return []string{"-c:a", "opus", "-strict", "-2", "-b:a", "128k"}
}

// Run, sesi yakalayıp Opus paketlerini onPacket'e verir; ctx bitene ya da hata olana kadar
// çalışır. bin: ffmpeg yolu.
func Run(ctx context.Context, bin string, onPacket func(pkt []byte)) error {
	if !Supported {
		return errors.New("ses yakalama bu sistemde yok")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stdin io.WriteCloser
	var cmd *exec.Cmd
	readDone := make(chan error, 1)
	onFormat := func(f Format) error {
		pf, err := f.ffmpegFormat()
		if err != nil {
			return err
		}
		args := []string{"-hide_banner", "-loglevel", "error",
			"-f", pf, "-ar", strconv.Itoa(f.Rate), "-ac", strconv.Itoa(f.Channels), "-i", "pipe:0",
			"-ac", "2", "-ar", "48000"}
		args = append(args, opusEncoder(bin)...)
		args = append(args, "-flush_packets", "1", "-page_duration", "10000", "-f", "ogg", "pipe:1")
		cmd = exec.CommandContext(ctx, bin, args...)
		sysutil.HideWindow(cmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if stdin, err = cmd.StdinPipe(); err != nil {
			return err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		if job, err := sysutil.KillWithParent(cmd.Process); err == nil {
			go func() { cmd.Wait(); job.Close() }()
		} else {
			go cmd.Wait()
		}
		log.Printf("ses: %d Hz, %d kanal, %d bit%s → Opus (%s)", f.Rate, f.Channels, f.Bits, map[bool]string{true: " float", false: ""}[f.Float], encName)
		go func() {
			readDone <- readOgg(stdout, onPacket)
			if s := bytes.TrimSpace(stderr.Bytes()); len(s) > 0 {
				log.Printf("[ffmpeg ses] %s", s)
			}
			cancel()
		}()
		return nil
	}
	err := Capture(ctx, onFormat, func(b []byte) error {
		_, err := stdin.Write(b)
		return err
	})
	if stdin != nil {
		stdin.Close()
	}
	if ctx.Err() != nil {
		select {
		case rerr := <-readDone:
			if rerr != nil && rerr != io.EOF {
				return rerr
			}
		default:
		}
	}
	return err
}

// readOgg, ffmpeg'in Ogg çıktısındaki Opus paketlerini ayırır (başlık sayfaları atlanır).
func readOgg(r io.Reader, onPacket func([]byte)) error {
	ogg, _, err := oggreader.NewWith(r)
	if err != nil {
		return err
	}
	for {
		page, _, err := ogg.ParseNextPage()
		if err != nil {
			return err
		}
		if len(page) == 0 || bytes.HasPrefix(page, []byte("OpusTags")) || bytes.HasPrefix(page, []byte("OpusHead")) {
			continue
		}
		onPacket(page)
	}
}
