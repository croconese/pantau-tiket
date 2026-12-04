// Pantau Tiket — cari tiket pesawat & hotel termurah dari banyak OTA,
// catat pergerakan harganya, dan kirim reminder (Telegram/WhatsApp/email) saat harga turun.
//
//	pantau-tiket serve   # web dashboard + pengecekan berkala (default)
//	pantau-tiket check   # cek semua pantauan sekali lalu keluar (untuk cron)
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	envFile := flag.String("env", ".env", "file konfigurasi")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Pemakaian: %s [-env .env] [serve|check]\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	loadDotEnv(*envFile)
	cfg := LoadConfig()

	store, err := OpenStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("gagal membuka data: %v", err)
	}
	provider := NewProvider(cfg)
	notifier := NewNotifier(cfg)
	checker := NewChecker(store, provider, notifier, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := flag.Arg(0)
	if cmd == "" {
		cmd = "serve"
	}
	switch cmd {
	case "check":
		log.Printf("sumber data: %s", provider.Name())
		checker.CheckAll(ctx)
	case "serve":
		srv := &Server{cfg: cfg, store: store, checker: checker, notifier: notifier, provider: provider}
		httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Routes(), ReadHeaderTimeout: 10 * time.Second}
		go checker.Loop(ctx)
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			httpSrv.Shutdown(sctx)
		}()
		log.Printf("Pantau Tiket jalan di %s · sumber data: %s · cek tiap %s", cfg.Addr, provider.Name(), cfg.Interval)
		if cfg.BasicUser == "" {
			log.Printf("PERINGATAN: APP_USER/APP_PASSWORD kosong — dashboard terbuka tanpa login")
		}
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}
