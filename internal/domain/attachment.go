package domain

import (
	"encoding/json"
	"time"
)

type InputPart struct {
	Type         string `json:"type"`
	Text         string `json:"text,omitempty"`
	AttachmentID string `json:"attachment_id,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
}

func (in Input) HasReferences() bool {
	for _, part := range in.Parts {
		if part.Type == "reference" {
			return true
		}
	}
	return false
}

// Content is prepared by the host after admission and complete download.
type Content struct{ Type, Text, Path, MIME, AttachmentID string }

func MessageContent(messages []Input) []Content {
	var result []Content
	appendPart := func(part Content) {
		if part.Type == "text" && len(result) > 0 && result[len(result)-1].Type == "text" {
			result[len(result)-1].Text += part.Text
		} else {
			result = append(result, part)
		}
	}
	for index, in := range messages {
		if index > 0 {
			appendPart(Content{Type: "text", Text: "\n\n"})
		}
		if len(in.Content) > 0 {
			for _, part := range in.Content {
				appendPart(part)
			}
			continue
		}
		if len(in.Parts) > 0 {
			for _, p := range in.Parts {
				if p.Type == "text" {
					appendPart(Content{Type: "text", Text: p.Text})
				}
			}
			continue
		}
		appendPart(Content{Type: "text", Text: in.Text})
	}
	return result
}

type Attachment struct {
	ID, MessageID, Kind, OriginalName, MIME, ResourceType string
	ResourceKey                                           string `json:"-"`
	Ordinal                                               int
	SizeBytes                                             int64
	SHA256, WorkspaceDir, LocalRelpath, State, ErrorCode  string
	ExpiresAt                                             time.Time
}

type InputPolicy struct {
	Version int  `json:"version"`
	Files   bool `json:"files"`
	Images  bool `json:"images"`
}

func (p Profile) inputPolicy() InputPolicy {
	var policy InputPolicy
	if json.Unmarshal([]byte(p.InputPolicy), &policy) != nil || policy.Version != 1 {
		return InputPolicy{}
	}
	return policy
}
func (p Profile) SupportsFiles() bool { return p.inputPolicy().Files }

// SupportsImages reports native image encoding, not permission to receive images as files.
func (p Profile) SupportsImages() bool { return p.inputPolicy().Images }

func (p Profile) InputKinds() []string {
	kinds := []string{"text"}
	if p.SupportsFiles() {
		kinds = append(kinds, "file")
	}
	// This is host intake, not a claim that the model has native vision.
	kinds = append(kinds, "image")
	return kinds
}
