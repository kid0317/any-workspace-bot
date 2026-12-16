package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"sort"

	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func runDefinitions(args []string, path, env string, out io.Writer) error {
	kind, op := args[0], args[1]
	fs := flag.NewFlagSet("definition", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name := fs.String("name", "", "")
	from := fs.String("from", "", "")
	file := fs.String("file", "", "")
	effort := fs.String("effort", "", "")
	if fs.Parse(args[2:]) != nil || fs.NArg() != 0 {
		return errors.New("invalid_definition_flags")
	}
	explicitEffort := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "effort" {
			explicitEffort = true
		}
	})
	if op == "set" {
		if kind != "profile" || !explicitEffort || *file != "" || *from != "" {
			return errors.New("expected_profile_set_name_and_effort")
		}
		spec, _ := json.Marshal(map[string]string{"reasoning_effort": *effort})
		raw, e := agentControl(path, env, "definition", channelconfig.Request{Definition: &config.DefinitionChange{Kind: kind, Operation: "update", Name: *name, Spec: string(spec)}})
		if e != nil {
			return e
		}
		_, e = out.Write(raw)
		return e
	}
	if explicitEffort {
		return errors.New("effort_flag_only_valid_for_profile_set")
	}
	switch op {
	case "list", "show", "check":
		if *file != "" || *from != "" || (op == "list" && *name != "") || (op == "show" && *name == "") {
			return errors.New("invalid_definition_read_flags")
		}
		value, e := config.DefinitionView(path, env, kind, *name)
		if e != nil {
			return e
		}
		if kind == "profile" && op == "list" {
			items := value["definitions"].(map[string]any)
			names := []string{}
			for name := range items {
				names = append(names, name)
			}
			sort.Strings(names)
			return json.NewEncoder(out).Encode(names)
		}
		if kind == "profile" && *name != "" {
			p := value["effective"].(domain.Profile)
			for k, v := range map[string]any{"alias": *name, "id": p.ID, "engine": p.Engine, "provider": p.Provider, "model": p.Model, "auth_mode": p.AuthMode, "catalog": p.ToolCatalog, "input_kinds": p.InputKinds(), "reasoning_effort": p.ReasoningEffort, "execution_policy": "local-full-v1"} {
				value[k] = v
			}
		}
		return json.NewEncoder(out).Encode(value)
	case "create", "update", "delete":
		if *name == "" || (*from != "" && op != "create") || (op == "delete" && (*file != "" || *from != "")) {
			return errors.New("invalid_definition_write_flags")
		}
		ch := config.DefinitionChange{Kind: kind, Operation: op, Name: *name, From: *from}
		if *file != "" {
			input := os.Stdin
			if *file != "-" {
				f, e := os.Open(*file)
				if e != nil {
					return errors.New("definition_spec_unavailable")
				}
				defer f.Close()
				input = f
			}
			data, e := io.ReadAll(io.LimitReader(input, 32769))
			if e != nil || len(data) > 32768 {
				return errors.New("definition_spec_invalid")
			}
			ch.Spec = string(data)
		}
		if op != "delete" && ch.Spec == "" && ch.From == "" {
			return errors.New("definition_spec_required")
		}
		raw, e := agentControl(path, env, "definition", channelconfig.Request{Definition: &ch})
		if e != nil {
			return e
		}
		_, e = out.Write(raw)
		return e
	default:
		return errors.New("unknown_definition_operation")
	}
}
