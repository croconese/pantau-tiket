# Pantau Tiket

![test](../../actions/workflows/test.yml/badge.svg)
![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go&logoColor=white)
![Dibuat bersama Claude](https://img.shields.io/badge/Dibuat%20bersama-Claude%20(Anthropic)-D97757)
![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)

> **Price tracker for flights & hotels across many OTAs**, with price history charts and price-drop alerts via Telegram, WhatsApp and email. Single Go binary, no external dependencies.

Aplikasi untuk mencari **tiket pesawat dan hotel termurah dari banyak OTA**, **mencatat pergerakan harganya**, dan mengirim **reminder ke Telegram, WhatsApp, atau email** ketika harga turun.

- Ditulis dalam Go, **tanpa dependensi eksternal** (cukup Go 1.22+). Hasilnya satu file binary, dashboard web sudah tertanam di dalamnya.
- Data disimpan di folder `data/` (JSON), jadi tidak perlu database.
- Bisa jalan sebagai service (`serve`) atau dipanggil cron (`check`).

![Dashboard Pantau Tiket](docs/dashboard.png)

## Tentang proyek ini

Proyek ini dibuat oleh **Syarif Mahfud** bersama **[Claude](https://claude.ai)** (AI dari Anthropic).

- **Syarif Mahfud** — ide, brief produk, kebutuhan fitur (pencarian multi-OTA, reminder Telegram/WhatsApp/email, pencatatan pergerakan harga, tautan ke OTA lokal & global), arahan desain, serta pengujian dan deployment.
- **Claude (Anthropic)** — menerjemahkan brief menjadi arsitektur dan kode Go, dashboard web, tes otomatis, dan dokumentasi, lewat percakapan iteratif dengan Syarif.

Commit yang dikerjakan bersama Claude ditandai dengan `Co-Authored-By: Claude`.

## Cara kerja

1. Kamu mencari rute pesawat atau hotel di dashboard.
2. Aplikasi mengambil harga dari **Google Flights / Google Hotels** lewat SerpApi. Keduanya sudah menggabungkan harga dari maskapai dan banyak OTA (biasanya Traveloka, tiket.com, Agoda, Booking.com, Trip.com, dll.), jadi satu pencarian mewakili banyak aplikasi sekaligus.
3. **Setiap pencarian otomatis disimpan sebagai pantauan** dan dicek ulang tiap `CHECK_INTERVAL`, sehingga riwayat harganya terbentuk (grafik per pantauan, termurah, terendah, tertinggi, harga per sumber).
4. Kalau 🔔 reminder diaktifkan, kamu dikabari ketika:
   - harga ≤ **target** yang kamu tentukan,
   - harga **turun ≥ DROP_PERCENT%** dibanding pengecekan sebelumnya, atau
   - harga mencapai **terendah baru** sejak dipantau (turun ≥1%).
5. Pantauan otomatis berhenti ketika tanggal berangkat / check-in sudah lewat.

### Hotel: per kota vs per hotel
- Isi **nama kota/area** (mis. `hotel dekat Masjidil Haram`) → daftar hotel termurah di sana. Klik **Bandingkan per OTA** pada salah satu hotel.
- Isi **nama hotel** (mis. `Swissotel Makkah`) atau klik tombol tadi → harga hotel itu **di setiap OTA**, dan grafiknya memuat satu garis per OTA.

### Pesawat
- Gunakan kode IATA (`CGK`, `JED`, `MED`, `DPS`). Beberapa bandara: `CGK,HLP`.
- Isi tanggal pulang untuk pulang-pergi (harga yang dicatat = total PP).
- `FLIGHT_OTA_DETAIL=true` menambahkan harga per OTA/maskapai untuk penerbangan termurah (memakai 1–2 request tambahan).

### Klik menuju situs OTA
- **Tabel harga per sumber**: tombol *Buka &lt;OTA&gt;* membawa ke halaman hotel/penerbangan itu di situs OTA-nya (lewat link redirect Google). Untuk pesawat dengan `FLIGHT_OTA_DETAIL=true`, tombol *Pesan di &lt;OTA&gt;* membuka halaman pemesanan di OTA/maskapai.
- **Bandingkan langsung di situs OTA**: tombol berisi pencarian yang sudah terisi (rute/hotel, tanggal, jumlah orang) untuk
  - Pesawat: Google Flights, Traveloka, tiket.com, Trip.com, Agoda, Kayak, Momondo, Skyscanner, Expedia, Kiwi.com
  - Hotel: Google Hotels, Agoda, Trip.com, Traveloka, tiket.com, Pegipegi, Klook, Booking.com, Hotels.com, Expedia, Kayak, Airbnb, Trivago

  Tanda *(cari)* = situs tersebut tidak punya format link pencarian publik, jadi dibuka lewat pencarian Google di situs itu. Daftar situs bisa ditambah di `links.go`.

## Menjalankan

```bash
cp .env.example .env      # isi SERPAPI_KEY, login, dan channel notifikasi
go build -o pantau-tiket .
./pantau-tiket serve      # buka http://localhost:8080
```

Tanpa `SERPAPI_KEY` aplikasi jalan dalam **mode demo** (harga simulasi) supaya bisa dicoba dulu.

Binary siap pakai untuk Ubuntu (amd64) tersedia di halaman **Releases**, atau build sendiri:
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o pantau-tiket-linux-amd64 .
```

### Sebagai service di Ubuntu

```bash
sudo useradd -r -s /usr/sbin/nologin pantau
sudo mkdir -p /opt/pantau-tiket && sudo cp pantau-tiket-linux-amd64 /opt/pantau-tiket/pantau-tiket
sudo cp .env /opt/pantau-tiket/.env && sudo chown -R pantau: /opt/pantau-tiket && sudo chmod 600 /opt/pantau-tiket/.env
sudo cp deploy/pantau-tiket.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now pantau-tiket
journalctl -u pantau-tiket -f
```

### Atau lewat cron (tanpa service)
Dashboard tetap butuh `serve`, tapi pengecekan bisa dijadwalkan sendiri:
```
0 */6 * * * cd /opt/pantau-tiket && ./pantau-tiket -env .env check >> check.log 2>&1
```

## Kuota SerpApi
Satu pengecekan = 1 request (pesawat dengan `FLIGHT_OTA_DETAIL=true`: 2–3 request).
Contoh: 5 pantauan × cek tiap 6 jam × 30 hari = **600 request/bulan**. Paket gratis 250/bulan → pakai `CHECK_INTERVAL=24h` atau kurangi pantauan; pantauan yang tidak perlu bisa dihentikan dari dashboard.

## Notifikasi
| Channel | Isi .env | Catatan |
|---|---|---|
| Telegram | `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID` | Bot dari @BotFather. Kirim pesan ke bot dulu, lalu ambil chat id dari `getUpdates`. Boleh beberapa id dipisah koma. |
| WhatsApp | `FONNTE_TOKEN`, `WHATSAPP_TO` | Gateway Fonnte (fonnte.com), hubungkan nomor WA pengirim di dashboard Fonnte. |
| Email | `SMTP_*`, `EMAIL_TO` | Port 587 (STARTTLS) atau 465 (SSL). Gmail butuh App Password. |

Setiap pantauan bisa memilih channel dan penerima sendiri (bagian "Penerima khusus"). Tes kirim: `curl -XPOST -u admin:pass localhost:8080/api/test-notify -d '{"channel":"telegram"}'`.

## API
| Method | Path | Fungsi |
|---|---|---|
| POST | `/api/search` | Cari harga + simpan sebagai pantauan (body: `kind`, `origin`, `destination`, `depart_date`, `return_date`, `hotel_query`, `property_token`, `check_in`, `check_out`, `adults`, `notify`, `target_price`, `channels`) |
| GET | `/api/watches` | Daftar pantauan & harga terakhir |
| PUT | `/api/watches/{id}` | Ubah reminder (`notify`, `target_price`, …) atau `active` |
| DELETE | `/api/watches/{id}` | Hapus pantauan + riwayat |
| POST | `/api/watches/{id}/check` | Cek sekarang |
| GET | `/api/watches/{id}/history` | Riwayat harga |
| GET | `/api/alerts` | Log reminder |

## Struktur data
```
data/watches.json            daftar pantauan
data/history/<id>.jsonl      1 baris = 1 pengecekan (semua harga per sumber)
data/alerts.jsonl            reminder yang dikirim
```

## Kenapa tidak langsung scraping Traveloka/tiket.com/Agoda?
OTA tidak menyediakan API publik untuk pencarian harga, melarang scraping di syarat layanannya, dan aktif memblokir bot (captcha, rate limit), sehingga scraper langsung cepat rusak. Google Flights/Hotels sudah mengumpulkan harga dari OTA-OTA tersebut, jadi itu jalur yang paling stabil. Kalau nanti punya akses API resmi (mis. program afiliasi OTA), cukup tambahkan implementasi `Provider` baru di `provider.go`.

## Pengujian
```bash
go test ./...
```
Tes juga berjalan otomatis di GitHub Actions setiap push.

## Struktur kode
| File | Isi |
|---|---|
| `main.go` | Entry point: `serve` / `check` |
| `provider.go` | Sumber harga: SerpApi (Google Flights & Hotels) dan mode demo |
| `checker.go` | Pengecekan berkala, aturan reminder, isi pesan |
| `notify.go` | Telegram, WhatsApp (Fonnte), email (SMTP) |
| `links.go` | Tautan pencarian ke situs OTA lokal & global |
| `store.go` | Penyimpanan JSON/JSONL |
| `server.go` | REST API + dashboard |
| `web/` | Dashboard (HTML/JS, Chart.js) |

![Detail hotel](docs/detail-hotel.png)

## Lisensi
MIT — lihat [LICENSE](LICENSE).
