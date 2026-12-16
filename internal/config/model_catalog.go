package config

import (
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"strings"
)

type ModelSpec struct {
	Inputs      []string              `yaml:"inputs"`
	FileAccess  string                `yaml:"file_access"`
	ImageRoutes map[string]ImageRoute `yaml:"image_routes"`
}
type ImageRoute struct {
	RuntimeVersion string `yaml:"runtime_version"`
	SDKVersion     string `yaml:"sdk_version"`
	Status         string `yaml:"status"`
}

func (c Config) inputPolicy(p domain.Profile) (string, error) {
	if len(c.ModelCatalog) == 0 {
		return "", nil
	}
	spec, ok := c.ModelCatalog[p.Provider+"/"+p.Model]
	if !ok {
		return "", errors.New("model_catalog_entry_missing")
	}
	if err := validateModelSpec(p.Provider+"/"+p.Model, spec); err != nil {
		return "", err
	}
	inputs := map[string]bool{}
	for _, kind := range spec.Inputs {
		inputs[kind] = true
	}
	route := spec.ImageRoutes[p.Engine+"/"+p.ConnectionMode]
	images := inputs["image"] && route.Status == "verified" && route.RuntimeVersion == p.RuntimeVersion && route.SDKVersion == p.SDKVersion
	// All three current adapters encode images; audio/video have no product encoder.
	images = images && (p.Engine == "codex" || p.Engine == "claude" || p.Engine == "antigravity")
	policy := domain.InputPolicy{Version: 1, Files: spec.FileAccess == "local_tools", Images: images}
	raw, _ := json.Marshal(policy)
	return string(raw), nil
}

func validateModelSpec(key string, spec ModelSpec) error {
	provider, model, ok := strings.Cut(key, "/")
	if !ok || !definitionName(provider) || model == "" || strings.TrimSpace(model) != model {
		return errors.New("model_catalog_key_invalid")
	}
	inputs := map[string]bool{}
	for _, kind := range spec.Inputs {
		if inputs[kind] || (kind != "text" && kind != "image" && kind != "audio" && kind != "video") {
			return errors.New("model_catalog_inputs_invalid")
		}
		inputs[kind] = true
	}
	if !inputs["text"] || (spec.FileAccess != "" && spec.FileAccess != "none" && spec.FileAccess != "local_tools") {
		return errors.New("model_catalog_inputs_invalid")
	}
	for key, route := range spec.ImageRoutes {
		engine, mode, ok := strings.Cut(key, "/")
		expected := map[string]string{"codex": "fc_responses", "claude": "fc_messages", "antigravity": "local_openai_fc_tool_choice_auto"}[engine]
		if !ok || expected == "" || (mode != "native_login" && mode != expected) || (route.Status != "verified" && route.Status != "preview" && route.Status != "unsupported") || (route.Status == "verified" && route.RuntimeVersion == "") {
			return errors.New("model_catalog_route_invalid")
		}
	}
	return nil
}
