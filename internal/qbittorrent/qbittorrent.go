// Package qbittorrent ports media_curator/services/qbittorrent.py: the minimal
// qBittorrent WebAPI client, auth layering and torrent status model.
package qbittorrent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/httpclient"
	"github.com/markmybytes/media-curator/internal/output"
)

const (
	loginPath = "/api/v2/auth/login"
)

var appAuthModes = []string{"auto", "none", "cookie", "bearer"}

var completeStates = map[string]bool{
	"uploading": true,
	"stalledUP": true,
	"forcedUP":  true,
	"queuedUP":  true,
	"pausedUP":  true,
	"stoppedUP": true,
}

// QBitError is raised when qBittorrent rejects a request.
type QBitError struct {
	Message string
	Code    *int
	Detail  *string
}

func (e *QBitError) Error() string { return e.Message }

// QBitConfig holds connection settings for qBittorrent and its optional auth proxy.
type QBitConfig struct {
	BaseURL       string
	Timeout       time.Duration
	ProxyUser     string
	ProxyPassword string
	AppAuth       string
	APIKey        string
	Username      string
	Password      string
}

// Resolved validates the config and resolves AppAuth plus default timeout.
func (c QBitConfig) Resolved() (QBitConfig, error) {
	if (c.ProxyUser != "") != (c.ProxyPassword != "") {
		return c, errors.New("Proxy Basic auth requires both MC_QBIT_PROXY_USER and MC_QBIT_PROXY_PASSWORD")
	}
	mode := c.AppAuth
	if mode == "" {
		mode = "auto"
	}
	if !contains(appAuthModes, mode) {
		return c, fmt.Errorf("Invalid MC_QBIT_AUTH %s; expected one of %s", output.Repr(mode), strings.Join(appAuthModes, ", "))
	}
	if mode == "auto" {
		if c.APIKey != "" {
			mode = "bearer"
		} else if c.Username != "" && c.Password != "" {
			mode = "cookie"
		} else {
			mode = "none"
		}
	}
	switch mode {
	case "none":
		if c.APIKey != "" || c.Username != "" || c.Password != "" {
			return c, errors.New("MC_QBIT_AUTH=none conflicts with MC_QBIT_API_KEY, MC_QBIT_USER or MC_QBIT_PASSWORD")
		}
	case "bearer":
		if c.APIKey == "" {
			return c, errors.New("MC_QBIT_AUTH=bearer requires MC_QBIT_API_KEY")
		}
	default:
		if !(c.Username != "" && c.Password != "") {
			return c, errors.New("MC_QBIT_AUTH=cookie requires MC_QBIT_USER and MC_QBIT_PASSWORD")
		}
	}
	if c.ProxyUser != "" && mode == "bearer" {
		return c, errors.New("Proxy Basic auth and qBittorrent Bearer auth cannot share the Authorization header; use cookie login behind the proxy, a separate API ingress, or a proxy API-key header")
	}
	c.AppAuth = mode
	if c.Timeout == 0 {
		c.Timeout = 30 * time.Second
	}
	return c, nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// TorrentStatus is the qBittorrent torrent state needed by the worker.
type TorrentStatus struct {
	Hash         string
	Name         string
	State        string
	Progress     float64
	CompletionOn int64
	ContentPath  string
	Size         int64
	SavePath     string
}

// IsComplete reports whether the torrent is safe to organize.
func (t TorrentStatus) IsComplete() bool {
	return t.Progress >= 1 && t.CompletionOn > 0 && completeStates[t.State]
}

// TorrentStatusFromMap builds a status from qBittorrent JSON.
func TorrentStatusFromMap(value map[string]any) (TorrentStatus, error) {
	hashValue, ok := value["hash"]
	if !ok {
		return TorrentStatus{}, errors.New("missing key: hash")
	}
	nameValue, ok := value["name"]
	if !ok {
		return TorrentStatus{}, errors.New("missing key: name")
	}
	stateValue, ok := value["state"]
	if !ok {
		return TorrentStatus{}, errors.New("missing key: state")
	}
	progressValue, ok := value["progress"]
	if !ok {
		return TorrentStatus{}, errors.New("missing key: progress")
	}
	return TorrentStatus{
		Hash:         toString(hashValue),
		Name:         toString(nameValue),
		State:        toString(stateValue),
		Progress:     toFloat(progressValue),
		CompletionOn: toInt(value["completion_on"]),
		ContentPath:  toStringDefault(value["content_path"], ""),
		Size:         toInt(value["size"]),
		SavePath:     toStringDefault(value["save_path"], ""),
	}, nil
}

func toString(value any) string {
	switch t := value.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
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

func toStringDefault(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	return toString(value)
}

func toFloat(value any) float64 {
	switch t := value.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int64:
		return float64(t)
	case int:
		return float64(t)
	case bool:
		if t {
			return 1
		}
		return 0
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	default:
		return 0
	}
}

func toInt(value any) int64 {
	switch t := value.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return 0
		}
		return int64(t)
	case bool:
		if t {
			return 1
		}
		return 0
	case string:
		if i, err := strconv.ParseInt(t, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return int64(f)
		}
		return 0
	default:
		return 0
	}
}

// TorrentFile is one file entry returned by the files endpoint.
type TorrentFile struct {
	Index    int64  `json:"index"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Priority int64  `json:"priority"`
}

// QBitClient is a synchronous qBittorrent WebAPI client.
type QBitClient struct {
	Config   QBitConfig
	baseURL  string
	jar      *cookiejar.Jar
	doer     httpclient.Doer
	loggedIn bool
	sleep    func(time.Duration)
	now      func() time.Time
}

// NewQBitClient validates config and builds the client.
func NewQBitClient(config QBitConfig) (*QBitClient, error) {
	resolved, err := config.Resolved()
	if err != nil {
		return nil, err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	client := &QBitClient{
		Config:  resolved,
		baseURL: strings.TrimRight(resolved.BaseURL, "/"),
		jar:     jar,
		doer:    &http.Client{Jar: jar},
		sleep:   time.Sleep,
		now:     func() time.Time { return time.Now().UTC() },
	}
	return client, nil
}

func (c *QBitClient) headers(contentType string) map[string]string {
	headers := map[string]string{
		"Referer": c.baseURL + "/",
		"Origin":  c.baseURL,
	}
	if c.Config.ProxyUser != "" {
		credentials := c.Config.ProxyUser + ":" + c.Config.ProxyPassword
		token := base64.StdEncoding.EncodeToString([]byte(credentials))
		headers["Authorization"] = "Basic " + token
	} else if c.Config.AppAuth == "bearer" {
		headers["Authorization"] = "Bearer " + c.Config.APIKey
	}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	return headers
}

func (c *QBitClient) loginChecked() error {
	if err := c.login(); err != nil {
		var qbitErr *QBitError
		if errors.As(err, &qbitErr) {
			return err
		}
		var statusErr *httpclient.HTTPStatusError
		if errors.As(err, &statusErr) {
			code := statusErr.Code
			detail := statusErr.Detail
			return &QBitError{Message: fmt.Sprintf("qBittorrent HTTP %d: %s", code, detail), Code: &code, Detail: &detail}
		}
		return &QBitError{Message: fmt.Sprintf("qBittorrent connection failed: %s", err.Error())}
	}
	return nil
}

func (c *QBitClient) login() error {
	body := []byte("username=" + url.QueryEscape(c.Config.Username) + "&password=" + url.QueryEscape(c.Config.Password))
	response, err := c.request(loginPath, body, c.headers("application/x-www-form-urlencoded"), "")
	if err != nil {
		return err
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(response), "\uFFFD"))
	if text != "" && text != "Ok." {
		return &QBitError{Message: "qBittorrent login failed: " + text}
	}
	c.loggedIn = true
	return nil
}

func (c *QBitClient) request(path string, data []byte, headers map[string]string, method string) ([]byte, error) {
	effectiveMethod := method
	if effectiveMethod == "" {
		if data != nil {
			effectiveMethod = http.MethodPost
		} else {
			effectiveMethod = http.MethodGet
		}
	}
	effectiveMethod = strings.ToUpper(effectiveMethod)
	if c.Config.AppAuth == "cookie" && !c.loggedIn && path != loginPath {
		if err := c.loginChecked(); err != nil {
			return nil, err
		}
	}
	if len(headers) == 0 {
		headers = c.headers("")
	}
	retry := httpclient.IsRetryableMethod(effectiveMethod)
	reloginAllowed := c.Config.AppAuth == "cookie" && path != loginPath && retry
	reloginUsed := false
	for {
		var bodyReader io.Reader
		if data != nil {
			bodyReader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(context.Background(), effectiveMethod, c.baseURL+path, bodyReader)
		if err != nil {
			return nil, err
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		response, err := httpclient.RequestWithRetry(context.Background(), c.doer, req, c.Config.Timeout, httpclient.Options{
			Retry: retry,
			Sleep: c.sleep,
			Now:   c.now,
		})
		if err == nil {
			return response, nil
		}
		var statusErr *httpclient.HTTPStatusError
		if errors.As(err, &statusErr) {
			if (statusErr.Code == 401 || statusErr.Code == 403) && reloginAllowed && !reloginUsed {
				reloginUsed = true
				c.loggedIn = false
				if loginErr := c.loginChecked(); loginErr != nil {
					return nil, loginErr
				}
				continue
			}
			code := statusErr.Code
			detail := statusErr.Detail
			return nil, &QBitError{Message: fmt.Sprintf("qBittorrent HTTP %d: %s", code, detail), Code: &code, Detail: &detail}
		}
		return nil, &QBitError{Message: fmt.Sprintf("qBittorrent connection failed: %s", transportDetail(err))}
	}
}

func transportDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	return err.Error()
}

func (c *QBitClient) decodeJSON(body []byte) (any, error) {
	value, err := output.Decode(body)
	if err != nil {
		previewBytes := body
		if len(previewBytes) > 120 {
			previewBytes = previewBytes[:120]
		}
		preview := strings.ToValidUTF8(string(previewBytes), "\uFFFD")
		return nil, &QBitError{Message: fmt.Sprintf("qBittorrent returned a non-JSON response: %v; body starts with: %s", err, output.Repr(preview))}
	}
	return output.ToPlain(value), nil
}

// Torrents lists torrents, optionally filtered by hash.
func (c *QBitClient) Torrents(hashes []string) ([]TorrentStatus, error) {
	path := "/api/v2/torrents/info"
	if len(hashes) > 0 {
		path += "?" + url.Values{"hashes": []string{strings.Join(hashes, "|")}}.Encode()
	}
	body, err := c.request(path, nil, nil, "")
	if err != nil {
		return nil, err
	}
	value, err := c.decodeJSON(body)
	if err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok {
		return nil, &QBitError{Message: "qBittorrent returned an invalid torrent list"}
	}
	torrents := make([]TorrentStatus, 0, len(items))
	for _, item := range items {
		dict, ok := item.(map[string]any)
		if !ok {
			continue
		}
		status, err := TorrentStatusFromMap(dict)
		if err != nil {
			return nil, err
		}
		torrents = append(torrents, status)
	}
	return torrents, nil
}

// TorrentFiles lists a torrent's files with selection priority.
func (c *QBitClient) TorrentFiles(torrentHash string) ([]TorrentFile, error) {
	body, err := c.request("/api/v2/torrents/files?"+url.Values{"hash": []string{torrentHash}}.Encode(), nil, nil, "")
	if err != nil {
		return nil, err
	}
	value, err := c.decodeJSON(body)
	if err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok {
		return nil, &QBitError{Message: "qBittorrent returned an invalid file list"}
	}
	files := make([]TorrentFile, 0, len(items))
	for _, item := range items {
		dict, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rawPath := dict["path"]
		if !truthyValue(rawPath) {
			rawPath = dict["name"]
		}
		if !truthyValue(rawPath) {
			rawPath = ""
		}
		files = append(files, TorrentFile{
			Index:    toInt(dict["index"]),
			Path:     toString(rawPath),
			Size:     toInt(dict["size"]),
			Priority: toInt(dict["priority"]),
		})
	}
	return files, nil
}

func truthyValue(value any) bool {
	switch t := value.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case int64:
		return t != 0
	case float64:
		return t != 0
	default:
		return true
	}
}

// ExportTorrent downloads the .torrent file for a hash and writes destination.
func (c *QBitClient) ExportTorrent(torrentHash, destination string) error {
	body, err := c.request("/api/v2/torrents/export?"+url.Values{"hash": []string{torrentHash}}.Encode(), nil, nil, "")
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return &QBitError{Message: fmt.Sprintf("qBittorrent returned an empty torrent for %s", torrentHash)}
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o777); err != nil {
		return err
	}
	return os.WriteFile(destination, body, 0o666)
}

// AddTorrent uploads and starts a .torrent file. savePath nil means no savepath field.
func (c *QBitClient) AddTorrent(torrentPath string, savePath *string) error {
	info, err := os.Stat(torrentPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", torrentPath)
	}
	torrentBytes, err := os.ReadFile(torrentPath)
	if err != nil {
		return err
	}
	boundary := "----media-curator-" + randomHex(16)
	fileName := strings.NewReplacer(`"`, "_", "\r", "_", "\n", "_").Replace(filepath.Base(torrentPath))
	var body bytes.Buffer
	if savePath != nil {
		fmt.Fprintf(&body, "--%s\r\n", boundary)
		body.WriteString("Content-Disposition: form-data; name=\"savepath\"\r\n\r\n")
		body.WriteString(*savePath)
		body.WriteString("\r\n")
	}
	fmt.Fprintf(&body, "--%s\r\n", boundary)
	fmt.Fprintf(&body, "Content-Disposition: form-data; name=\"torrents\"; filename=\"%s\"\r\n", fileName)
	body.WriteString("Content-Type: application/x-bittorrent\r\n\r\n")
	body.Write(torrentBytes)
	fmt.Fprintf(&body, "\r\n--%s--\r\n", boundary)
	_, err = c.request(
		"/api/v2/torrents/add",
		body.Bytes(),
		c.headers("multipart/form-data; boundary="+boundary),
		"",
	)
	return err
}

func randomHex(length int) string {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", length*2)
	}
	return hex.EncodeToString(buf)
}

// SelectedSummary counts selected files; priority 0 means unselected.
func SelectedSummary(files []TorrentFile) map[string]int {
	selected := 0
	for _, item := range files {
		if item.Priority != 0 {
			selected++
		}
	}
	return map[string]int{"selected": selected, "total": len(files)}
}

// Payload returns the qbittorrent list item payload in Python key order.
func (t TorrentStatus) Payload() output.Object {
	return output.Obj(
		"hash", t.Hash,
		"name", t.Name,
		"state", t.State,
		"progress", t.Progress,
		"completion_on", t.CompletionOn,
		"content_path", t.ContentPath,
		"save_path", t.SavePath,
		"size", t.Size,
		"complete", t.IsComplete(),
	)
}

// TorrentListPayload builds CLI qbittorrent list payload {"torrents": [...]}.
func TorrentListPayload(torrents []TorrentStatus) output.Object {
	items := make([]any, len(torrents))
	for i, torrent := range torrents {
		items[i] = torrent.Payload()
	}
	return output.Obj("torrents", items)
}

// ExportDryRunPayload builds the qbittorrent export --dry-run payload.
// archivePath empty means no --archive-dir was given.
func ExportDryRunPayload(hash, destination, archivePath string) output.Object {
	planned := output.Obj("exported", destination)
	if archivePath != "" {
		planned.Set("archived", archivePath)
	}
	return output.Obj("dry_run", true, "hash", hash, "planned", planned)
}

// ExportPayload builds the qbittorrent export success payload.
// archivePath empty means no --archive-dir was given.
func ExportPayload(hash, destination, archivePath string) output.Object {
	payload := output.Obj("exported", destination, "hash", hash)
	if archivePath != "" {
		payload.Set("archived", archivePath)
	}
	return payload
}

// FilesPayload builds CLI qbittorrent files payload {"hash","files","summary"}.
func FilesPayload(hash string, files []TorrentFile) output.Object {
	return output.Obj(
		"hash", hash,
		"files", files,
		"summary", output.Obj(
			"selected", SelectedSummary(files)["selected"],
			"total", SelectedSummary(files)["total"],
		),
	)
}
