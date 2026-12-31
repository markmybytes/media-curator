// Package notion ports media_curator/services/notion.py: the minimal Notion
// REST client plus the notional list payload helpers used by the CLI.
package notion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/markmybytes/media-curator/internal/httpx"
	"github.com/markmybytes/media-curator/internal/output"
)

const (
	DefaultAPIVersion = "2026-12-01"
	DefaultBaseURL    = "https://api.notion.com"
)

// NotionError is raised when Notion rejects a request. The token is never
// included in its message.
type NotionError struct {
	Message string
	Code    *int
	Detail  *string
}

func (e *NotionError) Error() string { return e.Message }

// NotionConfig holds connection settings for Notion.
type NotionConfig struct {
	Token      string
	APIVersion string
	Timeout    time.Duration
}

// NotionClient is a synchronous Notion REST client.
type NotionClient struct {
	Config  NotionConfig
	baseURL string
	doer    httpx.Doer
	sleep   func(time.Duration)
	now     func() time.Time
}

// NewNotionClient builds a client, applying the Python dataclass defaults.
func NewNotionClient(config NotionConfig) *NotionClient {
	if config.APIVersion == "" {
		config.APIVersion = DefaultAPIVersion
	}
	if config.Timeout == 0 {
		config.Timeout = 30 * time.Second
	}
	return &NotionClient{
		Config:  config,
		baseURL: DefaultBaseURL,
		doer:    &http.Client{},
		sleep:   time.Sleep,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (c *NotionClient) request(path, method string, payload any, retry bool) (map[string]any, error) {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	var req *http.Request
	if reader != nil {
		req, err = http.NewRequestWithContext(context.Background(), method, c.baseURL+path, reader)
	} else {
		req, err = http.NewRequestWithContext(context.Background(), method, c.baseURL+path, nil)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Config.Token)
	req.Header.Set("Notion-Version", c.Config.APIVersion)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return c.send(req, retry)
}

func (c *NotionClient) send(req *http.Request, retry bool) (map[string]any, error) {
	responseBody, err := httpx.RequestWithRetry(context.Background(), c.doer, req, c.Config.Timeout, httpx.Options{
		Retry: true,
		Sleep: c.sleep,
		Now:   c.now,
	})
	if err != nil {
		var statusErr *httpx.HTTPStatusError
		if errors.As(err, &statusErr) {
			suffix := ""
			if statusErr.RetryAfter != nil {
				suffix = fmt.Sprintf("; retry after %ss", secondsText(*statusErr.RetryAfter))
			}
			message := fmt.Sprintf("Notion HTTP %d%s: %s", statusErr.Code, suffix, statusErr.Detail)
			code := statusErr.Code
			detail := statusErr.Detail
			return nil, &NotionError{Message: message, Code: &code, Detail: &detail}
		}
		return nil, &NotionError{Message: fmt.Sprintf("Notion connection failed: %s", transportDetail(err))}
	}
	if len(responseBody) == 0 {
		return map[string]any{}, nil
	}
	value, err := output.Decode(responseBody)
	if err != nil {
		return nil, err
	}
	obj, ok := value.(output.Object)
	if !ok {
		return nil, &NotionError{Message: "Notion returned a non-object response"}
	}
	return obj.ToMap(), nil
}

func transportDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timed out"
	}
	return err.Error()
}

func secondsText(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// GetPage retrieves a page.
func (c *NotionClient) GetPage(pageID string) (map[string]any, error) {
	return c.request("/v1/pages/"+pageID, http.MethodGet, nil, true)
}

type createPagePayload struct {
	Parent     createPageParent `json:"parent"`
	Properties map[string]any   `json:"properties"`
}

type createPageParent struct {
	Type         string `json:"type"`
	DataSourceID string `json:"data_source_id"`
}

// CreatePage creates a page in a data source.
func (c *NotionClient) CreatePage(dataSourceID string, properties map[string]any) (map[string]any, error) {
	payload := createPagePayload{
		Parent: createPageParent{
			Type:         "data_source_id",
			DataSourceID: dataSourceID,
		},
		Properties: properties,
	}
	return c.request("/v1/pages", http.MethodPost, payload, true)
}

// UpdatePageProperties updates only the supplied page properties.
func (c *NotionClient) UpdatePageProperties(pageID string, properties map[string]any) (map[string]any, error) {
	payload := map[string]any{"properties": properties}
	return c.request("/v1/pages/"+pageID, http.MethodPatch, payload, true)
}

// QueryOptions mirrors the keyword arguments of query_data_source.
type QueryOptions struct {
	Filter        any
	Sorts         []map[string]string
	StartCursor   *string
	PageSize      int
	PropertyNames []string
}

type queryPayload struct {
	PageSize    int                 `json:"page_size"`
	Filter      any                 `json:"filter,omitempty"`
	Sorts       []map[string]string `json:"sorts,omitempty"`
	StartCursor *string             `json:"start_cursor,omitempty"`
}

// QueryDataSource queries a Notion data source. Notion returns only the title
// property unless PropertyNames lists the others; they travel as repeated
// filter_properties query parameters.
func (c *NotionClient) QueryDataSource(dataSourceID string, opts QueryOptions) (map[string]any, error) {
	pageSize := opts.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	query := ""
	if len(opts.PropertyNames) > 0 {
		values := url.Values{}
		for _, name := range opts.PropertyNames {
			values.Add("filter_properties", name)
		}
		query = "?" + values.Encode()
	}
	payload := queryPayload{
		PageSize:    pageSize,
		Filter:      opts.Filter,
		Sorts:       opts.Sorts,
		StartCursor: opts.StartCursor,
	}
	return c.request(fmt.Sprintf("/v1/data_sources/%s/query%s", dataSourceID, query), http.MethodPost, payload, true)
}

// RichText builds a Notion rich-text property value.
func RichText(value string) map[string]any {
	return map[string]any{
		"rich_text": []any{
			map[string]any{"text": map[string]any{"content": value}},
		},
	}
}

// Number builds a Notion number property value.
func Number(value any) map[string]any {
	return map[string]any{"number": value}
}

// Select builds a Notion select property value.
func Select(name string) map[string]any {
	return map[string]any{"select": map[string]any{"name": name}}
}

// Status builds a Notion status property value.
func Status(name string) map[string]any {
	return map[string]any{"status": map[string]any{"name": name}}
}

// URL builds a Notion URL property value.
func URL(value string) map[string]any {
	return map[string]any{"url": value}
}

// String helpers for callers that need a property map lookup.
func GetString(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}
