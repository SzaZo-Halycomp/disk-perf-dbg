// Command fbmon is the system and Firebird bottleneck monitor (docs/SPEC.md).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // TZ works in a minimal image too

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/firebird"
	"fbmon/internal/modules"
	"fbmon/internal/report"
	"fbmon/internal/store"
	"fbmon/internal/web"
	webfiles "fbmon/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	defaultConfig := "/config/fbmon.yaml"
	if v := os.Getenv(core.EnvConfig); v != "" {
		defaultConfig = v
	}
	configPath := flag.String("config", defaultConfig, "path of fbmon.yaml (env "+core.EnvConfig+")")
	showVersion := flag.Bool("version", false, "print the version and exit")
	healthcheck := flag.Bool("healthcheck", false, "call /api/health of the running instance; exit 0 when healthy (Docker HEALTHCHECK)")
	flag.Parse()
	if *showVersion {
		fmt.Println("fbmon", version)
		return 0
	}

	cfg, found, err := core.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fbmon: config:", err)
		return 2
	}
	if *healthcheck {
		return checkHealth(cfg.Server.Listen)
	}
	log := newLogger(cfg.Server.LogLevel)
	slog.SetDefault(log)
	if found {
		log.Info("config loaded", "path", *configPath)
	} else {
		log.Info("no config file, using defaults", "path", *configPath)
	}
	log.Info("fbmon starting", "version", version, "listen", cfg.Server.Listen,
		"db", cfg.Storage.Path, "firebird_configured", cfg.Firebird != nil)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.Storage.Path)
	if err != nil {
		log.Error("cannot open database", "err", err)
		return 1
	}
	defer st.Close()

	fb := firebird.NewClient(cfg) // nil without a firebird section
	defer fb.Close()
	var dk *docker.Client
	if cfg.Docker.Socket != "" {
		dk = docker.New(cfg.Docker.Socket)
	}

	reg := core.NewRegistry()
	for _, m := range modules.All(cfg, fb, dk) {
		if err := reg.Register(m); err != nil {
			log.Error("module registry", "err", err)
			return 1
		}
	}
	bus := core.NewBus()
	mgr := core.NewManager(reg, st, cfg, bus, core.SystemClock, log)
	mgr.SetPersist(func(module string, enabled bool) error {
		return core.SetModuleEnabledInFile(*configPath, module, enabled)
	})
	cfg.Watch.SetPersist(func(list []core.WatchedDisk) error {
		return core.SetDiskWatchInFile(*configPath, list)
	})
	cfg.Targets.SetPersist(func(list []core.NetTarget) error {
		return core.SetPingTargetsInFile(*configPath, list)
	})
	cfg.Live.SetPersist(func(s core.Settings) error {
		return core.SetSettingsInFile(*configPath, s)
	})
	runs := core.NewRuns(st, mgr.Scheduler(), bus, core.SystemClock, log, cfg.Incidents.MarkKeyword)
	// Resume before the modules start, so their first cycle already uses
	// the run's profile.
	if err := runs.Resume(ctx); err != nil {
		log.Error("cannot resume active run", "err", err)
	}
	if err := mgr.Start(ctx); err != nil {
		log.Error("cannot start modules", "err", err)
		return 1
	}

	// Incident detection (SPEC §4.3): listens on the bus from now on.
	detector := core.NewDetector(st, bus, mgr.Scheduler(), core.SystemClock, log, cfg.Incidents, mgr.Snapshot)
	if err := detector.Recover(ctx); err != nil {
		log.Error("cannot close incidents left open", "err", err)
	}
	go detector.Run(ctx)

	// Retention and rollups (SPEC §4.4).
	var loc *time.Location
	if cfg.Server.Timezone != "" {
		loc, _ = time.LoadLocation(cfg.Server.Timezone) // checked by the config
	}
	retention := core.NewRetention(st, mgr.RetainedTables, cfg.Storage, loc, core.SystemClock, log)
	go retention.Run(ctx)

	// The Settings page changes these live (SPEC §9).
	cfg.Live.OnChange(func(s core.Settings) {
		detector.SetConfig(s.Incidents)
		runs.SetMarkKeyword(s.Incidents.MarkKeyword)
		retention.SetDays(s.RawRetentionDays, s.RollupRetentionDays)
	})
	settings := &web.SettingsDeps{Live: cfg.Live, Docker: dk}
	if cfg.Firebird != nil {
		settings.FirebirdContainer = cfg.Firebird.Container
	}

	// Reports (SPEC §7): written next to the database.
	engine := report.NewEngine(st, cfg, core.SystemClock, log)
	reports := &web.ReportDeps{Builder: report.NewBuilder(st, cfg, core.SystemClock, engine), Engine: engine,
		Dir: filepath.Join(filepath.Dir(cfg.Storage.Path), "reports")}

	srv := web.New(cfg.Server.Listen, web.Deps{
		Store:     st,
		Manager:   mgr,
		Runs:      runs,
		Incidents: detector,
		Reports:   reports,
		Firebird:  fb,
		Settings:  settings,
		Disks:     &web.DisksDeps{Watch: cfg.Watch, Sys: cfg.Host.Sys, DevDir: cfg.Disks.DevDir},
		Network:   &web.NetworkDeps{Targets: cfg.Targets, Proc: cfg.Host.Proc},
		Clock:     core.SystemClock,
		Log:       log,
		Static:    webfiles.Files,
		Version:   version,
	})
	ln, err := srv.Listen()
	if err != nil {
		log.Error("cannot listen", "addr", cfg.Server.Listen, "err", err)
		shutdownModules(mgr)
		return 1
	}
	log.Info("http server listening", "addr", ln.Addr().String())

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	code := 0
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-serveErr:
		log.Error("http server stopped", "err", err)
		code = 1
	}

	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	mgr.Stop(sctx)
	log.Info("bye")
	return code
}

// checkHealth asks the running instance on listen for /api/health.
func checkHealth(listen string) int {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fbmon: healthcheck:", err)
		return 1
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/api/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, "fbmon: healthcheck:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "fbmon: healthcheck: status", resp.StatusCode)
		return 1
	}
	return 0
}

func shutdownModules(mgr *core.Manager) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mgr.Stop(ctx)
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(level)); err != nil {
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}
