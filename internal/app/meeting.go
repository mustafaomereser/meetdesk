package app

import (
	"fmt"
	"remotedesk/internal/i18n"

	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"remotedesk/internal/host"
)

// Toplantı: sohbet geçmişi, alınan dosyalar, gizlilik modu ve bunların yerel API'si.

// RecvFile, bağlanan birinden alınıp kaydedilen dosyadır.
type RecvFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	From string `json:"from"`
	Size int64  `json:"size"`
	TS   int64  `json:"ts"`
}

const maxChatHistory = 200

// fileDir: alınan dosyaların klasörü (İndirilenler/Meetdesk).
func fileDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads", "Meetdesk")
}

func (a *App) onChat(m host.ChatMsg) {
	a.update(func(s *State) {
		s.Chat = append(s.Chat, m)
		if len(s.Chat) > maxChatHistory {
			s.Chat = s.Chat[len(s.Chat)-maxChatHistory:]
		}
	})
	if m.ID != 0 { // bağlanan birinden (bu bilgisayarın kendi mesajı değil)
		text := []rune(m.Text)
		if len(text) > 120 {
			text = append(text[:120], '…')
		}
		a.attention("chat", fmt.Sprintf(i18n.T("%s yazdı"), m.Name), string(text), false)
	}
}

// onFiles: dosya listeleri değişti (Toplantı > Dosyalar).
func (a *App) onFiles(in []host.FileOffer, out []host.SharedFile, fresh *host.FileOffer) {
	a.update(func(s *State) { s.Offers, s.Shared = in, out })
	if fresh != nil {
		a.attention("file", AppName, fmt.Sprintf(i18n.T("%s bir dosya gönderiyor: %s"), fresh.Peer, fresh.Name), false)
	}
}

func (a *App) fileKeyBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Key string `json:"key"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return "", false
	}
	return body.Key, true
}

// handleFileAccept: listedeki dosyayı indir (key boş: hepsi).
func (a *App) handleFileAccept(w http.ResponseWriter, r *http.Request) {
	if key, ok := a.fileKeyBody(w, r); ok {
		if err := a.host.AcceptFile(key); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		writeOK(w)
	}
}

func (a *App) handleFileDecline(w http.ResponseWriter, r *http.Request) {
	if key, ok := a.fileKeyBody(w, r); ok {
		a.host.DeclineFile(key)
		writeOK(w)
	}
}

func (a *App) handleFileUnshare(w http.ResponseWriter, r *http.Request) {
	if key, ok := a.fileKeyBody(w, r); ok && key != "" {
		a.host.UnshareFile(key)
		writeOK(w)
	}
}

func (a *App) onFile(sid int, from, path string, size int64) {
	a.attention("file", AppName, fmt.Sprintf(i18n.T("%s kişisinden indirildi: %s"), from, filepath.Base(path)), false)
	a.update(func(s *State) {
		s.Received = append(s.Received, RecvFile{Name: filepath.Base(path), Path: path, From: from, Size: size, TS: time.Now().UnixMilli()})
		if len(s.Received) > 20 {
			s.Received = s.Received[len(s.Received)-20:]
		}
	})
}

// handleShare: bağlantı adresini paylaşmak için WhatsApp / Telegram / e-posta adresini varsayılan
// tarayıcıda (ya da e-posta programında) açar. Yalnızca bu hedeflere izin verilir.
func (a *App) handleShare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To   string `json:"to"`
		Text string `json:"text"`
	}
	if err := readJSON(r, &body); err != nil || len(body.Text) > 2000 {
		http.Error(w, "geçersiz istek", 400)
		return
	}
	q := url.QueryEscape(body.Text)
	var u string
	switch body.To {
	case "whatsapp":
		u = "https://wa.me/?text=" + q
	case "telegram":
		u = "https://t.me/share/url?url=" + q
	case "email":
		u = "mailto:?subject=" + url.PathEscape("Meetdesk bağlantısı") + "&body=" + url.PathEscape(body.Text)
	default:
		http.Error(w, "bilinmeyen hedef", 400)
		return
	}
	openDefaultBrowser(u)
	writeOK(w)
}

// onFileProgress: süren aktarımlar (ana pencerede Toplantı > Aktarımlar).
func (a *App) onFileProgress(p host.FileProgress) {
	a.update(func(s *State) {
		i := slices.IndexFunc(s.Transfers, func(x host.FileProgress) bool { return x.Key == p.Key })
		switch {
		case p.End && i >= 0:
			s.Transfers = slices.Delete(s.Transfers, i, i+1)
		case p.End:
		case i >= 0:
			s.Transfers[i] = p
		default:
			s.Transfers = append(s.Transfers, p)
		}
	})
}

// İzleme penceresinin karşıdan aldığı dosya parça parça diske yazılır (bellekte biriktirilmez):
// start → append (sırayla, birkaç MB'lık parçalar) → end (ya da abort).
type recvFile struct {
	f    *os.File
	tmp  string
	name string
}

var recvs = struct {
	sync.Mutex
	m map[string]*recvFile
}{m: map[string]*recvFile{}}

func (a *App) handleRecvStart(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.ReplaceAll(r.URL.Query().Get("name"), "\\", "/"))
	if name == "" || name == "." || name == ".." {
		http.Error(w, "dosya adı yok", 400)
		return
	}
	dir := fileDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		http.Error(w, "klasör oluşturulamadı", 500)
		return
	}
	f, err := os.CreateTemp(dir, ".meetdesk-*.part")
	if err != nil {
		http.Error(w, "dosya yazılamadı", 500)
		return
	}
	id := randString(16, "abcdefghijklmnopqrstuvwxyz0123456789")
	recvs.Lock()
	recvs.m[id] = &recvFile{f: f, tmp: f.Name(), name: name}
	recvs.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

func takeRecv(id string, remove bool) *recvFile {
	recvs.Lock()
	defer recvs.Unlock()
	rf := recvs.m[id]
	if remove {
		delete(recvs.m, id)
	}
	return rf
}

func (a *App) handleRecvAppend(w http.ResponseWriter, r *http.Request) {
	rf := takeRecv(r.URL.Query().Get("id"), false)
	if rf == nil {
		http.Error(w, "aktarım yok", 404)
		return
	}
	if _, err := io.Copy(rf.f, http.MaxBytesReader(w, r.Body, 64<<20)); err != nil {
		http.Error(w, "dosya yazılamadı (disk dolu olabilir)", 500)
		return
	}
	writeOK(w)
}

func (a *App) handleRecvEnd(w http.ResponseWriter, r *http.Request) {
	rf := takeRecv(r.URL.Query().Get("id"), true)
	if rf == nil {
		http.Error(w, "aktarım yok", 404)
		return
	}
	rf.f.Close()
	p := host.UniquePath(filepath.Dir(rf.tmp), rf.name)
	if err := os.Rename(rf.tmp, p); err != nil {
		os.Remove(rf.tmp)
		http.Error(w, "dosya kaydedilemedi", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"path": p, "name": filepath.Base(p)})
}

func (a *App) handleRecvAbort(w http.ResponseWriter, r *http.Request) {
	if rf := takeRecv(r.URL.Query().Get("id"), true); rf != nil {
		rf.f.Close()
		os.Remove(rf.tmp)
	}
	writeOK(w)
}

func (a *App) onPrivacy(on bool) { a.update(func(s *State) { s.Privacy = on }) }

func (a *App) handleChat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
		Name string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := a.host.Chat(body.Name, body.Text); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeOK(w)
}

func (a *App) handlePrivacy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := a.host.SetPrivacy(body.On, 0); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeOK(w)
}

// cleanSendTemp: program çökünce geride kalmış paylaşım kopyalarını siler (bir günden eski).
func cleanSendTemp() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "meetdesk-send-*"))
	for _, p := range old {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.Remove(p)
		}
	}
}

// handleFileSend: dosyayı bağlı kişilerin listesine koyar. Gövde dosyanın kendisidir; geçici
// dosyada durur, isteyen indirdikçe oradan gönderilir (bkz. host.ShareFile).
func (a *App) handleFileSend(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "dosya adı yok", 400)
		return
	}
	tmp, err := os.CreateTemp("", "meetdesk-send-*")
	if err != nil {
		http.Error(w, "geçici dosya açılamadı", 500)
		return
	}
	size, err := io.Copy(tmp, http.MaxBytesReader(w, r.Body, 8<<30))
	tmp.Close()
	if err != nil {
		os.Remove(tmp.Name())
		http.Error(w, "dosya okunamadı", 400)
		return
	}
	if err := a.host.ShareFile(name, size, tmp.Name()); err != nil {
		os.Remove(tmp.Name())
		http.Error(w, err.Error(), 400)
		return
	}
	writeOK(w)
}

// handleFileSave: izleme penceresinin karşıdan aldığı dosyayı kaydeder (gövde = dosya).
func (a *App) handleFileSave(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.ReplaceAll(r.URL.Query().Get("name"), "\\", "/"))
	if name == "" || name == "." || name == ".." {
		http.Error(w, "dosya adı yok", 400)
		return
	}
	dir := fileDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		http.Error(w, "klasör oluşturulamadı", 500)
		return
	}
	p := host.UniquePath(dir, name)
	f, err := os.Create(p)
	if err != nil {
		http.Error(w, "dosya yazılamadı", 500)
		return
	}
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, 8<<30))
	f.Close()
	if err != nil {
		os.Remove(p)
		http.Error(w, "dosya yazılamadı", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"path": p, "name": filepath.Base(p)})
}

// handleFileReveal: dosyayı (yalnızca alınan dosyalar klasöründe) dosya yöneticisinde gösterir.
func (a *App) handleFileReveal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	readJSON(r, &body)
	dir := fileDir()
	p := filepath.Clean(body.Path)
	if body.Path == "" {
		p = dir
		os.MkdirAll(dir, 0o755)
	} else if rel, err := filepath.Rel(dir, p); err != nil || strings.HasPrefix(rel, "..") {
		http.Error(w, "izin yok", 403)
		return
	}
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows" && p != dir:
		cmd = exec.Command("explorer", "/select,", p)
	case runtime.GOOS == "windows":
		cmd = exec.Command("explorer", p)
	case p != dir:
		cmd = exec.Command("open", "-R", p)
	default:
		cmd = exec.Command("open", p)
	}
	cmd.Start()
	writeOK(w)
}

// ---- ekranımı toplantıda paylaş ----
// Bu bilgisayar başka bir bilgisayardaki toplantıya bağlıyken "Ekranımı herkese göster"
// denince bir toplantı anahtarı üretilir. Toplantıdakiler bu bilgisayara anahtarla, onaysız ve
// yalnızca izleme izniyle bağlanır. Paylaşım bitince anahtar geçersiz olur, izleyenler çıkarılır.

func (a *App) isMeetingKey(pw string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.meetKeys[pw]
	return ok && time.Now().Before(exp)
}

func (a *App) handlePresent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !body.On {
		a.mu.Lock()
		a.meetKeys = nil
		a.mu.Unlock()
		a.host.KickGuests()
		writeOK(w)
		return
	}
	a.mu.Lock()
	online := a.st.Online
	id := a.st.DeviceID
	if id == "" || a.st.Hub != "online" {
		id = a.st.ID // sunucusuz mod: tünel adresi
	}
	a.mu.Unlock()
	if !online || id == "" {
		http.Error(w, "Ekranını paylaşmak için önce \"Gelen bağlantılara açık\" olmalısın.", 409)
		return
	}
	key := randString(24, "abcdefghijkmnpqrstuvwxyz23456789")
	a.mu.Lock()
	if a.meetKeys == nil {
		a.meetKeys = map[string]time.Time{}
	}
	a.meetKeys[key] = time.Now().Add(4 * time.Hour)
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"id": id, "pw": key})
}

func (a *App) handleAskPresent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := a.host.AskPresent(body.ID, body.Name); err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	writeOK(w)
}

func (a *App) onStage(id, name string) {
	a.update(func(s *State) {
		if id == "" {
			s.Stage = ""
		} else {
			s.Stage = name
		}
	})
}
