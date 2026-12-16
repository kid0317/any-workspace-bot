package feishu

import (
	"context"
	"errors"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"io"
	"net/http"
	"strings"
)

var errResourceTooLarge = errors.New("attachment_too_large")

type boundedDownloadClient struct {
	base  larkcore.HttpClient
	limit int64
}
type boundedBody struct {
	io.Reader
	io.Closer
}

func (c boundedDownloadClient) Do(r *http.Request) (*http.Response, error) {
	base := c.base
	if base == nil {
		base = http.DefaultClient
	}
	response, err := base.Do(r)
	if err != nil {
		return nil, err
	}
	if strings.Contains(r.URL.Path, "/resources/") && response.StatusCode == 200 {
		if response.ContentLength > c.limit {
			_ = response.Body.Close()
			return nil, errResourceTooLarge
		}
		response.Body = boundedBody{Reader: io.LimitReader(response.Body, c.limit+1), Closer: response.Body}
	}
	return response, nil
}

// SDK v3.14 buffers downloads, so bound its HTTP reader before SDK ReadAll.
// The caller also counts written bytes and atomically publishes the local file.
func (a *API) Download(ctx context.Context, message, key, kind string, limit int64) (io.ReadCloser, string, error) {
	if message == "" || key == "" || (kind != "image" && kind != "file") || limit < 1 {
		return nil, "", errors.New("attachment_resource_invalid")
	}
	cfg := *a.config
	cfg.HttpClient = boundedDownloadClient{base: a.config.HttpClient, limit: limit}
	response, err := larkim.New(&cfg).MessageResource.Get(ctx, larkim.NewGetMessageResourceReqBuilder().MessageId(message).FileKey(key).Type(kind).Build())
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if errors.Is(err, errResourceTooLarge) {
		return nil, "", errResourceTooLarge
	}
	if err != nil || response == nil {
		return nil, "", errors.New("attachment_download_failed")
	}
	if !response.Success() || response.StatusCode != 200 || response.File == nil {
		return nil, "", errors.New("attachment_resource_unavailable")
	}
	if int64(len(response.RawBody)) > limit {
		return nil, "", errResourceTooLarge
	}
	return io.NopCloser(response.File), response.Header.Get("Content-Type"), nil
}
