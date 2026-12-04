package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const flightsJSON = `{
 "search_metadata": {"google_flights_url": "https://www.google.com/travel/flights?x"},
 "best_flights": [{"flights":[{"airline":"Citilink","flight_number":"QG 690","departure_airport":{"id":"CGK","time":"2027-02-27 06:10"},"arrival_airport":{"id":"DPS","time":"2027-02-27 09:00"}}],"price":1250000,"total_duration":110,"departure_token":"DEP1"}],
 "other_flights": [{"flights":[{"airline":"Lion Air","flight_number":"JT 30","departure_airport":{"id":"CGK","time":"2027-02-27 05:00"}},{"airline":"Wings Air","flight_number":"IW 1","arrival_airport":{"id":"DPS","time":"2027-02-27 11:00"}}],"price":1100000,"total_duration":300,"departure_token":"DEP2"}],
 "price_insights": {"lowest_price":1100000,"price_level":"low","typical_price_range":[1200000,1600000]}
}`

const returnJSON = `{"best_flights":[{"flights":[{"airline":"Citilink","flight_number":"QG 691"}],"price":1100000,"booking_token":"BOOK1"}]}`

const bookingJSON = `{"booking_options":[
 {"together":{"book_with":"Traveloka","price":1080000,"booking_request":{"url":"https://www.google.com/travel/clk/f","post_data":"u=ABC"}}},
 {"together":{"book_with":"Lion Air","price":1100000}}]}`

const hotelDetailJSON = `{
 "name":"Swissotel Al Maqam",
 "featured_prices":[{"source":"Agoda","rate_per_night":{"extracted_lowest":2000000},"total_rate":{"extracted_lowest":6000000}}],
 "prices":[
   {"source":"Agoda","rate_per_night":{"extracted_lowest":1900000},"total_rate":{"extracted_lowest":5700000}},
   {"source":"Traveloka","rate_per_night":{"extracted_lowest":1950000}},
   {"source":"Booking.com","total_rate":{"extracted_lowest":6100000}}],
 "typical_price_range":{"extracted_lowest":1500000,"extracted_highest":2500000}
}`

const hotelListJSON = `{"properties":[
 {"name":"Hotel A","property_token":"TA","rate_per_night":{"extracted_lowest":500000},"total_rate":{"extracted_lowest":1500000},"overall_rating":4.3,"hotel_class":"Hotel bintang 4"},
 {"name":"Hotel B","property_token":"TB","rate_per_night":{"extracted_lowest":300000}}]}`

func future(days int) string { return time.Now().AddDate(0, 0, days).Format(dateLayout) }

func TestParseFlights(t *testing.T) {
	var r gfResponse
	if err := json.Unmarshal([]byte(flightsJSON), &r); err != nil {
		t.Fatal(err)
	}
	res := parseFlights(r, "IDR")
	if len(res.Offers) != 2 {
		t.Fatalf("want 2 offers, got %d", len(res.Offers))
	}
	o := res.Offers[1]
	if o.Source != "Lion Air + Wings Air" || o.Price != 1100000 || !strings.Contains(o.Detail, "1 transit") {
		t.Fatalf("bad offer: %+v", o)
	}
	if !strings.Contains(res.Note, "rendah") || !strings.Contains(res.Note, "Rp1.200.000") {
		t.Fatalf("bad note: %q", res.Note)
	}
}

func TestParseHotelsDetailAndList(t *testing.T) {
	w := Watch{Kind: KindHotel, CheckIn: "2027-02-27", CheckOut: "2027-03-02", Currency: "IDR"} // 3 malam
	var r ghResponse
	json.Unmarshal([]byte(hotelDetailJSON), &r)
	res := parseHotels(r, w)
	got := map[string]float64{}
	for _, o := range res.Offers {
		got[o.Source] = o.Price
	}
	if got["Agoda"] != 5700000 || got["Traveloka"] != 5850000 || got["Booking.com"] != 6100000 || len(got) != 3 {
		t.Fatalf("bad per-OTA prices: %v", got)
	}
	var r2 ghResponse
	json.Unmarshal([]byte(hotelListJSON), &r2)
	res2 := parseHotels(r2, w)
	if len(res2.Offers) != 2 || res2.Offers[1].Price != 900000 || res2.Offers[0].Token != "TA" {
		t.Fatalf("bad list: %+v", res2.Offers)
	}
}

func TestSerpAPIRoundTripOTADetail(t *testing.T) {
	var calls []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("api_key") != "k" || q.Get("currency") != "IDR" || q.Get("type") != "1" {
			t.Errorf("bad params: %v", q)
		}
		switch {
		case q.Get("booking_token") != "":
			calls = append(calls, "booking")
			w.Write([]byte(bookingJSON))
		case q.Get("departure_token") != "":
			calls = append(calls, "return:"+q.Get("departure_token"))
			w.Write([]byte(returnJSON))
		default:
			calls = append(calls, "search")
			w.Write([]byte(flightsJSON))
		}
	}))
	defer ts.Close()
	s := &SerpAPI{Key: "k", OTADetail: true, Client: ts.Client(), BaseURL: ts.URL}
	w := Watch{Kind: KindFlight, Origin: "CGK", Destination: "DPS", DepartDate: future(30), ReturnDate: future(35), Adults: 1, Cabin: 1, Currency: "IDR"}
	res, err := s.Search(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "search,return:DEP2,booking" {
		t.Fatalf("calls: %v", calls)
	}
	if res.Offers[0].Source != "Traveloka" || res.Offers[0].Price != 1080000 || res.Offers[0].PostData != "u=ABC" {
		t.Fatalf("OTA offer missing: %+v", res.Offers[0])
	}
}

func TestSerpAPIError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"Invalid API key."}`))
	}))
	defer ts.Close()
	s := &SerpAPI{Key: "bad", Client: ts.Client(), BaseURL: ts.URL}
	_, err := s.Search(context.Background(), Watch{Kind: KindHotel, HotelQuery: "x", CheckIn: future(1), CheckOut: future(2)})
	if err == nil || !strings.Contains(err.Error(), "Invalid API key") {
		t.Fatalf("want api error, got %v", err)
	}
}

type seqProvider struct{ prices []float64 }

func (p *seqProvider) Name() string { return "seq" }
func (p *seqProvider) Search(ctx context.Context, w Watch) (Result, error) {
	v := p.prices[0]
	p.prices = p.prices[1:]
	return Result{Offers: []Offer{{Source: "Traveloka", Price: v, Currency: "IDR"}, {Source: "Agoda", Price: v + 50000, Currency: "IDR"}}}, nil
}

func TestCheckerAlerts(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	cfg := Config{DropPercent: 3, MaxOffers: 10}
	prov := &seqProvider{prices: []float64{1_000_000, 995_000, 950_000, 960_000, 940_000, 800_000}}
	ch := NewChecker(store, prov, NewNotifier(cfg), cfg)
	w := Watch{Kind: KindHotel, HotelQuery: "Hotel A", CheckIn: future(10), CheckOut: future(12), Notify: true, TargetPrice: 850_000}
	if err := w.Normalize(time.Now()); err != nil {
		t.Fatal(err)
	}
	w.ID, w.Active = "w1", true
	store.Save(w)

	var alerted []bool
	for range 6 {
		r, err := ch.Check(context.Background(), "w1")
		if err != nil {
			t.Fatal(err)
		}
		alerted = append(alerted, r.Alert != nil)
	}
	// 1.000.000 pertama: tidak ada pembanding · 995rb: turun 0,5% · 950rb: turun 4% → alert
	// 960rb: naik · 940rb: turun 2%, terendah baru turun 1,05% → alert · 800rb: di bawah target → alert
	want := []bool{false, false, true, false, true, true}
	for i := range want {
		if alerted[i] != want[i] {
			t.Fatalf("check %d: alert=%v want %v (all: %v)", i, alerted[i], want[i], alerted)
		}
	}
	got, _ := store.Get("w1")
	if got.LowestPrice != 800_000 || got.HighestPrice != 1_000_000 || got.ChecksCount != 6 || got.PrevPrice != 940_000 {
		t.Fatalf("bad stats: %+v", got)
	}
	hist, _ := store.History("w1", 0)
	if len(hist) != 6 || hist[5].MinSource != "Traveloka" || len(hist[5].Offers) != 2 {
		t.Fatalf("bad history: %d", len(hist))
	}
	alerts, _ := store.Alerts("w1", 0)
	if len(alerts) != 3 || !strings.Contains(strings.Join(alerts[0].Reasons, ";"), "target") {
		t.Fatalf("bad alerts: %+v", alerts)
	}
}

func TestNormalize(t *testing.T) {
	w := Watch{Kind: KindFlight, Origin: "cgk", Destination: "jed", DepartDate: future(5)}
	if err := w.Normalize(time.Now()); err != nil || w.Origin != "CGK" || w.Currency != "IDR" || w.Adults != 1 {
		t.Fatalf("normalize: %v %+v", err, w)
	}
	bad := Watch{Kind: KindFlight, Origin: "Jakarta", Destination: "JED", DepartDate: future(5)}
	if bad.Normalize(time.Now()) == nil {
		t.Fatal("want IATA error")
	}
	past := Watch{Kind: KindHotel, HotelQuery: "x", CheckIn: "2020-01-01", CheckOut: "2020-01-02"}
	if past.Normalize(time.Now()) == nil {
		t.Fatal("want past-date error")
	}
	if money(1234567, "IDR") != "Rp1.234.567" {
		t.Fatal(money(1234567, "IDR"))
	}
}

func TestNormalizeMultiCity(t *testing.T) {
	w := Watch{Kind: KindMultiCity, Legs: []Leg{
		{Origin: "cgk", Destination: "dps", Date: future(10)},
		{Origin: "dps", Destination: "sin", Date: future(15)},
		{Origin: "sin", Destination: "cgk", Date: future(20)},
	}}
	if err := w.Normalize(time.Now()); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if w.Legs[0].Origin != "CGK" || w.Legs[1].Destination != "SIN" {
		t.Fatalf("legs not uppercased: %+v", w.Legs)
	}
	if w.Origin != "" || w.DepartDate != "" {
		t.Fatalf("single-flight fields should be cleared: %+v", w)
	}
	if !strings.Contains(w.DefaultLabel(), "CGK → DPS → SIN → CGK") {
		t.Fatalf("bad label: %s", w.DefaultLabel())
	}
	if w.Expired(time.Now()) {
		t.Fatal("should not be expired")
	}

	tooFew := Watch{Kind: KindMultiCity, Legs: []Leg{{Origin: "CGK", Destination: "DPS", Date: future(5)}}}
	if tooFew.Normalize(time.Now()) == nil {
		t.Fatal("want error: minimal 2 rute")
	}
	outOfOrder := Watch{Kind: KindMultiCity, Legs: []Leg{
		{Origin: "CGK", Destination: "DPS", Date: future(10)},
		{Origin: "DPS", Destination: "SIN", Date: future(5)},
	}}
	if outOfOrder.Normalize(time.Now()) == nil {
		t.Fatal("want error: tanggal harus urut")
	}
	badCode := Watch{Kind: KindMultiCity, Legs: []Leg{
		{Origin: "CGK,HLP", Destination: "DPS", Date: future(5)},
		{Origin: "DPS", Destination: "SIN", Date: future(10)},
	}}
	if badCode.Normalize(time.Now()) == nil {
		t.Fatal("want error: kode bandara rute harus satu kode IATA")
	}
}

func TestSerpAPIMultiCityParams(t *testing.T) {
	var gotParams url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotParams = r.URL.Query()
		w.Write([]byte(flightsJSON))
	}))
	defer ts.Close()
	s := &SerpAPI{Key: "k", Client: ts.Client(), BaseURL: ts.URL}
	watch := Watch{Kind: KindMultiCity, Adults: 2, Cabin: 1, Currency: "IDR", Legs: []Leg{
		{Origin: "CGK", Destination: "DPS", Date: "2027-02-27"},
		{Origin: "DPS", Destination: "SIN", Date: "2027-03-01"},
	}}
	if _, err := s.Search(context.Background(), watch); err != nil {
		t.Fatal(err)
	}
	if gotParams.Get("type") != "3" {
		t.Fatalf("want type=3, got %v", gotParams)
	}
	var legs []mcLeg
	if err := json.Unmarshal([]byte(gotParams.Get("multi_city_json")), &legs); err != nil {
		t.Fatal(err)
	}
	if len(legs) != 2 || legs[0].DepartureID != "CGK" || legs[1].ArrivalID != "SIN" {
		t.Fatalf("bad legs: %+v", legs)
	}
}

func TestNotifierTelegramWhatsApp(t *testing.T) {
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/botTOKEN/sendMessage"):
			var m map[string]any
			json.NewDecoder(r.Body).Decode(&m)
			got = append(got, "tg:"+m["chat_id"].(string))
			w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/send":
			r.ParseForm()
			if r.Header.Get("Authorization") != "FT" {
				w.Write([]byte(`{"status":false,"reason":"invalid token"}`))
				return
			}
			got = append(got, "wa:"+r.Form.Get("target"))
			w.Write([]byte(`{"status":true}`))
		}
	}))
	defer ts.Close()
	telegramAPI, fonnteAPI = ts.URL, ts.URL+"/send"
	n := NewNotifier(Config{TelegramToken: "TOKEN", TelegramChatID: "111,222", FonnteToken: "FT", WhatsAppTo: "0812"})
	sent, errs := n.Broadcast(context.Background(), Watch{}, "subj", "body")
	if strings.Join(sent, ",") != "telegram,whatsapp" || len(errs) != 0 {
		t.Fatalf("sent=%v errs=%v", sent, errs)
	}
	if strings.Join(got, ",") != "tg:111,tg:222,wa:0812" {
		t.Fatalf("got %v", got)
	}
	bad := NewNotifier(Config{FonnteToken: "WRONG", WhatsAppTo: "0812"})
	if err := bad.Send(context.Background(), "whatsapp", "0812", "s", "b"); err == nil || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("want fonnte error, got %v", err)
	}
}

func TestOTALinks(t *testing.T) {
	f := Watch{Kind: KindFlight, Origin: "CGK,HLP", Destination: "JED", DepartDate: "2027-02-27", ReturnDate: "2027-03-12", Adults: 2, Cabin: 1, Currency: "IDR"}
	got := map[string]string{}
	for _, l := range OTALinks(f) {
		got[l.Name] = l.URL
	}
	want := map[string]string{
		"Kayak":      "https://www.kayak.com/flights/CGK-JED/2027-02-27/2027-03-12/2adults?sort=price_a",
		"Skyscanner": "https://www.skyscanner.co.id/transport/flights/cgk/jed/270227/270312/?adultsv2=2&cabinclass=economy&currency=IDR",
		"Traveloka":  "https://www.traveloka.com/id-id/flight/fullsearch?ap=CGK.JED&dt=27-02-2027.12-03-2027&ps=2.0.0&sc=ECONOMY",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s:\n got %s\nwant %s", k, got[k], v)
		}
	}
	for _, k := range []string{"Google Flights", "tiket.com", "Trip.com", "Momondo", "Expedia", "Kiwi.com"} {
		if got[k] == "" {
			t.Errorf("missing %s", k)
		}
	}
	h := Watch{Kind: KindHotel, HotelQuery: "Swissotel Makkah", CheckIn: "2027-02-27", CheckOut: "2027-03-12", Adults: 2, Currency: "IDR"}
	names := []string{}
	for _, l := range OTALinks(h) {
		names = append(names, l.Name)
		if l.Name == "Booking.com" && !strings.Contains(l.URL, "ss=Swissotel+Makkah&checkin=2027-02-27&checkout=2027-03-12&group_adults=2") {
			t.Errorf("booking: %s", l.URL)
		}
		if l.Name == "Klook" && (l.Exact || !strings.Contains(l.URL, "site%3Aklook.com")) {
			t.Errorf("klook: %+v", l)
		}
	}
	for _, k := range []string{"Agoda", "Traveloka", "tiket.com", "Trip.com", "Klook", "Booking.com", "Hotels.com", "Expedia", "Kayak", "Airbnb", "Trivago", "Pegipegi"} {
		if !contains(names, k) {
			t.Errorf("missing %s in %v", k, names)
		}
	}
}
