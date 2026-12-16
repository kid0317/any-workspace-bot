package config

import (
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"strings"
	"testing"
)

func TestProviderReferenceFreezesEffectiveRouteWithoutChangingInlineIdentity(t *testing.T) {
	for _, engine := range []string{"codex", "claude", "antigravity"} {
		for _, api := range []bool{false, true} {
			p := nativeFixture(engine)
			if api {
				p.Provider, p.Model = "glm", "glm-5.3"
				p.AuthMode, p.AuthStateDir = "", ""
				p.Endpoint, p.CredentialRef = "https://example.invalid", "MODEL_KEY"
				p.ConnectionMode = map[string]string{"codex": "fc_responses", "claude": "fc_messages", "antigravity": "local_openai_fc_tool_choice_auto"}[engine]
				p.APIProtocol = map[string]string{"codex": "responses", "claude": "messages", "antigravity": "chat"}[engine]
			}
			c := Config{EngineProfiles: map[string]domain.Profile{"native": p}}
			before, e := c.ProfileByAlias("native")
			if e != nil {
				t.Fatal(e)
			}
			c.ProviderConnections = map[string]ProviderConnection{"account": connection(p)}
			p.ProviderRef = "account"
			p.Provider = ""
			p.Endpoint = ""
			p.CredentialRef = ""
			p.APIProtocol = ""
			p.ConnectionMode = ""
			p.AuthMode = ""
			p.AuthStateDir = ""
			p.CredentialVersion = ""
			c.EngineProfiles["native"] = p
			after, e := c.ProfileByAlias("native")
			if e != nil || after != before {
				t.Fatalf("equivalent reference changed snapshot: %v", e)
			}
			p.Endpoint = "https://conflict.invalid"
			c.EngineProfiles["native"] = p
			if _, e = c.ProfileByAlias("native"); e == nil {
				t.Fatal("inline conflict accepted")
			}
		}
	}
}

func TestDefinitionCRUDValidatesUnusedEntriesAndPreservesSourceOnFailure(t *testing.T) {
	path, env := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", validYAML+"# keep this comment\nmodel_catalog: {}\n")
	apply := func(ch DefinitionChange) {
		t.Helper()
		raw, _, e := PrepareDefinition(path, env, ch)
		if e != nil {
			t.Fatal(e)
		}
		if e = SaveDefinitions(path, raw); e != nil {
			t.Fatal(e)
		}
	}
	apply(DefinitionChange{Kind: "provider", Operation: "create", Name: "test", Spec: "provider: example\nendpoint: https://example.invalid\napi_protocol: responses\nconnection_mode: fc_responses\ncredential_ref: MODEL_KEY\ncredential_version: v1\n"})
	apply(DefinitionChange{Kind: "provider", Operation: "update", Name: "test", Spec: "credential_version: v2\n"})
	before, _ := os.ReadFile(path)
	for _, ch := range []DefinitionChange{
		{Kind: "provider", Operation: "create", Name: "test", From: "test"},
		{Kind: "provider", Operation: "update", Name: "test", Spec: "api_key: DO_NOT_ECHO\n"},
		{Kind: "model", Operation: "create", Name: "example/bad", Spec: "inputs: [text, text]\n"},
		{Kind: "model", Operation: "create", Name: "example/bad", Spec: "inputs: [text]\n---\ninputs: [image]\n"},
		{Kind: "model", Operation: "create", Name: "example/bad", Spec: "inputs: [text]\ninputs: [image]\n"},
	} {
		if _, _, e := PrepareDefinition(path, env, ch); e == nil || strings.Contains(e.Error(), "DO_NOT_ECHO") {
			t.Fatal("invalid edit or secret echo", e)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || !strings.Contains(string(after), "# keep this comment") {
		t.Fatal("failed edit wrote source")
	}
	apply(DefinitionChange{Kind: "provider", Operation: "delete", Name: "test"})
}

func TestCreateIntoNullSectionAndUpdateNullEntry(t *testing.T) {
	spec := "provider: example\nendpoint: https://example.invalid\napi_protocol: responses\nconnection_mode: fc_responses\ncredential_ref: MODEL_KEY\ncredential_version: v1\n"
	for _, body := range []string{"provider_connections:\n", "provider_connections: null\n", "provider_connections:\n  test: null\n"} {
		path, env := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", validYAML+body)
		op := "create"
		if strings.Contains(body, "test:") {
			op = "update"
		}
		_, candidate, e := PrepareDefinition(path, env, DefinitionChange{Kind: "provider", Operation: op, Name: "test", Spec: spec})
		if e != nil || candidate.ProviderConnections["test"].Provider != "example" {
			t.Fatal("null mapping lost successful mutation", e)
		}
	}
}
