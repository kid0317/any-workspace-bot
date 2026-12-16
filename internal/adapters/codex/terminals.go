package codex

import (
	"context"
	"encoding/json"
	"errors"
)

type nativeCall func(context.Context, string, any) (json.RawMessage, error)

// Background terminal IDs belong to one loaded thread, not the shared server.
func backgroundTerminals(ctx context.Context, call nativeCall, thread string) (map[string]bool, error) {
	ids, cursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	for {
		params := map[string]any{"threadId": thread, "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := call(ctx, "thread/backgroundTerminals/list", params)
		var page struct {
			Data *[]struct {
				ProcessID string `json:"processId"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Data == nil {
			return nil, errors.New("native_terminal_list_unconfirmed")
		}
		for _, item := range *page.Data {
			if item.ProcessID == "" {
				return nil, errors.New("native_terminal_list_unconfirmed")
			}
			ids[item.ProcessID] = true
		}
		cursor = page.NextCursor
		if cursor == "" {
			return ids, nil
		}
		if cursors[cursor] {
			return nil, errors.New("native_terminal_list_unconfirmed")
		}
		cursors[cursor] = true
	}
}

func stopRunTerminals(ctx context.Context, call nativeCall, thread string, before map[string]bool) error {
	current, err := backgroundTerminals(ctx, call, thread)
	if err != nil {
		return err
	}
	for id := range current {
		if before[id] {
			continue
		}
		raw, err := call(ctx, "thread/backgroundTerminals/terminate", map[string]string{"threadId": thread, "processId": id})
		var result struct {
			Terminated *bool `json:"terminated"`
		}
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Terminated == nil {
			return errors.New("native_terminal_stop_unconfirmed")
		}
		// A terminal may exit naturally before terminate. Independent list
		// readback below must confirm absence even when terminated is false.
	}
	after, err := backgroundTerminals(ctx, call, thread)
	if err != nil {
		return err
	}
	for id := range after {
		if !before[id] {
			return errors.New("native_terminal_stop_unconfirmed")
		}
	}
	return nil
}
