package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // named time zones work in minimal containers and on Windows

	"vexel/internal/config"
	"vexel/internal/hub"
	"vexel/internal/lg"
	"vexel/internal/store"
	"vexel/internal/tlsutil"
	"vexel/internal/web"
)

func main() {
	cfg := config.Load()

	st, err := store.New(cfg.DataFile, cfg.MediaDir, cfg.DefaultSlideSec)
	if err != nil {
		log.Fatalf("init store: %v", err)
	}

	h := hub.New(st)
	srv := web.NewServer(cfg, st, h)

	if !st.HasUsers() {
		log.Printf("No users configured yet. Open the web UI to complete first-time Admin + TOTP setup.")
	}
	if tok := st.GetAdminToken(); tok != "" {
		log.Printf("CLI admin override token active")
	}
	if ptok := st.GetPlayerToken(); ptok != "" {
		log.Printf("CLI TV auto-enrollment token active")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.SSDPIntervalSec > 0 {
		go runSSDPScanner(ctx, st, h, time.Duration(cfg.SSDPIntervalSec)*time.Second)
	}

	go srv.Run(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("Vexel Control Centre listening on %s (media dir: %s)", cfg.ListenAddr, cfg.MediaDir)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	var httpsSrv *http.Server
	if cfg.TLSListenAddr != "" {
		dataDir := filepath.Dir(cfg.DataFile)
		certPath := filepath.Join(dataDir, "cert.pem")
		keyPath := filepath.Join(dataDir, "key.pem")
		if err := tlsutil.EnsureSelfSignedCert(certPath, keyPath); err != nil {
			log.Printf("HTTPS disabled (cert generation error): %v", err)
		} else {
			httpsSrv = &http.Server{
				Addr:              cfg.TLSListenAddr,
				Handler:           srv.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       60 * time.Second,
			}
			go func() {
				log.Printf("Vexel HTTPS listening on %s (LAN device casting enabled)", cfg.TLSListenAddr)
				if err := httpsSrv.ListenAndServeTLS(certPath, keyPath); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Printf("https server error: %v", err)
				}
			}()
		}
	}

	<-ctx.Done()
	log.Println("Shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if httpsSrv != nil {
		_ = httpsSrv.Shutdown(shutdownCtx)
	}
}

func runSSDPScanner(ctx context.Context, st *store.Store, h *hub.Hub, interval time.Duration) {
	loggedErr := false
	scan := func() {
		scanCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		found, err := lg.DiscoverSSDP(scanCtx, 2*time.Second)
		if err != nil {
			if !loggedErr {
				log.Printf("SSDP discovery unavailable: %v", err)
				loggedErr = true
			}
			return
		}
		loggedErr = false
		for _, d := range found {
			st.UpsertSSDPTV(d.USN, d.IP, d.Model)
		}
		if len(found) > 0 {
			h.BroadcastAdminState()
		}
	}

	scan()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan()
		}
	}
}
