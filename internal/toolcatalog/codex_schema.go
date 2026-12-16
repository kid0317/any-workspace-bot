package toolcatalog

import (
	"encoding/json"
	"errors"
	"reflect"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

// CodexSpecs returns the actual native wire catalog. Callers also use these
// concrete definitions in the enabled Codex Profile ID.
func CodexSpecs(id string) ([]enginegateway.ToolSpec, error) {
	specs, err := Resolve(id)
	if err != nil {
		return nil, err
	}
	for i, spec := range specs {
		specs[i].InputSchema, err = WireInputSchema(spec.InputSchema)
		if err != nil {
			return nil, err
		}
	}
	return specs, nil
}

// WireInputSchema adds native type information to object root unions without
// changing their accepted inputs. Codex and MCP serializers share this helper;
// All/Resolve remain the original canonical catalog. The result is a copy.
func WireInputSchema(raw json.RawMessage) (json.RawMessage, error) {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return nil, errors.New("tool_schema_invalid")
	}
	unchanged := func() (json.RawMessage, error) { return append(json.RawMessage(nil), raw...), nil }
	branches, ok := root["oneOf"].([]any)
	if !ok || len(branches) == 0 {
		return unchanged()
	}
	objects, closedObjects := true, true
	for _, value := range branches {
		branch, ok := value.(map[string]any)
		if !ok || branch["type"] != "object" {
			objects = false
			break
		}
		closedObjects = closedObjects && branch["additionalProperties"] == false
	}
	if !objects {
		return unchanged()
	}
	changed := false
	if _, exists := root["type"]; !exists {
		root["type"] = "object"
		changed = true
	}
	if _, exists := root["properties"]; !exists && closedObjects {
		// The pinned runtimes do not discover root oneOf properties, even with
		// type=object. Each union property accepts its exact original branch
		// schema; closed branches forbid extra fields, so this cannot narrow a
		// valid branch. Keep the complete original oneOf as the authority.
		variants := map[string][]any{}
		for _, value := range branches {
			branch := value.(map[string]any)
			properties, _ := branch["properties"].(map[string]any)
			for name, schema := range properties {
				duplicate := false
				for _, prior := range variants[name] {
					if reflect.DeepEqual(prior, schema) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					variants[name] = append(variants[name], schema)
				}
			}
		}
		properties := map[string]any{}
		for name, schemas := range variants {
			if len(schemas) == 1 {
				properties[name] = schemas[0]
			} else {
				properties[name] = map[string]any{"anyOf": schemas}
			}
		}
		root["properties"] = properties
		changed = true
	}
	if !changed {
		return unchanged()
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return nil, errors.New("tool_schema_invalid")
	}
	return encoded, nil
}
