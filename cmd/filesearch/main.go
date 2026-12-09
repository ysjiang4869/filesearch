package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"filesearch/internal/api"
	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/coordinator"
	"filesearch/internal/extractors"
	"filesearch/internal/filters"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/doccontent"
	"filesearch/internal/providers/filesystem"
	"filesearch/internal/providers/qumagie"
	"filesearch/internal/providers/sist2"
	"filesearch/internal/providers/unified"
	"filesearch/internal/registry"
	"filesearch/internal/webembed"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	dbPath := filepath.Join(cfg.DataDir, "cache.db")
	store, err := cache.Open(dbPath, cfg.CacheMaxMB)
	if err != nil {
		log.Fatalf("open sqlite cache (%s): %v", dbPath, err)
	}
	defer store.Close()

	mapper := pathmap.New(cfg.Roots, cfg.IgnoreNames, cfg.SMBHost)
	api.ApplyPersistedDirectorySettings(context.Background(), cfg, store, mapper)
	reg := registry.New()

	// Initialize providers.
	fsProv := filesystem.New(mapper)
	fsProv.AttachStore(context.Background(), store)
	qmProv := qumagie.New(cfg, mapper)
	defer qmProv.Close()
	docProv := doccontent.New(fsProv, reg, store, cfg.DocWorkers)
	sistProv := sist2.New(cfg.Sist2URL, cfg.Sist2IndexesFile, mapper)
	sistProv.AttachManager(cfg, store)
	sistProv.Start(context.Background())
	defer sistProv.Close()

	quickSources := []plugin.SearchProvider{fsProv, qmProv, sistProv}
	uniProv := unified.New(quickSources...)
	if !cfg.Sist2Quick {
		uniProv.AttachStore(context.Background(), store, "sist2")
	} else {
		uniProv.AttachStore(context.Background(), store)
	}

	// Register extensible plugins (adding new ones only requires registering here).
	extractors.RegisterBuiltins(reg, cfg)
	filters.RegisterBuiltins(reg, qmProv)
	reg.RegisterProvider(uniProv)
	reg.RegisterProvider(fsProv)
	reg.RegisterProvider(docProv)
	reg.RegisterProvider(qmProv)
	reg.RegisterProvider(sistProv)

	coord := coordinator.New(reg, mapper, store, cfg.DefaultTimeoutSec)
	srv := api.New(cfg, mapper, reg, fsProv, coord, store, webembed.Dist())
	srv.SetSist2Provider(sistProv)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("FileSearch v%s listening on %s (roots=%d, qumagie=%v)",
			api.Version, cfg.ListenAddr, len(mapper.Roots()), qmProv.HealthCheck(context.Background()).Available)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http serve: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Println("shutting down FileSearch...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
