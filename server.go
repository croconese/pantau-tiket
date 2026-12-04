package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"time"
)

//go:embed web
var webFS embed.FS

type Server struct {
	cfg      Config
	store    *Store
	checker  *Checker
	notifier *Notifier
	provider Provider
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("GET /", http.FileServer(http.FS(sub)))

	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/search", s.search)
	mux.HandleFunc("GET /api/watches", s.listWatches)
	mux.HandleFunc("PUT /api/watches/{id}", s.updateWatch)
	mux.HandleFunc("DELETE /api/watches/{id}", s.deleteWatch)
	mux.HandleFunc("POST /api/watches/{id}/check", s.checkWatch)
	mux.HandleFunc("GET /api/watches/{id}/history", s.history)
	mux.HandleFunc("GET /api/watches/{id}/links", s.links)
	mux.HandleFunc("GET /api/alerts", s.alerts)
	mux.HandleFunc("POST /api/test-notify", s.testNotify)
	return s.auth(mux)
}

func (s *Server) auth(next http.Handler) http.Handler {
	if s.cfg.BasicUser == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(s.cfg.BasicUser)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(s.cfg.BasicPass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Pantau Tiket"`)
			http.Error(w, "butuh login", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"provider":     s.provider.Name(),
		"demo":         s.cfg.Provider != "serpapi" || s.cfg.SerpAPIKey == "",
		"channels":     s.notifier.Configured(),
		"interval":     s.cfg.Interval.String(),
		"drop_percent": s.cfg.DropPercent,
		"next_run":     s.checker.NextRun,
		"default_to":   map[string]bool{"telegram": s.cfg.TelegramChatID != "", "whatsapp": s.cfg.WhatsAppTo != "", "email": s.cfg.EmailTo != ""},
		"flight_ota":   s.cfg.FlightOTADetail,
	})
}

// search: cari harga sekarang. Setiap pencarian otomatis disimpan sebagai pantauan
// sehingga pergerakan harganya terus dicatat (reminder hanya aktif bila notify=true).
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var in Watch
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, errors.New("input tidak valid"))
		return
	}
	now := time.Now()
	if err := in.Normalize(now); err != nil {
		writeErr(w, 400, err)
		return
	}
	watch, exists := s.store.FindByKey(in.Key())
	if exists {
		watch.Active = true
		if in.Notify { // aktifkan / perbarui reminder; pencarian biasa tidak mematikan reminder yang sudah ada
			copyReminder(&watch, in)
		}
	} else {
		watch = in
		watch.ID = newID()
		watch.Active = true
		watch.CreatedAt = now
		watch.CreatedBy = "search"
		if in.Notify {
			watch.CreatedBy = "reminder"
		}
		// bersihkan field status yang mungkin ikut terkirim
		watch.LastCheckedAt, watch.LastPrice, watch.PrevPrice, watch.LowestPrice, watch.HighestPrice = nil, 0, 0, 0, 0
		watch.LowestAt, watch.LastAlertAt, watch.LastAlertPrice, watch.ChecksCount, watch.LastError = nil, nil, 0, 0, ""
	}
	if err := s.store.Save(watch); err != nil {
		writeErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := s.checker.Check(ctx, watch.ID)
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": err.Error(), "watch": res.Watch})
		return
	}
	writeJSON(w, 200, res)
}

func copyReminder(dst *Watch, src Watch) {
	dst.Notify = src.Notify
	dst.TargetPrice = src.TargetPrice
	dst.DropPercent = src.DropPercent
	dst.Channels = src.Channels
	dst.TelegramChatID, dst.WhatsApp, dst.Email = src.TelegramChatID, src.WhatsApp, src.Email
}

func (s *Server) listWatches(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.store.List())
}

func (s *Server) updateWatch(w http.ResponseWriter, r *http.Request) {
	cur, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	var in struct {
		Watch
		Active *bool   `json:"active"`
		Label  *string `json:"label"`
		Notify *bool   `json:"notify"` // bila dikirim, pengaturan reminder ikut diperbarui
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, errors.New("input tidak valid"))
		return
	}
	if in.Notify != nil {
		in.Watch.Notify = *in.Notify
		copyReminder(&cur, in.Watch)
	}
	if in.Active != nil {
		cur.Active = *in.Active
		if cur.Active && cur.Expired(time.Now()) {
			writeErr(w, 400, errors.New("tanggalnya sudah lewat, tidak bisa diaktifkan lagi"))
			return
		}
	}
	if in.Label != nil && *in.Label != "" {
		cur.Label = *in.Label
	}
	if err := s.store.Save(cur); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, cur)
}

func (s *Server) deleteWatch(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Delete(r.PathValue("id")); err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) checkWatch(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := s.checker.Check(ctx, r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeErr(w, 404, err)
		return
	}
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": err.Error(), "watch": res.Watch})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.store.Get(id); err != nil {
		writeErr(w, 404, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 1000
	}
	h, err := s.store.History(id, limit)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, h)
}

func (s *Server) alerts(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Alerts(r.URL.Query().Get("watch"), 200)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	var in struct{ Channel, To string }
	json.NewDecoder(r.Body).Decode(&in)
	if !s.notifier.Configured()[in.Channel] {
		writeErr(w, 400, errors.New(in.Channel+" belum dikonfigurasi di .env"))
		return
	}
	to := firstNonEmpty(in.To, s.notifier.recipient(in.Channel, Watch{}))
	if to == "" {
		writeErr(w, 400, errors.New("isi penerima dulu"))
		return
	}
	err := s.notifier.Send(r.Context(), in.Channel, to, "✅ Tes Pantau Tiket", "Notifikasi "+in.Channel+" sudah tersambung. Reminder harga turun akan dikirim ke sini.")
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// links: tombol "buka di situs OTA" dengan pencarian yang sudah terisi.
func (s *Server) links(w http.ResponseWriter, r *http.Request) {
	watch, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, OTALinks(watch))
}
