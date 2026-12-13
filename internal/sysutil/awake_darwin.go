//go:build darwin

package sysutil

import (
	"log"
	"os"
	"os/exec"
	"strconv"
	"sync"
)

var awake struct {
	sync.Mutex
	cmd *exec.Cmd
}

// KeepAwake, biri bağlıyken Mac'in kendiliğinden uyumasını ve ekranının kapanmasını engeller
// (sistemin caffeinate aracı; -w ile bu uygulama kapanınca o da kapanır).
func KeepAwake(on bool) {
	awake.Lock()
	defer awake.Unlock()
	if on == (awake.cmd != nil) {
		return
	}
	if !on {
		awake.cmd.Process.Kill()
		awake.cmd = nil
		return
	}
	cmd := exec.Command("/usr/bin/caffeinate", "-d", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		log.Printf("uyku engeli açılamadı: %v", err)
		return
	}
	go cmd.Wait()
	awake.cmd = cmd
}
