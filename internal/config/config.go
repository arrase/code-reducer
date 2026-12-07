package config

import "github.com/arrase/code-reducer/internal/ollama"

const (
	ConfigFileName = ".code-reducer.yaml"

	DefaultOllamaURL              = "http://localhost:11434"
	DefaultNumCtx                 = "auto"
	DefaultKeepAlive              = "10m"
	DefaultReasoningEffort        = "low"
	DefaultExtractReasoningEffort = "off"
	DefaultDocsDir                = "wiki"
	DefaultLanguage               = "English"

	EnvModel                  = "CODE_REDUCER_MODEL"
	EnvOllamaURL              = "CODE_REDUCER_OLLAMA_URL"
	EnvOllamaHost             = "OLLAMA_HOST"
	EnvNumCtx                 = "CODE_REDUCER_NUM_CTX"
	EnvKeepAlive              = "CODE_REDUCER_KEEP_ALIVE"
	EnvReasoningEffort        = "CODE_REDUCER_REASONING_EFFORT"
	EnvExtractReasoningEffort = "CODE_REDUCER_EXTRACT_REASONING_EFFORT"
	EnvDocsDir                = "CODE_REDUCER_DOCS_DIR"
	EnvLanguage               = "CODE_REDUCER_LANGUAGE"
)

type PromptOverrides struct {
	FileBrief    string `yaml:"file_brief,omitempty"`
	Module       string `yaml:"module,omitempty"`
	Architecture string `yaml:"architecture,omitempty"`
	Quickstart   string `yaml:"quickstart,omitempty"`
}

type Config struct {
	Model                  string                `yaml:"model,omitempty"`
	OllamaURL              string                `yaml:"ollama_url,omitempty"`
	NumCtx                 string                `yaml:"num_ctx,omitempty"`
	KeepAlive              string                `yaml:"keep_alive,omitempty"`
	ReasoningEffort        string                `yaml:"reasoning_effort,omitempty"`
	ExtractReasoningEffort string                `yaml:"extract_reasoning_effort,omitempty"`
	DocsDir                string                `yaml:"docs_dir,omitempty"`
	Language               string                `yaml:"language,omitempty"`
	Ignore                 []string              `yaml:"ignore,omitempty"`
	Sampling               ollama.SamplingParams `yaml:"sampling,omitempty"`
	ExtraInstructions      string                `yaml:"extra_instructions,omitempty"`
	Prompts                PromptOverrides       `yaml:"prompts,omitempty"`
}

func Default() Config {
	return Config{
		OllamaURL:              DefaultOllamaURL,
		NumCtx:                 DefaultNumCtx,
		KeepAlive:              DefaultKeepAlive,
		ReasoningEffort:        DefaultReasoningEffort,
		ExtractReasoningEffort: DefaultExtractReasoningEffort,
		DocsDir:                DefaultDocsDir,
		Language:               DefaultLanguage,
	}
}
