package main

import (
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/synamcps/synamcps-server/internal/access"
	"github.com/synamcps/synamcps-server/internal/agent"
	"github.com/synamcps/synamcps-server/internal/agentkeys"
	"github.com/synamcps/synamcps-server/internal/auth"
	"github.com/synamcps/synamcps-server/internal/auth/oauthas"
	"github.com/synamcps/synamcps-server/internal/bus"
	"github.com/synamcps/synamcps-server/internal/config"
	"github.com/synamcps/synamcps-server/internal/counter"
	"github.com/synamcps/synamcps-server/internal/gitstore"
	"github.com/synamcps/synamcps-server/internal/httpapi"
	"github.com/synamcps/synamcps-server/internal/knowledge"
	"github.com/synamcps/synamcps-server/internal/knowledge/ingest"
	"github.com/synamcps/synamcps-server/internal/llm"
	"github.com/synamcps/synamcps-server/internal/logstore"
	"github.com/synamcps/synamcps-server/internal/mcp"
	"github.com/synamcps/synamcps-server/internal/mcpproxy"
	"github.com/synamcps/synamcps-server/internal/observability"
	"github.com/synamcps/synamcps-server/internal/policy"
	"github.com/synamcps/synamcps-server/internal/queue"
	"github.com/synamcps/synamcps-server/internal/s3api"
	"github.com/synamcps/synamcps-server/internal/s3store"
	"github.com/synamcps/synamcps-server/internal/schedule"
	"github.com/synamcps/synamcps-server/internal/secrets"
	"github.com/synamcps/synamcps-server/internal/securebus"
	"github.com/synamcps/synamcps-server/internal/session"
	"github.com/synamcps/synamcps-server/internal/sqltables"
	"github.com/synamcps/synamcps-server/internal/storage/blob"
	metapg "github.com/synamcps/synamcps-server/internal/storage/meta/postgres"
	"github.com/synamcps/synamcps-server/internal/storage/migrate"
	"github.com/synamcps/synamcps-server/internal/storage/pgconn"
	"github.com/synamcps/synamcps-server/internal/storage/vector"
	"github.com/synamcps/synamcps-server/internal/storage/vector/pgvector"
	"github.com/synamcps/synamcps-server/internal/storage/vector/qdrant"
	"github.com/synamcps/synamcps-server/internal/transport/legacysse"
	"github.com/synamcps/synamcps-server/internal/transport/streamablehttp"
	"github.com/synamcps/synamcps-server/internal/usage"
	"github.com/synamcps/synamcps-server/internal/variable"
	"github.com/synamcps/synamcps-server/internal/web"
)

func main() {
	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		configPath = "configs/config.example.yaml"
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	warnInsecureJWKS(cfg)
	warnOAuthASPublicURL(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sessions := session.NewStore(cfg.Redis)
	resourceMetadataURL := ""
	if cfg.OAuthAS.Enabled {
		resourceMetadataURL = strings.TrimRight(cfg.OAuthAS.PublicBaseURL, "/") + "/.well-known/oauth-protected-resource"
	}
	gateway := auth.NewGateway(auth.GatewayConfig{
		OAuth:               cfg.OAuth,
		Teleport:            cfg.Teleport,
		APIScopes:           cfg.API.Scopes,
		DevMode:             cfg.Server.DevMode,
		ResourceMetadataURL: resourceMetadataURL,
	})

	var pgPool *pgxpool.Pool
	if cfg.Metadata.DSN != "" {
		pgPool, err = pgconn.NewPool(ctx, cfg.Metadata)
		if err != nil {
			log.Fatalf("init postgres pool: %v", err)
		}
		if err := migrate.Up(pgPool, ""); err != nil {
			log.Fatalf("apply migrations: %v", err)
		}
	}

	accessStore, err := initAccessStore(ctx, pgPool, cfg.Metadata.DSN)
	if err != nil {
		log.Fatalf("init access store: %v", err)
	}
	accessStore.SetS3Naming(cfg.Server.Name, cfg.S3.KeyPrefix)

	var mcpStore *mcpproxy.Store
	var mcpManager *mcpproxy.Manager
	var mcpAccess *mcpproxy.AccessService
	accessOpts := []access.ServiceOption{}
	if cfg.MCPProxy.Enabled {
		cipher, err := secrets.NewCipher(cfg.MCPProxySecretsKey())
		if err != nil {
			log.Printf("mcp proxy secrets disabled: %v", err)
		} else {
			mcpStore, err = initMCPStore(ctx, pgPool, cfg.Metadata.DSN, cipher)
			if err != nil {
				log.Fatalf("init mcp proxy store: %v", err)
			}
			mcpManager = mcpproxy.NewManager(cfg.MCPProxy, mcpStore)
			mcpAccess = mcpproxy.NewAccessService(mcpStore)
			accessOpts = append(accessOpts, access.WithMCPScopeLoader(mcpStore))
		}
	}
	accessService := access.NewService(accessStore, accessOpts...)
	gateway.SetOpaqueTokenResolver(accessService)

	usageService := usage.NewService(cfg.Redis, cfg.Usage)
	if cfg.Usage.Exporters.VictoriaMetrics.Enabled {
		usageService.StartVictoriaMetricsExporter(ctx, cfg.Usage.Exporters.VictoriaMetrics.RemoteWriteURL, time.Duration(cfg.Usage.Exporters.VictoriaMetrics.IntervalSeconds)*time.Second)
	}

	catalog, err := initCatalog(ctx, pgPool, cfg.Metadata.DSN)
	if err != nil {
		log.Fatalf("init metadata catalog: %v", err)
	}
	blobStore, err := blob.NewStore(cfg)
	if err != nil {
		log.Fatalf("init s3 store: %v", err)
	}
	var vec vector.Store
	if cfg.VectorBackend.Active == "qdrant" {
		vec, err = qdrant.New(cfg.VectorBackend.QdrantURL, cfg.VectorBackend.QdrantCollection)
		if err != nil {
			log.Fatalf("init qdrant store: %v", err)
		}
	} else {
		vecStore, err := initVectorStore(ctx, pgPool, cfg.Metadata.DSN)
		if err != nil {
			log.Fatalf("init pgvector store: %v", err)
		}
		vec = vecStore
	}

	summarizer := llm.NewSimpleSummarizer(cfg.Summarization)
	embedder := llm.NewSimpleEmbeddingProvider(cfg.Embedding)
	jobStore := ingest.NewJobStore(ctx, pgPool)
	pipeline := ingest.NewPipeline(ingest.PipelineConfig{
		Chunking:      cfg.Chunking,
		LargeDocBytes: cfg.S3.LargeDocBytes,
	}, summarizer, embedder, vec, catalog, blobStore, jobStore)
	ingestWorker := ingest.NewWorker(pipeline, jobStore, ingest.WorkerConfig{})
	ingestWorker.Start(ctx)
	knowledgeService, err := knowledge.NewService(catalog, vec, pipeline, accessService, cfg.S3.Bucket, ingestWorker)
	if err != nil {
		log.Fatalf("init knowledge service: %v", err)
	}
	var agentService *agent.Service
	if cfg.Agent.Enabled {
		agentStore := agent.NewStore(pgPool)
		chatModel := llm.NewChatModel(cfg.Agent, cfg.AgentAPIKey())
		agentService, err = agent.NewService(cfg.Agent, agentStore, knowledgeService, accessService, chatModel, usageService)
		if err != nil {
			log.Fatalf("init agent service: %v", err)
		}
	}

	rootMux := http.NewServeMux()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	metrics := observability.NewHTTPMetrics()
	metrics.AttachUsageExporter(usageService)
	rootMux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	rootMux.Handle("/metrics", metrics.Handler())
	rootMux.Handle("/readyz", observability.ReadyzHandler(logger, map[string]observability.Pinger{
		"redis":    sessions,
		"metadata": catalog,
		"blob":     blobStore,
	}))
	statusHandler := httpapi.NewStatusHandler(cfg, usageService, catalog, sessions, blobStore)

	opener := policy.NewOpener(accessService, pgPool)
	var rabbitAMQP queue.AMQP
	if cfg.Queue.RabbitMQ.URL != "" {
		rabbitAMQP = queue.NewRabbitClient(cfg.Queue.RabbitMQ.URL)
	}
	var kafkaBus bus.Kafka
	if len(cfg.Bus.Kafka.Brokers) > 0 {
		kafkaBus = bus.NewKafkaClient(cfg.Bus.Kafka.Brokers)
	}
	variableSvc := variable.NewService()
	var counterRedis *redis.Client
	if cfg.Redis.Addr != "" {
		counterRedis = redis.NewClient(&redis.Options{Addr: cfg.Redis.Addr, Password: cfg.Redis.Password, DB: cfg.Redis.DB})
	}
	counterSvc := counter.NewService(counterRedis, cfg.Redis.KeyPrefix)
	logSvc := logstore.NewService(blobStore)
	queueSvc := queue.NewService(rabbitAMQP)
	busSvc := bus.NewService(kafkaBus)
	agentKeyStore := agentkeys.NewStore(pgPool, counterRedis, cfg.Redis.KeyPrefix)
	policySigner, signErr := securebus.NewPolicySignerFromMaterial(cfg.SecureBusPolicySigningKey())
	if signErr != nil {
		log.Fatalf("init securebus policy signer: %v", signErr)
	}
	if cfg.SecureBus.PolicyGraceSeconds <= 0 {
		cfg.SecureBus.PolicyGraceSeconds = 300
	}
	secureBusSvc := securebus.NewService(agentKeyStore, policySigner, cfg.SecureBus.PolicyGraceSeconds)
	scheduleSvc := schedule.NewService()
	tableSvc := sqltables.NewService()
	gitSvc := gitstore.NewService(blobStore)
	s3BucketSvc := s3store.NewService(blobStore)
	var s3CredCipher *secrets.Cipher
	if key := cfg.S3APICredentialsKey(); key != "" {
		s3CredCipher, err = secrets.NewCipher(key)
		if err != nil {
			log.Printf("s3 api credentials cipher disabled: %v", err)
		}
	} else if key := cfg.MCPProxySecretsKey(); key != "" {
		// Fall back to MCP proxy key for local/dev so S3 API keys can be issued without extra config.
		s3CredCipher, err = secrets.NewCipher(key)
		if err != nil {
			log.Printf("s3 api credentials cipher disabled: %v", err)
		}
	}
	s3CredStore := s3api.NewCredStore(pgPool, s3CredCipher)
	s3APIHandler := &s3api.Handler{
		Access: accessService, Opener: opener, Store: s3BucketSvc, Creds: s3CredStore,
		Region: cfg.S3.APIRegion, MaxBytes: cfg.Limits.MaxUploadBytes,
	}
	s3CredHandler := &httpapi.S3CredentialsHandler{Creds: s3CredStore}
	dataHandler := &httpapi.DataObjectHandler{
		Access: accessService, Opener: opener,
		Variable: variableSvc, Counter: counterSvc, Log: logSvc,
		Queue: queueSvc, Bus: busSvc, SecureBus: secureBusSvc, Schedule: scheduleSvc, Table: tableSvc, Git: gitSvc,
		S3: s3BucketSvc,
	}
	agentKeysHandler := &httpapi.AgentKeysHandler{Store: agentKeyStore}
	go schedule.NewWorker(pgPool, scheduleSvc, logger).Run(ctx)
	go logstore.NewWorker(pgPool, logSvc, logger).Run(ctx)

	apiRouter := httpapi.NewRouter(httpapi.RouterDeps{
		Gateway:               gateway,
		Sessions:              sessions,
		Knowledge:             knowledgeService,
		Access:                accessService,
		Usage:                 usageService,
		S3Bucket:              cfg.S3.Bucket,
		AllowPartialSourceURL: cfg.Search.Filters.SourceURL.AllowPartialMatch,
		Status:                statusHandler,
		MCPStore:              mcpStore,
		MCPManager:            mcpManager,
		MCPAccess:             mcpAccess,
		Agent:                 agentService,
		MaxBodyBytes:          cfg.Limits.MaxUploadBytes,
		OAuthASEnabled:        cfg.OAuthAS.Enabled,
		PublicBaseURL:         cfg.OAuthAS.PublicBaseURL,
		DataObjects:           dataHandler,
		AgentKeys:             agentKeysHandler,
		S3Credentials:         s3CredHandler,
	})
	rootMux.Handle("/api/", apiRouter)
	authResolver := httpapi.NewAuthResolver(gateway, sessions)
	dataHandler.RegisterGit(rootMux, authResolver.Middleware)
	s3APIHandler.Register(rootMux)
	rootMux.HandleFunc("/.well-known/synamcps-keys", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(policySigner.JWKS())
	})
	rootMux.HandleFunc("/api/capabilities", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"transports": map[string]bool{
				"streamable_http": cfg.Transport.StreamableHTTP,
				"legacy_sse":      cfg.Transport.LegacySSE,
			},
			"auth_methods": buildAuthMethods(cfg),
			"securebus": map[string]any{
				"policy_schema": securebus.PolicySchemaID,
				"jwks":          "/.well-known/synamcps-keys",
			},
		})
	})
	if cfg.OAuthAS.Enabled {
		oauthAS := oauthas.NewServer(oauthas.Deps{
			Config:   cfg.OAuthAS,
			OAuth:    cfg.OAuth,
			Web:      cfg.Web,
			Store:    oauthas.NewStore(pgPool),
			Access:   accessService,
			Router:   gateway.ProviderRouter(),
			S3Bucket: cfg.S3.Bucket,
		})
		oauthAS.Register(rootMux)
	} else {
		rootMux.Handle("/.well-known/oauth-protected-resource", gateway.ProtectedResourceMetadataHandler())
		rootMux.Handle("/.well-known/oauth-authorization-server", gateway.AuthorizationServerMetadataHandler())
	}

	if cfg.Web.EnableUI {
		rootMux.Handle("/", web.NewHandler(cfg, sessions, accessService))
	}

	mcpServer := mcp.NewServer(mcp.ServerDeps{
		Sessions:  sessions,
		Knowledge: knowledgeService,
		Access:    accessService,
		Usage:     usageService,
		Proxy:     mcpManager,
		MCPAccess: mcpAccess,
	})
	mcpServer.AttachDataServices(mcp.DataServices{
		Opener: opener, Variable: variableSvc, Counter: counterSvc, Log: logSvc,
		Queue: queueSvc, Bus: busSvc, SecureBus: secureBusSvc, Schedule: scheduleSvc, Table: tableSvc, Git: gitSvc,
		S3: s3BucketSvc,
	})
	if cfg.Transport.StreamableHTTP {
		streamablehttp.NewHandler(mcpServer, gateway, sessions).Register(rootMux)
	}
	if cfg.Transport.LegacySSE {
		legacysse.NewHandler().Register(rootMux)
	}

	server := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           metrics.Middleware(logger, withMiddlewares(rootMux, cfg)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		// WriteTimeout must stay disabled: Streamable HTTP GET /mcp holds an SSE
		// response open with keepalives. A finite WriteTimeout cuts Claude's
		// post-OAuth session stream and surfaces as McpServerError.
		WriteTimeout: 0,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		log.Printf("server listening on %s", cfg.Server.ListenAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	ingestWorker.Shutdown()
	sessions.EvictExpired()
	_ = sessions.Close()
	_ = server.Shutdown(shutdownCtx)
	if pgPool != nil {
		pgPool.Close()
	}
}

func initAccessStore(ctx context.Context, pool *pgxpool.Pool, dsn string) (*access.Store, error) {
	if pool != nil {
		return access.NewStoreWithPool(ctx, pool)
	}
	return access.NewStore(ctx, dsn)
}

func initCatalog(ctx context.Context, pool *pgxpool.Pool, dsn string) (*metapg.Store, error) {
	if pool != nil {
		return metapg.NewWithPool(ctx, pool)
	}
	return metapg.New(ctx, dsn)
}

func initVectorStore(ctx context.Context, pool *pgxpool.Pool, dsn string) (*pgvector.Store, error) {
	if pool != nil {
		return pgvector.NewWithPool(ctx, pool)
	}
	return pgvector.New(ctx, dsn)
}

func initMCPStore(ctx context.Context, pool *pgxpool.Pool, dsn string, cipher *secrets.Cipher) (*mcpproxy.Store, error) {
	if pool != nil {
		return mcpproxy.NewStoreWithPool(ctx, pool, cipher)
	}
	return mcpproxy.NewStore(ctx, dsn, cipher)
}

func warnInsecureJWKS(cfg config.Config) {
	if !cfg.Server.DevMode {
		return
	}
	for _, p := range cfg.OAuth.Providers {
		if p.JWKSURL == "insecure" {
			log.Printf("WARNING: dev_mode enabled with jwks_url=insecure for provider %q — JWT signatures are NOT verified", p.Name)
		}
	}
}

func warnOAuthASPublicURL(cfg config.Config) {
	if !cfg.OAuthAS.Enabled {
		return
	}
	if auth.IsLoopbackPublicURL(cfg.OAuthAS.PublicBaseURL) {
		log.Printf("WARNING: oauth_as.public_base_url=%q is loopback; Claude Desktop/Connectors cannot register against localhost. Set server.public_base_url / oauth_as.public_base_url to your public HTTPS origin (e.g. https://ares.synamcps.net). Metadata will fall back to X-Forwarded-Proto/Host when present.", cfg.OAuthAS.PublicBaseURL)
	}
}

func buildAuthMethods(cfg config.Config) []string {
	out := make([]string, 0, len(cfg.OAuth.Providers)+2)
	for _, p := range cfg.OAuth.Providers {
		out = append(out, p.Name)
	}
	if cfg.Teleport.Enabled {
		out = append(out, "teleport_proxy")
	}
	if cfg.OAuthAS.Enabled {
		out = append(out, "oauth_as")
	}
	return out
}

func withMiddlewares(next http.Handler, cfg config.Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		// MCP transports are bearer-authenticated. Rejecting them by browser Origin
		// breaks Claude Desktop/Connectors (Origin: https://claude.ai) after a
		// successful OAuth handshake while /oauth/* still works.
		if !isWebRoute(r.URL.Path) && !isMCPRoute(r.URL.Path) && !isAllowedOrigin(origin, r.Host, cfg.API.AllowedOrigins) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Mcp-Session-Id, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, MCP-Protocol-Version, WWW-Authenticate")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isWebRoute(path string) bool {
	return path == "/" || path == "/login" || path == "/logout" ||
		path == "/register" || path == "/authorize" || path == "/token" ||
		strings.HasPrefix(path, "/app") || strings.HasPrefix(path, "/admin") ||
		strings.HasPrefix(path, "/oauth") || strings.HasPrefix(path, "/.well-known/") ||
		strings.HasPrefix(path, "/git/")
}

func isMCPRoute(path string) bool {
	return path == "/mcp" || strings.HasPrefix(path, "/mcp/") ||
		path == "/sse" || path == "/messages" || strings.HasPrefix(path, "/messages/")
}

func isAllowedOrigin(origin, host string, allowlist []string) bool {
	if origin == "" {
		return true
	}
	if origin == "http://"+host || origin == "https://"+host {
		return true
	}
	originURL, err := url.Parse(origin)
	if err == nil {
		// Localhost UI and MCP clients often run on ephemeral ports during
		// development; allow loopback origins even when they are not listed.
		if sameHost(originURL.Host, host) || isLoopbackHost(originURL.Hostname()) {
			return true
		}
	}
	for _, allowed := range allowlist {
		if allowed == "*" {
			return true
		}
		if allowed == origin {
			return true
		}
	}
	return false
}

func sameHost(a, b string) bool {
	aHost, aPort := splitHostPort(a)
	bHost, bPort := splitHostPort(b)
	return aHost != "" && aHost == bHost && aPort == bPort
}

func splitHostPort(value string) (string, string) {
	host, port, err := net.SplitHostPort(value)
	if err == nil {
		return host, port
	}
	return value, ""
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
