package toolcatalog

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestCodexObjectUnionWireRetainsCanonicalBranches(t *testing.T) {
	before, _ := json.Marshal(All())
	specs, err := CodexSpecs(Version)
	if err != nil {
		t.Fatal(err)
	}
	canonical := All()
	if len(specs) != 28 {
		t.Fatal("wire lost tools")
	}
	for i, spec := range specs {
		var source, wire map[string]any
		if json.Unmarshal(canonical[i].InputSchema, &source) != nil || json.Unmarshal(spec.InputSchema, &wire) != nil {
			t.Fatal("invalid schema")
		}
		if branches, ok := source["oneOf"]; ok {
			if wire["type"] != "object" || !reflect.DeepEqual(branches, wire["oneOf"]) {
				t.Fatalf("%s object/oneOf not preserved", spec.Name)
			}
			properties, ok := wire["properties"].(map[string]any)
			if !ok || len(properties) == 0 {
				t.Fatalf("%s missing native type properties", spec.Name)
			}
			for _, rawBranch := range branches.([]any) {
				branch := rawBranch.(map[string]any)
				if branch["additionalProperties"] != false {
					t.Fatalf("%s projection applied to open branch", spec.Name)
				}
				for name, schema := range branch["properties"].(map[string]any) {
					projected := properties[name]
					accepted := reflect.DeepEqual(projected, schema)
					if union, ok := projected.(map[string]any); ok {
						if alternatives, ok := union["anyOf"].([]any); ok {
							for _, alternative := range alternatives {
								accepted = accepted || reflect.DeepEqual(alternative, schema)
							}
						}
					}
					if !accepted {
						t.Fatalf("%s.%s narrowed an original branch", spec.Name, name)
					}
				}
			}
		} else if !bytes.Equal(canonical[i].InputSchema, spec.InputSchema) {
			t.Fatalf("unaffected %s changed", spec.Name)
		}
	}
	after, _ := json.Marshal(All())
	if !bytes.Equal(before, after) {
		t.Fatal("canonical SDK/MCP catalog was mutated")
	}
	for _, id := range []string{"", "none"} {
		zero, err := CodexSpecs(id)
		if err != nil || len(zero) != 0 {
			t.Fatal("zero catalog changed")
		}
	}
}

func TestSharedWireSchemaIsIndependentAndIdempotent(t *testing.T) {
	for _, spec := range All() {
		original := append([]byte(nil), spec.InputSchema...)
		wire, err := WireInputSchema(spec.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		again, err := WireInputSchema(wire)
		if err != nil || !bytes.Equal(wire, again) {
			t.Fatalf("%s repeated serialization changed definition", spec.Name)
		}
		if len(wire) > 0 {
			wire[0] = '['
		}
		if !bytes.Equal(original, spec.InputSchema) {
			t.Fatalf("%s wire mutates canonical storage", spec.Name)
		}
	}
}
