package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Kind string

const (
	KindFlight    Kind = "flight"
	KindHotel     Kind = "hotel"
	KindMultiCity Kind = "multicity" // pesawat dengan beberapa rute berbeda kota, tiap rute tanggalnya sendiri
)

// Leg adalah satu rute dalam pencarian multi-kota.
type Leg struct {
	Origin      string `json:"origin"`      // kode IATA, satu bandara saja
	Destination string `json:"destination"` // kode IATA
	Date        string `json:"date"`        // 2006-01-02
}

// Watch adalah satu rute/hotel yang dicari & dipantau harganya.
type Watch struct {
	ID    string `json:"id"`
	Kind  Kind   `json:"kind"`
	Label string `json:"label"`

	// Pesawat
	Origin      string `json:"origin,omitempty"`      // kode IATA, boleh lebih dari satu: "CGK,HLP"
	Destination string `json:"destination,omitempty"` // kode IATA
	DepartDate  string `json:"depart_date,omitempty"` // 2006-01-02
	ReturnDate  string `json:"return_date,omitempty"` // kosong = sekali jalan
	Cabin       int    `json:"cabin,omitempty"`       // 1 ekonomi, 2 premium ekonomi, 3 bisnis, 4 first
	Legs        []Leg  `json:"legs,omitempty"`        // dipakai bila Kind = multicity

	// Hotel
	HotelQuery    string `json:"hotel_query,omitempty"`    // nama hotel atau kota
	PropertyToken string `json:"property_token,omitempty"` // token hotel spesifik (harga per-OTA)
	CheckIn       string `json:"check_in,omitempty"`
	CheckOut      string `json:"check_out,omitempty"`

	Adults   int    `json:"adults"`
	Currency string `json:"currency"`

	// Reminder
	Notify         bool     `json:"notify"`
	TargetPrice    float64  `json:"target_price,omitempty"`
	DropPercent    float64  `json:"drop_percent,omitempty"` // 0 = pakai default
	Channels       []string `json:"channels,omitempty"`     // telegram, whatsapp, email; kosong = semua yang aktif
	TelegramChatID string   `json:"telegram_chat_id,omitempty"`
	WhatsApp       string   `json:"whatsapp,omitempty"`
	Email          string   `json:"email,omitempty"`

	Active    bool      `json:"active"`
	CreatedBy string    `json:"created_by"` // "search" (otomatis dari pencarian) atau "reminder"
	CreatedAt time.Time `json:"created_at"`

	// Status terakhir
	LastCheckedAt  *time.Time `json:"last_checked_at,omitempty"`
	LastPrice      float64    `json:"last_price,omitempty"`
	PrevPrice      float64    `json:"prev_price,omitempty"`
	LastSource     string     `json:"last_source,omitempty"`
	LowestPrice    float64    `json:"lowest_price,omitempty"`
	LowestAt       *time.Time `json:"lowest_at,omitempty"`
	HighestPrice   float64    `json:"highest_price,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	LastAlertAt    *time.Time `json:"last_alert_at,omitempty"`
	LastAlertPrice float64    `json:"last_alert_price,omitempty"`
	Link           string     `json:"link,omitempty"`
	ChecksCount    int        `json:"checks_count"`
}

// Offer adalah satu harga dari satu sumber (OTA / maskapai / hotel).
type Offer struct {
	Source   string  `json:"source"`
	Title    string  `json:"title,omitempty"`
	Price    float64 `json:"price"`
	Currency string  `json:"currency"`
	Detail   string  `json:"detail,omitempty"`
	Link     string  `json:"link,omitempty"`
	Token    string  `json:"token,omitempty"`     // property_token untuk hotel
	PostData string  `json:"post_data,omitempty"` // link pemesanan Google Flights harus dibuka dengan POST
}

type Snapshot struct {
	WatchID   string    `json:"watch_id"`
	At        time.Time `json:"at"`
	MinPrice  float64   `json:"min_price,omitempty"`
	MinSource string    `json:"min_source,omitempty"`
	Offers    []Offer   `json:"offers,omitempty"`
	Note      string    `json:"note,omitempty"`
	Error     string    `json:"error,omitempty"`
}

type Alert struct {
	WatchID   string    `json:"watch_id"`
	Label     string    `json:"label"`
	At        time.Time `json:"at"`
	Price     float64   `json:"price"`
	PrevPrice float64   `json:"prev_price,omitempty"`
	Reasons   []string  `json:"reasons"`
	Sent      []string  `json:"sent,omitempty"`
	Errors    []string  `json:"errors,omitempty"`
}

const dateLayout = "2006-01-02"

var iataRe = regexp.MustCompile(`^[A-Z]{3}(,[A-Z]{3})*$`)
var iataSingleRe = regexp.MustCompile(`^[A-Z]{3}$`)

// Normalize merapikan input dan memvalidasinya.
func (w *Watch) Normalize(now time.Time) error {
	w.Origin = strings.ToUpper(strings.ReplaceAll(w.Origin, " ", ""))
	w.Destination = strings.ToUpper(strings.ReplaceAll(w.Destination, " ", ""))
	w.HotelQuery = strings.TrimSpace(w.HotelQuery)
	w.Currency = strings.ToUpper(strings.TrimSpace(w.Currency))
	if w.Currency == "" {
		w.Currency = "IDR"
	}
	if w.Adults <= 0 {
		w.Adults = 1
	}
	today := now.Format(dateLayout)
	switch w.Kind {
	case KindFlight:
		if !iataRe.MatchString(w.Origin) || !iataRe.MatchString(w.Destination) {
			return fmt.Errorf("kode bandara harus kode IATA 3 huruf, mis. CGK atau CGK,HLP")
		}
		if w.Origin == w.Destination {
			return fmt.Errorf("bandara asal dan tujuan sama")
		}
		if err := checkDate(w.DepartDate, "tanggal berangkat"); err != nil {
			return err
		}
		if w.DepartDate < today {
			return fmt.Errorf("tanggal berangkat sudah lewat")
		}
		if w.ReturnDate != "" {
			if err := checkDate(w.ReturnDate, "tanggal pulang"); err != nil {
				return err
			}
			if w.ReturnDate < w.DepartDate {
				return fmt.Errorf("tanggal pulang sebelum tanggal berangkat")
			}
		}
		if w.Cabin < 1 || w.Cabin > 4 {
			w.Cabin = 1
		}
		w.HotelQuery, w.PropertyToken, w.CheckIn, w.CheckOut = "", "", "", ""
		w.Legs = nil
	case KindMultiCity:
		if len(w.Legs) < 2 {
			return fmt.Errorf("multi-kota minimal 2 rute")
		}
		if len(w.Legs) > 6 {
			return fmt.Errorf("multi-kota maksimal 6 rute")
		}
		prevDate := ""
		for i := range w.Legs {
			leg := &w.Legs[i]
			leg.Origin = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(leg.Origin), " ", ""))
			leg.Destination = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(leg.Destination), " ", ""))
			leg.Date = strings.TrimSpace(leg.Date)
			if !iataSingleRe.MatchString(leg.Origin) || !iataSingleRe.MatchString(leg.Destination) {
				return fmt.Errorf("rute %d: kode bandara harus kode IATA 3 huruf, mis. CGK", i+1)
			}
			if leg.Origin == leg.Destination {
				return fmt.Errorf("rute %d: bandara asal dan tujuan sama", i+1)
			}
			if err := checkDate(leg.Date, fmt.Sprintf("tanggal rute %d", i+1)); err != nil {
				return err
			}
			if leg.Date < today {
				return fmt.Errorf("rute %d: tanggalnya sudah lewat", i+1)
			}
			if prevDate != "" && leg.Date < prevDate {
				return fmt.Errorf("rute %d: tanggal harus urut, tidak boleh sebelum rute sebelumnya", i+1)
			}
			prevDate = leg.Date
		}
		if w.Cabin < 1 || w.Cabin > 4 {
			w.Cabin = 1
		}
		w.Origin, w.Destination, w.DepartDate, w.ReturnDate = "", "", "", ""
		w.HotelQuery, w.PropertyToken, w.CheckIn, w.CheckOut = "", "", "", ""
	case KindHotel:
		if w.HotelQuery == "" && w.PropertyToken == "" {
			return fmt.Errorf("nama hotel atau kota wajib diisi")
		}
		if err := checkDate(w.CheckIn, "tanggal check-in"); err != nil {
			return err
		}
		if err := checkDate(w.CheckOut, "tanggal check-out"); err != nil {
			return err
		}
		if w.CheckIn < today {
			return fmt.Errorf("tanggal check-in sudah lewat")
		}
		if w.CheckOut <= w.CheckIn {
			return fmt.Errorf("check-out harus setelah check-in")
		}
		w.Origin, w.Destination, w.DepartDate, w.ReturnDate, w.Cabin = "", "", "", "", 0
		w.Legs = nil
	default:
		return fmt.Errorf("jenis harus flight, multicity, atau hotel")
	}
	if w.Label == "" {
		w.Label = w.DefaultLabel()
	}
	return nil
}

func checkDate(s, name string) error {
	if _, err := time.Parse(dateLayout, s); err != nil {
		return fmt.Errorf("%s tidak valid (format YYYY-MM-DD)", name)
	}
	return nil
}

func (w Watch) DefaultLabel() string {
	switch w.Kind {
	case KindFlight:
		l := fmt.Sprintf("%s → %s, %s", w.Origin, w.Destination, idDate(w.DepartDate))
		if w.ReturnDate != "" {
			l += " (PP " + idDate(w.ReturnDate) + ")"
		}
		return l
	case KindMultiCity:
		if len(w.Legs) == 0 {
			return "Multi-kota"
		}
		cities := []string{w.Legs[0].Origin}
		for _, l := range w.Legs {
			cities = append(cities, l.Destination)
		}
		return fmt.Sprintf("%s, mulai %s", strings.Join(cities, " → "), idDate(w.Legs[0].Date))
	default:
		return fmt.Sprintf("%s, %s – %s", w.HotelQuery, idDate(w.CheckIn), idDate(w.CheckOut))
	}
}

// Key dipakai agar pencarian yang sama tidak membuat pantauan ganda.
func (w Watch) Key() string {
	switch w.Kind {
	case KindFlight:
		return strings.Join([]string{"flight", w.Origin, w.Destination, w.DepartDate, w.ReturnDate,
			fmt.Sprint(w.Adults), fmt.Sprint(w.Cabin), w.Currency}, "|")
	case KindMultiCity:
		parts := []string{"multicity"}
		for _, l := range w.Legs {
			parts = append(parts, l.Origin, l.Destination, l.Date)
		}
		parts = append(parts, fmt.Sprint(w.Adults), fmt.Sprint(w.Cabin), w.Currency)
		return strings.Join(parts, "|")
	default:
		return strings.Join([]string{"hotel", strings.ToLower(w.HotelQuery), w.PropertyToken, w.CheckIn, w.CheckOut,
			fmt.Sprint(w.Adults), w.Currency}, "|")
	}
}

// Expired: tanggal berangkat / rute pertama / check-in sudah lewat.
func (w Watch) Expired(now time.Time) bool {
	d := w.DepartDate
	switch w.Kind {
	case KindHotel:
		d = w.CheckIn
	case KindMultiCity:
		if len(w.Legs) == 0 {
			return false
		}
		d = w.Legs[0].Date
	}
	return d != "" && d < now.Format(dateLayout)
}

func (w Watch) Nights() int {
	a, err1 := time.Parse(dateLayout, w.CheckIn)
	b, err2 := time.Parse(dateLayout, w.CheckOut)
	if err1 != nil || err2 != nil {
		return 1
	}
	n := int(b.Sub(a).Hours() / 24)
	if n < 1 {
		n = 1
	}
	return n
}

var idMonths = []string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}

func idDate(s string) string {
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return s
	}
	return fmt.Sprintf("%d %s %d", t.Day(), idMonths[t.Month()-1], t.Year())
}

// money memformat harga: IDR → "Rp1.234.000", lainnya → "USD 123.45".
func money(v float64, cur string) string {
	if cur == "" || cur == "IDR" {
		return "Rp" + thousands(int64(v+0.5))
	}
	return fmt.Sprintf("%s %.2f", cur, v)
}

func thousands(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
