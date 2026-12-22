package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"kitchensync/internal/api"
	"kitchensync/internal/db"
	"kitchensync/internal/syncengine"
	"kitchensync/internal/webapi"
)

func main() {
	listenAddr := flag.String("listen", envOr("KITCHENSYNC_LISTEN", ":8384"), "HTTP listen address")
	adminListen := flag.String("admin-listen", envOr("KITCHENSYNC_ADMIN_LISTEN", ""), "Optional separate listen address for Admin Web UI (if empty, served on --listen)")
	dataDir := flag.String("data-dir", envOr("KITCHENSYNC_DATA_DIR", "./data"), "Directory for SQLite DB and temporary uploads")
	publicURL := flag.String("public-url", envOr("KITCHENSYNC_PUBLIC_URL", ""), "Public URL behind reverse proxy used for QR pairing codes (e.g. https://sync.example.com)")
	rescanIntervalStr := flag.String("rescan-interval", envOr("KITCHENSYNC_RESCAN_INTERVAL", "0"), "Optional periodic rescan interval (e.g. 6h for NFS/SMB; 0 disables polling to allow HDD spindown)")
	flag.Parse()

	dbPath := filepath.Join(*dataDir, "kitchensync.db")
	tempDir := filepath.Join(*dataDir, "tmp")

	store, err := db.Open(dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer store.Close()

	sse := webapi.NewSSEBroker()

	hub := api.NewHub(store, func(deviceID string, online bool) {
		sse.Broadcast("device_presence", map[string]any{"device_id": deviceID, "online": online})
	})

	mgr := syncengine.NewManager(store, func(folderID string, seq int64) {
		hub.NotifyFolderUpdated(context.Background(), folderID, seq, "")
		sse.Broadcast("folders_changed", map[string]any{"folder_id": folderID, "seq": seq})
	})
	if *rescanIntervalStr != "" && *rescanIntervalStr != "0" {
		if d, err := time.ParseDuration(*rescanIntervalStr); err == nil && d > 0 {
			mgr.SetRescanInterval(d)
			log.Printf("Periodic safety rescan enabled: %s", d)
		} else {
			log.Fatalf("invalid --rescan-interval %q: %v", *rescanIntervalStr, err)
		}
	}
	defer mgr.StopAll()

	// Start watchers and initial scan for existing folders.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if folders, err := store.ListFolders(ctx); err == nil {
		for _, f := range folders {
			go func(id string) {
				if _, err := mgr.ScanFolder(ctx, id); err != nil {
					log.Printf("initial scan %s: %v", id, err)
				}
				if err := mgr.StartWatching(ctx, id); err != nil {
					log.Printf("watch %s: %v", id, err)
				}
			}(f.ID)
		}
	}

	syncHandler := api.NewSyncHandler(store, hub, tempDir, func(ev db.Event) {
		sse.Broadcast("event", ev)
		sse.Broadcast("devices_changed", nil)
		sse.Broadcast("folders_changed", nil)
	})
	syncHandler.Transfers = api.NewTransferTracker(func(list []api.ActiveTransfer) {
		sse.Broadcast("transfers", list)
	})
	syncHandler.OnStatusUpdated = func(deviceID, folderID string) {
		sse.Broadcast("folders_changed", map[string]any{"device_id": deviceID, "folder_id": folderID})
		sse.Broadcast("devices_changed", map[string]any{"device_id": deviceID})
	}
	adminHandler := webapi.NewAdminHandler(store, mgr, hub, syncHandler.Transfers, sse, *publicURL)

	mainMux := http.NewServeMux()
	syncHandler.RegisterRoutes(mainMux)

	var adminSrv *http.Server
	if *adminListen != "" {
		adminMux := http.NewServeMux()
		adminHandler.RegisterRoutes(adminMux)
		adminMux.Handle("/", webapi.StaticHandler())
		adminSrv = &http.Server{
			Addr:              *adminListen,
			Handler:           adminMux,
			ReadHeaderTimeout: 15 * time.Second,
		}
		go func() {
			log.Printf("KitchenSync Admin UI listening on %s", *adminListen)
			if err := adminSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("admin server error: %v", err)
			}
		}()
	} else {
		adminHandler.RegisterRoutes(mainMux)
		mainMux.Handle("/", webapi.StaticHandler())
	}

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           mainMux,
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("KitchenSync server listening on %s (data: %s)", *listenAddr, *dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Println("Shutting down KitchenSync server...")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
	if adminSrv != nil {
		_ = adminSrv.Shutdown(shutdownCtx)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
