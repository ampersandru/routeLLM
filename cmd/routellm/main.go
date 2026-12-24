package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/importer"
	"github.com/routellm/routellm/internal/params"
	"github.com/routellm/routellm/internal/router"
	"github.com/routellm/routellm/internal/server"
	"github.com/routellm/routellm/internal/store"
	"github.com/routellm/routellm/internal/telemetry"
)

var Version = "1.13.2"

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && args[0][0] != '-' {
		cmd = args[0]
		args = args[1:]
	}

	switch cmd {
	case "serve":
		runServe(args)
	case "validate":
		runValidate(args)
	case "simulate":
		runSimulate(args)
	case "import-litellm":
		runImport(args)
	case "backup":
		runBackup(args)
	case "hash-password":
		runHashPassword(args)
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\nUsage: routellm [serve|validate|simulate|import-litellm|backup|hash-password]\n", cmd)
		os.Exit(1)
	}
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := fs.String("data-dir", envOr("ROUTELLM_DATA_DIR", "/data"), "Persistent data directory")
	listen := fs.String("listen", envOr("ROUTELLM_LISTEN_ADDR", "0.0.0.0:8080"), "HTTP listen address")
	seedConfig := fs.String("config", envOr("ROUTELLM_CONFIG_FILE", ""), "Optional JSON config file to seed if DB is empty")
	_ = fs.Parse(args)

	dbPath := filepath.Join(*dataDir, "routellm.db")
	st, err := store.Open(dbPath, 2048)
	if err != nil {
		log.Fatalf("open sqlite store %s: %v", dbPath, err)
	}
	defer st.Close()

	keySecret, err := server.LoadOrCreateSecret(*dataDir)
	if err != nil {
		log.Fatalf("load secret key: %v", err)
	}

	snap, err := st.LoadLatestSnapshot()
	if err != nil {
		log.Fatalf("load config snapshot: %v", err)
	}
	if snap == nil {
		if *seedConfig != "" {
			raw, err := os.ReadFile(*seedConfig)
			if err != nil {
				log.Fatalf("read seed config %s: %v", *seedConfig, err)
			}
			var seeded config.Snapshot
			if err := json.Unmarshal(raw, &seeded); err != nil {
				log.Fatalf("parse seed config %s: %v", *seedConfig, err)
			}
			snap = &seeded
		} else {
			snap = config.DefaultSnapshot()
		}
		// Allow explicit env overrides for dev/mock upstream endpoints without mutating production defaults.
		applyEnvOverrides(snap)
		saved, err := st.SaveSnapshot(snap, 0, "system", "Initial migration snapshot")
		if err != nil {
			log.Fatalf("save initial config snapshot: %v", err)
		}
		snap = saved
	} else if os.Getenv("ROUTELLM_APPLY_ENV_OVERRIDES") == "true" {
		applyEnvOverrides(snap)
	}

	// Optional bootstrap admin via env (first run only).
	if n, err := st.CountUsers(); err == nil && n == 0 {
		adminUser := envOr("ROUTELLM_BOOTSTRAP_ADMIN_USER", "")
		adminPass := envOr("ROUTELLM_BOOTSTRAP_ADMIN_PASSWORD", "")
		if adminUser != "" && len(adminPass) >= 8 {
			if hash, err := auth.HashPassword(adminPass); err == nil {
				_, _ = st.CreateUser(store.User{
					Username:     adminUser,
					PasswordHash: hash,
					Role:         "admin",
					AuthSource:   "local",
				})
				st.AddAudit("system", "auth.bootstrap_env", "user", adminUser, "Bootstrapped admin user from env", nil)
				log.Printf("Bootstrapped initial admin user %q from environment", adminUser)
			}
		}
	}

	// Optional dev/test app key seed via env (only when no apps exist yet).
	if devKey := os.Getenv("ROUTELLM_DEV_API_KEY"); devKey != "" {
		if apps, err := st.ListApps(); err == nil && len(apps) == 0 {
			app, err := st.UpsertApp(store.App{
				Name:          "Dev Client",
				Description:   "Seeded from ROUTELLM_DEV_API_KEY for local testing",
				Enabled:       true,
				Labels:        []string{"dev"},
				AllowedModels: []string{"*"},
			})
			if err == nil {
				prefix := devKey
				if len(prefix) > 8 {
					prefix = prefix[:8] + "..."
				}
				_, _ = st.CreateCredential(store.Credential{
					AppID:   app.ID,
					Digest:  auth.KeyDigest(keySecret, devKey),
					Prefix:  prefix,
					Label:   "dev-seed",
					WeakAck: true,
				})
				log.Printf("Seeded dev app %q with key prefix %s", app.Name, prefix)
			}
		}
	}

	srv, err := server.New(st, snap, keySecret, Version)
	if err != nil {
		log.Fatalf("init server: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("[startup] HTTP listener preparing on %s (policy v%d, data=%s)", *listen, snap.Version, dbPath)
	srv.StartBackgroundJobs(ctx)

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Do NOT set a short WriteTimeout so long streaming SSE prefill/decode never gets killed.
	}

	go func() {
		log.Printf("routeLLM v%s listening on %s (policy v%d, data=%s)", Version, *listen, snap.Version, dbPath)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("routeLLM shutting down gracefully...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	log.Println("routeLLM stopped.")
}

func applyEnvOverrides(snap *config.Snapshot) {
	if v := os.Getenv("ROUTELLM_STRATA_URL"); v != "" {
		for i := range snap.Endpoints {
			if snap.Endpoints[i].ID == "ep-strata" {
				snap.Endpoints[i].BaseURL = v
			}
		}
	}
	if v := os.Getenv("ROUTELLM_BASALT_URL"); v != "" {
		for i := range snap.Endpoints {
			if snap.Endpoints[i].ID == "ep-basalt" {
				snap.Endpoints[i].BaseURL = v
			}
		}
	}
	if v := os.Getenv("ROUTELLM_TELEMETRY_MODE"); v != "" {
		snap.Telemetry.Mode = v
	}
	if os.Getenv("ROUTELLM_TELEMETRY_MODE") == "mock" {
		snap.Telemetry.MockLoaded = os.Getenv("ROUTELLM_MOCK_LOADED") != "false"
		snap.Telemetry.MockFreeVRAMMiB = 16000
	}
}

func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	path := fs.String("config", "", "Path to JSON config snapshot (empty validates default snapshot)")
	_ = fs.Parse(args)

	var snap *config.Snapshot
	if *path == "" {
		snap = config.DefaultSnapshot()
	} else {
		raw, err := os.ReadFile(*path)
		if err != nil {
			log.Fatalf("read %s: %v", *path, err)
		}
		var s config.Snapshot
		if err := json.Unmarshal(raw, &s); err != nil {
			log.Fatalf("parse json: %v", err)
		}
		snap = &s
	}
	if err := snap.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "INVALID: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("VALID: %d groups, %d endpoints, %d models, %d aliases, %d virtual models, %d rules\n",
		len(snap.Groups), len(snap.Endpoints), len(snap.Models), len(snap.Aliases), len(snap.Virtuals), len(snap.Rules))
}

func runSimulate(args []string) {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	modelName := fs.String("model", "LLM:thinking-tools", "Public model name")
	payloadBytes := fs.Int64("bytes", 1024, "Payload size in bytes")
	hasMedia := fs.Bool("media", false, "Request contains media")
	hasTools := fs.Bool("tools", false, "Request contains tools")
	mockVRAM := fs.Int("mock-vram", 16000, "Mock free VRAM MiB")
	mockLoaded := fs.Bool("mock-loaded", true, "Mock secondary loaded state")
	_ = fs.Parse(args)

	snap := config.DefaultSnapshot()
	snap.Telemetry.Mode = "mock"
	snap.Telemetry.MockFreeVRAMMiB = *mockVRAM
	snap.Telemetry.MockLoaded = *mockLoaded

	adm := admission.NewManager(snap.Groups)
	tel := telemetry.NewProvider(snap.Telemetry)
	dec, err := router.Plan(snap, adm, tel, router.RequestFacts{
		Model: *modelName, PayloadBytes: *payloadBytes, HasMedia: *hasMedia, HasTools: *hasTools,
	})
	if err != nil {
		log.Fatalf("simulate error: %v", err)
	}
	var previews []params.Preview
	client := map[string]any{"model": *modelName, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	for _, ev := range dec.Evaluations {
		a, _ := snap.FindAliasByName(ev.AliasName)
		m, _ := snap.FindModel(a.ModelID)
		ep, _ := snap.FindEndpoint(m.EndpointID)
		if _, p, err := params.Transform(client, dec.Virtual, a, m, ep); err == nil {
			previews = append(previews, p)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"decision": dec, "previews": previews})
}

func runImport(args []string) {
	fs := flag.NewFlagSet("import-litellm", flag.ExitOnError)
	path := fs.String("file", "./references/config.yaml", "Path to LiteLLM config.yaml")
	includeSnap := fs.Bool("with-snapshot", false, "Include generated routeLLM snapshot JSON")
	_ = fs.Parse(args)

	rep, err := importer.ImportLiteLLM(*path, *includeSnap)
	if err != nil {
		log.Fatalf("import error: %v", err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

func runBackup(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	dataDir := fs.String("data-dir", envOr("ROUTELLM_DATA_DIR", "/data"), "Data directory")
	dest := fs.String("out", "", "Output backup path")
	_ = fs.Parse(args)

	st, err := store.Open(filepath.Join(*dataDir, "routellm.db"), 64)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer st.Close()
	outPath := *dest
	if outPath == "" {
		outPath = filepath.Join(*dataDir, "backups", fmt.Sprintf("routellm-%s.db", time.Now().UTC().Format("20060102-150405")))
	}
	if err := st.Backup(context.Background(), outPath); err != nil {
		log.Fatalf("backup failed: %v", err)
	}
	fmt.Printf("Backup written to %s\n", outPath)
}

func runHashPassword(args []string) {
	if len(args) == 0 {
		log.Fatal("usage: routellm hash-password <password>")
	}
	h, err := auth.HashPassword(args[0])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(h)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
