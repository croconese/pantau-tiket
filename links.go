package main

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OTALink adalah tombol "buka di situs X" dengan pencarian yang sudah terisi (rute/hotel, tanggal, jumlah orang).
// Harga di situs-situs ini tidak diambil otomatis; tombol ini untuk membandingkan manual di OTA yang
// tidak muncul di hasil Google (mis. Kayak, Skyscanner, Klook).
type OTALink struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Region string `json:"region"` // "lokal" atau "global"
	Exact  bool   `json:"exact"`  // true = langsung ke hasil pencarian; false = lewat pencarian Google di situs tsb.
}

func OTALinks(w Watch) []OTALink {
	switch w.Kind {
	case KindFlight:
		return flightLinks(w)
	case KindMultiCity:
		return multiCityLinks(w)
	default:
		return hotelLinks(w)
	}
}

// multiCityLinks: kebanyakan OTA tidak punya URL pencarian multi-kota yang seragam,
// jadi cukup satu tombol ke Google Flights dengan rute & tanggalnya sudah dijelaskan di teks pencarian.
func multiCityLinks(w Watch) []OTALink {
	if len(w.Legs) == 0 {
		return nil
	}
	n := itoa(w.Adults)
	var parts []string
	for _, l := range w.Legs {
		parts = append(parts, l.Origin+"-"+l.Destination+" "+l.Date)
	}
	gq := "Multi-city flights " + strings.Join(parts, ", ") + " " + n + " adults"
	return []OTALink{{Name: "Google Flights", Region: "global", Exact: true,
		URL: "https://www.google.com/travel/flights?hl=id&curr=" + w.Currency + "&q=" + url.QueryEscape(gq)}}
}

func firstCode(s string) string { c, _, _ := strings.Cut(s, ","); return c }

func reformat(d, layout string) string {
	t, err := time.Parse(dateLayout, d)
	if err != nil {
		return d
	}
	return t.Format(layout)
}

func flightLinks(w Watch) []OTALink {
	o, d := firstCode(w.Origin), firstCode(w.Destination)
	lo, ld := strings.ToLower(o), strings.ToLower(d)
	dep, ret := w.DepartDate, w.ReturnDate
	rt := ret != ""
	n := itoa(w.Adults)
	cabin := map[int][4]string{ // kayak, skyscanner, traveloka, expedia
		1: {"", "economy", "ECONOMY", "economy"},
		2: {"/premium", "premiumeconomy", "PREMIUM_ECONOMY", "premium_economy"},
		3: {"/business", "business", "BUSINESS", "business"},
		4: {"/first", "first", "FIRST", "first"},
	}[max(1, min(4, w.Cabin))]

	var L []OTALink
	add := func(name, region, u string) { L = append(L, OTALink{Name: name, URL: u, Region: region, Exact: true}) }

	gq := "Flights from " + o + " to " + d + " on " + dep
	if rt {
		gq += " through " + ret
	}
	add("Google Flights", "global", "https://www.google.com/travel/flights?hl=id&curr="+w.Currency+"&q="+url.QueryEscape(gq))

	// Lokal / Asia
	tvDates := reformat(dep, "02-01-2006")
	if rt {
		tvDates += "." + reformat(ret, "02-01-2006")
	}
	add("Traveloka", "lokal", "https://www.traveloka.com/id-id/flight/fullsearch?ap="+o+"."+d+"&dt="+tvDates+"&ps="+n+".0.0&sc="+cabin[2])
	tk := url.Values{"d": {o}, "a": {d}, "date": {dep}, "adult": {n}, "child": {"0"}, "infant": {"0"},
		"class": {strings.ToLower(cabin[2])}, "dType": {"AIRPORT"}, "aType": {"AIRPORT"}, "type": {"depart"}}
	if rt {
		tk.Set("returnDate", ret)
	}
	add("tiket.com", "lokal", "https://www.tiket.com/pesawat/search?"+tk.Encode())
	tc := url.Values{"dcity": {lo}, "acity": {ld}, "ddate": {dep}, "quantity": {n}, "class": {"y"}, "triptype": {"ow"}, "curr": {w.Currency}}
	if rt {
		tc.Set("triptype", "rt")
		tc.Set("rdate", ret)
	}
	add("Trip.com", "lokal", "https://id.trip.com/flights/showfarefirst?"+tc.Encode())
	add("Agoda", "lokal", siteSearch("agoda.com", "tiket pesawat "+o+" "+d))
	L[len(L)-1].Exact = false

	// Global
	kp := o + "-" + d + "/" + dep
	if rt {
		kp += "/" + ret
	}
	kp += "/" + n + "adults" + cabin[0] + "?sort=price_a"
	add("Kayak", "global", "https://www.kayak.com/flights/"+kp)
	add("Momondo", "global", "https://www.momondo.com/flight-search/"+kp)
	sk := "https://www.skyscanner.co.id/transport/flights/" + lo + "/" + ld + "/" + reformat(dep, "060102") + "/"
	if rt {
		sk += reformat(ret, "060102") + "/"
	}
	add("Skyscanner", "global", sk+"?adultsv2="+n+"&cabinclass="+cabin[1]+"&currency="+w.Currency)
	ex := "https://www.expedia.com/Flights-Search?mode=search&passengers=adults:" + n +
		"&options=cabinclass:" + cabin[3] + "&leg1=" + url.QueryEscape("from:"+o+",to:"+d+",departure:"+reformat(dep, "01/02/2006")+"TANYT")
	if rt {
		ex += "&trip=roundtrip&leg2=" + url.QueryEscape("from:"+d+",to:"+o+",departure:"+reformat(ret, "01/02/2006")+"TANYT")
	} else {
		ex += "&trip=oneway"
	}
	add("Expedia", "global", ex)
	kw := "https://www.kiwi.com/id/search/results/" + lo + "/" + ld + "/" + dep
	if rt {
		kw += "/" + ret
	} else {
		kw += "/no-return"
	}
	add("Kiwi.com", "global", kw+"?adults="+n)
	return L
}

func hotelLinks(w Watch) []OTALink {
	q := w.HotelQuery
	in, out, n := w.CheckIn, w.CheckOut, itoa(w.Adults)
	qe := url.QueryEscape(q)
	var L []OTALink
	exact := func(name, region, u string) { L = append(L, OTALink{Name: name, URL: u, Region: region, Exact: true}) }
	viaGoogle := func(name, region, domain string) {
		L = append(L, OTALink{Name: name, URL: siteSearch(domain, q), Region: region})
	}

	exact("Google Hotels", "global", "https://www.google.com/travel/search?hl=id&curr="+w.Currency+"&q="+qe+
		"&checkin="+in+"&checkout="+out+"&adults="+n)

	// Lokal / Asia
	exact("Agoda", "lokal", "https://www.agoda.com/id-id/search?textToSearch="+qe+"&checkIn="+in+"&checkOut="+out+
		"&rooms=1&adults="+n+"&currencyCode="+w.Currency)
	exact("Trip.com", "lokal", "https://id.trip.com/hotels/list?keyword="+qe+"&checkIn="+in+"&checkOut="+out+
		"&adult="+n+"&crn=1&curr="+w.Currency)
	viaGoogle("Traveloka", "lokal", "traveloka.com")
	viaGoogle("tiket.com", "lokal", "tiket.com")
	viaGoogle("Pegipegi", "lokal", "pegipegi.com")
	viaGoogle("Klook", "lokal", "klook.com")

	// Global
	exact("Booking.com", "global", "https://www.booking.com/searchresults.id.html?ss="+qe+"&checkin="+in+"&checkout="+out+
		"&group_adults="+n+"&no_rooms=1&selected_currency="+w.Currency)
	exact("Hotels.com", "global", "https://www.hotels.com/Hotel-Search?destination="+qe+"&startDate="+in+"&endDate="+out+"&adults="+n)
	exact("Expedia", "global", "https://www.expedia.com/Hotel-Search?destination="+qe+"&startDate="+in+"&endDate="+out+"&adults="+n)
	exact("Kayak", "global", "https://www.kayak.com/hotels/"+url.PathEscape(strings.ReplaceAll(q, " ", "-"))+"/"+in+"/"+out+"/"+n+"adults?sort=price_a")
	exact("Airbnb", "global", "https://www.airbnb.com/s/"+url.PathEscape(q)+"/homes?checkin="+in+"&checkout="+out+"&adults="+n)
	viaGoogle("Trivago", "global", "trivago.com")
	return L
}

func siteSearch(domain, q string) string {
	return "https://www.google.com/search?q=" + url.QueryEscape("site:"+domain+" "+q)
}

func itoa(n int) string {
	if n < 1 {
		n = 1
	}
	return strconv.Itoa(n)
}
