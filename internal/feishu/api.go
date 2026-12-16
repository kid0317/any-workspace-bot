package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdocx "github.com/larksuite/oapi-sdk-go/v3/service/docx/v1"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// API is bound to one App. No caller-supplied App or credentials can change it.
type API struct {
	config *larkcore.Config
	im     *larkim.V1
	docx   *larkdocx.V1
	drive  *larkdrive.V1
}

type Message struct{ ID, ChatID, Type, Content string }

func NewAPI(app domain.App) *API {
	return newAPI(app, "https://open.feishu.cn", &http.Client{Timeout: 15 * time.Second})
}

func newAPI(app domain.App, baseURL string, client larkcore.HttpClient) *API {
	c := &larkcore.Config{BaseUrl: baseURL, AppId: app.FeishuAppID, AppSecret: app.FeishuAppSecret,
		AppType: larkcore.AppTypeSelfBuilt, EnableTokenCache: true, Logger: silentLogger{}, HttpClient: client}
	larkcore.NewCache(c)
	larkcore.NewSerialization(c)
	return &API{config: c, im: larkim.New(c), docx: larkdocx.New(c), drive: larkdrive.New(c)}
}

func (a *API) SendText(ctx context.Context, chatID, text string) (string, error) {
	return a.create(ctx, chatID, "text", output.TextContent(text))
}

func (a *API) SendPost(ctx context.Context, chatID, text string) (string, error) {
	return a.create(ctx, chatID, "post", output.PostContent(text))
}

func (a *API) CreateCard(ctx context.Context, chatID, cardJSON string) (string, error) {
	if !json.Valid([]byte(cardJSON)) {
		return "", errors.New("feishu_card_invalid")
	}
	return a.create(ctx, chatID, "interactive", cardJSON)
}

func (a *API) create(ctx context.Context, chatID, kind, content string) (string, error) {
	if ctx.Err() != nil {
		return "", errors.New("feishu_request_cancelled")
	}
	if chatID == "" {
		return "", errors.New("feishu_chat_required")
	}
	req := larkim.NewCreateMessageReqBuilder().ReceiveIdType("chat_id").Body(
		larkim.NewCreateMessageReqBodyBuilder().ReceiveId(chatID).MsgType(kind).Content(content).Build()).Build()
	for attempt := 0; ; attempt++ {
		resp, err := a.im.Message.Create(ctx, req)
		// SDK v3.14 retries only failed dials and explicit invalid-token responses;
		// timeout, EOF and malformed responses are returned without resending writes.
		if err != nil || resp == nil {
			return "", fmt.Errorf("%w: create", output.ErrUnknown)
		}
		if !resp.Success() {
			if attempt < 2 && (resp.StatusCode == http.StatusTooManyRequests || resp.Code == 99991400 || resp.Code == 230020) {
				delay := time.Duration(attempt+1) * 400 * time.Millisecond
				for _, name := range []string{"Retry-After", "x-ogw-ratelimit-reset"} {
					if seconds, e := strconv.Atoi(resp.Header.Get(name)); e == nil && seconds > 0 {
						delay = time.Duration(seconds) * time.Second
					}
				}
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
					continue
				case <-ctx.Done():
					timer.Stop()
					return "", errors.New("feishu_rate_limit_wait_cancelled")
				}
			}
			return "", fmt.Errorf("feishu_create_rejected:%d", resp.Code)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.Data == nil || value(resp.Data.MessageId) == "" {
			return "", fmt.Errorf("%w: create_response", output.ErrUnknown)
		}
		return value(resp.Data.MessageId), nil
	}
}

func (a *API) PatchCard(ctx context.Context, messageID, cardJSON string) error {
	if ctx.Err() != nil {
		return errors.New("feishu_request_cancelled")
	}
	if messageID == "" || !json.Valid([]byte(cardJSON)) {
		return errors.New("feishu_card_invalid")
	}
	req := larkim.NewPatchMessageReqBuilder().MessageId(messageID).Body(
		larkim.NewPatchMessageReqBodyBuilder().Content(cardJSON).Build()).Build()
	resp, err := a.im.Message.Patch(ctx, req)
	if err != nil || resp == nil {
		return fmt.Errorf("%w: patch", output.ErrUnknown)
	}
	if !resp.Success() {
		return fmt.Errorf("feishu_patch_rejected:%d", resp.Code)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: patch_response", output.ErrUnknown)
	}
	return nil
}

// ReadMessage makes a separate GET rather than echoing a successful write.
func (a *API) ReadMessage(ctx context.Context, messageID string) (*Message, error) {
	items, err := a.ReadMessages(ctx, messageID)
	if err != nil {
		return nil, err
	}
	if len(items) != 1 {
		return nil, errors.New("feishu_read_failed")
	}
	return &items[0], nil
}

// ReadMessages also returns the child messages exposed by a merged forward GET.
func (a *API) ReadMessages(ctx context.Context, messageID string) ([]Message, error) {
	if messageID == "" {
		return nil, errors.New("feishu_message_required")
	}
	resp, err := a.im.Message.Get(ctx, larkim.NewGetMessageReqBuilder().MessageId(messageID).Build())
	if err != nil || resp == nil || !resp.Success() || resp.StatusCode != http.StatusOK || resp.Data == nil || len(resp.Data.Items) == 0 {
		return nil, errors.New("feishu_read_failed")
	}
	found := false
	var result []Message
	for _, m := range resp.Data.Items {
		if m == nil || m.Body == nil {
			continue
		}
		found = found || value(m.MessageId) == messageID
		result = append(result, Message{ID: value(m.MessageId), ChatID: value(m.ChatId), Type: value(m.MsgType), Content: value(m.Body.Content)})
	}
	if !found {
		return nil, errors.New("feishu_read_invalid")
	}
	return result, nil
}

// BotOpenID is needed to strip only this Bot's platform mention keys.
func (a *API) BotOpenID(ctx context.Context) (string, error) {
	resp, err := larkcore.Request(ctx, &larkcore.ApiReq{HttpMethod: http.MethodGet, ApiPath: "/open-apis/bot/v3/info",
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant}}, a.config)
	if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
		return "", errors.New("feishu_bot_identity_failed")
	}
	var body struct {
		Code int `json:"code"`
		Bot  struct {
			OpenID string `json:"open_id"`
		} `json:"bot"`
		Data struct {
			Bot struct {
				OpenID string `json:"open_id"`
			} `json:"bot"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.RawBody, &body) != nil || body.Code != 0 {
		return "", errors.New("feishu_bot_identity_failed")
	}
	id := body.Bot.OpenID
	if id == "" {
		id = body.Data.Bot.OpenID
	}
	if id == "" {
		return "", errors.New("feishu_bot_identity_missing")
	}
	return id, nil
}

var _ output.Client = (*API)(nil)
