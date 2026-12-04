package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

var allChannels = []string{"telegram", "whatsapp", "email"}

// Alamat API (variabel supaya bisa diganti saat pengujian).
var (
	telegramAPI = "https://api.telegram.org"
	fonnteAPI   = "https://api.fonnte.com/send"
)

type Notifier struct {
	cfg    Config
	client *http.Client
}

func NewNotifier(c Config) *Notifier {
	return &Notifier{cfg: c, client: &http.Client{Timeout: 30 * time.Second}}
}

// Configured: channel mana yang kredensialnya sudah diisi.
func (n *Notifier) Configured() map[string]bool {
	return map[string]bool{
		"telegram": n.cfg.TelegramToken != "",
		"whatsapp": n.cfg.FonnteToken != "",
		"email":    n.cfg.SMTPHost != "" && n.cfg.SMTPFrom != "",
	}
}

func (n *Notifier) recipient(ch string, w Watch) string {
	switch ch {
	case "telegram":
		return firstNonEmpty(w.TelegramChatID, n.cfg.TelegramChatID)
	case "whatsapp":
		return firstNonEmpty(w.WhatsApp, n.cfg.WhatsAppTo)
	case "email":
		return firstNonEmpty(w.Email, n.cfg.EmailTo)
	}
	return ""
}

// Broadcast mengirim reminder ke channel pilihan pantauan (atau semua yang aktif).
func (n *Notifier) Broadcast(ctx context.Context, w Watch, subject, body string) (sent, errs []string) {
	chans := w.Channels
	if len(chans) == 0 {
		chans = allChannels
	}
	conf := n.Configured()
	for _, ch := range chans {
		if !conf[ch] {
			if len(w.Channels) > 0 {
				errs = append(errs, ch+": belum dikonfigurasi di .env")
			}
			continue
		}
		to := n.recipient(ch, w)
		if to == "" {
			errs = append(errs, ch+": penerima belum diisi")
			continue
		}
		if err := n.Send(ctx, ch, to, subject, body); err != nil {
			errs = append(errs, ch+": "+err.Error())
		} else {
			sent = append(sent, ch)
		}
	}
	return
}

func (n *Notifier) Send(ctx context.Context, ch, to, subject, body string) error {
	switch ch {
	case "telegram":
		for _, id := range splitList(to) { // boleh beberapa chat id, pisahkan dengan koma
			if err := n.telegram(ctx, id, subject+"\n\n"+body); err != nil {
				return err
			}
		}
		return nil
	case "whatsapp":
		return n.whatsapp(ctx, to, "*"+subject+"*\n\n"+body)
	case "email":
		return n.email(to, subject, body)
	}
	return fmt.Errorf("channel tidak dikenal: %s", ch)
}

func (n *Notifier) telegram(ctx context.Context, chatID, text string) error {
	payload, _ := json.Marshal(map[string]any{"chat_id": chatID, "text": text, "disable_web_page_preview": true})
	u := telegramAPI + "/bot" + n.cfg.TelegramToken + "/sendMessage"
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return scrub(err, n.cfg.TelegramToken)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	json.NewDecoder(resp.Body).Decode(&r)
	if !r.OK {
		return fmt.Errorf("telegram: %s", firstNonEmpty(r.Description, resp.Status))
	}
	return nil
}

// whatsapp lewat Fonnte (gateway WhatsApp yang umum dipakai di Indonesia).
func (n *Notifier) whatsapp(ctx context.Context, target, text string) error {
	form := url.Values{}
	form.Set("target", strings.ReplaceAll(target, " ", ""))
	form.Set("message", text)
	form.Set("countryCode", "62")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fonnteAPI, strings.NewReader(form.Encode()))
	req.Header.Set("Authorization", n.cfg.FonnteToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var r struct {
		Status bool   `json:"status"`
		Reason string `json:"reason"`
	}
	json.Unmarshal(b, &r)
	if !r.Status {
		return fmt.Errorf("fonnte: %s", firstNonEmpty(r.Reason, strings.TrimSpace(string(b)), resp.Status))
	}
	return nil
}

func (n *Notifier) email(to, subject, body string) error {
	c := n.cfg
	addr := net.JoinHostPort(c.SMTPHost, fmt.Sprint(c.SMTPPort))
	rcpts := splitList(to)
	msg := "From: " + c.SMTPFrom + "\r\n" +
		"To: " + strings.Join(rcpts, ", ") + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", subject) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n\r\n" +
		strings.ReplaceAll(body, "\n", "\r\n")
	var auth smtp.Auth
	if c.SMTPUser != "" {
		auth = smtp.PlainAuth("", c.SMTPUser, c.SMTPPass, c.SMTPHost)
	}
	if c.SMTPPort != 465 {
		return smtp.SendMail(addr, auth, c.SMTPFrom, rcpts, []byte(msg)) // STARTTLS otomatis
	}
	// Port 465: TLS langsung
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 20 * time.Second}, "tcp", addr, &tls.Config{ServerName: c.SMTPHost})
	if err != nil {
		return err
	}
	cl, err := smtp.NewClient(conn, c.SMTPHost)
	if err != nil {
		return err
	}
	defer cl.Close()
	if auth != nil {
		if err := cl.Auth(auth); err != nil {
			return err
		}
	}
	if err := cl.Mail(c.SMTPFrom); err != nil {
		return err
	}
	for _, r := range rcpts {
		if err := cl.Rcpt(r); err != nil {
			return err
		}
	}
	wc, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		out = append(out, p)
	}
	return out
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// scrub menghapus token dari pesan error (URL Telegram memuat token bot).
func scrub(err error, secret string) error {
	if secret == "" {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), secret, "***"))
}
