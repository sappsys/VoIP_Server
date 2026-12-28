package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/pbx"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/update"
	"github.com/sappsys/VoIP_Server/internal/version"
	"github.com/sappsys/VoIP_Server/internal/web"
)

func main() {
	cfgPath := flag.String("config", "config.toml", "path to config.toml")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version)
		return
	}

	cfg, err := config.LoadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	log := config.NewLogger(cfg.Logging)
	log.Info("starting VoIP PBX", "version", version.Version, "log_level", cfg.Logging.Level)

	cfgDir := filepath.Dir(*cfgPath)
	if cfgDir == "." {
		cfgDir, _ = os.Getwd()
	}

	dbPath := cfg.Database.Path
	if !filepath.IsAbs(dbPath) {
		dbPath = filepath.Join(cfgDir, dbPath)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		log.Error("mkdir data", "error", err)
		os.Exit(1)
	}

	extDir := cfg.Paths.ExtensionsDir
	if !filepath.IsAbs(extDir) {
		extDir = filepath.Join(cfgDir, extDir)
	}

	phonebookDir := cfg.Paths.PhonebookDir
	if !filepath.IsAbs(phonebookDir) {
		phonebookDir = filepath.Join(cfgDir, phonebookDir)
	}
	_ = os.MkdirAll(phonebookDir, 0o755)

	st, err := store.Open(dbPath)
	if err != nil {
		log.Error("open store", "error", err)
		os.Exit(1)
	}

	for _, u := range cfg.Users {
		role := u.Role
		if role == "" {
			role = "admin"
		}
		if err := st.SyncConfigUser(u.Username, u.Password, role); err != nil {
			log.Error("web user from config", "user", u.Username, "error", err)
		}
	}

	exts, err := config.LoadExtensions(extDir, cfg.Limits.MaxCallsPerExtension)
	if err != nil {
		log.Error("load extensions", "error", err)
		os.Exit(1)
	}

	pbxSrv, err := pbx.New(cfg, cfgDir, extDir, exts, st, log)
	if err != nil {
		log.Error("pbx init", "error", err)
		os.Exit(1)
	}

	webSrv := web.New(cfg, *cfgPath, extDir, phonebookDir, st, pbxSrv, log)
	// Updates: checked a minute after starting and then daily; an installed one is
	// started in place of this process once the PBX has stopped cleanly.
	exe := runningProgram()
	updates := &update.Checker{Current: version.Version}
	restartReq := make(chan struct{}, 1)
	webSrv.SetUpdates(updates, exe, func() {
		select {
		case restartReq <- struct{}{}:
		default:
		}
	})
	httpSrv := &http.Server{Addr: cfg.Web.Listen, Handler: webSrv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	// SIP has to outlive the signal: calls are ended with BYE before it stops.
	sipCtx, stopSIP := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	failed := make(chan error, 2)

	go func() {
		log.Info("web listening", "addr", cfg.Web.Listen)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			failed <- fmt.Errorf("web server: %w", err)
		}
	}()

	go func() {
		log.Info("sip listening", "addr", cfg.SIPBindHost(), "port", cfg.Server.BindPort, "transports", cfg.Server.SIPTransports())
		if cfg.NAT.SIPProxyEnabled {
			log.Info("sip nat proxy", "port", cfg.NAT.SIPProxyPort)
		}
		if cfg.NAT.STUNEnabled {
			log.Info("stun enabled", "addr", cfg.STUNBindHost(), "port", cfg.NAT.STUNPort)
		}
		if err := pbxSrv.Run(sipCtx); sipCtx.Err() == nil {
			failed <- fmt.Errorf("sip server stopped: %w", err)
		}
	}()

	go updates.Run(sipCtx, time.Minute, 24*time.Hour, func(r update.Result) {
		switch {
		case r.Err != "":
			log.Warn("update check failed", "error", r.Err)
		case r.Newer:
			log.Info("update available", "running", version.Version, "latest", r.Latest.Tag)
		default:
			log.Debug("update check", "running", version.Version, "latest", r.Latest.Tag)
		}
	})

	exit, restart := 0, false
	select {
	case sig := <-sigs:
		log.Info("stopping", "signal", sig.String())
	case err := <-failed:
		log.Error("fatal", "error", err)
		exit = 1 // lets systemd restart the service
	case <-restartReq:
		log.Info("stopping to start the installed update")
		restart = true
	}
	signal.Stop(sigs) // a second signal ends the process at once
	pbxSrv.HangupAll()
	pbxSrv.LeaveTrunks()
	stopSIP()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()
	_ = pbxSrv.Close()
	_ = st.Close()
	log.Info("shutdown complete")
	if restart {
		restartInto(exe, log) // returns only if it could not
		exit = 1              // lets systemd start the new program instead
	}
	os.Exit(exit)
}

// runningProgram is the path of this program, as it is now; an update replaces the
// file there. Empty if it cannot be found.
func runningProgram() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return exe
}
