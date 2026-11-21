package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	agentskill "github.com/mnhkahn/xiaoli/internal/agent/tool/skill"
	"github.com/stretchr/testify/assert"
)

func TestLoadConfigSetsDefaultSkillConfig(t *testing.T) {
	t.Setenv("XIAOLI_SKILL_ROOTS", "")
	t.Setenv("XIAOLI_ENABLED_SKILLS", "")
	t.Setenv("XIAOLI_SKILL_MAX_BYTES", "")
	t.Setenv("XIAOLI_SKILL_EXEC_TIMEOUT_SECONDS", "")
	t.Setenv("XIAOLI_SKILL_EXEC_MAX_OUTPUT_BYTES", "")
	t.Setenv("XIAOLI_SKILL_EXEC_GLOBAL_BIN_DIRS", "")

	cfg := LoadConfig()
	if len(cfg.SkillRoots) != 1 || cfg.SkillRoots[0] != "/opt/xiaoli/skills" {
		t.Fatalf("SkillRoots = %#v, want /opt/xiaoli/skills", cfg.SkillRoots)
	}
	if len(cfg.EnabledSkills) != 1 || cfg.EnabledSkills[0] != "*" {
		t.Fatalf("EnabledSkills = %#v, want *", cfg.EnabledSkills)
	}
	if cfg.SkillMaxBytes != agentskill.DefaultMaxBytes {
		t.Fatalf("SkillMaxBytes = %d, want %d", cfg.SkillMaxBytes, agentskill.DefaultMaxBytes)
	}
	if cfg.SkillExecTimeout != agentskill.DefaultExecTimeout {
		t.Fatalf("SkillExecTimeout = %s, want %s", cfg.SkillExecTimeout, agentskill.DefaultExecTimeout)
	}
	if cfg.SkillExecMaxOutputBytes != agentskill.DefaultExecMaxOutputBytes {
		t.Fatalf("SkillExecMaxOutputBytes = %d, want %d", cfg.SkillExecMaxOutputBytes, agentskill.DefaultExecMaxOutputBytes)
	}
	if len(cfg.SkillExecGlobalBinDirs) != 1 || cfg.SkillExecGlobalBinDirs[0] != "/usr/local/bin" {
		t.Fatalf("SkillExecGlobalBinDirs = %#v, want /usr/local/bin", cfg.SkillExecGlobalBinDirs)
	}
}

func TestLoadConfigReadsLLMModelOptions(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"models": {
			"llm": {
				"default": "model-a",
				"options": {
					"model-b": {"base_url": "https://example.test", "model": "real-b"},
					"model-a": {"base_url": "https://example.test", "model": "real-a"}
				}
			}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := LoadConfig()

	if cfg.GoLLMModel != "model-a" {
		t.Fatalf("GoLLMModel = %q, want model-a", cfg.GoLLMModel)
	}
	if len(cfg.GoLLMModels) != 2 || cfg.GoLLMModels[0] != "model-a" || cfg.GoLLMModels[1] != "model-b" {
		t.Fatalf("GoLLMModels = %#v, want model-a/model-b", cfg.GoLLMModels)
	}
}

func TestLoadConfigReadsOpenRouterDecisionModel(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TEST_DECISION_API_KEY", "decision-key")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"model_catalog": {"enabled": false, "providers": {
			"openrouter": {
				"base_url": "https://openrouter.ai/api/v1",
				"api_key_env": "TEST_DECISION_API_KEY",
				"decision_model": " typesafe/custom-version ",
				"max_tokens": 8192
			}
		}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfig()
	assert.Equal(t, "typesafe/custom-version", cfg.NewsRankingModel)
	assert.Equal(t, "decision-key", cfg.NewsRankingAPIKey)
	assert.NotContains(t, cfg.GoLLMModels, "typesafe/custom-version")
	settings, _ := loadSettings([]string{"settings.json"})
	provider := settings.ModelCatalog.catalogConfig().Providers["openrouter"]
	assert.Equal(t, "https://openrouter.ai/api/v1", provider.BaseURL)
	assert.Equal(t, "TEST_DECISION_API_KEY", provider.APIKeyEnv)
	assert.Equal(t, 8192, provider.MaxTokens)
}

func TestLoadConfigKeepsExplicitOpenRouterDefaultWhenCatalogHasOtherFreeModel(t *testing.T) {
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":1,"providers":{"openrouter":["another/free-model:free"]}}`))
	}))
	t.Cleanup(catalog.Close)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("XIAOLI_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"models": {"llm": {
			"default": "openrouter:poolside",
			"options": {"openrouter:poolside": {
				"base_url": "https://openrouter.ai/api/v1",
				"model": "poolside/laguna-s-2.1:free",
				"api_key_env": "OPENROUTER_API_KEY"
			}}
		}},
		"model_catalog": {
			"enabled": true,
			"url": "`+catalog.URL+`",
			"providers": {"openrouter": {"base_url":"https://openrouter.ai/api/v1", "api_key_env":"OPENROUTER_API_KEY"}}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfig()
	if cfg.GoLLMModel != "openrouter:poolside" || cfg.GoLLMModelConfigs[cfg.GoLLMModel].Model != "poolside/laguna-s-2.1:free" {
		t.Fatalf("selected model = %q / %#v, want explicit Poolside config", cfg.GoLLMModel, cfg.GoLLMModelConfigs[cfg.GoLLMModel])
	}
	if _, ok := cfg.GoLLMModelConfigs["openrouter:another/free-model:free"]; !ok {
		t.Fatalf("catalog model was not added: %#v", cfg.GoLLMModelConfigs)
	}
}

func TestLoadConfigDefaultsLLMModelOptionsToCurrentModel(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"models": {
			"llm": {
				"options": {
					"model-a": {"base_url": "https://example.test", "model": "real-a"}
				}
			}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := LoadConfig()

	if cfg.GoLLMModel != "model-a" {
		t.Fatalf("GoLLMModel = %q, want first configured model", cfg.GoLLMModel)
	}
	if len(cfg.GoLLMModels) != 1 || cfg.GoLLMModels[0] != "model-a" {
		t.Fatalf("GoLLMModels = %#v, want configured model", cfg.GoLLMModels)
	}
}

func TestLoadConfigReadsModelAndMCPSettingsFromJSON(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SILICONFLOW_API_KEY", "secret-from-env")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"models": {
			"llm": {
				"default": "siliconflow:qwen3-8b",
				"options": {
					"siliconflow:qwen3-8b": {
						"name": "Qwen3 8B",
						"base_url": "https://settings.example/v1/chat/completions",
						"model": "Qwen/Qwen3-8B",
						"api_key_env": "SILICONFLOW_API_KEY"
					},
					"siliconflow:deepseek-v3": {
						"name": "DeepSeek V3",
						"base_url": "https://settings.example/v1/chat/completions",
						"model": "deepseek-ai/DeepSeek-V3",
						"api_key_env": "SILICONFLOW_API_KEY"
					}
				}
			},
			"vision": {
				"base_url": "https://settings.example/v1/chat/completions",
				"model": "Qwen/Qwen3-VL-8B-Instruct",
				"api_key_env": "SILICONFLOW_API_KEY"
			},
			"asr": {
				"base_url": "https://settings.example/v1/audio/transcriptions",
				"model": "FunAudioLLM/SenseVoiceSmall",
				"api_key_env": "SILICONFLOW_API_KEY"
			},
			"tts": {
				"base_url": "https://settings.example/v1/audio/speech",
				"model": "FunAudioLLM/CosyVoice2-0.5B",
				"voice": "FunAudioLLM/CosyVoice2-0.5B:anna",
				"response_format": "opus",
				"api_key_env": "SILICONFLOW_API_KEY"
			}
		},
		"mcp_servers": [
			{
				"name": "CYEAM",
				"url": "https://cyeam-wiki-mcp-production.up.railway.app/mcp"
			}
		]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := LoadConfig()

	if cfg.GoLLMModel != "siliconflow:qwen3-8b" {
		t.Fatalf("GoLLMModel = %q, want settings default id", cfg.GoLLMModel)
	}
	if cfg.GoLLMURL != "https://settings.example/v1/chat/completions" {
		t.Fatalf("GoLLMURL = %q, want settings URL", cfg.GoLLMURL)
	}
	if cfg.GoLLMAPIKey != "secret-from-env" {
		t.Fatalf("GoLLMAPIKey = %q, want env secret", cfg.GoLLMAPIKey)
	}
	if len(cfg.GoLLMModels) != 2 || cfg.GoLLMModels[0] != "siliconflow:deepseek-v3" || cfg.GoLLMModels[1] != "siliconflow:qwen3-8b" {
		t.Fatalf("GoLLMModels = %#v, want sorted settings ids", cfg.GoLLMModels)
	}
	if got := cfg.GoLLMModelConfigs["siliconflow:qwen3-8b"]; got.Model != "Qwen/Qwen3-8B" || got.DisplayName != "Qwen3 8B" {
		t.Fatalf("GoLLMModelConfigs[qwen] = %#v, want model config", got)
	}
	if cfg.GoVLLMURL != "https://settings.example/v1/chat/completions" || cfg.GoVLLMModel != "Qwen/Qwen3-VL-8B-Instruct" || cfg.GoVLLMAPIKey != "secret-from-env" {
		t.Fatalf("vision config = url %q model %q key %q, want settings", cfg.GoVLLMURL, cfg.GoVLLMModel, cfg.GoVLLMAPIKey)
	}
	if cfg.GoASRURL != "https://settings.example/v1/audio/transcriptions" || cfg.GoASRModel != "FunAudioLLM/SenseVoiceSmall" || cfg.GoASRAPIKey != "secret-from-env" {
		t.Fatalf("asr config = url %q model %q key %q, want settings", cfg.GoASRURL, cfg.GoASRModel, cfg.GoASRAPIKey)
	}
	if cfg.GoTTSURL != "https://settings.example/v1/audio/speech" || cfg.GoTTSModel != "FunAudioLLM/CosyVoice2-0.5B" || cfg.GoTTSVoice != "FunAudioLLM/CosyVoice2-0.5B:anna" || cfg.GoTTSResponseFormat != "opus" || cfg.GoTTSAPIKey != "secret-from-env" {
		t.Fatalf("tts config = %#v/%q/%q/%q/%q, want settings", cfg.GoTTSURL, cfg.GoTTSModel, cfg.GoTTSVoice, cfg.GoTTSResponseFormat, cfg.GoTTSAPIKey)
	}
	if len(cfg.ExternalMCPEndpoints) != 1 || cfg.ExternalMCPEndpoints[0].URL != "https://cyeam-wiki-mcp-production.up.railway.app/mcp" {
		t.Fatalf("ExternalMCPEndpoints = %#v, want settings MCP URL", cfg.ExternalMCPEndpoints)
	}
}

func TestLoadConfigReadsBuiltinWebFetchSettings(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfig()
	if !cfg.BuiltinWebFetchEnabled {
		t.Fatal("BuiltinWebFetchEnabled = false, want default true")
	}

	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"tools": {
			"webfetch": {"enabled": false}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg = LoadConfig()
	if cfg.BuiltinWebFetchEnabled {
		t.Fatal("BuiltinWebFetchEnabled = true, want configured false")
	}
}

func TestLoadConfigUsesClonedVoiceForEveryDevice(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"models": {"tts": {"voice": "FunAudioLLM/CosyVoice2-0.5B:anna"}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XIAOLI_DEVICE_TTS_VOICE", "speech:cloned-voice")
	t.Setenv("XIAOLI_DEVICE_TTS_VOICE_ID", "4c:11:ae:32:50:c8")

	cfg := LoadConfig()
	if cfg.GoTTSVoice != "speech:cloned-voice" {
		t.Fatalf("GoTTSVoice = %q, want cloned voice as the shared TTS default", cfg.GoTTSVoice)
	}
}

func TestLoadConfigReadsLLMPromptFromAgentMarkdown(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "AGENT.md"), []byte("你是仓库里的小李。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XIAOLI_GO_LLM_PROMPT", "env prompt should not be used")

	cfg := LoadConfig()

	if cfg.GoLLMPrompt != "你是仓库里的小李。" {
		t.Fatalf("GoLLMPrompt = %q, want AGENT.md content", cfg.GoLLMPrompt)
	}
}

func TestLoadAgentPromptCombinesAgentAndSoulMarkdown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENT.md"), []byte("agent rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SOUL.md"), []byte("soul voice\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prompt := loadAgentPrompt([]string{dir})

	if prompt != "agent rules\n\nsoul voice" {
		t.Fatalf("prompt = %q, want AGENT and SOUL joined", prompt)
	}
}

func TestLoadConfig_A2A(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.Clearenv()
	os.Setenv("A2A_PARTNER_A_SECRET", "secret1")
	os.Setenv("A2A_PARTNER_B_SECRET", "secret2")
	err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"a2a": {
			"enabled": true,
			"public_agent_card": false,
			"keys": [
				{"id": "partner_a", "secret_env": "A2A_PARTNER_A_SECRET"},
				{"id": "partner_b", "secret_env": "A2A_PARTNER_B_SECRET"}
			],
			"max_input_chars": 3000,
			"timeout_seconds": 90,
			"rate_limit_per_minute": 40,
			"rate_limit_global_per_minute": 150,
			"max_concurrent": 3,
			"task_ttl_seconds": 2400,
			"allowed_skills": ["holiday", "news"]
		}
	}`), 0644)
	assert.NoError(t, err)

	cfg := LoadConfig()

	assert.True(t, cfg.A2A.Enabled)
	assert.False(t, cfg.A2A.PublicAgentCard)
	assert.Equal(t, "secret1", cfg.A2A.APIKeys["partner_a"])
	assert.Equal(t, "secret2", cfg.A2A.APIKeys["partner_b"])
	assert.Equal(t, 40, cfg.A2A.RateLimitPerKey)
	assert.Equal(t, 150, cfg.A2A.RateLimitGlobal)
	assert.Equal(t, 3, cfg.A2A.MaxConcurrentPerKey)
	assert.Equal(t, 3000, cfg.A2A.MaxInputChars)
	assert.Equal(t, 90, cfg.A2A.TimeoutSeconds)
	assert.Equal(t, 2400, cfg.A2A.TaskTTLSeconds)
	assert.Equal(t, []string{"holiday", "news"}, cfg.A2A.AllowedSkills)
}

func TestLoadConfig_A2AKeyIDValidation(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.Clearenv()
	os.Setenv("A2A_SEC1", "sec1")
	os.Setenv("A2A_SEC2", "sec2")
	os.Setenv("A2A_SEC3", "sec3")
	err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{
		"a2a": {
			"enabled": true,
			"keys": [
				{"id": "valid.key", "secret_env": "A2A_SEC1"},
				{"id": "invalid!key", "secret_env": "A2A_SEC2"},
				{"id": "another-valid_123", "secret_env": "A2A_SEC3"}
			]
		}
	}`), 0644)
	assert.NoError(t, err)

	cfg := LoadConfig()

	assert.Equal(t, "sec1", cfg.A2A.APIKeys["valid.key"])
	assert.Equal(t, "sec3", cfg.A2A.APIKeys["another-valid_123"])
	_, exists := cfg.A2A.APIKeys["invalid!key"]
	assert.False(t, exists)
}

func TestLoadConfig_A2ADefaults(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.Clearenv()
	cfg := LoadConfig()

	assert.False(t, cfg.A2A.Enabled)
	assert.True(t, cfg.A2A.PublicAgentCard)
	assert.Empty(t, cfg.A2A.APIKeys)
	assert.Equal(t, 30, cfg.A2A.RateLimitPerKey)
	assert.Equal(t, 120, cfg.A2A.RateLimitGlobal)
	assert.Equal(t, 2, cfg.A2A.MaxConcurrentPerKey)
	assert.Equal(t, 2000, cfg.A2A.MaxInputChars)
	assert.Equal(t, 600, cfg.A2A.TimeoutSeconds)
	assert.Equal(t, 1800, cfg.A2A.TaskTTLSeconds)
	assert.False(t, cfg.A2A.Trace.LogOutputs)
}

func TestLoadConfigTimeoutDefaultsAllowNestedLLMRuns(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.Clearenv()

	cfg := LoadConfig()

	assert.Equal(t, 240*time.Second, cfg.GoLLMTimeout)
	assert.Equal(t, 600*time.Second, cfg.ChatReact.Timeout)
	assert.Equal(t, 600, cfg.A2A.TimeoutSeconds)
}

func TestHomeAssistantConfigFromEnvironment(t *testing.T) {
	t.Setenv("XIAOLI_HA_URL", "https://ha.example.com/?external_auth=1")
	t.Setenv("XIAOLI_HA_TOKEN", "private-token")
	cfg := LoadConfig()
	if cfg.HomeAssistant.URL != "https://ha.example.com/?external_auth=1" || cfg.HomeAssistant.Token != "private-token" || !cfg.HomeAssistant.Enabled() {
		t.Fatal("Home Assistant configuration not loaded")
	}
	t.Setenv("XIAOLI_HA_TOKEN", "")
	if LoadConfig().HomeAssistant.Enabled() {
		t.Fatal("Home Assistant enabled without credentials")
	}
}
