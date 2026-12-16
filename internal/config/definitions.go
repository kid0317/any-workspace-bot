package config

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
)

// ProviderConnection stores references only; no secret value belongs here.
type ProviderConnection struct {
	Provider          string `yaml:"provider"`
	Endpoint          string `yaml:"endpoint,omitempty"`
	APIProtocol       string `yaml:"api_protocol"`
	ConnectionMode    string `yaml:"connection_mode"`
	CredentialRef     string `yaml:"credential_ref,omitempty"`
	CredentialVersion string `yaml:"credential_version"`
	AuthMode          string `yaml:"auth_mode,omitempty"`
	AuthStateDir      string `yaml:"auth_state_dir,omitempty"`
}

var connectionFields = []string{"provider", "endpoint", "api_protocol", "connection_mode", "credential_ref", "credential_version", "auth_mode", "auth_state_dir"}

func connection(p domain.Profile) ProviderConnection {
	return ProviderConnection{p.Provider, p.Endpoint, p.APIProtocol, p.ConnectionMode, p.CredentialRef, p.CredentialVersion, p.AuthMode, p.AuthStateDir}
}
func (c Config) resolveProvider(p domain.Profile) (domain.Profile, error) {
	if p.ProviderRef == "" {
		return p, nil
	}
	v, ok := c.ProviderConnections[p.ProviderRef]
	if !ok {
		return p, errors.New("provider_reference_missing")
	}
	if e := v.validate(); e != nil {
		return p, e
	}
	have := connection(p)
	for _, pair := range [][2]string{{have.Provider, v.Provider}, {have.Endpoint, v.Endpoint}, {have.APIProtocol, v.APIProtocol}, {have.ConnectionMode, v.ConnectionMode}, {have.CredentialRef, v.CredentialRef}, {have.CredentialVersion, v.CredentialVersion}, {have.AuthMode, v.AuthMode}, {have.AuthStateDir, v.AuthStateDir}} {
		if pair[0] != "" && pair[0] != pair[1] {
			return p, errors.New("provider_reference_inline_conflict")
		}
	}
	p.Provider, p.Endpoint, p.APIProtocol, p.ConnectionMode = v.Provider, v.Endpoint, v.APIProtocol, v.ConnectionMode
	p.CredentialRef, p.CredentialVersion, p.AuthMode, p.AuthStateDir = v.CredentialRef, v.CredentialVersion, v.AuthMode, v.AuthStateDir
	p.ProviderRef = "" // Effective snapshots are independent of mutable definitions.
	return p, nil
}
func (v ProviderConnection) validate() error {
	if !definitionName(v.Provider) || v.CredentialVersion == "" {
		return errors.New("provider_connection_invalid")
	}
	if v.AuthMode == "local_login" {
		protocol := map[string]string{"openai": "responses", "anthropic": "messages", "google": "acp"}[v.Provider]
		if protocol == "" || protocol != v.APIProtocol || v.ConnectionMode != "native_login" || !filepath.IsAbs(v.AuthStateDir) || v.Endpoint != "" || v.CredentialRef != "" {
			return errors.New("provider_connection_invalid")
		}
		return nil
	}
	u, e := url.Parse(v.Endpoint)
	protocol := map[string]string{"fc_responses": "responses", "fc_messages": "messages", "local_openai_fc_tool_choice_auto": "chat"}[v.ConnectionMode]
	if (v.AuthMode != "" && v.AuthMode != "api_key") || v.AuthStateDir != "" || protocol == "" || v.APIProtocol != protocol || e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !environmentName.MatchString(v.CredentialRef) {
		return errors.New("provider_connection_invalid")
	}
	return nil
}
func definitionName(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "/@\\ \t\r\n")
}

// ValidateDefinitions checks unused entries too. It makes no model requests.
func (c Config) ValidateDefinitions() error {
	for name, v := range c.ProviderConnections {
		if !definitionName(name) {
			return errors.New("definition_name_invalid")
		}
		if e := v.validate(); e != nil {
			return e
		}
	}
	for name, v := range c.ModelCatalog {
		if e := validateModelSpec(name, v); e != nil {
			return e
		}
	}
	for alias := range c.EngineProfiles {
		if _, e := c.ProfileByAlias(alias); e != nil {
			return e
		}
	}
	for _, alias := range c.AppProfiles {
		if _, e := c.ProfileByAlias(alias); e != nil {
			return errors.New("profile_referenced_by_app_config")
		}
	}
	return nil
}

type DefinitionChange struct {
	Kind      string `json:"kind"`
	Operation string `json:"operation"`
	Name      string `json:"name"`
	From      string `json:"from,omitempty"`
	Spec      string `json:"spec,omitempty"`
}

func section(kind string) string {
	return map[string]string{"provider": "provider_connections", "model": "model_catalog", "profile": "engine_profiles"}[kind]
}
func field(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
func remove(n *yaml.Node, key string) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = append(n.Content[:i], n.Content[i+2:]...)
			return
		}
	}
}
func put(n *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content[i+1] = value
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}
func mapping(raw []byte) (*yaml.Node, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(raw))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("definition_spec_invalid")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, errors.New("definition_spec_invalid")
	}
	var duplicateCheck map[string]any
	if doc.Decode(&duplicateCheck) != nil {
		return nil, errors.New("definition_spec_invalid")
	}
	return doc.Content[0], nil
}

// PrepareDefinition builds a candidate in memory. Failed edits never write YAML.
func PrepareDefinition(path, env string, ch DefinitionChange) ([]byte, Config, error) {
	fail := func(code string) ([]byte, Config, error) { return nil, Config{}, errors.New(code) }
	sec := section(ch.Kind)
	if sec == "" || ch.Name == "" || strings.TrimSpace(ch.Name) != ch.Name || (ch.Kind != "model" && !definitionName(ch.Name)) || ch.Name == "mock" {
		return fail("definition_name_invalid")
	}
	if ch.Operation != "create" && ch.Operation != "update" && ch.Operation != "delete" {
		return fail("definition_operation_invalid")
	}
	if ch.From != "" && ch.Operation != "create" {
		return fail("clone_only_valid_for_create")
	}
	before, e := Load(path, env)
	if e != nil {
		return nil, Config{}, e
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return fail("configuration_unavailable")
	}
	root, e := mapping(raw)
	if e != nil {
		return nil, Config{}, e
	}
	entries := field(root, sec)
	if entries == nil || entries.Tag == "!!null" {
		entries = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		put(root, sec, entries)
	}
	existing := field(entries, ch.Name)
	if ch.Operation == "create" && existing != nil {
		return fail("definition_already_exists")
	}
	if ch.Operation != "create" && existing == nil {
		return fail("definition_not_declared")
	}
	if ch.Operation == "delete" {
		if ch.Spec != "" || ch.From != "" {
			return fail("delete_takes_only_name")
		}
		for alias, p := range before.EngineProfiles {
			if ch.Kind == "provider" && p.ProviderRef == ch.Name {
				return fail("provider_referenced_by_profile")
			}
			if ch.Kind == "model" {
				effective, err := before.ProfileByAlias(alias)
				if err != nil {
					return nil, Config{}, err
				}
				if effective.Provider+"/"+effective.Model == ch.Name {
					return fail("model_referenced_by_profile")
				}
			}
		}
		if ch.Kind == "profile" {
			for _, alias := range before.AppProfiles {
				if alias == ch.Name {
					return fail("profile_referenced_by_app_config")
				}
			}
		}
		remove(entries, ch.Name)
	} else {
		target := existing
		if target != nil && target.Tag == "!!null" {
			target = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		if ch.Operation == "create" {
			target = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if ch.From != "" {
				source := field(entries, ch.From)
				if source == nil {
					return fail("clone_source_not_declared")
				}
				b, _ := yaml.Marshal(source)
				target, e = mapping(b)
				if e != nil {
					return nil, Config{}, e
				}
			}
		}
		if ch.Spec != "" {
			patch, err := mapping([]byte(ch.Spec))
			if err != nil {
				return nil, Config{}, err
			}
			if ch.Kind == "profile" {
				if ref := field(patch, "provider_ref"); ref != nil && ref.Value != "" {
					for _, key := range connectionFields {
						remove(target, key)
					}
				}
			}
			for i := 0; i < len(patch.Content); i += 2 {
				put(target, patch.Content[i].Value, patch.Content[i+1])
			}
		} else if ch.From == "" {
			return fail("definition_spec_required")
		}
		put(entries, ch.Name, target)
	}
	var output bytes.Buffer
	enc := yaml.NewEncoder(&output)
	enc.SetIndent(2)
	if enc.Encode(root) != nil {
		return fail("definition_encode_failed")
	}
	_ = enc.Close()
	candidate, e := parse(output.Bytes(), path, env)
	if e != nil {
		return nil, Config{}, e
	}
	if e = candidate.ValidateDefinitions(); e != nil {
		return nil, Config{}, e
	}
	return output.Bytes(), candidate, nil
}

func SaveDefinitions(path string, raw []byte) error {
	info, e := os.Stat(path)
	if e != nil {
		return errors.New("configuration_unavailable")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".catalog-*")
	if e != nil {
		return errors.New("catalog_save_failed")
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(info.Mode().Perm()); e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e != nil {
		return errors.New("catalog_save_failed")
	}
	return nil
}

// DefinitionView returns declaration fields only, never resolved credentials.
func DefinitionView(path, env, kind, name string) (map[string]any, error) {
	c, e := Load(path, env)
	if e != nil {
		return nil, e
	}
	if e = c.ValidateDefinitions(); e != nil {
		return nil, e
	}
	sec := section(kind)
	if sec == "" {
		return nil, errors.New("definition_kind_invalid")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, errors.New("configuration_unavailable")
	}
	root, e := mapping(raw)
	if e != nil {
		return nil, e
	}
	entries := field(root, sec)
	result := map[string]any{"configuration_valid": true, "runtime_verified": false}
	if name == "" {
		items := map[string]any{}
		if entries != nil {
			if e = entries.Decode(&items); e != nil {
				return nil, errors.New("definition_spec_invalid")
			}
		}
		result["definitions"] = items
		return result, nil
	}
	if entries == nil || field(entries, name) == nil {
		return nil, errors.New("definition_not_declared")
	}
	var item map[string]any
	if field(entries, name).Decode(&item) != nil {
		return nil, errors.New("definition_spec_invalid")
	}
	result["name"], result["definition"] = name, item
	if kind == "profile" {
		p, err := c.ProfileByAlias(name)
		if err != nil {
			return nil, err
		}
		result["effective"] = p
	}
	return result, nil
}
