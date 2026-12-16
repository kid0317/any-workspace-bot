package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/kid0317/any-workspace-bot/internal/output"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func (a *API) SendAudio(ctx context.Context, chat string, audio output.Audio) (string, string, error) {
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if chat == "" || len(audio.Data) == 0 || audio.DurationMS <= 0 {
		return "", "", errors.New("audio_payload_invalid")
	}
	upload, err := a.im.File.Create(ctx, larkim.NewCreateFileReqBuilder().Body(larkim.NewCreateFileReqBodyBuilder().FileType("opus").FileName("reply.opus").Duration(audio.DurationMS).File(bytes.NewReader(audio.Data)).Build()).Build())
	if err != nil || upload == nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", errors.New("audio_upload_failed")
	}
	if !upload.Success() || upload.Data == nil || upload.Data.FileKey == nil || *upload.Data.FileKey == "" {
		return "", "", errors.New("audio_upload_rejected")
	}
	key := *upload.Data.FileKey
	content, _ := json.Marshal(map[string]string{"file_key": key})
	id, err := a.create(ctx, chat, "audio", string(content))
	return id, key, err
}
