package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

type Checker struct {
	store    *Store
	provider Provider
	notifier *Notifier
	cfg      Config

	mu      sync.Mutex // satu pengecekan per pantauan pada satu waktu
	running map[string]bool

	NextRun time.Time
}

func NewChecker(s *Store, p Provider, n *Notifier, c Config) *Checker {
	return &Checker{store: s, provider: p, notifier: n, cfg: c, running: map[string]bool{}}
}

type CheckResult struct {
	Watch    Watch    `json:"watch"`
	Snapshot Snapshot `json:"snapshot"`
	Alert    *Alert   `json:"alert,omitempty"`
}

// Check mencari harga terbaru untuk satu pantauan, mencatat riwayat, dan mengirim reminder bila harga turun.
func (c *Checker) Check(ctx context.Context, id string) (CheckResult, error) {
	c.mu.Lock()
	if c.running[id] {
		c.mu.Unlock()
		return CheckResult{}, fmt.Errorf("pantauan sedang dicek, coba lagi sebentar")
	}
	c.running[id] = true
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.running, id); c.mu.Unlock() }()

	w, err := c.store.Get(id)
	if err != nil {
		return CheckResult{}, err
	}
	now := time.Now()
	snap := Snapshot{WatchID: id, At: now}
	res, err := c.provider.Search(ctx, w)

	var offers []Offer
	for _, o := range res.Offers {
		if o.Price > 0 {
			offers = append(offers, o)
		}
	}
	sort.SliceStable(offers, func(i, j int) bool { return offers[i].Price < offers[j].Price })
	if max := c.cfg.MaxOffers; max > 0 && len(offers) > max {
		offers = offers[:max]
	}
	if err == nil && len(offers) == 0 {
		err = fmt.Errorf("tidak ada harga ditemukan untuk pencarian ini")
	}

	w.LastCheckedAt = &now
	w.ChecksCount++
	if err != nil {
		snap.Error = err.Error()
		w.LastError = err.Error()
		c.store.AppendSnapshot(snap)
		c.store.Save(w)
		return CheckResult{Watch: w, Snapshot: snap}, err
	}

	min := offers[0]
	snap.Offers, snap.MinPrice, snap.MinSource, snap.Note = offers, min.Price, min.Source, res.Note

	reasons := c.evaluate(w, min.Price)
	prevLast := w.LastPrice
	w.PrevPrice = prevLast
	w.LastPrice, w.LastSource, w.LastError = min.Price, min.Source, ""
	if res.Link != "" {
		w.Link = res.Link
	}
	if w.LowestPrice == 0 || min.Price < w.LowestPrice {
		w.LowestPrice, w.LowestAt = min.Price, &now
	}
	if min.Price > w.HighestPrice {
		w.HighestPrice = min.Price
	}

	var alert *Alert
	if w.Notify && len(reasons) > 0 {
		subject, body := c.message(w, min, prevLast, reasons, res.Note)
		sent, errs := c.notifier.Broadcast(ctx, w, subject, body)
		alert = &Alert{WatchID: w.ID, Label: w.Label, At: now, Price: min.Price, PrevPrice: prevLast,
			Reasons: reasons, Sent: sent, Errors: errs}
		if len(sent) == 0 && len(errs) == 0 {
			alert.Errors = []string{"belum ada channel notifikasi yang dikonfigurasi"}
		}
		c.store.AppendAlert(*alert)
		w.LastAlertAt, w.LastAlertPrice = &now, min.Price
		log.Printf("reminder %q: %s (terkirim: %v, gagal: %v)", w.Label, strings.Join(reasons, "; "), sent, errs)
	}

	if err := c.store.AppendSnapshot(snap); err != nil {
		log.Printf("gagal menyimpan riwayat: %v", err)
	}
	return CheckResult{Watch: w, Snapshot: snap, Alert: alert}, c.store.Save(w)
}

// evaluate menentukan apakah harga baru layak dikirimi reminder.
func (c *Checker) evaluate(w Watch, price float64) []string {
	var reasons []string
	cur := w.Currency
	if w.TargetPrice > 0 && price <= w.TargetPrice && (w.LastAlertPrice == 0 || price < w.LastAlertPrice) {
		reasons = append(reasons, fmt.Sprintf("Sudah di bawah target %s", money(w.TargetPrice, cur)))
	}
	drop := w.DropPercent
	if drop <= 0 {
		drop = c.cfg.DropPercent
	}
	if w.LastPrice > 0 && price < w.LastPrice {
		pct := (w.LastPrice - price) / w.LastPrice * 100
		if pct >= drop {
			reasons = append(reasons, fmt.Sprintf("Turun %.1f%% dari pengecekan sebelumnya (%s)", pct, money(w.LastPrice, cur)))
		}
	}
	if w.LowestPrice > 0 && price < w.LowestPrice && (w.LowestPrice-price)/w.LowestPrice*100 >= 1 {
		reasons = append(reasons, fmt.Sprintf("Harga terendah sejak dipantau (sebelumnya %s)", money(w.LowestPrice, cur)))
	}
	return reasons
}

func (c *Checker) message(w Watch, min Offer, prev float64, reasons []string, note string) (string, string) {
	icon := "✈️"
	if w.Kind == KindHotel {
		icon = "🏨"
	}
	subject := fmt.Sprintf("🔔 Harga turun: %s %s", w.Label, money(min.Price, w.Currency))
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", icon, w.Label)
	if w.Kind == KindFlight {
		fmt.Fprintf(&b, "%d penumpang\n", w.Adults)
	} else {
		fmt.Fprintf(&b, "%d malam · %d tamu\n", w.Nights(), w.Adults)
	}
	fmt.Fprintf(&b, "\nHarga termurah sekarang: %s\nSumber: %s", money(min.Price, w.Currency), min.Source)
	if min.Title != "" && min.Title != min.Source {
		fmt.Fprintf(&b, " (%s)", min.Title)
	}
	b.WriteString("\n")
	if prev > 0 {
		fmt.Fprintf(&b, "Sebelumnya: %s (%+.1f%%)\n", money(prev, w.Currency), (min.Price-prev)/prev*100)
	}
	b.WriteString("\n")
	for _, r := range reasons {
		b.WriteString("• " + r + "\n")
	}
	if note != "" {
		b.WriteString("\n" + note + "\n")
	}
	if link := firstNonEmpty(min.Link, w.Link); link != "" {
		b.WriteString("\nCek & pesan: " + link + "\n")
	}
	if c.cfg.BaseURL != "" {
		b.WriteString("Riwayat harga: " + c.cfg.BaseURL + "/#" + w.ID + "\n")
	}
	return subject, b.String()
}

// CheckAll mengecek semua pantauan aktif. Pantauan yang tanggalnya sudah lewat dinonaktifkan.
func (c *Checker) CheckAll(ctx context.Context) {
	now := time.Now()
	for i, w := range c.store.List() {
		if !w.Active {
			continue
		}
		if w.Expired(now) {
			w.Active = false
			c.store.Save(w)
			log.Printf("pantauan %q dinonaktifkan: tanggal sudah lewat", w.Label)
			continue
		}
		if i > 0 && c.cfg.RequestGap > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.cfg.RequestGap):
			}
		}
		r, err := c.Check(ctx, w.ID)
		if err != nil {
			log.Printf("cek %q gagal: %v", w.Label, err)
			continue
		}
		log.Printf("cek %q: %s (%s)", w.Label, money(r.Snapshot.MinPrice, w.Currency), r.Snapshot.MinSource)
	}
}

// Loop menjalankan CheckAll setiap interval.
func (c *Checker) Loop(ctx context.Context) {
	for {
		c.NextRun = time.Now().Add(c.cfg.Interval)
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.cfg.Interval):
			c.CheckAll(ctx)
		}
	}
}
