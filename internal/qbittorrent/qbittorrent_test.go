package qbittorrent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
)

func testStatus(overrides map[string]any) TorrentStatus {
	value := map[string]any{
		"hash":          "abc",
		"name":          "Release",
		"state":         "uploading",
		"progress":      1.0,
		"completion_on": int64(123),
		"content_path":  "/downloads/Release",
		"size":          int64(456),
	}
	for k, v := range overrides {
		value[k] = v
	}
	status, err := TorrentStatusFromMap(value)
	if err != nil {
		panic(err)
	}
	return status
}

func TestTorrentStatusCompletenessAndSavePath(t *testing.T) {
	if !testStatus(nil).IsComplete() {
		t.Error("uploading complete torrent should be complete")
	}
	if testStatus(nil).SavePath != "" {
		t.Errorf("save_path default = %q", testStatus(nil).SavePath)
	}
	if got := testStatus(map[string]any{"save_path": "/downloads"}).SavePath; got != "/downloads" {
		t.Errorf("save_path = %q", got)
	}
	for _, state := range []string{"uploading", "stalledUP", "forcedUP", "queuedUP", "pausedUP", "stoppedUP"} {
		if !testStatus(map[string]any{"state": state}).IsComplete() {
			t.Errorf("%s should be complete", state)
		}
	}
	incomplete := []map[string]any{
		{"progress": 0.9},
		{"completion_on": int64(0)},
		{"state": "moving"},
		{"state": "checkingResumeData"},
		{"state": "checkingUP"},
		{"state": "checkingDL"},
		{"state": "downloading"},
		{"state": "broken"},
		{"state": "error"},
		{"state": "missingFiles"},
		{"state": "unknown"},
	}
	for _, overrides := range incomplete {
		if testStatus(overrides).IsComplete() {
			t.Errorf("%v should be incomplete", overrides)
		}
	}
}

func TestConfigModesAndValidation(t *testing.T) {
	mustResolve := func(cfg QBitConfig) QBitConfig {
		t.Helper()
		resolved, err := cfg.Resolved()
		if err != nil {
			t.Fatalf("Resolved(%+v): %v", cfg, err)
		}
		return resolved
	}
	if got := mustResolve(QBitConfig{BaseURL: "http://localhost:8080", APIKey: "key"}).AppAuth; got != "bearer" {
		t.Errorf("auto bearer = %q", got)
	}
	if got := mustResolve(QBitConfig{BaseURL: "http://localhost:8080", Username: "admin", Password: "pw"}).AppAuth; got != "cookie" {
		t.Errorf("auto cookie = %q", got)
	}
	empty := mustResolve(QBitConfig{BaseURL: "http://localhost:8080"})
	if empty.AppAuth != "none" || empty.APIKey != "" {
		t.Errorf("auto none = %+v", empty)
	}
	explicit := []struct {
		cfg  QBitConfig
		want string
	}{
		{QBitConfig{BaseURL: "u", AppAuth: "none"}, "none"},
		{QBitConfig{BaseURL: "u", AppAuth: "cookie", Username: "admin", Password: "pw"}, "cookie"},
		{QBitConfig{BaseURL: "u", AppAuth: "bearer", APIKey: "key"}, "bearer"},
		{QBitConfig{BaseURL: "u", AppAuth: "auto", APIKey: "key"}, "bearer"},
	}
	for _, tc := range explicit {
		if got := mustResolve(tc.cfg).AppAuth; got != tc.want {
			t.Errorf("%+v -> %q want %q", tc.cfg, got, tc.want)
		}
	}
	invalid := []struct {
		cfg   QBitConfig
		match string
	}{
		{QBitConfig{BaseURL: "u", AppAuth: "digest"}, "Invalid MC_QBIT_AUTH"},
		{QBitConfig{BaseURL: "u", AppAuth: "bearer"}, "MC_QBIT_API_KEY"},
		{QBitConfig{BaseURL: "u", AppAuth: "cookie"}, "MC_QBIT_USER and MC_QBIT_PASSWORD"},
		{QBitConfig{BaseURL: "u", AppAuth: "cookie", Username: "admin"}, "MC_QBIT_USER and MC_QBIT_PASSWORD"},
		{QBitConfig{BaseURL: "u", AppAuth: "cookie", Password: "pw"}, "MC_QBIT_USER and MC_QBIT_PASSWORD"},
		{QBitConfig{BaseURL: "u", AppAuth: "none", APIKey: "key"}, "MC_QBIT_AUTH=none conflicts"},
		{QBitConfig{BaseURL: "u", ProxyUser: "edge"}, "MC_QBIT_PROXY_USER"},
		{QBitConfig{BaseURL: "u", ProxyPassword: "pw"}, "MC_QBIT_PROXY_USER"},
		{QBitConfig{BaseURL: "u", ProxyUser: "edge", ProxyPassword: "pw", APIKey: "key"}, "Authorization header"},
		{QBitConfig{BaseURL: "u", ProxyUser: "edge", ProxyPassword: "pw", AppAuth: "bearer", APIKey: "key"}, "Authorization header"},
	}
	for _, tc := range invalid {
		if _, err := tc.cfg.Resolved(); err == nil || !strings.Contains(err.Error(), tc.match) {
			t.Errorf("%+v err = %v want match %q", tc.cfg, err, tc.match)
		}
	}
	proxyCookie := mustResolve(QBitConfig{BaseURL: "u", ProxyUser: "edge", ProxyPassword: "pw", Username: "admin", Password: "s3cret"})
	if proxyCookie.AppAuth != "cookie" {
		t.Errorf("proxy cookie app_auth = %q", proxyCookie.AppAuth)
	}
}

func TestHeaders(t *testing.T) {
	plain, err := NewQBitClient(QBitConfig{BaseURL: "http://localhost:8080"})
	if err != nil {
		t.Fatal(err)
	}
	wantPlain := map[string]string{"Referer": "http://localhost:8080/", "Origin": "http://localhost:8080"}
	if got := plain.headers(""); !reflect.DeepEqual(got, wantPlain) {
		t.Errorf("plain headers = %v", got)
	}
	bearer, _ := NewQBitClient(QBitConfig{BaseURL: "http://localhost:8080", APIKey: "key"})
	if got := bearer.headers("")["Authorization"]; got != "Bearer key" {
		t.Errorf("bearer auth = %q", got)
	}
	proxy, _ := NewQBitClient(QBitConfig{BaseURL: "http://localhost:8080", ProxyUser: "edge", ProxyPassword: "pw"})
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("edge:pw"))
	if got := proxy.headers("")["Authorization"]; got != expected {
		t.Errorf("proxy auth = %q want %q", got, expected)
	}
	proxyCookie, _ := NewQBitClient(QBitConfig{BaseURL: "http://localhost:8080", ProxyUser: "edge", ProxyPassword: "pw", Username: "admin", Password: "s3cret"})
	got := proxyCookie.headers("application/x-www-form-urlencoded")
	if !strings.HasPrefix(got["Authorization"], "Basic ") || strings.Contains(got["Authorization"], "Bearer") {
		t.Errorf("proxy cookie auth = %q", got["Authorization"])
	}
	if got["Content-Type"] != "application/x-www-form-urlencoded" {
		t.Errorf("content type = %q", got["Content-Type"])
	}
}

func TestRequestsUseBearerAPIKey(t *testing.T) {
	var header http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		w.Write([]byte("[]"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Torrents(nil); err != nil {
		t.Fatal(err)
	}
	if header.Get("Authorization") != "Bearer qbt_test_key" {
		t.Errorf("Authorization = %q", header.Get("Authorization"))
	}
	if header.Get("Referer") != server.URL+"/" || header.Get("Origin") != server.URL {
		t.Errorf("Referer=%q Origin=%q", header.Get("Referer"), header.Get("Origin"))
	}
}

func TestRequestsWithoutAPIKeyOmitAuthorization(t *testing.T) {
	for _, apiKey := range []string{"", "explicit-empty"} {
		var header http.Header
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header = r.Header.Clone()
			w.Write([]byte("[]"))
		}))
		var client *QBitClient
		var err error
		if apiKey == "explicit-empty" {
			client, err = NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: ""})
		} else {
			client, err = NewQBitClient(QBitConfig{BaseURL: server.URL})
		}
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		if _, err := client.Torrents(nil); err != nil {
			server.Close()
			t.Fatal(err)
		}
		server.Close()
		if header.Get("Authorization") != "" {
			t.Errorf("Authorization = %q", header.Get("Authorization"))
		}
		if header.Get("Referer") == "" || header.Get("Origin") == "" {
			t.Errorf("missing referer/origin: %v", header)
		}
	}
}

func TestNonJSONResponseReportsBodyPrefix(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>proxy page</html>"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Torrents(nil)
	qbitErr, ok := err.(*QBitError)
	if !ok || !strings.Contains(qbitErr.Message, "non-JSON") || !strings.Contains(qbitErr.Message, "<html>proxy page</html>") {
		t.Fatalf("err = %v", err)
	}
}

func TestCookieLoginThenTorrentsSendsSIDCookie(t *testing.T) {
	type call struct {
		method string
		path   string
		body   string
		header http.Header
	}
	var mutex sync.Mutex
	calls := []call{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mutex.Lock()
		calls = append(calls, call{method: r.Method, path: r.URL.Path, body: string(body), header: r.Header.Clone()})
		mutex.Unlock()
		if r.URL.Path == loginPath {
			w.Header().Set("Set-Cookie", "SID=abc123; Path=/")
			w.Write([]byte("Ok."))
			return
		}
		w.Write([]byte("[]"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, Username: "admin", Password: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if client.Config.AppAuth != "cookie" {
		t.Fatalf("app_auth = %q", client.Config.AppAuth)
	}
	for i := 0; i < 2; i++ {
		if torrents, err := client.Torrents(nil); err != nil || len(torrents) != 0 {
			t.Fatalf("torrents = (%v, %v)", torrents, err)
		}
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].path != loginPath || calls[0].method != http.MethodPost || calls[0].body != "username=admin&password=s3cret" {
		t.Errorf("login call = %+v", calls[0])
	}
	if calls[0].header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("login content type = %q", calls[0].header.Get("Content-Type"))
	}
	if calls[0].header.Get("Authorization") != "" {
		t.Errorf("login Authorization = %q", calls[0].header.Get("Authorization"))
	}
	if calls[1].path != "/api/v2/torrents/info" || calls[2].path != "/api/v2/torrents/info" {
		t.Errorf("info paths = %q %q", calls[1].path, calls[2].path)
	}
	if calls[1].header.Get("Cookie") != "SID=abc123" || calls[2].header.Get("Cookie") != "SID=abc123" {
		t.Errorf("cookies = %q %q", calls[1].header.Get("Cookie"), calls[2].header.Get("Cookie"))
	}
}

func TestProxyBasicWithCookieLogin(t *testing.T) {
	type call struct {
		path   string
		header http.Header
	}
	var mutex sync.Mutex
	calls := []call{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		calls = append(calls, call{path: r.URL.Path, header: r.Header.Clone()})
		mutex.Unlock()
		if r.URL.Path == loginPath {
			w.Header().Set("Set-Cookie", "SID=abc123; Path=/")
			w.Write([]byte("Ok."))
			return
		}
		w.Write([]byte("[]"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, ProxyUser: "edge", ProxyPassword: "pw", Username: "admin", Password: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Torrents(nil); err != nil {
		t.Fatal(err)
	}
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("edge:pw"))
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].header.Get("Authorization") != expected || calls[1].header.Get("Authorization") != expected {
		t.Errorf("Authorization = %q %q", calls[0].header.Get("Authorization"), calls[1].header.Get("Authorization"))
	}
	if calls[1].header.Get("Cookie") != "SID=abc123" {
		t.Errorf("Cookie = %q", calls[1].header.Get("Cookie"))
	}
}

func TestLoginFailureIsReported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("Fails."))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, Username: "admin", Password: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Torrents(nil)
	if err == nil || !strings.Contains(err.Error(), "login failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestBearerClientNeverCallsLogin(t *testing.T) {
	var path string
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		if r.URL.Path == loginPath {
			t.Error("login called for bearer client")
		}
		w.Write([]byte("[]"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Torrents(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "/api/v2/torrents/info") || auth != "Bearer key" {
		t.Errorf("path=%q auth=%q", path, auth)
	}
}

func TestTorrentFilesReturnsPerFileFields(t *testing.T) {
	var request *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request = r.Clone(r.Context())
		w.Write([]byte(`[{"index":0,"path":"Show/E01.mkv","size":100,"priority":1,"progress":1},` +
			`{"index":1,"name":"Show/E02.mkv","size":200,"priority":0}]`))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := client.TorrentFiles("abc123")
	if err != nil {
		t.Fatal(err)
	}
	if request.Method != http.MethodGet || request.URL.Path != "/api/v2/torrents/files" || request.URL.Query().Get("hash") != "abc123" {
		t.Errorf("request = %s %s?%s", request.Method, request.URL.Path, request.URL.RawQuery)
	}
	want := []TorrentFile{
		{Index: 0, Path: "Show/E01.mkv", Size: 100, Priority: 1},
		{Index: 1, Path: "Show/E02.mkv", Size: 200, Priority: 0},
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("files = %+v want %+v", files, want)
	}
}

func TestTorrentFilesRejectsNonList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"nope":true}`))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.TorrentFiles("abc123"); err == nil || !strings.Contains(err.Error(), "invalid file list") {
		t.Errorf("err = %v", err)
	}
}

func TestSelectedSummaryCountsPriorityZeroAsUnselected(t *testing.T) {
	files := []TorrentFile{{Index: 0, Path: "a", Size: 1, Priority: 1}, {Index: 1, Path: "b", Size: 1, Priority: 0}, {Index: 2, Path: "c", Size: 1, Priority: 6}}
	got := SelectedSummary(files)
	if got["selected"] != 2 || got["total"] != 3 {
		t.Errorf("summary = %v", got)
	}
}

func TestExportTorrentWritesBytesAndEncodesHash(t *testing.T) {
	var request *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request = r.Clone(r.Context())
		w.Write([]byte("d4:infod4:name4:teste"))
	}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "nested", "dir", "release.torrent")
	if err := client.ExportTorrent("abc123", destination); err != nil {
		t.Fatal(err)
	}
	if request.URL.Path != "/api/v2/torrents/export" || request.URL.Query().Get("hash") != "abc123" {
		t.Errorf("request = %s?%s", request.URL.Path, request.URL.RawQuery)
	}
	raw, err := os.ReadFile(destination)
	if err != nil || string(raw) != "d4:infod4:name4:teste" {
		t.Errorf("bytes = %q err=%v", raw, err)
	}

	torrentHash := "ab/cd&ef g"
	if err := client.ExportTorrent(torrentHash, filepath.Join(t.TempDir(), "release.torrent")); err != nil {
		t.Fatal(err)
	}
	wantQuery := url.Values{"hash": {torrentHash}}.Encode()
	if request.URL.RawQuery != wantQuery {
		t.Errorf("query = %q want %q", request.URL.RawQuery, wantQuery)
	}
	if strings.Contains(request.URL.String(), " ") {
		t.Errorf("url contains raw space: %q", request.URL.String())
	}
}

func TestExportTorrentRejectsEmptyResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "release.torrent")
	err = client.ExportTorrent("abc123", destination)
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Error("destination created on empty export")
	}
}

func TestAddTorrentUploadsMultipart(t *testing.T) {
	var path string
	var body []byte
	var contentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		contentType = r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		w.Write([]byte("Ok."))
	}))
	defer server.Close()
	torrent := filepath.Join(t.TempDir(), "release.torrent")
	if err := os.WriteFile(torrent, []byte("torrent-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	client, err := NewQBitClient(QBitConfig{BaseURL: server.URL, APIKey: "qbt_test_key"})
	if err != nil {
		t.Fatal(err)
	}
	savePath := "/downloads"
	if err := client.AddTorrent(torrent, &savePath); err != nil {
		t.Fatal(err)
	}
	if path != "/api/v2/torrents/add" {
		t.Errorf("path = %q", path)
	}
	if !strings.HasPrefix(contentType, "multipart/form-data; boundary=----media-curator-") {
		t.Errorf("content type = %q", contentType)
	}
	if !bytes.Contains(body, []byte("torrent-data")) || !bytes.Contains(body, []byte(`name="savepath"`)) || !bytes.Contains(body, []byte("/downloads")) {
		t.Errorf("body = %q", body)
	}
}

type scriptedResponse struct {
	status  int
	body    string
	headers map[string]string
	err     error
}

type scriptedDoer struct {
	responses []scriptedResponse
	calls     int
}

func (d *scriptedDoer) Do(req *http.Request) (*http.Response, error) {
	index := d.calls
	d.calls++
	if index >= len(d.responses) {
		return nil, errors.New("scripted doer exhausted")
	}
	out := d.responses[index]
	if out.err != nil {
		return nil, out.err
	}
	status := out.status
	if status == 0 {
		status = 200
	}
	header := http.Header{}
	for k, v := range out.headers {
		header.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(out.body)),
	}, nil
}

func scriptedClient(t *testing.T, config QBitConfig, responses ...scriptedResponse) (*QBitClient, *scriptedDoer) {
	t.Helper()
	config.BaseURL = "http://localhost:8080"
	client, err := NewQBitClient(config)
	if err != nil {
		t.Fatal(err)
	}
	doer := &scriptedDoer{responses: responses}
	client.doer = doer
	return client, doer
}

func TestCookie401ReloginsOnceThenSucceeds(t *testing.T) {
	client, doer := scriptedClient(t, QBitConfig{Username: "admin", Password: "pw"},
		scriptedResponse{body: "Ok."},
		scriptedResponse{status: 401, body: "denied"},
		scriptedResponse{body: "Ok."},
		scriptedResponse{body: "[]"},
	)
	torrents, err := client.Torrents(nil)
	if err != nil || len(torrents) != 0 {
		t.Fatalf("torrents = (%v, %v)", torrents, err)
	}
	if doer.calls != 4 {
		t.Errorf("calls = %d", doer.calls)
	}
}

func TestCookie401ReloginsOnlyOnce(t *testing.T) {
	client, doer := scriptedClient(t, QBitConfig{Username: "admin", Password: "pw"},
		scriptedResponse{body: "Ok."},
		scriptedResponse{status: 401, body: "denied"},
		scriptedResponse{body: "Ok."},
		scriptedResponse{status: 401, body: "denied"},
	)
	_, err := client.Torrents(nil)
	qbitErr, ok := err.(*QBitError)
	if !ok || qbitErr.Code == nil || *qbitErr.Code != 401 || !strings.Contains(qbitErr.Message, "HTTP 401") {
		t.Fatalf("err = %v", err)
	}
	if doer.calls != 4 {
		t.Errorf("calls = %d", doer.calls)
	}
}

func TestBearerOrNone401And403AreImmediate(t *testing.T) {
	for _, cfg := range []QBitConfig{{APIKey: "key"}, {}} {
		for _, code := range []int{401, 403} {
			client, doer := scriptedClient(t, cfg, scriptedResponse{status: code, body: "denied"})
			_, err := client.Torrents(nil)
			qbitErr, ok := err.(*QBitError)
			if !ok || qbitErr.Code == nil || *qbitErr.Code != code || !strings.Contains(qbitErr.Message, "HTTP 401") && !strings.Contains(qbitErr.Message, "HTTP 403") {
				t.Errorf("cfg=%+v code=%d err=%v", cfg, code, err)
			}
			if doer.calls != 1 {
				t.Errorf("calls = %d", doer.calls)
			}
		}
	}
}

func TestCookieReloginFailureSurfacesAsQBitError(t *testing.T) {
	client, doer := scriptedClient(t, QBitConfig{Username: "admin", Password: "pw"},
		scriptedResponse{status: 401, body: "denied"},
		scriptedResponse{status: 500, body: "login broken"},
	)
	client.loggedIn = true
	_, err := client.Torrents(nil)
	qbitErr, ok := err.(*QBitError)
	if !ok || qbitErr.Code == nil || *qbitErr.Code != 500 {
		t.Fatalf("err = %v", err)
	}
	if doer.calls != 2 {
		t.Errorf("calls = %d", doer.calls)
	}
}

func TestGet5xxIsRetried(t *testing.T) {
	client, doer := scriptedClient(t, QBitConfig{APIKey: "key"},
		scriptedResponse{status: 503, body: "busy"},
		scriptedResponse{body: "[]"},
	)
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	torrents, err := client.Torrents(nil)
	if err != nil || len(torrents) != 0 {
		t.Fatalf("torrents = (%v, %v)", torrents, err)
	}
	if doer.calls != 2 || len(sleeps) != 1 || sleeps[0] != 0.5 {
		t.Errorf("calls=%d sleeps=%v", doer.calls, sleeps)
	}
}

func TestAddTorrentPostIsNotRetried(t *testing.T) {
	torrent := filepath.Join(t.TempDir(), "release.torrent")
	if err := os.WriteFile(torrent, []byte("d4:info"), 0o644); err != nil {
		t.Fatal(err)
	}
	client, doer := scriptedClient(t, QBitConfig{APIKey: "key"},
		scriptedResponse{status: 500, body: "boom"},
	)
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	err := client.AddTorrent(torrent, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("err = %v", err)
	}
	if doer.calls != 1 || len(sleeps) != 0 {
		t.Errorf("calls=%d sleeps=%v", doer.calls, sleeps)
	}
}

func TestQBitContractGolden(t *testing.T) {
	statuses := []TorrentStatus{
		{
			Hash:         "abc123",
			Name:         "Release",
			State:        "uploading",
			Progress:     1.0,
			CompletionOn: 1766361600,
			ContentPath:  "<PATH>/downloads/Release",
			Size:         2048,
		},
		{
			Hash:         "def456",
			Name:         "Spare",
			State:        "downloading",
			Progress:     0.5,
			CompletionOn: 0,
			ContentPath:  "<PATH>/downloads/Spare",
			Size:         1024,
		},
	}
	payload := TorrentListPayload(statuses)
	var buf bytes.Buffer
	if err := output.Emit(&buf, payload); err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "qbittorrent_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(golden) {
		t.Fatalf("payload mismatch\n got: %s\nwant: %s", buf.String(), golden)
	}
}

func TestFilesPayloadShape(t *testing.T) {
	files := []TorrentFile{{Index: 0, Path: "a.mkv", Size: 5, Priority: 1}, {Index: 1, Path: "b.srt", Size: 2, Priority: 0}}
	payload := FilesPayload("abc123", files)
	var buf bytes.Buffer
	if err := output.Emit(&buf, payload); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["hash"] != "abc123" {
		t.Errorf("hash = %v", decoded["hash"])
	}
	summary := decoded["summary"].(map[string]any)
	if summary["selected"] != float64(1) || summary["total"] != float64(2) {
		t.Errorf("summary = %v", summary)
	}
	if !strings.Contains(buf.String(), "\"index\": 0") || strings.Index(buf.String(), "\"index\"") > strings.Index(buf.String(), "\"priority\"") {
		t.Errorf("file field order wrong: %s", buf.String())
	}
}
