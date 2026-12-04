package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr     string
	DataDir  string
	BaseURL  string
	Provider string // serpapi | demo

	SerpAPIKey      string
	FlightOTADetail bool // ambil harga per-OTA untuk penerbangan termurah (+1–2 request)
	MaxOffers       int

	Interval    time.Duration
	DropPercent float64
	RequestGap  time.Duration

	BasicUser, BasicPass string

	TelegramToken  string
	TelegramChatID string

	FonnteToken string
	WhatsAppTo  string

	SMTPHost, SMTPUser, SMTPPass, SMTPFrom, EmailTo string
	SMTPPort                                        int
}

func LoadConfig() Config {
	c := Config{
		Addr:            env("ADDR", ":8080"),
		DataDir:         env("DATA_DIR", "./data"),
		BaseURL:         strings.TrimRight(env("BASE_URL", ""), "/"),
		SerpAPIKey:      env("SERPAPI_KEY", ""),
		FlightOTADetail: envBool("FLIGHT_OTA_DETAIL", false),
		MaxOffers:       envInt("MAX_OFFERS", 40),
		Interval:        envDur("CHECK_INTERVAL", 6*time.Hour),
		DropPercent:     envFloat("DROP_PERCENT", 3),
		RequestGap:      envDur("REQUEST_GAP", 2*time.Second),
		BasicUser:       env("APP_USER", ""),
		BasicPass:       env("APP_PASSWORD", ""),
		TelegramToken:   env("TELEGRAM_BOT_TOKEN", ""),
		TelegramChatID:  env("TELEGRAM_CHAT_ID", ""),
		FonnteToken:     env("FONNTE_TOKEN", ""),
		WhatsAppTo:      env("WHATSAPP_TO", ""),
		SMTPHost:        env("SMTP_HOST", ""),
		SMTPPort:        envInt("SMTP_PORT", 587),
		SMTPUser:        env("SMTP_USER", ""),
		SMTPPass:        env("SMTP_PASSWORD", ""),
		SMTPFrom:        env("SMTP_FROM", ""),
		EmailTo:         env("EMAIL_TO", ""),
	}
	c.Provider = strings.ToLower(env("PROVIDER", ""))
	if c.Provider == "" {
		if c.SerpAPIKey != "" {
			c.Provider = "serpapi"
		} else {
			c.Provider = "demo"
		}
	}
	if c.SMTPFrom == "" {
		c.SMTPFrom = c.SMTPUser
	}
	return c
}

// loadDotEnv membaca file .env sederhana (KEY=VALUE). Variabel yang sudah ada di environment tidak ditimpa.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil {
		return n
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if n, err := strconv.ParseFloat(env(k, ""), 64); err == nil {
		return n
	}
	return def
}

func envBool(k string, def bool) bool {
	if b, err := strconv.ParseBool(env(k, "")); err == nil {
		return b
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(env(k, "")); err == nil && d > 0 {
		return d
	}
	return def
}
