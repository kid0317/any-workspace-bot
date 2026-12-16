// Package speech converts final reply text into a Feishu-compatible audio payload.
package speech

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/output"
)

const Endpoint = "https://aip.baidubce.com/rest/2.0/speech/publiccloudspeech/v1/tts"

type Client struct {
	Key, Voice, Endpoint, FFmpeg, FFprobe, TempRoot string
	HTTP                                            *http.Client
}

func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (c *Client) Synthesize(ctx context.Context, text string) (output.Audio, error) {
	if c.Key == "" || strings.TrimSpace(text) == "" {
		return output.Audio{}, errors.New("speech_not_configured")
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = Endpoint
	}
	voice := c.Voice
	if voice == "" {
		voice = "5003"
	}
	raw, _ := json.Marshal(map[string]any{"text": text, "voice": voice, "lang": "zh", "format": "mp3", "sample_rate": 16000})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return output.Audio{}, errors.New("speech_request_invalid")
	}
	request.Header.Set("Authorization", "Bearer "+c.Key)
	request.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return output.Audio{}, ctx.Err()
		}
		return output.Audio{}, errors.New("speech_request_failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "audio/") {
		return output.Audio{}, errors.New("speech_provider_rejected")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 15*1024*1024+1))
	if err != nil {
		if ctx.Err() != nil {
			return output.Audio{}, ctx.Err()
		}
		return output.Audio{}, errors.New("speech_audio_read_failed")
	}
	if len(body) == 0 || len(body) > 15*1024*1024 {
		return output.Audio{}, errors.New("speech_audio_size_invalid")
	}
	if err = os.MkdirAll(c.TempRoot, 0700); err != nil {
		return output.Audio{}, errors.New("speech_temp_unavailable")
	}
	dir, err := os.MkdirTemp(c.TempRoot, "voice-*")
	if err != nil {
		return output.Audio{}, errors.New("speech_temp_unavailable")
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "input.audio")
	opus := filepath.Join(dir, "reply.opus")
	if os.WriteFile(input, body, 0600) != nil {
		return output.Audio{}, errors.New("speech_temp_unavailable")
	}
	ffmpeg := c.FFmpeg
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	ffprobe := c.FFprobe
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	encode := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", input, "-ac", "1", "-ar", "48000", "-c:a", "libopus", "-b:a", "24000", "-f", "opus", opus)
	encode.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8"}
	if encode.Run() != nil {
		if ctx.Err() != nil {
			return output.Audio{}, ctx.Err()
		}
		return output.Audio{}, errors.New("speech_encode_failed")
	}
	probe := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries", "format=duration", "-show_entries", "stream=codec_name", "-of", "json", opus)
	probe.Env = encode.Env
	metadata, err := probe.Output()
	if err != nil {
		if ctx.Err() != nil {
			return output.Audio{}, ctx.Err()
		}
		return output.Audio{}, errors.New("speech_probe_failed")
	}
	var info struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Codec string `json:"codec_name"`
		} `json:"streams"`
	}
	if json.Unmarshal(metadata, &info) != nil || len(info.Streams) != 1 || info.Streams[0].Codec != "opus" {
		return output.Audio{}, errors.New("speech_codec_invalid")
	}
	seconds, err := strconv.ParseFloat(info.Format.Duration, 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > 600 {
		return output.Audio{}, errors.New("speech_duration_invalid")
	}
	data, err := os.ReadFile(opus)
	if err != nil || len(data) == 0 || len(data) > 15*1024*1024 {
		return output.Audio{}, errors.New("speech_audio_invalid")
	}
	return output.Audio{Data: data, DurationMS: int(math.Ceil(seconds * 1000)), Provider: "baidu", Voice: voice, TextHash: Hash([]byte(text)), Hash: Hash(data)}, nil
}
