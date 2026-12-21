package importer

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/routellm/routellm/internal/config"
)

// Report summarizes a dry-run LiteLLM config.yaml import without exposing any credentials.
type Report struct {
	SourcePath     string   `json:"source_path"`
	TotalAliases   int      `json:"total_aliases"`
	StrataAliases  []string `json:"strata_aliases"`
	BasaltAliases  []string `json:"basalt_aliases"`
	VirtualModels  []string `json:"virtual_models"`
	Unsupported    []string `json:"unsupported_settings"`
	Warnings       []string `json:"warnings"`
	Snapshot       *config.Snapshot `json:"snapshot,omitempty"`
}

type litellmFile struct {
	GeneralSettings map[string]any `yaml:"general_settings"`
	LiteLLMSettings map[string]any `yaml:"litellm_settings"`
	RouterSettings  map[string]any `yaml:"router_settings"`
	ModelList       []struct {
		ModelName     string         `yaml:"model_name"`
		LiteLLMParams map[string]any `yaml:"litellm_params"`
		ModelInfo     map[string]any `yaml:"model_info"`
	} `yaml:"model_list"`
}

// ImportLiteLLM performs a sanitized dry-run parse of a LiteLLM config.yaml and returns a migration report.
func ImportLiteLLM(path string, includeSnapshot bool) (*Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var lf litellmFile
	if err := yaml.Unmarshal(raw, &lf); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}

	rep := &Report{
		SourcePath: path,
	}
	for k := range lf.GeneralSettings {
		rep.Unsupported = append(rep.Unsupported, "general_settings."+k)
	}
	for k := range lf.LiteLLMSettings {
		rep.Unsupported = append(rep.Unsupported, "litellm_settings."+k)
	}
	for k := range lf.RouterSettings {
		rep.Unsupported = append(rep.Unsupported, "router_settings."+k)
	}

	for _, entry := range lf.ModelList {
		name := entry.ModelName
		if name == "" {
			continue
		}
		rep.TotalAliases++
		switch {
		case strings.HasPrefix(name, "3090:"):
			rep.StrataAliases = append(rep.StrataAliases, name)
		case strings.HasPrefix(name, "5060ti:"):
			rep.BasaltAliases = append(rep.BasaltAliases, name)
		case strings.HasPrefix(name, "LLM:"):
			rep.VirtualModels = append(rep.VirtualModels, name)
		default:
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("unclassified alias prefix: %s", name))
		}
		if base, ok := entry.LiteLLMParams["api_base"].(string); ok && strings.Contains(base, ":18024") {
			// Expected migration target: replace intermediate router :18024 with direct :18020 / :18028.
		}
		if key, ok := entry.LiteLLMParams["api_key"].(string); ok && key != "" && !strings.HasPrefix(key, "os.environ/") {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("alias %s had inline api_key (redacted; replace with env:STRATA_API_KEY or env:BASALT_API_KEY)", name))
		}
	}

	if len(rep.StrataAliases) > 0 || len(rep.BasaltAliases) > 0 {
		rep.Warnings = append(rep.Warnings, "Legacy api_base :18024/* is mapped directly to Strata (:18020/v1) and Basalt (:18028/v1).")
	}

	if includeSnapshot {
		rep.Snapshot = config.DefaultSnapshot()
	}
	return rep, nil
}
