package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Sohbet çevirisi (yalnızca kullanıcı sohbette "Çevir"i açtıysa çağrılır; mesaj Google'a gider).
// Ayarda Google Cloud API anahtarı varsa resmi Translation v2 kullanılır; yoksa ya da o
// başarısız olursa anahtar istemeyen translate_a/single adresi denenir. Anahtar sayfaya gitmez.

var trClient = &http.Client{Timeout: 10 * time.Second}

type trResult struct {
	Text string `json:"text"`
	Src  string `json:"src"` // algılanan kaynak dil
}

var (
	trCacheMu sync.Mutex
	trCache   = map[string]trResult{}
)

func translateV2(ctx context.Context, key, text, to string) (trResult, error) {
	form := url.Values{"q": {text}, "target": {to}, "format": {"text"}}
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://translation.googleapis.com/language/translate/v2?key="+url.QueryEscape(key), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := trClient.Do(req)
	if err != nil {
		return trResult{}, err
	}
	defer resp.Body.Close()
	var body struct {
		Data struct {
			Translations []struct {
				TranslatedText         string `json:"translatedText"`
				DetectedSourceLanguage string `json:"detectedSourceLanguage"`
			} `json:"translations"`
		} `json:"data"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return trResult{}, err
	}
	if resp.StatusCode != 200 || len(body.Data.Translations) == 0 {
		if body.Error.Message != "" {
			return trResult{}, errors.New(body.Error.Message)
		}
		return trResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	t := body.Data.Translations[0]
	return trResult{Text: html.UnescapeString(t.TranslatedText), Src: t.DetectedSourceLanguage}, nil
}

func translateFree(ctx context.Context, text, to string) (trResult, error) {
	u := "https://translate.googleapis.com/translate_a/single?client=gtx&sl=auto&dt=t&tl=" + url.QueryEscape(to) + "&q=" + url.QueryEscape(text)
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	resp, err := trClient.Do(req)
	if err != nil {
		return trResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return trResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var raw []any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw); err != nil {
		return trResult{}, err
	}
	return parseFree(raw)
}

// parseFree: [[["çeviri","asıl",...],...],null,"tr",...]
func parseFree(raw []any) (trResult, error) {
	var r trResult
	if len(raw) > 0 {
		if segs, ok := raw[0].([]any); ok {
			var b strings.Builder
			for _, s := range segs {
				if p, ok := s.([]any); ok && len(p) > 0 {
					if t, ok := p[0].(string); ok {
						b.WriteString(t)
					}
				}
			}
			r.Text = b.String()
		}
	}
	if len(raw) > 2 {
		r.Src, _ = raw[2].(string)
	}
	if r.Text == "" {
		return r, errors.New("boş yanıt")
	}
	return r, nil
}

func (a *App) translate(ctx context.Context, text, to string) (trResult, error) {
	ck := to + "\x00" + text
	trCacheMu.Lock()
	if r, ok := trCache[ck]; ok {
		trCacheMu.Unlock()
		return r, nil
	}
	trCacheMu.Unlock()
	a.mu.Lock()
	key := a.set.TranslateKey
	a.mu.Unlock()
	var r trResult
	err := errors.New("çeviri yapılamadı")
	if key != "" {
		r, err = translateV2(ctx, key, text, to)
	}
	if err != nil {
		r, err = translateFree(ctx, text, to)
	}
	if err != nil {
		return r, err
	}
	trCacheMu.Lock()
	if len(trCache) > 2000 {
		trCache = map[string]trResult{}
	}
	trCache[ck] = r
	trCacheMu.Unlock()
	return r, nil
}

func (a *App) handleTranslate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		http.Error(w, "Geçersiz istek.", http.StatusBadRequest)
		return
	}
	if body.To == "" {
		body.To = "en"
	}
	if len(body.Text) > 5000 {
		body.Text = body.Text[:5000]
	}
	res, err := a.translate(r.Context(), body.Text, body.To)
	if err != nil {
		http.Error(w, "Çeviri yapılamadı.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

// checkTranslateKey: kaydedilmeden önce anahtarın çalıştığını dener.
func checkTranslateKey(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := translateV2(ctx, key, "merhaba", "en")
	return err
}
