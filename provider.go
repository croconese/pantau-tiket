package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type Result struct {
	Offers []Offer
	Note   string // mis. "Harga tergolong rendah · kisaran biasa Rp1,2–1,6 jt"
	Link   string // tautan ke halaman pencarian
}

type Provider interface {
	Name() string
	Search(ctx context.Context, w Watch) (Result, error)
}

func NewProvider(c Config) Provider {
	if c.Provider == "serpapi" && c.SerpAPIKey != "" {
		return &SerpAPI{Key: c.SerpAPIKey, OTADetail: c.FlightOTADetail, Client: &http.Client{Timeout: 60 * time.Second}}
	}
	return &Demo{}
}

// ---------------------------------------------------------------------------
// SerpApi: Google Flights & Google Hotels.
// Google Flights/Hotels mengumpulkan harga dari maskapai dan banyak OTA
// (Traveloka, tiket.com, Agoda, Booking.com, Trip.com, dll.), jadi satu
// request sudah mewakili banyak aplikasi OTA sekaligus.
// ---------------------------------------------------------------------------

type SerpAPI struct {
	Key       string
	OTADetail bool
	Client    *http.Client
	BaseURL   string // untuk tes; default https://serpapi.com/search.json
}

func (s *SerpAPI) Name() string { return "SerpApi (Google Flights & Google Hotels)" }

func (s *SerpAPI) get(ctx context.Context, params url.Values, out any) error {
	base := s.BaseURL
	if base == "" {
		base = "https://serpapi.com/search.json"
	}
	params.Set("api_key", s.Key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return fmt.Errorf("gagal menghubungi SerpApi: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return err
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	if e.Error != "" {
		return fmt.Errorf("SerpApi: %s", e.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SerpApi HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (s *SerpAPI) Search(ctx context.Context, w Watch) (Result, error) {
	switch w.Kind {
	case KindFlight:
		return s.flights(ctx, w)
	case KindMultiCity:
		return s.multiCity(ctx, w)
	default:
		return s.hotels(ctx, w)
	}
}

// --- Google Flights ---

type gfLeg struct {
	Airline          string                    `json:"airline"`
	FlightNumber     string                    `json:"flight_number"`
	DepartureAirport struct{ ID, Time string } `json:"departure_airport"`
	ArrivalAirport   struct{ ID, Time string } `json:"arrival_airport"`
}

type gfOption struct {
	Flights        []gfLeg `json:"flights"`
	Price          float64 `json:"price"`
	TotalDuration  int     `json:"total_duration"`
	DepartureToken string  `json:"departure_token"`
	BookingToken   string  `json:"booking_token"`
}

type gfResponse struct {
	SearchMetadata struct {
		GoogleFlightsURL string `json:"google_flights_url"`
	} `json:"search_metadata"`
	BestFlights   []gfOption `json:"best_flights"`
	OtherFlights  []gfOption `json:"other_flights"`
	PriceInsights struct {
		LowestPrice       float64   `json:"lowest_price"`
		PriceLevel        string    `json:"price_level"`
		TypicalPriceRange []float64 `json:"typical_price_range"`
	} `json:"price_insights"`
	BookingOptions []struct {
		Together struct {
			BookWith       string  `json:"book_with"`
			Price          float64 `json:"price"`
			BookingRequest struct {
				URL      string `json:"url"`
				PostData string `json:"post_data"`
			} `json:"booking_request"`
		} `json:"together"`
	} `json:"booking_options"`
}

func (s *SerpAPI) flightParams(w Watch) url.Values {
	p := url.Values{}
	p.Set("engine", "google_flights")
	p.Set("departure_id", w.Origin)
	p.Set("arrival_id", w.Destination)
	p.Set("outbound_date", w.DepartDate)
	if w.ReturnDate != "" {
		p.Set("type", "1")
		p.Set("return_date", w.ReturnDate)
	} else {
		p.Set("type", "2")
	}
	p.Set("adults", fmt.Sprint(w.Adults))
	p.Set("travel_class", fmt.Sprint(max(w.Cabin, 1)))
	p.Set("currency", w.Currency)
	p.Set("hl", "id")
	p.Set("gl", "id")
	return p
}

func (s *SerpAPI) flights(ctx context.Context, w Watch) (Result, error) {
	var r gfResponse
	if err := s.get(ctx, s.flightParams(w), &r); err != nil {
		return Result{}, err
	}
	res := parseFlights(r, w.Currency)
	if s.OTADetail && len(res.Offers) > 0 {
		// Harga per-OTA/maskapai untuk penerbangan termurah.
		if extra, err := s.flightBookingOptions(ctx, w, r); err == nil && len(extra) > 0 {
			res.Offers = append(extra, res.Offers...)
		}
	}
	return res, nil
}

// mcLeg adalah satu rute untuk parameter multi_city_json milik Google Flights.
type mcLeg struct {
	DepartureID string `json:"departure_id"`
	ArrivalID   string `json:"arrival_id"`
	Date        string `json:"date"`
}

func (s *SerpAPI) multiCityParams(w Watch) url.Values {
	p := url.Values{}
	p.Set("engine", "google_flights")
	p.Set("type", "3") // multi-city
	legs := make([]mcLeg, len(w.Legs))
	for i, l := range w.Legs {
		legs[i] = mcLeg{DepartureID: l.Origin, ArrivalID: l.Destination, Date: l.Date}
	}
	b, _ := json.Marshal(legs)
	p.Set("multi_city_json", string(b))
	p.Set("adults", fmt.Sprint(w.Adults))
	p.Set("travel_class", fmt.Sprint(max(w.Cabin, 1)))
	p.Set("currency", w.Currency)
	p.Set("hl", "id")
	p.Set("gl", "id")
	return p
}

// multiCity mencari harga untuk rute berbeda kota (tiap rute tanggalnya sendiri).
// Tidak mengambil rincian harga per-OTA (booking_options) seperti pada pencarian
// biasa karena alur token Google Flights untuk multi-kota lebih dari dua tahap.
func (s *SerpAPI) multiCity(ctx context.Context, w Watch) (Result, error) {
	var r gfResponse
	if err := s.get(ctx, s.multiCityParams(w), &r); err != nil {
		return Result{}, err
	}
	return parseFlights(r, w.Currency), nil
}

func parseFlights(r gfResponse, cur string) Result {
	res := Result{Link: r.SearchMetadata.GoogleFlightsURL}
	for _, o := range append(append([]gfOption{}, r.BestFlights...), r.OtherFlights...) {
		if o.Price <= 0 || len(o.Flights) == 0 {
			continue
		}
		var airlines, numbers []string
		for _, l := range o.Flights {
			if !contains(airlines, l.Airline) {
				airlines = append(airlines, l.Airline)
			}
			numbers = append(numbers, l.FlightNumber)
		}
		first, last := o.Flights[0], o.Flights[len(o.Flights)-1]
		stops := "langsung"
		if len(o.Flights) > 1 {
			stops = fmt.Sprintf("%d transit", len(o.Flights)-1)
		}
		res.Offers = append(res.Offers, Offer{
			Source:   strings.Join(airlines, " + "),
			Title:    strings.Join(numbers, ", "),
			Price:    o.Price,
			Currency: cur,
			Detail: fmt.Sprintf("%s %s → %s %s · %s · %s", first.DepartureAirport.ID, hhmm(first.DepartureAirport.Time),
				last.ArrivalAirport.ID, hhmm(last.ArrivalAirport.Time), duration(o.TotalDuration), stops),
			Link: r.SearchMetadata.GoogleFlightsURL,
		})
	}
	pi := r.PriceInsights
	if pi.PriceLevel != "" || len(pi.TypicalPriceRange) == 2 {
		level := map[string]string{"low": "rendah", "typical": "normal", "high": "tinggi"}[pi.PriceLevel]
		if level == "" {
			level = pi.PriceLevel
		}
		res.Note = "Harga saat ini tergolong " + level
		if len(pi.TypicalPriceRange) == 2 {
			res.Note += fmt.Sprintf(" · kisaran biasa %s – %s", money(pi.TypicalPriceRange[0], cur), money(pi.TypicalPriceRange[1], cur))
		}
	}
	return res
}

func (s *SerpAPI) flightBookingOptions(ctx context.Context, w Watch, r gfResponse) ([]Offer, error) {
	all := append(append([]gfOption{}, r.BestFlights...), r.OtherFlights...)
	sort.Slice(all, func(i, j int) bool { return all[i].Price < all[j].Price })
	if len(all) == 0 {
		return nil, nil
	}
	cheapest := all[0]
	token := cheapest.BookingToken
	if token == "" && cheapest.DepartureToken != "" { // pulang-pergi: pilih penerbangan pulang dulu
		p := s.flightParams(w)
		p.Set("departure_token", cheapest.DepartureToken)
		var r2 gfResponse
		if err := s.get(ctx, p, &r2); err != nil {
			return nil, err
		}
		ret := append(append([]gfOption{}, r2.BestFlights...), r2.OtherFlights...)
		sort.Slice(ret, func(i, j int) bool { return ret[i].Price < ret[j].Price })
		for _, o := range ret {
			if o.BookingToken != "" {
				token = o.BookingToken
				break
			}
		}
	}
	if token == "" {
		return nil, nil
	}
	p := s.flightParams(w)
	p.Set("booking_token", token)
	var rb gfResponse
	if err := s.get(ctx, p, &rb); err != nil {
		return nil, err
	}
	title := ""
	if len(cheapest.Flights) > 0 {
		title = cheapest.Flights[0].FlightNumber
	}
	var out []Offer
	for _, b := range rb.BookingOptions {
		t := b.Together
		if t.Price <= 0 || t.BookWith == "" {
			continue
		}
		out = append(out, Offer{Source: t.BookWith, Title: title, Price: t.Price, Currency: w.Currency,
			Detail: "Opsi pemesanan untuk penerbangan termurah", Link: t.BookingRequest.URL, PostData: t.BookingRequest.PostData})
	}
	return out, nil
}

// --- Google Hotels ---

type ghRate struct {
	ExtractedLowest float64 `json:"extracted_lowest"`
}

type ghPrice struct {
	Source       string `json:"source"`
	Link         string `json:"link"`
	RatePerNight ghRate `json:"rate_per_night"`
	TotalRate    ghRate `json:"total_rate"`
}

type ghProperty struct {
	Name          string  `json:"name"`
	Link          string  `json:"link"`
	PropertyToken string  `json:"property_token"`
	OverallRating float64 `json:"overall_rating"`
	HotelClass    string  `json:"hotel_class"`
	RatePerNight  ghRate  `json:"rate_per_night"`
	TotalRate     ghRate  `json:"total_rate"`
}

type ghResponse struct {
	SearchMetadata struct {
		GoogleHotelsURL string `json:"google_hotels_url"`
	} `json:"search_metadata"`
	// Mode daftar (pencarian kota/area)
	Properties []ghProperty `json:"properties"`
	// Mode detail (hotel spesifik / property_token)
	Name              string    `json:"name"`
	Link              string    `json:"link"`
	FeaturedPrices    []ghPrice `json:"featured_prices"`
	Prices            []ghPrice `json:"prices"`
	TypicalPriceRange struct {
		ExtractedLowest  float64 `json:"extracted_lowest"`
		ExtractedHighest float64 `json:"extracted_highest"`
	} `json:"typical_price_range"`
}

func (s *SerpAPI) hotels(ctx context.Context, w Watch) (Result, error) {
	p := url.Values{}
	p.Set("engine", "google_hotels")
	q := w.HotelQuery
	if q == "" {
		q = "hotel"
	}
	p.Set("q", q)
	if w.PropertyToken != "" {
		p.Set("property_token", w.PropertyToken)
	}
	p.Set("check_in_date", w.CheckIn)
	p.Set("check_out_date", w.CheckOut)
	p.Set("adults", fmt.Sprint(w.Adults))
	p.Set("currency", w.Currency)
	p.Set("hl", "id")
	p.Set("gl", "id")
	var r ghResponse
	if err := s.get(ctx, p, &r); err != nil {
		return Result{}, err
	}
	return parseHotels(r, w), nil
}

func parseHotels(r ghResponse, w Watch) Result {
	nights := float64(w.Nights())
	res := Result{Link: r.SearchMetadata.GoogleHotelsURL}
	total := func(rt ghRate, night ghRate) float64 {
		if rt.ExtractedLowest > 0 {
			return rt.ExtractedLowest
		}
		return night.ExtractedLowest * nights
	}
	if len(r.Prices) > 0 || len(r.FeaturedPrices) > 0 {
		// Hotel spesifik → harga per OTA. Ambil harga termurah per sumber.
		best := map[string]Offer{}
		for _, pr := range append(append([]ghPrice{}, r.FeaturedPrices...), r.Prices...) {
			v := total(pr.TotalRate, pr.RatePerNight)
			if v <= 0 || pr.Source == "" {
				continue
			}
			if cur, ok := best[pr.Source]; !ok || v < cur.Price {
				best[pr.Source] = Offer{Source: pr.Source, Title: r.Name, Price: v, Currency: w.Currency,
					Detail: fmt.Sprintf("%s/malam · total %d malam", money(v/nights, w.Currency), int(nights)), Link: pr.Link}
			}
		}
		for _, o := range best {
			res.Offers = append(res.Offers, o)
		}
		if tr := r.TypicalPriceRange; tr.ExtractedLowest > 0 && tr.ExtractedHighest > 0 {
			res.Note = fmt.Sprintf("Kisaran harga biasa %s – %s per malam", money(tr.ExtractedLowest, w.Currency), money(tr.ExtractedHighest, w.Currency))
		}
		return res
	}
	for _, pr := range r.Properties {
		v := total(pr.TotalRate, pr.RatePerNight)
		if v <= 0 {
			continue
		}
		d := fmt.Sprintf("%s/malam", money(v/nights, w.Currency))
		if pr.HotelClass != "" {
			d += " · " + pr.HotelClass
		}
		if pr.OverallRating > 0 {
			d += fmt.Sprintf(" · rating %.1f", pr.OverallRating)
		}
		res.Offers = append(res.Offers, Offer{Source: pr.Name, Title: pr.Name, Price: v, Currency: w.Currency,
			Detail: d, Link: pr.Link, Token: pr.PropertyToken})
	}
	return res
}

// ---------------------------------------------------------------------------
// Demo: data simulasi supaya aplikasi bisa dicoba tanpa API key.
// ---------------------------------------------------------------------------

type Demo struct{}

func (d *Demo) Name() string { return "Mode demo (harga simulasi)" }

func (d *Demo) Search(ctx context.Context, w Watch) (Result, error) {
	h := fnv.New64a()
	h.Write([]byte(w.Key()))
	seed := h.Sum64()
	base := 650_000 + float64(seed%2_500_000)
	t := float64(time.Now().Unix()) / 3600
	wave := 1 + 0.12*math.Sin(t/9+float64(seed%7))
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	var sources []string
	link := "https://www.google.com/travel/flights"
	routeDetail := ""
	switch w.Kind {
	case KindFlight:
		if w.ReturnDate != "" {
			base *= 1.8
		}
		base *= float64(w.Adults)
		sources = []string{"Garuda Indonesia", "Citilink", "Lion Air", "Batik Air", "AirAsia", "Super Air Jet"}
		routeDetail = fmt.Sprintf("%s → %s", w.Origin, w.Destination)
	case KindMultiCity:
		base = 0
		for range w.Legs {
			base += 650_000 + float64(seed%2_500_000)
		}
		base *= float64(w.Adults)
		sources = []string{"Garuda Indonesia", "Citilink", "Lion Air", "Batik Air", "AirAsia", "Super Air Jet"}
		cities := []string{}
		if len(w.Legs) > 0 {
			cities = append(cities, w.Legs[0].Origin)
			for _, l := range w.Legs {
				cities = append(cities, l.Destination)
			}
		}
		routeDetail = strings.Join(cities, " → ")
	default:
		base = (300_000 + float64(seed%1_700_000)) * float64(w.Nights())
		sources = []string{"Traveloka", "tiket.com", "Agoda", "Booking.com", "Trip.com", "Hotels.com", "Expedia", "Klook", "Pegipegi"}
		link = "https://www.google.com/travel/hotels"
	}
	res := Result{Link: link, Note: "Data simulasi — isi SERPAPI_KEY untuk harga asli"}
	siteOf := map[string]string{}
	for _, l := range OTALinks(w) {
		siteOf[l.Name] = l.URL
	}
	for i, src := range sources {
		f := 1 + float64((seed>>(i*4%60))%15)/100 + (rng.Float64()-0.5)*0.08
		price := math.Round(base*wave*f/1000) * 1000
		o := Offer{Source: src, Price: price, Currency: w.Currency, Link: firstNonEmpty(siteOf[src], link)}
		switch w.Kind {
		case KindFlight:
			o.Title = fmt.Sprintf("%s-%d", strings.ToUpper(src[:2]), 100+(seed>>(i*3))%800)
			o.Detail = fmt.Sprintf("%s · %s", routeDetail, []string{"langsung", "1 transit"}[i%2])
		case KindMultiCity:
			o.Title = fmt.Sprintf("%s-%d", strings.ToUpper(src[:2]), 100+(seed>>(i*3))%800)
			o.Detail = fmt.Sprintf("%s · %d rute", routeDetail, len(w.Legs))
		default:
			o.Title = w.HotelQuery
			o.Detail = fmt.Sprintf("%s/malam", money(price/float64(w.Nights()), w.Currency))
		}
		res.Offers = append(res.Offers, o)
	}
	return res, nil
}

// --- helper ---

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hhmm(s string) string { // "2027-02-27 06:10" → "06:10"
	if i := strings.LastIndex(s, " "); i >= 0 {
		return s[i+1:]
	}
	return s
}

func duration(min int) string {
	if min <= 0 {
		return "-"
	}
	return fmt.Sprintf("%dj %dm", min/60, min%60)
}
