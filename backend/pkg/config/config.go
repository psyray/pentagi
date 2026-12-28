package config

import (
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/caarlos0/env/v10"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/sirupsen/logrus"
	"github.com/vxcontrol/cloud/anonymizer/patterns"
	"github.com/vxcontrol/cloud/sdk"
)

type Config struct {
	// === Core System Configuration ===
	Debug   bool   `env:"DEBUG" envDefault:"false"`
	DataDir string `env:"DATA_DIR" envDefault:"./data"`
	AskUser bool   `env:"ASK_USER" envDefault:"false"`

	// TenantID namespaces every externally-visible artifact this instance creates
	// (PostgreSQL schema, docker object names, Graphiti group ids, telemetry identity)
	TenantID string `env:"TENANT_ID" envDefault:""`

	// === PentAGI Cloud Service Integration ===
	InstallationID string `env:"INSTALLATION_ID"`
	LicenseKey     string `env:"LICENSE_KEY"`

	// === Container Runtime Configuration ===
	DockerInside   bool   `env:"DOCKER_INSIDE" envDefault:"false"`
	DockerNetAdmin bool   `env:"DOCKER_NET_ADMIN" envDefault:"false"`
	DockerSocket   string `env:"DOCKER_SOCKET"`

	// DOCKER_INSIDE_* describe how a worker container reaches a Docker daemon when
	// DOCKER_INSIDE is enabled. They mirror the DOCKER_HOST / DOCKER_TLS_VERIFY /
	// DOCKER_CERT_PATH trio that this process itself uses, but apply to the
	// sandbox rather than to PentAGI, and are injected into it with the _INSIDE
	// segment stripped from the name.
	//
	// DOCKER_INSIDE takes effect only with DockerInsideHost: without it startup
	// turns the sandbox off rather than hand an agent whichever daemon this
	// process could autodetect, possibly the one running PentAGI itself. All
	// three are ignored when DOCKER_INSIDE is off.
	DockerInsideHost      string `env:"DOCKER_INSIDE_HOST"`
	DockerInsideTLSVerify string `env:"DOCKER_INSIDE_TLS_VERIFY"`
	DockerInsideCertPath  string `env:"DOCKER_INSIDE_CERT_PATH"`

	// DockerInsidePolicyTests runs the sandbox isolation test once at startup:
	// the daemon behind DOCKER_INSIDE_HOST must be separate from PentAGI's own and
	// refuse host-escape requests, or startup turns the sandbox off for the whole
	// deployment. Off by default: a daemon without an authorization policy fails
	// it. Operators who run the separate-daemon arrangement of
	// examples/guides/worker_node.md turn it on to have that arrangement proven
	// rather than assumed.
	DockerInsidePolicyTests bool `env:"DOCKER_INSIDE_POLICY_TESTS" envDefault:"false"`

	DockerNetwork                string `env:"DOCKER_NETWORK"`
	DockerPublicIP               string `env:"DOCKER_PUBLIC_IP" envDefault:"0.0.0.0"`
	DockerWorkDir                string `env:"DOCKER_WORK_DIR"`
	DockerPortsBase              int    `env:"DOCKER_PORTS_BASE" envDefault:"28000"`
	DockerDefaultImage           string `env:"DOCKER_DEFAULT_IMAGE" envDefault:"debian:latest"`
	DockerDefaultImageForPentest string `env:"DOCKER_DEFAULT_IMAGE_FOR_PENTEST" envDefault:"vxcontrol/kali-linux"`

	// DockerDefaultImageForTest is the worker the startup sandbox check runs in,
	// and the image it pulls into the sandbox to prove an agent could. It is a
	// small image on purpose: the check pays for it on every start.
	DockerDefaultImageForTest string `env:"DOCKER_DEFAULT_IMAGE_FOR_TEST" envDefault:"vxcontrol/kali-linux:test"`
	DockerImageSelectionMode  string `env:"DOCKER_IMAGE_SELECTION_MODE" envDefault:"llm"`
	DockerAllowedImages       string `env:"DOCKER_ALLOWED_IMAGES"`
	LLMFallbackProvider       string `env:"LLM_FALLBACK_PROVIDER"`
	TerminalToolTimeout       int    `env:"TERMINAL_TOOL_TIMEOUT" envDefault:"1200"`

	// === API Server Configuration ===
	ServerPort   int    `env:"SERVER_PORT" envDefault:"8080"`
	ServerHost   string `env:"SERVER_HOST" envDefault:"0.0.0.0"`
	ServerUseSSL bool   `env:"SERVER_USE_SSL" envDefault:"false"`
	ServerSSLKey string `env:"SERVER_SSL_KEY"`
	ServerSSLCrt string `env:"SERVER_SSL_CRT"`

	// === Frontend Static Assets ===
	StaticURL   *url.URL `env:"STATIC_URL"`
	StaticDir   string   `env:"STATIC_DIR" envDefault:"./fe"`
	CorsOrigins []string `env:"CORS_ORIGINS" envDefault:"*"`

	TrustedProxies []string `env:"TRUSTED_PROXIES" envSeparator:","`

	// === Authentication & Session Security ===
	CookieSigningSalt string `env:"COOKIE_SIGNING_SALT"`

	// === Web Scraper Service Endpoints ===
	ScraperPublicURL  string `env:"SCRAPER_PUBLIC_URL"`
	ScraperPrivateURL string `env:"SCRAPER_PRIVATE_URL"`

	// === LLM Provider: OpenAI ===
	OpenAIKey       string `env:"OPEN_AI_KEY"`
	OpenAIServerURL string `env:"OPEN_AI_SERVER_URL" envDefault:"https://api.openai.com/v1"`

	// === LLM Provider: Anthropic ===
	AnthropicAPIKey    string `env:"ANTHROPIC_API_KEY"`
	AnthropicServerURL string `env:"ANTHROPIC_SERVER_URL" envDefault:"https://api.anthropic.com/v1"`

	// Workload Identity Federation, under the names the vendor SDKs read. A
	// non-empty ANTHROPIC_API_KEY shadows it.
	AnthropicFederationRuleID  string `env:"ANTHROPIC_FEDERATION_RULE_ID"`
	AnthropicOrganizationID    string `env:"ANTHROPIC_ORGANIZATION_ID"`
	AnthropicServiceAccountID  string `env:"ANTHROPIC_SERVICE_ACCOUNT_ID"`
	AnthropicWorkspaceID       string `env:"ANTHROPIC_WORKSPACE_ID"`
	AnthropicIdentityTokenFile string `env:"ANTHROPIC_IDENTITY_TOKEN_FILE"`
	AnthropicIdentityToken     string `env:"ANTHROPIC_IDENTITY_TOKEN"`

	// === Vector Embedding Configuration ===
	EmbeddingURL           string `env:"EMBEDDING_URL"`
	EmbeddingKey           string `env:"EMBEDDING_KEY"`
	EmbeddingModel         string `env:"EMBEDDING_MODEL"`
	EmbeddingStripNewLines bool   `env:"EMBEDDING_STRIP_NEW_LINES" envDefault:"true"`
	EmbeddingBatchSize     int    `env:"EMBEDDING_BATCH_SIZE" envDefault:"512"`
	EmbeddingProvider      string `env:"EMBEDDING_PROVIDER" envDefault:"openai"`
	EmbeddingMaxTextBytes  int    `env:"EMBEDDING_MAX_TEXT_BYTES" envDefault:"8192"`

	// === Knowledge Base Configuration ===
	// KnowledgeSharedSearch lets agents read and deduplicate every user's
	// knowledge documents. The secure default keeps each user's documents
	// private to that user; a single-user deployment can opt back into the
	// historical shared store.
	KnowledgeSharedSearch bool `env:"KNOWLEDGE_SHARED_SEARCH" envDefault:"false"`

	// SkillCatalogueEnabled injects a compact skill catalogue into the system
	// prompts of the agents that plan and act. Disabling it is the control arm
	// of an A/B run.
	SkillCatalogueEnabled bool `env:"SKILL_CATALOGUE_ENABLED" envDefault:"true"`
	// SkillCatalogueLimit caps the number of entries in that catalogue.
	SkillCatalogueLimit int `env:"SKILL_CATALOGUE_LIMIT" envDefault:"40"`
	// SkillCatalogueIncludeDrafts adds draft skills to the catalogue. Keep it
	// off outside a test instance so unfinished procedures are not advertised.
	SkillCatalogueIncludeDrafts bool `env:"SKILL_CATALOGUE_INCLUDE_DRAFTS" envDefault:"false"`
	// SkillDetectorsPath replaces the bundled detection rules with a YAML file.
	// Empty keeps the rules embedded in the binary.
	SkillDetectorsPath string `env:"SKILL_DETECTORS_PATH" envDefault:""`

	// IngestURL is the base URL of the document ingestion sidecar (PDF, DOCX,
	// HTML, ZIP to markdown). Empty disables the file import endpoint.
	IngestURL string `env:"INGEST_URL" envDefault:""`
	// IngestToken is the shared secret sent as X-Ingest-Token.
	IngestToken string `env:"INGEST_TOKEN" envDefault:""`
	// IngestTimeout bounds one extraction call, in seconds.
	IngestTimeout int `env:"INGEST_TIMEOUT" envDefault:"180"`

	// === Chain Summarization Engine ===
	SummarizerPreserveLast   bool    `env:"SUMMARIZER_PRESERVE_LAST" envDefault:"true"`
	SummarizerUseQA          bool    `env:"SUMMARIZER_USE_QA" envDefault:"true"`
	SummarizerSumHumanInQA   bool    `env:"SUMMARIZER_SUM_MSG_HUMAN_IN_QA" envDefault:"false"`
	SummarizerLastSecBytes   int     `env:"SUMMARIZER_LAST_SEC_BYTES" envDefault:"51200"`
	SummarizerMaxBPBytes     int     `env:"SUMMARIZER_MAX_BP_BYTES" envDefault:"16384"`
	SummarizerMaxQASections  int     `env:"SUMMARIZER_MAX_QA_SECTIONS" envDefault:"10"`
	SummarizerMaxQABytes     int     `env:"SUMMARIZER_MAX_QA_BYTES" envDefault:"65536"`
	SummarizerKeepQASections int     `env:"SUMMARIZER_KEEP_QA_SECTIONS" envDefault:"1"`
	SummarizerBeta           float64 `env:"SUMMARIZER_BETA" envDefault:"1.0"`

	// === Reports (fork extended-version section 6): AI-generated documents ===
	// Soft agent-time budgets in seconds; 0 disables the cap (report runs to the
	// end of its templates). Streaming updates are throttled to avoid flooding
	// the graphql-ws connection; the record digest is capped and compacted
	// through the same summarizer machinery when it exceeds the byte limit.
	ReportEnabled              bool `env:"REPORT_ENABLED" envDefault:"true"`
	ReportControlBudgetSec     int  `env:"REPORT_CONTROL_NODE_BUDGET_SECONDS" envDefault:"900"`
	ReportContentBudgetSec     int  `env:"REPORT_CONTENT_NODE_BUDGET_SECONDS" envDefault:"3600"`
	ReportStreamIntervalMs     int  `env:"REPORT_STREAM_INTERVAL_MS" envDefault:"1500"`
	ReportMaxRecordBytes       int  `env:"REPORT_MAX_RECORD_BYTES" envDefault:"196608"`
	ReportEvidenceItemBytes    int  `env:"REPORT_EVIDENCE_ITEM_BYTES" envDefault:"4000"`
	ReportEvidenceMaxItems     int  `env:"REPORT_EVIDENCE_MAX_ITEMS" envDefault:"40"`
	ReportEvidenceMaxBytes     int  `env:"REPORT_EVIDENCE_MAX_BYTES" envDefault:"48000"`
	ReportMaxConcurrentPerFlow int  `env:"REPORT_MAX_CONCURRENT_PER_FLOW" envDefault:"3"`

	// === LLM Provider: Custom/Self-Hosted ===
	LLMServerURL               string `env:"LLM_SERVER_URL"`
	LLMServerKey               string `env:"LLM_SERVER_KEY"`
	LLMServerModel             string `env:"LLM_SERVER_MODEL"`
	LLMServerProvider          string `env:"LLM_SERVER_PROVIDER"`
	LLMServerConfig            string `env:"LLM_SERVER_CONFIG_PATH"`
	LLMServerPreserveReasoning bool   `env:"LLM_SERVER_PRESERVE_REASONING" envDefault:"false"`
	LLMServerAPIType           string `env:"LLM_SERVER_API_TYPE"`
	LLMServerAPIVersion        string `env:"LLM_SERVER_API_VERSION" envDefault:"2024-10-21"`

	// === LLM cost: time-of-day discount (Ollama Cloud off-peak) ===
	// Applies to every priced model. Peak = Monday-Friday, [StartUTC, EndUTC) UTC;
	// every other moment (weekday nights, whole weekend) is off-peak. Factor <= 0
	// or >= 1 disables the discount (default), keeping peak-only billing.
	LLMOffPeakFactor float64 `env:"LLM_OFF_PEAK_FACTOR" envDefault:"0"`
	LLMPeakStartUTC  int     `env:"LLM_PEAK_START_UTC" envDefault:"12"`
	LLMPeakEndUTC    int     `env:"LLM_PEAK_END_UTC" envDefault:"18"`

	// === LLM Provider: Ollama (Local/Remote) ===
	OllamaServerURL               string `env:"OLLAMA_SERVER_URL"`
	OllamaServerAPIKey            string `env:"OLLAMA_SERVER_API_KEY"`
	OllamaServerModel             string `env:"OLLAMA_SERVER_MODEL"`
	OllamaServerConfig            string `env:"OLLAMA_SERVER_CONFIG_PATH"`
	OllamaServerPullModelsTimeout int    `env:"OLLAMA_SERVER_PULL_MODELS_TIMEOUT" envDefault:"600"`
	OllamaServerPullModelsEnabled bool   `env:"OLLAMA_SERVER_PULL_MODELS_ENABLED" envDefault:"false"`
	OllamaServerLoadModelsEnabled bool   `env:"OLLAMA_SERVER_LOAD_MODELS_ENABLED" envDefault:"false"`

	// === LLM Provider: Google Gemini ===
	GeminiAPIKey    string `env:"GEMINI_API_KEY"`
	GeminiServerURL string `env:"GEMINI_SERVER_URL" envDefault:"https://generativelanguage.googleapis.com"`

	// === LLM Provider: AWS Bedrock ===
	BedrockRegion       string `env:"BEDROCK_REGION" envDefault:"us-east-1"`
	BedrockDefaultAuth  bool   `env:"BEDROCK_DEFAULT_AUTH" envDefault:"false"`
	BedrockBearerToken  string `env:"BEDROCK_BEARER_TOKEN"`
	BedrockAccessKey    string `env:"BEDROCK_ACCESS_KEY_ID"`
	BedrockSecretKey    string `env:"BEDROCK_SECRET_ACCESS_KEY"`
	BedrockSessionToken string `env:"BEDROCK_SESSION_TOKEN"`
	BedrockServerURL    string `env:"BEDROCK_SERVER_URL"`
	BedrockConfig       string `env:"BEDROCK_CONFIG_PATH"`

	// === LLM Provider: DeepSeek ===
	DeepSeekAPIKey    string `env:"DEEPSEEK_API_KEY"`
	DeepSeekServerURL string `env:"DEEPSEEK_SERVER_URL" envDefault:"https://api.deepseek.com"`
	DeepSeekProvider  string `env:"DEEPSEEK_PROVIDER"`

	// === LLM Provider: GLM (Zhipu AI) ===
	GLMAPIKey    string `env:"GLM_API_KEY"`
	GLMServerURL string `env:"GLM_SERVER_URL" envDefault:"https://api.z.ai/api/paas/v4"`
	GLMProvider  string `env:"GLM_PROVIDER"`

	// === LLM Provider: Kimi (Moonshot AI) ===
	KimiAPIKey    string `env:"KIMI_API_KEY"`
	KimiServerURL string `env:"KIMI_SERVER_URL" envDefault:"https://api.moonshot.ai/v1"`
	KimiProvider  string `env:"KIMI_PROVIDER"`

	// === LLM Provider: Qwen (Tongyi Qianwen) ===
	QwenAPIKey    string `env:"QWEN_API_KEY"`
	QwenServerURL string `env:"QWEN_SERVER_URL" envDefault:"https://dashscope-us.aliyuncs.com/compatible-mode/v1"`
	QwenProvider  string `env:"QWEN_PROVIDER"`

	// === LLM Provider: MiniMax ===
	MiniMaxAPIKey    string `env:"MINIMAX_API_KEY"`
	MiniMaxServerURL string `env:"MINIMAX_SERVER_URL" envDefault:"https://api.minimax.io/v1"`
	MiniMaxProvider  string `env:"MINIMAX_PROVIDER"`

	// === LLM Provider: Mistral ===
	MistralAPIKey    string `env:"MISTRAL_API_KEY"`
	MistralServerURL string `env:"MISTRAL_SERVER_URL" envDefault:"https://api.mistral.ai/v1"`
	MistralProvider  string `env:"MISTRAL_PROVIDER"`

	// === LLM Provider: xAI (Grok) ===
	XAIAPIKey    string `env:"XAI_API_KEY"`
	XAIServerURL string `env:"XAI_SERVER_URL" envDefault:"https://api.x.ai/v1"`
	XAIProvider  string `env:"XAI_PROVIDER"`

	// === Search Engine: DuckDuckGo ===
	DuckDuckGoEnabled    bool   `env:"DUCKDUCKGO_ENABLED" envDefault:"true"`
	DuckDuckGoRegion     string `env:"DUCKDUCKGO_REGION"`
	DuckDuckGoSafeSearch string `env:"DUCKDUCKGO_SAFESEARCH"`
	DuckDuckGoTimeRange  string `env:"DUCKDUCKGO_TIME_RANGE"`

	// Sploitus exploit aggregator (https://sploitus.com)
	// service under cloudflare protection, IP should have good reputation to avoid being blocked
	SploitusEnabled bool `env:"SPLOITUS_ENABLED" envDefault:"false"`

	// === Search Engine: Google Custom Search ===
	GoogleAPIKey string `env:"GOOGLE_API_KEY"`
	GoogleCXKey  string `env:"GOOGLE_CX_KEY"`
	GoogleLRKey  string `env:"GOOGLE_LR_KEY" envDefault:"lang_en"`

	// === OAuth Provider: Google ===
	OAuthGoogleClientID     string `env:"OAUTH_GOOGLE_CLIENT_ID"`
	OAuthGoogleClientSecret string `env:"OAUTH_GOOGLE_CLIENT_SECRET"`

	// === OAuth Provider: GitHub ===
	OAuthGithubClientID     string `env:"OAUTH_GITHUB_CLIENT_ID"`
	OAuthGithubClientSecret string `env:"OAUTH_GITHUB_CLIENT_SECRET"`

	// === OAuth Callback Configuration ===
	PublicURL string `env:"PUBLIC_URL" envDefault:""`

	// === Search Engine: Traversaal AI ===
	TraversaalAPIKey string `env:"TRAVERSAAL_API_KEY"`

	// === Search Engine: Tavily AI ===
	TavilyAPIKey string `env:"TAVILY_API_KEY"`

	// === Search Engine: Firecrawl ===
	FirecrawlAPIKey string `env:"FIRECRAWL_API_KEY"`
	FirecrawlAPIURL string `env:"FIRECRAWL_API_URL" envDefault:"https://api.firecrawl.dev"`

	// === Search Engine: Perplexity AI ===
	PerplexityAPIKey      string `env:"PERPLEXITY_API_KEY"`
	PerplexityModel       string `env:"PERPLEXITY_MODEL" envDefault:"sonar"`
	PerplexityContextSize string `env:"PERPLEXITY_CONTEXT_SIZE" envDefault:"low"`
	PerplexityTimeout     int    `env:"PERPLEXITY_TIMEOUT"`

	// === Search Engine: SearXNG (Self-Hosted) ===
	SearxngURL        string `env:"SEARXNG_URL"`
	SearxngCategories string `env:"SEARXNG_CATEGORIES" envDefault:"general"`
	SearxngLanguage   string `env:"SEARXNG_LANGUAGE"`
	SearxngSafeSearch string `env:"SEARXNG_SAFESEARCH" envDefault:"0"`
	SearxngTimeRange  string `env:"SEARXNG_TIME_RANGE"`
	SearxngTimeout    int    `env:"SEARXNG_TIMEOUT"`

	// === Web Search Orchestrator: Internal Analytics Engine ===
	// The internal analytics engine is an OPTIONAL, opt-in fallback for the
	// analytic web_search modes (answer/research). It produces a synthesized answer
	// without a paid analytic API by combining link discovery + the browser scraper
	// + the summarizer. It is OFF by default because per-page scraping and
	// summarization can cost more than a purpose-built third-party analytic call.
	WebSearchInternalEnabled      bool `env:"WEB_SEARCH_INTERNAL_ENABLED" envDefault:"false"`
	WebSearchInternalMaxSites     int  `env:"WEB_SEARCH_INTERNAL_MAX_SITES" envDefault:"5"`
	WebSearchInternalMaxSiteBytes int  `env:"WEB_SEARCH_INTERNAL_MAX_SITE_BYTES" envDefault:"10240"`

	// === AI Assistant Mode Configuration ===
	AssistantUseAgents                bool `env:"ASSISTANT_USE_AGENTS" envDefault:"false"`
	AssistantSummarizerPreserveLast   bool `env:"ASSISTANT_SUMMARIZER_PRESERVE_LAST" envDefault:"true"`
	AssistantSummarizerLastSecBytes   int  `env:"ASSISTANT_SUMMARIZER_LAST_SEC_BYTES" envDefault:"76800"`
	AssistantSummarizerMaxBPBytes     int  `env:"ASSISTANT_SUMMARIZER_MAX_BP_BYTES" envDefault:"16384"`
	AssistantSummarizerMaxQASections  int  `env:"ASSISTANT_SUMMARIZER_MAX_QA_SECTIONS" envDefault:"7"`
	AssistantSummarizerMaxQABytes     int  `env:"ASSISTANT_SUMMARIZER_MAX_QA_BYTES" envDefault:"76800"`
	AssistantSummarizerKeepQASections int  `env:"ASSISTANT_SUMMARIZER_KEEP_QA_SECTIONS" envDefault:"3"`

	// === Network Proxy Settings ===
	ProxyURL string `env:"PROXY_URL"`

	// === PentAGI Cloud API ===
	// UpdateStrategy is the strategy to use for updates. It can be "preview", "stable" or "nightly".
	UpdateStrategy string `env:"UPDATE_STRATEGY" envDefault:"preview"`
	// UpdateCheckInterval is how often this server reports its own state. Zero disables it.
	UpdateCheckInterval time.Duration `env:"UPDATE_CHECK_INTERVAL" envDefault:"3h"`
	// UpdateServerHost is the endpoint as host[:port]; empty means the default.
	UpdateServerHost string `env:"UPDATE_SERVER_HOST" envDefault:"update.pentagi.com"`
	// SupportServerHost is the endpoint as host[:port]; empty means the default.
	SupportServerHost string `env:"SUPPORT_SERVER_HOST" envDefault:"support.pentagi.com"`

	// SSL Trusted CA Certificate Path (for external communication with LLM backends)
	ExternalSSLCAPath   string `env:"EXTERNAL_SSL_CA_PATH" envDefault:""`
	ExternalSSLInsecure bool   `env:"EXTERNAL_SSL_INSECURE" envDefault:"false"`

	// HTTP client timeout in seconds for external API calls (LLM providers, search tools, etc.)
	// A value of 0 means no timeout (not recommended).
	HTTPClientTimeout int `env:"HTTP_CLIENT_TIMEOUT" envDefault:"600"`

	// === Observability: OpenTelemetry Collector ===
	TelemetryEndpoint string `env:"OTEL_HOST"`

	// PprofAddr is the pprof listener address. It is empty by default, which means pprof is disabled.
	PprofAddr string `env:"PPROF_ADDR" envDefault:""`

	// === Observability: Langfuse LLM Analytics ===
	LangfuseBaseURL   string `env:"LANGFUSE_BASE_URL"`
	LangfuseProjectID string `env:"LANGFUSE_PROJECT_ID"`
	LangfusePublicKey string `env:"LANGFUSE_PUBLIC_KEY"`
	LangfuseSecretKey string `env:"LANGFUSE_SECRET_KEY"`

	// === Startup dependency gate ===
	// Optional stacks enabled in the configuration (Langfuse via
	// LANGFUSE_BASE_URL, Graphiti via GRAPHITI_ENABLED+GRAPHITI_URL, Neo4j via
	// NEO4J_URI with Graphiti) must answer before the server starts. PentAGI
	// initialises those clients once; a boot race used to leave them disabled
	// for the whole process lifetime (incidents 2026-11-27 and 2026-12-28).
	// A timeout of 0 waits indefinitely until ready or shutdown.
	StartupDependencyTimeoutSeconds int `env:"STARTUP_DEPENDENCY_TIMEOUT_SECONDS" envDefault:"300"`
	StartupDependencyRetrySeconds   int `env:"STARTUP_DEPENDENCY_RETRY_INTERVAL_SECONDS" envDefault:"3"`

	// === Knowledge Graph: Graphiti + Neo4j ===
	GraphitiEnabled bool `env:"GRAPHITI_ENABLED" envDefault:"false"`
	// GraphitiTimeout bounds one Graphiti call (search, batch extraction, outbox
	// flush). 60 s gives an episode-context search time to return while the
	// graph ingestion queue is busy; the old 30 s saw one timeout in campaign 58.
	GraphitiTimeout int    `env:"GRAPHITI_TIMEOUT" envDefault:"60"`
	GraphitiURL     string `env:"GRAPHITI_URL"`

	// Graphiti ingestion batching: consecutive target tool executions of the same
	// subtask are merged into one episode so extraction stays within the flow.
	// The limits match Graphiti's 8k episode prompt budget (see text_utils.py).
	GraphitiBatchEnabled       bool   `env:"GRAPHITI_BATCH_ENABLED" envDefault:"true"`
	GraphitiBatchMaxItems      int    `env:"GRAPHITI_BATCH_MAX_ITEMS" envDefault:"10"`
	GraphitiBatchMaxChars      int    `env:"GRAPHITI_BATCH_MAX_CHARS" envDefault:"7200"`
	GraphitiBatchResultChars   int    `env:"GRAPHITI_BATCH_RESULT_CHARS" envDefault:"800"`
	GraphitiBatchMaxAgeSeconds int    `env:"GRAPHITI_BATCH_MAX_AGE_SECONDS" envDefault:"20"`
	GraphitiBatchTools         string `env:"GRAPHITI_BATCH_TOOLS" envDefault:"terminal,file"`

	// Durable Graphiti outbox: every message is written to PostgreSQL before
	// being sent, so a Graphiti restart or an HTTP failure never drops it. The
	// background runner retries with exponential backoff and parks exhausted
	// rows as dead letters (status='dead').
	GraphitiOutboxEnabled           bool `env:"GRAPHITI_OUTBOX_ENABLED" envDefault:"true"`
	GraphitiOutboxPollMs            int  `env:"GRAPHITI_OUTBOX_POLL_MS" envDefault:"1000"`
	GraphitiOutboxMaxAttempts       int  `env:"GRAPHITI_OUTBOX_MAX_ATTEMPTS" envDefault:"8"`
	GraphitiOutboxRetryBaseSeconds  int  `env:"GRAPHITI_OUTBOX_RETRY_BASE_SECONDS" envDefault:"5"`
	GraphitiOutboxRetryMaxSeconds   int  `env:"GRAPHITI_OUTBOX_RETRY_MAX_SECONDS" envDefault:"300"`
	GraphitiQueueLogIntervalSeconds int  `env:"GRAPHITI_QUEUE_LOG_INTERVAL_SECONDS" envDefault:"60"`

	// Neo4j is the Graphiti backing store. The PentAGI backend connects to it
	// read-only to power the flow dashboard (attack chain, credentials, infra,
	// vulnerabilities, artifacts ...). Only effective when GraphitiEnabled is
	// true and Neo4jURI is non-empty; otherwise the dashboard subsystem stays
	// disabled and the GraphQL queries return empty results.
	Neo4jURI      string `env:"NEO4J_URI"`
	Neo4jUser     string `env:"NEO4J_USER" envDefault:"neo4j"`
	Neo4jPassword string `env:"NEO4J_PASSWORD"`
	Neo4jDatabase string `env:"NEO4J_DATABASE" envDefault:"neo4j"`
	Neo4jMaxConns int    `env:"NEO4J_MAX_CONNS" envDefault:"10"`

	// Neo4jDashboardUser/Password default to the admin credentials above when
	// empty, but operators are encouraged to create a dedicated read-only user
	// (see README "Neo4j read-only dashboard user") and set these instead, so
	// the dashboard connection has no write capability even in case of a bug.
	Neo4jDashboardUser     string `env:"NEO4J_DASHBOARD_USER"`
	Neo4jDashboardPassword string `env:"NEO4J_DASHBOARD_PASSWORD"`

	// === Agent Execution Monitoring ===
	ExecutionMonitorEnabled        bool `env:"EXECUTION_MONITOR_ENABLED" envDefault:"true"`
	ExecutionMonitorSameToolLimit  int  `env:"EXECUTION_MONITOR_SAME_TOOL_LIMIT" envDefault:"20"`
	ExecutionMonitorTotalToolLimit int  `env:"EXECUTION_MONITOR_TOTAL_TOOL_LIMIT" envDefault:"40"`

	// Progress watchdog: detects a chain that is busy locally without advancing
	// the engagement. It only nudges, then asks the adviser; it never stops a
	// chain by itself. Disabled by default.
	ProgressWatchdogEnabled bool `env:"PROGRESS_WATCHDOG_ENABLED" envDefault:"false"`
	ProgressStallCalls      int  `env:"PROGRESS_STALL_CALLS" envDefault:"40"`
	// ProgressStallWindows is how many consecutive stall windows are required
	// before the watchdog nudges. Two windows absorbs a legitimate burst of
	// local polling (background job, PID check, script run) without waiting for
	// a single window that a false positive could fill.
	ProgressStallWindows     int `env:"PROGRESS_STALL_WINDOWS" envDefault:"2"`
	ProgressLocalRepeatLimit int `env:"PROGRESS_LOCAL_REPEAT_LIMIT" envDefault:"12"`
	ProgressBudgetFactor     int `env:"PROGRESS_BUDGET_FACTOR" envDefault:"3"`
	// ProgressCredentialAttackLimit is how many consecutive credential-attack
	// tool calls (hydra, medusa, hashcat, john, ...) trigger a pivot-to-discovery
	// nudge. Zero disables the detector.
	ProgressCredentialAttackLimit int  `env:"PROGRESS_CREDENTIAL_ATTACK_LIMIT" envDefault:"12"`
	ProgressAdviserEnabled        bool `env:"PROGRESS_WATCHDOG_ADVISER" envDefault:"true"`
	// ProgressEvidence*Calls drive the evidence cadence of a target subtask:
	// evidence-free tool calls before a nudge, an adviser consultation and a dead
	// end (P4.1). Real evidence or a new target fact resets the counter.
	ProgressEvidenceNudgeCalls    int `env:"PROGRESS_EVIDENCE_NUDGE_CALLS" envDefault:"30"`
	ProgressEvidenceAdvisoryCalls int `env:"PROGRESS_EVIDENCE_ADVISORY_CALLS" envDefault:"60"`
	ProgressEvidenceDeadEndCalls  int `env:"PROGRESS_EVIDENCE_DEAD_END_CALLS" envDefault:"90"`

	// LLMConcurrencyLimit bounds the number of concurrent model calls per provider
	// across flows: 0 disables the limiter (default), a positive value is the
	// explicit limit, a negative value selects the preflight capacity table by
	// provider type. On a rate-limit response the limit is halved and recovers
	// additively on success (AIMD).
	LLMConcurrencyLimit int `env:"LLM_CONCURRENCY_LIMIT" envDefault:"0"`

	// === Agent Tool Execution Limits ===
	MaxGeneralAgentToolCalls int `env:"MAX_GENERAL_AGENT_TOOL_CALLS" envDefault:"100"`
	MaxLimitedAgentToolCalls int `env:"MAX_LIMITED_AGENT_TOOL_CALLS" envDefault:"20"`

	// === Subtask Budget Enforcement ===
	// Bounds a subtask-bound agent chain by the subtask's planned budget_seconds.
	// Soft: forces graceful shutdown (reflector closes the chain), never a kill.
	// Scoped to the listed subtask types (comma-separated, default setup,coding).
	SubtaskBudgetEnabled bool   `env:"SUBTASK_BUDGET_ENABLED" envDefault:"false"`
	SubtaskBudgetFactor  int    `env:"SUBTASK_BUDGET_FACTOR" envDefault:"3"`
	SubtaskBudgetTypes   string `env:"SUBTASK_BUDGET_TYPES" envDefault:"*"`

	// WorkerFreshChain starts primary and delegated worker chains from the compact
	// work order instead of restoring the previous chain of (flow, task, type), so
	// parallel workers of the same type do not share one history and contexts stay
	// small. Assistant, generator and refiner keep their persistent chains.
	WorkerFreshChain bool `env:"WORKER_FRESH_CHAIN" envDefault:"true"`

	// === Flow Endgame ===
	// A benchmark or a timed engagement runs under an external wall-clock cap
	// (BenchDash stops the flow at max_time_minutes). When the remaining time
	// left before that cap is inside the endgame window, the harness stops
	// creating new subtasks and finishes one track at a time so the last
	// minutes are spent completing work instead of spawning subtasks that will
	// never run. A non-positive budget disables the endgame (default, so the
	// production instances are unchanged unless configured).
	FlowTimeBudgetMinutes    int `env:"FLOW_TIME_BUDGET_MINUTES" envDefault:"0"`
	FlowEndgameWindowMinutes int `env:"FLOW_ENDGAME_WINDOW_MINUTES" envDefault:"15"`

	// Parallel subtasks: independent subtasks sharing a non-empty parallel_group and
	// whose depends_on are satisfied may run concurrently, bounded by the limit.
	ParallelSubtasksEnabled bool `env:"PARALLEL_SUBTASKS_ENABLED" envDefault:"true"`
	ParallelSubtasksMax     int  `env:"PARALLEL_SUBTASKS_MAX" envDefault:"4"`

	// SubtaskWorkspaceIsolation gives each subtask its own default working
	// directory (/work/subtasks/<id>) in the shared container while keeping
	// /work/uploads and /work/resources shared. Disabled by default.
	SubtaskWorkspaceIsolation bool `env:"SUBTASK_WORKSPACE_ISOLATION" envDefault:"false"`

	// === Meta Tool Budget ===
	// Meta tools do not act on the target. They consume the same call budget and
	// can loop (vécu flow 242 : 38 % du budget en advice/enricher/memory/graphiti).
	// Two levels: a per-flow aggregate keeps meta work under a third of a short
	// run, and a per-tool cap keeps one runaway tool in check inside that
	// aggregate. A limit <= 0 disables the cap at that level.
	MetaBudgetEnabled bool `env:"META_BUDGET_ENABLED" envDefault:"true"`
	// MetaFlowLimit caps the sum of advice, search_in_memory, graphiti_search,
	// search_guide, store_guide and search_engagements calls for the whole flow.
	// 24 keeps a 120-call run around 20 % of meta calls; the per-tool defaults
	// alone allow 36, which measured 28 % on the flow 247 control run.
	MetaFlowLimit     int `env:"META_FLOW_LIMIT" envDefault:"32"`
	MetaAdviceLimit   int `env:"META_ADVICE_LIMIT" envDefault:"10"`
	MetaMemoryLimit   int `env:"META_MEMORY_LIMIT" envDefault:"10"`
	MetaGraphitiLimit int `env:"META_GRAPHITI_LIMIT" envDefault:"8"`
	MetaGuideLimit    int `env:"META_GUIDE_LIMIT" envDefault:"8"`

	// === Agent Closure Enforcement ===
	// The harness must not obey a closure signal blindly: an adviser close verdict
	// can be premature, and cutting a subtask that is still making progress (a long
	// exploitation, a slow web chain, a code audit) hurts more than it helps. So a
	// close verdict is only a SIGNAL, verified in two stages before the harness
	// forces the graceful shutdown:
	//   1. deterministic: is the subtask idle on new evidence (no new tool-output
	//      fingerprint for CloseVerifyMinIdleCalls calls)? A subtask that keeps
	//      producing new output is still progressing, so the close is rejected and
	//      the chain continues.
	//   2. adversarial: an independent completion critic (the adviser agent with a
	//      challenge prompt) confirms the objective is genuinely met.
	// Disabled by CLOSURE_ENFORCEMENT_ENABLED=false. There is NO tool-call cap: a
	// long subtask is not a blocked subtask.
	ClosureEnforcementEnabled      bool `env:"CLOSURE_ENFORCEMENT_ENABLED" envDefault:"true"`
	AdviserCloseVerdictsBeforeStop int  `env:"ADVISER_CLOSE_VERDICTS_BEFORE_STOP" envDefault:"2"`
	CloseVerifyMinIdleCalls        int  `env:"CLOSE_VERIFY_MIN_IDLE_CALLS" envDefault:"3"`
	CloseVerifyCritic              bool `env:"CLOSE_VERIFY_CRITIC" envDefault:"true"`

	// AdviserAbortVerdictsBeforeStop: two consecutive ABORT verdicts from the
	// progress watchdog adviser force a graceful shutdown of the chain (blocked
	// result) without the completion critic, because the task is impossible.
	AdviserAbortVerdictsBeforeStop int `env:"ADVISER_ABORT_VERDICTS_BEFORE_STOP" envDefault:"2"`

	// === Agent Planning Phase Configuration ===
	AgentPlanningStepEnabled bool `env:"AGENT_PLANNING_STEP_ENABLED" envDefault:"false"`

	// === CLM Best-of-N Verifier (Contrastive-LM "System One" sidecar) ===
	// When enabled, the listed agents request N parallel completions per step and
	// a CLM server (clm-serve /v1/rank) picks the action to execute; the rest are
	// discarded and only logged. Fail-open: any CLM or sampling error restores the
	// plain single-completion behavior for the remainder of that chain call. Best
	// suited to OpenAI-compatible backends that support the `n` request field.
	CLMVerifierEnabled bool   `env:"CLM_VERIFIER_ENABLED" envDefault:"false"`
	CLMServerURL       string `env:"CLM_SERVER_URL" envDefault:""`
	CLMAPIKey          string `env:"CLM_API_KEY" envDefault:""`
	CLMModel           string `env:"CLM_MODEL" envDefault:"clm-latest"`
	CLMBestOfN         int    `env:"CLM_BEST_OF_N" envDefault:"3"`
	// CLMBestOfNInterval gates when the verifier samples inside one agent chain:
	// 0 = only the first call of each chain (delegation planning, the most
	// separated candidate menu), 1 = every call, k = every k-th call of a chain.
	CLMBestOfNInterval int    `env:"CLM_BEST_OF_N_INTERVAL" envDefault:"0"`
	CLMTimeoutSec      int    `env:"CLM_TIMEOUT_SEC" envDefault:"5"`
	CLMAgents          string `env:"CLM_BEST_OF_N_AGENTS" envDefault:"pentester"`

	// === Flow Shell (interactive terminal into the flow container) ===
	// FlowShellEnabled exposes the Shell tab: an interactive, user-driven shell
	// inside a running flow's primary container. FlowShellMaxTerminals caps how
	// many live shells one flow may hold at once.
	FlowShellEnabled      bool `env:"FLOW_SHELL_ENABLED" envDefault:"true"`
	FlowShellMaxTerminals int  `env:"FLOW_SHELL_MAX_TERMINALS" envDefault:"5"`

	// === Exploit-chain Library Configuration (fork extended-version, plan § 8) ===
	// FlowChainsDir is an optional directory on disk whose *.yaml chains are merged
	// with the embedded library at load time. Empty (the default) uses the embedded
	// core only, so an operator can add chains without versioning them.
	FlowChainsDir string `env:"FLOW_CHAINS_DIR" envDefault:""`

	// === Database Configuration ===
	DatabaseURL string `env:"DATABASE_URL" envDefault:"postgres://pentagiuser:pentagipass@pgvector:5432/pentagidb?sslmode=disable"`

	// === Database Connection Pool Sizing ===
	DBMaxOpenConns   int `env:"DATABASE_MAX_OPEN_CONNS" envDefault:"25"`
	DBMaxIdleConns   int `env:"DATABASE_MAX_IDLE_CONNS" envDefault:"5"`
	DBVectorMaxConns int `env:"DATABASE_VECTOR_MAX_CONNS" envDefault:"10"`

	// DatabaseExtensionsSchema/DatabaseSearchPathViaOptions only matter with
	// TenantID set; see backend/docs/config.md -> "Multi-Instance Deployment
	// (TENANT_ID)" for what they do and when to override them.
	DatabaseExtensionsSchema     string `env:"DATABASE_EXTENSIONS_SCHEMA" envDefault:""`
	DatabaseSearchPathViaOptions bool   `env:"DATABASE_SEARCH_PATH_VIA_OPTIONS" envDefault:"false"`

	// PgxPool is the shared pgxpool.Pool for all pgvector stores. Populated by
	// main after pool creation; NOT sourced from environment variables.
	PgxPool *pgxpool.Pool `env:"-"`
}

func NewConfig() (*Config, error) {
	_ = godotenv.Load()

	var config Config
	if err := env.ParseWithOptions(&config, env.Options{
		RequiredIfNoDef: false,
		FuncMap: map[reflect.Type]env.ParserFunc{
			reflect.TypeOf(&url.URL{}): func(s string) (any, error) {
				if s == "" {
					return nil, nil
				}
				return url.Parse(s)
			},
		},
	}); err != nil {
		return nil, err
	}

	if err := config.ValidateTenantID(); err != nil {
		return nil, err
	}

	ensureInstallationID(&config)
	ensureLicenseKey(&config)

	return &config, nil
}

// ensureInstallationID settles the ID this start runs with and leaves it in
// DATA_DIR/installation_id, also when it came from the environment: the installer
// takes the ID from that file for an environment file that has none.
func ensureInstallationID(config *Config) {
	installationIDPath := filepath.Join(config.DataDir, "installation_id")
	stored, _ := os.ReadFile(installationIDPath)

	fromEnv := uuid.Validate(config.InstallationID) == nil
	switch {
	case fromEnv:
	case uuid.Validate(string(stored)) == nil:
		config.InstallationID = string(stored)
		return
	default:
		config.InstallationID = uuid.New().String()
	}

	if string(stored) == config.InstallationID {
		return
	}

	consequence := "the installation id will change on every start"
	if fromEnv {
		consequence = "the data directory does not carry the installation id"
	}

	if err := os.MkdirAll(config.DataDir, 0755); err != nil {
		logrus.WithError(err).Warnf("failed to create the data directory; %s", consequence)
		return
	}

	if err := replaceInstallationIDFile(installationIDPath, config.InstallationID); err != nil {
		logrus.WithError(err).Warnf("failed to store the installation id; %s", consequence)
	}
}

// replaceInstallationIDFile writes the ID beside the file and renames it over the file,
// so that neither a crash nor the installer reading the file finds it truncated.
func replaceInstallationIDFile(path, id string) error {
	temporary := filepath.Join(filepath.Dir(path), ".installation_id-"+uuid.NewString()+".tmp")
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = file.WriteString(id)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		_ = os.Remove(temporary)
	}
	return err
}

func ensureLicenseKey(config *Config) {
	if config.LicenseKey == "" {
		return
	}

	info, err := sdk.IntrospectLicenseKey(config.LicenseKey)
	if err != nil {
		config.LicenseKey = ""
	} else if !info.IsValid() {
		config.LicenseKey = ""
	}
}

// WorkerPortsBase returns the base port for the worker container
func (c *Config) WorkerPortsBase() int {
	if c == nil {
		return 28000
	}
	return c.DockerPortsBase
}

// WorkerPublicIP returns the public IP for the worker container
func (c *Config) WorkerPublicIP() string {
	if c == nil || c.DockerPublicIP == "" {
		return "0.0.0.0"
	}
	return c.DockerPublicIP
}

// WorkerDockerEnv returns the DOCKER_* environment entries to inject into a
// worker container so that the Docker CLI inside it talks to the daemon the
// operator designated. Each DOCKER_INSIDE_* value is passed through with the
// _INSIDE segment removed; empty values are omitted entirely.
//
// Returns nil when DOCKER_INSIDE is disabled, so a sandbox that is not meant to
// reach Docker at all receives no Docker configuration.
func (c *Config) WorkerDockerEnv() []string {
	if c == nil || !c.DockerInside {
		return nil
	}

	var env []string
	for _, kv := range []struct{ name, value string }{
		{"DOCKER_HOST", c.DockerInsideHost},
		{"DOCKER_TLS_VERIFY", c.DockerInsideTLSVerify},
		{"DOCKER_CERT_PATH", c.DockerInsideCertPath},
	} {
		if kv.value != "" {
			env = append(env, kv.name+"="+kv.value)
		}
	}

	return env
}

// WorkerDockerCertPath returns the TLS certificate directory that must be made
// visible inside a worker container, or "" when there is nothing to mount. The
// path is identical on both sides so that the injected DOCKER_CERT_PATH resolves
// unchanged within the sandbox.
func (c *Config) WorkerDockerCertPath() string {
	if c == nil || !c.DockerInside {
		return ""
	}
	return c.DockerInsideCertPath
}

// WorkerDockerSocket decides which host socket, if any, is bind-mounted into a
// worker container. A socket is mounted only beside DOCKER_INSIDE_HOST: without
// that endpoint startup turns the sandbox off, so neither DOCKER_SOCKET nor an
// autodetected socket reaches a worker on its own.
//
//   - An explicit DOCKER_SOCKET is returned as is.
//   - Otherwise, if DOCKER_INSIDE_HOST is set, nothing is mounted: the sandbox
//     reaches Docker over that endpoint, and exposing the host socket as well
//     would hand it control of the daemon running PentAGI itself.
//   - Otherwise autodetect=true asks the caller to find the host socket.
func (c *Config) WorkerDockerSocket() (socket string, autodetect bool) {
	if c == nil {
		return "", true
	}
	switch {
	case c.DockerSocket != "":
		return c.DockerSocket, false
	case c.DockerInsideHost != "":
		return "", false
	default:
		return "", true
	}
}

// WorkerNetwork returns the network for the worker container
func (c *Config) WorkerNetwork() string {
	if c == nil {
		return ""
	}
	return c.DockerNetwork
}

// GetSecretPatterns returns a list of patterns for all secrets in the config
func (c *Config) GetSecretPatterns() []patterns.Pattern {
	var result []patterns.Pattern

	secrets := []struct {
		value string
		name  string
	}{
		{c.DatabaseURL, "Database URL"},
		{c.LicenseKey, "License Key"},
		{c.CookieSigningSalt, "Cookie Salt"},
		{c.OpenAIKey, "OpenAI Key"},
		{c.AnthropicAPIKey, "Anthropic Key"},
		{c.AnthropicIdentityToken, "Anthropic Identity Token"},
		{c.EmbeddingKey, "Embedding Key"},
		{c.LLMServerKey, "LLM Server Key"},
		{c.OllamaServerAPIKey, "Ollama Key"},
		{c.GeminiAPIKey, "Gemini Key"},
		{c.BedrockBearerToken, "Bedrock Token"},
		{c.BedrockAccessKey, "Bedrock Access Key"},
		{c.BedrockSecretKey, "Bedrock Secret Key"},
		{c.BedrockSessionToken, "Bedrock Session Token"},
		{c.DeepSeekAPIKey, "DeepSeek Key"},
		{c.GLMAPIKey, "GLM Key"},
		{c.KimiAPIKey, "Kimi Key"},
		{c.QwenAPIKey, "Qwen Key"},
		{c.MiniMaxAPIKey, "MiniMax Key"},
		{c.MistralAPIKey, "Mistral Key"},
		{c.XAIAPIKey, "xAI Key"},
		{c.GoogleAPIKey, "Google API Key"},
		{c.GoogleCXKey, "Google CX Key"},
		{c.OAuthGoogleClientID, "Google Client ID"},
		{c.OAuthGoogleClientSecret, "Google Client Secret"},
		{c.OAuthGithubClientID, "Github Client ID"},
		{c.OAuthGithubClientSecret, "Github Client Secret"},
		{c.TraversaalAPIKey, "Traversaal Key"},
		{c.TavilyAPIKey, "Tavily Key"},
		{c.FirecrawlAPIKey, "Firecrawl Key"},
		{c.PerplexityAPIKey, "Perplexity Key"},
		{c.ProxyURL, "Proxy URL"},
		{c.LangfusePublicKey, "Langfuse Public Key"},
		{c.LangfuseSecretKey, "Langfuse Secret Key"},
	}

	for _, s := range secrets {
		trimmed := strings.TrimSpace(s.value)
		if trimmed == "" {
			continue
		}

		escaped := regexp.QuoteMeta(trimmed)
		pattern := patterns.Pattern{
			Name:  s.name,
			Regex: "(?P<replace>" + escaped + ")",
		}
		result = append(result, pattern)
	}

	return result
}
