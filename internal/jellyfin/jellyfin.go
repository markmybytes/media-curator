// Package jellyfin ports media_curator/services/jellyfin.py: the minimal
// Jellyfin API client (library refresh POST and item/episode queries).
package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/httpx"
	"github.com/markmybytes/media-curator/internal/output"
)

// JellyfinError is raised when Jellyfin rejects a request.
type JellyfinError struct {
	Message string
}

func (e *JellyfinError) Error() string { return e.Message }

// JellyfinConfig holds connection settings for Jellyfin.
type JellyfinConfig struct {
	BaseURL string
	APIKey  string
	UserID  string
	Timeout time.Duration
}

// JellyfinItem holds the Jellyfin item fields used for verification.
type JellyfinItem struct {
	ID       string
	Name     string
	ItemType string
	Path     *string
	Season   *int64
	Episode  *int64
}

// JellyfinItemFromMap builds an item from Jellyfin JSON.
func JellyfinItemFromMap(value map[string]any) (JellyfinItem, error) {
	idValue, ok := value["Id"]
	if !ok {
		return JellyfinItem{}, errors.New("missing key: Id")
	}
	item := JellyfinItem{
		ID:       pyStr(idValue),
		Name:     pyStrDefault(value["Name"], ""),
		ItemType: pyStrDefault(value["Type"], ""),
	}
	if pathValue, ok := value["Path"]; ok && pathValue != nil {
		path := pyStr(pathValue)
		item.Path = &path
	}
	if season, ok := value["ParentIndexNumber"].(int64); ok {
		item.Season = &season
	}
	if episode, ok := value["IndexNumber"].(int64); ok {
		item.Episode = &episode
	}
	return item, nil
}

func pyStr(value any) string {
	switch t := value.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return output.Repr(t)
	case bool:
		if t {
			return "True"
		}
		return "False"
	case nil:
		return "None"
	default:
		return fmt.Sprintf("%v", value)
	}
}

func pyStrDefault(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	return pyStr(value)
}

// JellyfinClient is a synchronous Jellyfin API client.
type JellyfinClient struct {
	Config  JellyfinConfig
	baseURL string
	doer    httpx.Doer
}

// NewJellyfinClient builds a client, applying default timeout.
func NewJellyfinClient(config JellyfinConfig) *JellyfinClient {
	if config.Timeout == 0 {
		config.Timeout = 30 * time.Second
	}
	return &JellyfinClient{
		Config:  config,
		baseURL: strings.TrimRight(config.BaseURL, "/"),
		doer:    &http.Client{},
	}
}

func (c *JellyfinClient) request(path, method string, params [][2]string) ([]byte, error) {
	target := c.baseURL + path
	if len(params) > 0 {
		values := url.Values{}
		for _, pair := range params {
			values.Add(pair[0], pair[1])
		}
		target += "?" + values.Encode()
	}
	req, err := http.NewRequestWithContext(context.Background(), method, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Emby-Token", c.Config.APIKey)
	req.Header.Set("Accept", "application/json")
	ctx := context.Background()
	var cancel context.CancelFunc
	if c.Config.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.Config.Timeout)
		defer cancel()
	}
	req = req.WithContext(ctx)
	response, err := c.doer.Do(req)
	if err != nil {
		return nil, &JellyfinError{Message: fmt.Sprintf("Jellyfin connection failed: %s", transportDetail(err))}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, &JellyfinError{Message: fmt.Sprintf("Jellyfin connection failed: %s", err.Error())}
	}
	if response.StatusCode >= 400 {
		detail := strings.ToValidUTF8(string(body), "\uFFFD")
		return nil, &JellyfinError{Message: fmt.Sprintf("Jellyfin HTTP %d: %s", response.StatusCode, detail)}
	}
	return body, nil
}

func transportDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	return err.Error()
}

// RefreshLibrary starts a Jellyfin library metadata refresh (POST, returns immediately).
func (c *JellyfinClient) RefreshLibrary() error {
	_, err := c.request("/Library/Refresh", http.MethodPost, nil)
	return err
}

// ItemsOptions mirrors the keyword arguments of items().
type ItemsOptions struct {
	ItemType  string
	Recursive *bool
	Fields    []string
}

// Items queries library items.
func (c *JellyfinClient) Items(opts ItemsOptions) ([]JellyfinItem, error) {
	recursive := true
	if opts.Recursive != nil {
		recursive = *opts.Recursive
	}
	params := [][2]string{{"Recursive", strconv.FormatBool(recursive)}}
	if c.Config.UserID != "" {
		params = append(params, [2]string{"UserId", c.Config.UserID})
	}
	if opts.ItemType != "" {
		params = append(params, [2]string{"IncludeItemTypes", opts.ItemType})
	}
	if len(opts.Fields) > 0 {
		params = append(params, [2]string{"Fields", strings.Join(opts.Fields, ",")})
	}
	body, err := c.request("/Items", http.MethodGet, params)
	if err != nil {
		return nil, err
	}
	decoded, err := output.Decode(body)
	if err != nil {
		return nil, &JellyfinError{Message: fmt.Sprintf("Jellyfin returned invalid JSON: %v", err)}
	}
	obj, ok := decoded.(output.Object)
	if !ok {
		return nil, &JellyfinError{Message: "Jellyfin returned an invalid item list"}
	}
	rawItems, ok := obj.Get("Items")
	if !ok {
		return nil, &JellyfinError{Message: "Jellyfin returned an invalid item list"}
	}
	list, ok := rawItems.([]any)
	if !ok {
		return nil, &JellyfinError{Message: "Jellyfin returned an invalid item list"}
	}
	items := make([]JellyfinItem, 0, len(list))
	for _, entry := range list {
		dict, ok := entry.(output.Object)
		if !ok {
			continue
		}
		item, err := JellyfinItemFromMap(dict.ToMap())
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// Episodes queries episode items with verification fields.
func (c *JellyfinClient) Episodes() ([]JellyfinItem, error) {
	return c.Items(ItemsOptions{
		ItemType: "Episode",
		Fields:   []string{"Path", "ParentIndexNumber", "IndexNumber"},
	})
}
