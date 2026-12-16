package feishu

import (
	"encoding/json"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// Parsing never downloads a resource. Only the owning FIFO worker may do so.
func attachmentInput(in domain.Input, kind, raw, bot string, mentions map[string]string) domain.Input {
	fail := func(code string) domain.Input {
		in.Kind = "unsupported"
		in.ErrorCode = code
		in.Parts = nil
		in.Attachments = nil
		in.Text = ""
		return in
	}
	add := func(resourceType, key, name string, size int64) {
		ordinal := len(in.Attachments)
		id := strconv.Itoa(ordinal)
		in.Attachments = append(in.Attachments, domain.Attachment{ID: id, Ordinal: ordinal, Kind: resourceType, ResourceType: resourceType, ResourceKey: key, OriginalName: name, SizeBytes: size, State: "staged"})
		in.Parts = append(in.Parts, domain.InputPart{Type: "attachment", AttachmentID: id})
	}
	seenFiles := map[string]bool{}
	addFile := func(key, name string, size int64) {
		if !seenFiles[key] {
			seenFiles[key] = true
			add("file", key, name, size)
		}
	}
	if kind == "audio" {
		return fail("unsupported_audio_input")
	}
	if kind == "media" {
		return fail("unsupported_video_input")
	}
	if kind == "image" || kind == "file" {
		var content struct {
			ImageKey string `json:"image_key"`
			FileKey  string `json:"file_key"`
			Name     string `json:"file_name"`
			Size     int64  `json:"file_size"`
		}
		if json.Unmarshal([]byte(raw), &content) != nil {
			return fail("attachment_content_invalid")
		}
		key := content.FileKey
		if kind == "image" {
			key = content.ImageKey
		}
		if key == "" {
			return fail("attachment_content_invalid")
		}
		add(kind, key, content.Name, content.Size)
		in.Kind = kind
		return in
	}
	if kind != "post" {
		if kind == "merge_forward" {
			in.Kind = "post"
			in.Parts = []domain.InputPart{{Type: "reference", MessageID: in.MessageID}}
			return in
		}
		return structuredInput(in, kind, raw)
	}
	type node struct {
		Tag      string `json:"tag"`
		Text     string `json:"text"`
		UserID   string `json:"user_id"`
		Name     string `json:"user_name"`
		ImageKey string `json:"image_key"`
		FileKey  string `json:"file_key"`
		FileName string `json:"file_name"`
		FileSize int64  `json:"file_size"`
		Href     string `json:"href"`
		Language string `json:"language"`
		Emoji    string `json:"emoji_type"`
		Unescape bool   `json:"un_escape"`
	}
	type fileRef struct {
		Key      string `json:"key"`
		FileKey  string `json:"file_key"`
		Name     string `json:"name"`
		FileName string `json:"file_name"`
		FileSize int64  `json:"file_size"`
		IsFolder bool   `json:"is_folder"`
	}
	type post struct {
		Title     string    `json:"title"`
		Content   [][]node  `json:"content"`
		ContentV2 [][]node  `json:"content_v2"`
		Files     []fileRef `json:"files"`
	}
	var body post
	if json.Unmarshal([]byte(raw), &body) != nil {
		return fail("attachment_content_invalid")
	}
	if body.Content == nil {
		var localized map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &localized) != nil {
			return fail("attachment_content_invalid")
		}
		for _, lang := range []string{"zh_cn", "en_us"} {
			if rawBody, ok := localized[lang]; ok {
				var p post
				if json.Unmarshal(rawBody, &p) != nil {
					return fail("attachment_content_invalid")
				}
				p.Files = append(p.Files, body.Files...)
				body = p
				break
			}
		}
	}
	if len(body.ContentV2) > 0 {
		body.Content = body.ContentV2
	}
	if body.Content == nil && len(body.Files) == 0 {
		return fail("attachment_content_invalid")
	}
	text := func(s string) {
		if s != "" {
			in.Parts = append(in.Parts, domain.InputPart{Type: "text", Text: s})
			in.Text += s
		}
	}
	if body.Title != "" {
		text(body.Title + "\n")
	}
	for _, line := range body.Content {
		for i, n := range line {
			switch n.Tag {
			case "text":
				value := n.Text
				if n.Unescape {
					value = html.UnescapeString(value)
				}
				if i == len(line)-1 {
					value += "\n"
				}
				text(value)
			case "a":
				text("[" + n.Text + "](" + n.Href + ")\n")
			case "code_block":
				text("\n```" + n.Language + "\n" + n.Text + "\n```\n")
			case "emotion":
				text("[表情：" + n.Emoji + "]\n")
			case "hr":
				text("\n---\n")
			case "md":
				// Keep Markdown text while extracting the platform's resource-key image syntax.
				remaining := n.Text
				for _, match := range markdownImageMatches(n.Text) {
					start := len(n.Text) - len(remaining)
					text(n.Text[start:match[0]])
					add("image", n.Text[match[4]:match[5]], "", 0)
					remaining = n.Text[match[1]:]
				}
				text(remaining + "\n")
			case "at":
				if bot == "" || (n.UserID != bot && mentions[n.UserID] != bot) {
					text("@" + n.Name + " ")
				}
			case "img":
				if n.ImageKey == "" {
					return fail("attachment_content_invalid")
				}
				add("image", n.ImageKey, "", 0)
			case "file":
				if n.FileKey == "" {
					return fail("attachment_content_invalid")
				}
				addFile(n.FileKey, n.FileName, n.FileSize)
			case "media":
				return fail("unsupported_video_input")
			default:
				return fail("unsupported_post_content")
			}
		}
	}
	for _, file := range body.Files {
		if file.IsFolder {
			return fail("unsupported_folder_input")
		}
		key, name := file.FileKey, file.FileName
		if key == "" {
			key = file.Key
		}
		if name == "" {
			name = file.Name
		}
		if key == "" {
			return fail("attachment_content_invalid")
		}
		addFile(key, name, file.FileSize)
	}
	in.Text = strings.TrimSpace(in.Text)
	in.Kind = "post"
	if len(in.Parts) == 0 {
		in.Kind = "unsupported"
		in.ErrorCode = "empty_input"
	}
	return in
}

var postMarkdownImage = regexp.MustCompile(`!\[([^\]\n]*)\]\((img_[a-zA-Z0-9_-]+)\)`)

func markdownImageMatches(text string) [][]int {
	var result [][]int
	cursor, delimiter := 0, 0
	for _, match := range postMarkdownImage.FindAllStringSubmatchIndex(text, -1) {
		for cursor < match[0] {
			if text[cursor] != '`' || cursor > 0 && text[cursor-1] == '\\' {
				cursor++
				continue
			}
			end := cursor
			for end < len(text) && text[end] == '`' {
				end++
			}
			if delimiter == 0 {
				delimiter = end - cursor
			} else if delimiter == end-cursor {
				delimiter = 0
			}
			cursor = end
		}
		if delimiter == 0 && (match[0] == 0 || text[match[0]-1] != '\\') {
			result = append(result, match)
		}
	}
	return result
}
