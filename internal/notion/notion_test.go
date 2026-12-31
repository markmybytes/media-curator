package notion

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
)

type recordedRequest struct {
	Method  string
	Path    string
	Query   string
	Headers http.Header
	Body    []byte
}

func newTestClient(t *testing.T, handler http.HandlerFunc) (*NotionClient, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewNotionClient(NotionConfig{Token: "secret"})
	client.baseURL = server.URL
	return client, server
}

func recordAll(server *httptest.Server) *[]recordedRequest {
	var mutex sync.Mutex
	records := []recordedRequest{}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mutex.Lock()
		records = append(records, recordedRequest{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
			Body:    body,
		})
		mutex.Unlock()
	})
	return &records
}

func TestGetPageSendsVersionAndToken(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/pages/page-1" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Notion-Version") != DefaultAPIVersion {
			t.Errorf("Notion-Version = %q", r.Header.Get("Notion-Version"))
		}
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("content headers = %v", r.Header)
		}
		w.Write([]byte(`{"object":"page","id":"page-1"}`))
	})
	page, err := client.GetPage("page-1")
	if err != nil {
		t.Fatal(err)
	}
	if page["id"] != "page-1" {
		t.Errorf("page = %v", page)
	}
}

func TestUpdatePageProperties(t *testing.T) {
	var method string
	var body map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Write([]byte(`{"object":"page","id":"page-1"}`))
	})
	_, err := client.UpdatePageProperties("page-1", map[string]any{
		"Status":         Status("Done"),
		"blocked_reason": RichText(""),
	})
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPatch {
		t.Errorf("method = %s", method)
	}
	props := body["properties"].(map[string]any)
	status := props["Status"].(map[string]any)["status"].(map[string]any)["name"]
	if status != "Done" {
		t.Errorf("status = %v", status)
	}
}

func TestQueryDataSource(t *testing.T) {
	var rawURL string
	var body map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		rawURL = r.URL.String()
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Write([]byte(`{"object":"list","results":[]}`))
	})
	if _, err := client.QueryDataSource("source-1", QueryOptions{PageSize: 25}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(rawURL, "/v1/data_sources/source-1/query") {
		t.Errorf("url = %s", rawURL)
	}
	if body["page_size"] != float64(25) {
		t.Errorf("page_size = %v", body["page_size"])
	}
}

func TestQueryDataSourceFilterProperties(t *testing.T) {
	var request *http.Request
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		request = r.Clone(r.Context())
		w.Write([]byte(`{"object":"list","results":[]}`))
	})
	_, err := client.QueryDataSource("source-1", QueryOptions{
		PropertyNames: ReadProperties,
		Filter:        ListFilter("Done", "電影"),
		StartCursor:   ptr("cursor-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	values := request.URL.Query()["filter_properties"]
	if !reflect.DeepEqual(values, ReadProperties) {
		t.Errorf("filter_properties = %v", values)
	}
}

func ptr(s string) *string { return &s }

func TestRateLimitErrorIncludesRetryAfter(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "12")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"code":"rate_limited"}`))
	})
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	_, err := client.GetPage("page-1")
	notionErr, ok := err.(*NotionError)
	if !ok {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(notionErr.Message, "retry after 12s") || notionErr.Code == nil || *notionErr.Code != 429 {
		t.Errorf("error = %+v code=%v", notionErr, notionErr.Code)
	}
	if calls != 4 {
		t.Errorf("calls = %d", calls)
	}
	want := []float64{12, 12, 12}
	if !reflect.DeepEqual(sleeps, want) {
		t.Errorf("sleeps = %v want %v", sleeps, want)
	}
}

func TestRichTextKeepsEmptyValueAsOneItem(t *testing.T) {
	got, _ := output.Marshal(RichText(""))
	want, _ := output.Marshal(map[string]any{"rich_text": []any{map[string]any{"text": map[string]any{"content": ""}}}})
	if !bytes.Equal(got, want) {
		t.Errorf("RichText = %s want %s", got, want)
	}
}

func TestCreatePagePostsDataSourceParent(t *testing.T) {
	var request *http.Request
	var body map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		request = r.Clone(r.Context())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Write([]byte(`{"object":"page","id":"page-new"}`))
	})
	page, err := client.CreatePage("source-1", map[string]any{"Status": Status("Downloading")})
	if err != nil {
		t.Fatal(err)
	}
	if request.URL.String() != request.URL.Scheme {
		_ = request
	}
	if request.Method != http.MethodPost || !strings.HasSuffix(request.URL.Path, "/v1/pages") {
		t.Errorf("request = %s %s", request.Method, request.URL.Path)
	}
	parent := body["parent"].(map[string]any)
	if parent["type"] != "data_source_id" || parent["data_source_id"] != "source-1" {
		t.Errorf("parent = %v", parent)
	}
	props := body["properties"].(map[string]any)
	if props["Status"].(map[string]any)["status"].(map[string]any)["name"] != "Downloading" {
		t.Errorf("properties = %v", props)
	}
	if page["id"] != "page-new" {
		t.Errorf("page = %v", page)
	}
}

func TestCreatePageRetries5xx(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(500)
			w.Write([]byte("boom"))
			return
		}
		w.Write([]byte(`{"object":"page","id":"page-new"}`))
	})
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	page, err := client.CreatePage("source-1", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if page["id"] != "page-new" || calls != 2 || len(sleeps) != 1 || sleeps[0] != 0.5 {
		t.Errorf("page=%v calls=%d sleeps=%v", page, calls, sleeps)
	}
}

func TestNotionRestCallsRetry429WithRetryAfter(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(429)
			w.Write([]byte("slow down"))
			return
		}
		w.Write([]byte(`{"id":"page-1"}`))
	})
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	if _, err := client.UpdatePageProperties("page-1", map[string]any{"Status": Status("Done")}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(sleeps) != 1 || sleeps[0] != 2.0 {
		t.Errorf("calls=%d sleeps=%v", calls, sleeps)
	}
}

func TestRetryMatrix(t *testing.T) {
	cases := []struct {
		name   string
		first  int
		method func(*NotionClient) (map[string]any, error)
	}{
		{"query503", 503, func(c *NotionClient) (map[string]any, error) {
			return c.QueryDataSource("source-1", QueryOptions{})
		}},
		{"get503", 503, func(c *NotionClient) (map[string]any, error) {
			return c.GetPage("page-1")
		}},
		{"patch502", 502, func(c *NotionClient) (map[string]any, error) {
			return c.UpdatePageProperties("page-1", map[string]any{"Status": Status("done")})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(tc.first)
					w.Write([]byte("busy"))
					return
				}
				if r.URL.Path == "/v1/pages/page-1" {
					w.Write([]byte(`{"object":"page","id":"page-1"}`))
				} else {
					w.Write([]byte(`{"object":"list","results":[]}`))
				}
			})
			var sleeps []float64
			client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
			if _, err := tc.method(client); err != nil {
				t.Fatal(err)
			}
			if calls != 2 || len(sleeps) != 1 || sleeps[0] != 0.5 {
				t.Errorf("calls=%d sleeps=%v", calls, sleeps)
			}
		})
	}
}

func Test404NotRetried(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(404)
		w.Write([]byte("missing"))
	})
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	_, err := client.GetPage("page-1")
	notionErr, ok := err.(*NotionError)
	if !ok || notionErr.Code == nil || *notionErr.Code != 404 || !strings.Contains(notionErr.Message, "HTTP 404") {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 || len(sleeps) != 0 {
		t.Errorf("calls=%d sleeps=%v", calls, sleeps)
	}
}

func Test429HonorsRetryAfterAndRetries(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{"object":"page","id":"page-1"}`))
	})
	var sleeps []float64
	client.sleep = func(d time.Duration) { sleeps = append(sleeps, d.Seconds()) }
	page, err := client.GetPage("page-1")
	if err != nil || page["id"] != "page-1" {
		t.Fatalf("page=%v err=%v", page, err)
	}
	if len(sleeps) != 1 || sleeps[0] != 3.0 {
		t.Errorf("sleeps = %v", sleeps)
	}
}

func TestErrorsNeverContainTokenAndEmptyNonObject(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte("bad"))
	})
	client.Config.Token = "secret-token"
	_, err := client.GetPage("page-1")
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("err = %v", err)
	}

	emptyClient, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	})
	page, err := emptyClient.GetPage("page-1")
	if err != nil || len(page) != 0 {
		t.Errorf("empty response = (%v, %v)", page, err)
	}

	arrayClient, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	})
	if _, err := arrayClient.GetPage("page-1"); err == nil || !strings.Contains(err.Error(), "non-object") {
		t.Errorf("non-object err = %v", err)
	}
}

func TestListFilter(t *testing.T) {
	if got := ListFilter("", ""); got != nil {
		t.Errorf("empty filter = %v", got)
	}
	single, _ := output.Marshal(ListFilter("", "自訂選項"))
	wantSingle, _ := output.Marshal(map[string]any{"property": "Destination", "select": map[string]any{"equals": "自訂選項"}})
	if !bytes.Equal(single, wantSingle) {
		t.Errorf("single filter = %s", single)
	}
	both, _ := output.Marshal(ListFilter("Done", "電影"))
	wantBoth, _ := output.Marshal(map[string]any{"and": []any{
		map[string]any{"property": "Status", "select": map[string]any{"equals": "Done"}},
		map[string]any{"property": "Destination", "select": map[string]any{"equals": "電影"}},
	}})
	if !bytes.Equal(both, wantBoth) {
		t.Errorf("both filter = %s", both)
	}
}

type queryCall struct {
	PageSize    int     `json:"page_size"`
	Filter      any     `json:"filter"`
	StartCursor *string `json:"start_cursor"`
	HasFilter   bool
}

func listServer(t *testing.T, responses []string) (*NotionClient, *[]queryCall) {
	t.Helper()
	calls := []queryCall{}
	callIndex := 0
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		call := queryCall{HasFilter: body["filter"] != nil, Filter: body["filter"]}
		if v, ok := body["page_size"].(float64); ok {
			call.PageSize = int(v)
		}
		if v, ok := body["start_cursor"].(string); ok {
			call.StartCursor = &v
		}
		calls = append(calls, call)
		index := callIndex
		if index >= len(responses) {
			index = len(responses) - 1
		}
		callIndex++
		w.Write([]byte(responses[index]))
	})
	return client, &calls
}

func fixturePageJSON(id, status, title string) string {
	return `{"id":"` + id + `","properties":{` +
		`"Name":{"title":[{"plain_text":"` + title + `"}]},` +
		`"Destination":{"select":{"name":"劇集"}},` +
		`"Season":{"number":1},` +
		`"Release Year":{"number":2026},` +
		`"Status":{"select":{"name":"` + status + `"}},` +
		`"TMDB ID":{"number":123},` +
		`"Notes":{"rich_text":[{"plain_text":"note"}]}}}`
}

func TestNotionListPayloadGolden(t *testing.T) {
	response := `{"results":[` + fixturePageJSON("page-1", "Downloading", "Show") + `],"has_more":false,"next_cursor":null}`
	client, _ := listServer(t, []string{response})
	limit := 5
	payload, err := client.ListRows("data-source-1", ListFilter("", ""), &limit)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := output.Emit(&buf, payload); err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "notion_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(golden) {
		t.Fatalf("payload mismatch\n got: %s\nwant: %s", buf.String(), golden)
	}
}

func TestNotionListFiltersRowsAndPagination(t *testing.T) {
	client, calls := listServer(t, []string{
		`{"results":[{"id":"page-1"}],"has_more":false}`,
	})
	limit := 5
	payload, err := client.ListRows("data-source-1", ListFilter("Done", "電影"), &limit)
	if err != nil {
		t.Fatal(err)
	}
	rows := payload[0].Value.([]any)
	if len(rows) != 1 || rows[0].(output.Object)[0].Value != "page-1" {
		t.Errorf("rows = %v", rows)
	}
	if len(*calls) != 1 || (*calls)[0].PageSize != 5 {
		t.Errorf("calls = %+v", *calls)
	}
	filter, _ := output.Marshal((*calls)[0].Filter)
	want, _ := output.Marshal(map[string]any{"and": []any{
		map[string]any{"property": "Status", "select": map[string]any{"equals": "Done"}},
		map[string]any{"property": "Destination", "select": map[string]any{"equals": "電影"}},
	}})
	if !bytes.Equal(filter, want) {
		t.Errorf("filter = %s", filter)
	}
}

func TestNotionListWithoutFilters(t *testing.T) {
	client, calls := listServer(t, []string{`{"results":[],"has_more":false}`})
	payload, err := client.ListRows("data-source-1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rows := payload[0].Value.([]any); len(rows) != 0 {
		t.Errorf("rows = %v", rows)
	}
	if len(*calls) != 1 || (*calls)[0].HasFilter || (*calls)[0].PageSize != 100 {
		t.Errorf("calls = %+v", *calls)
	}
}

func TestNotionListPaginatesWithLimit(t *testing.T) {
	client, calls := listServer(t, []string{
		`{"results":[{"id":"page-1"},{"id":"page-2"}],"has_more":true,"next_cursor":"cursor-2"}`,
		`{"results":[{"id":"page-3"},{"id":"page-4"}],"has_more":false,"next_cursor":null}`,
	})
	limit := 3
	payload, err := client.ListRows("data-source-1", nil, &limit)
	if err != nil {
		t.Fatal(err)
	}
	rows := payload[0].Value.([]any)
	ids := []any{}
	for _, row := range rows {
		ids = append(ids, row.(output.Object)[0].Value)
	}
	if !reflect.DeepEqual(ids, []any{"page-1", "page-2", "page-3"}) {
		t.Errorf("ids = %v", ids)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls = %+v", *calls)
	}
	if (*calls)[0].StartCursor != nil || (*calls)[0].PageSize != 3 {
		t.Errorf("call 0 = %+v", (*calls)[0])
	}
	if (*calls)[1].StartCursor == nil || *(*calls)[1].StartCursor != "cursor-2" || (*calls)[1].PageSize != 1 {
		t.Errorf("call 1 = %+v", (*calls)[1])
	}
	if limited := payload[1].Value; limited != true {
		t.Errorf("limited = %v", limited)
	}
}

func TestNotionListDefaultFetchesAllPages(t *testing.T) {
	client, calls := listServer(t, []string{
		`{"results":[{"id":"page-1"},{"id":"page-2"}],"has_more":true,"next_cursor":"cursor-2"}`,
		`{"results":[{"id":"page-3"}],"has_more":false,"next_cursor":null}`,
	})
	payload, err := client.ListRows("data-source-1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := payload[0].Value.([]any)
	if len(rows) != 3 {
		t.Errorf("rows = %d", len(rows))
	}
	if limited := payload[1].Value; limited != false {
		t.Errorf("limited = %v", limited)
	}
	if len(*calls) != 2 || (*calls)[0].PageSize != 100 || (*calls)[1].PageSize != 100 {
		t.Errorf("calls = %+v", *calls)
	}
}

func TestNotionListLimitedWhenLimitStopsPagination(t *testing.T) {
	client, calls := listServer(t, []string{
		`{"results":[{"id":"page-1"},{"id":"page-2"}],"has_more":true,"next_cursor":"cursor-2"}`,
	})
	limit := 2
	payload, err := client.ListRows("data-source-1", nil, &limit)
	if err != nil {
		t.Fatal(err)
	}
	if rows := payload[0].Value.([]any); len(rows) != 2 {
		t.Errorf("rows = %d", len(rows))
	}
	if limited := payload[1].Value; limited != true {
		t.Errorf("limited = %v", limited)
	}
	if len(*calls) != 1 {
		t.Errorf("calls = %d", len(*calls))
	}
}

func TestNotionListNotLimitedWhenSourceExhausted(t *testing.T) {
	client, _ := listServer(t, []string{`{"results":[{"id":"page-1"}],"has_more":false}`})
	limit := 5
	payload, err := client.ListRows("data-source-1", nil, &limit)
	if err != nil {
		t.Fatal(err)
	}
	if rows := payload[0].Value.([]any); len(rows) != 1 {
		t.Errorf("rows = %d", len(rows))
	}
	if limited := payload[1].Value; limited != false {
		t.Errorf("limited = %v", limited)
	}
}

func TestNormalizePageHandlesMissingAndTypes(t *testing.T) {
	row := NormalizePage(map[string]any{})
	if v, _ := row.Get("page_id"); v != nil {
		t.Errorf("page_id = %v", v)
	}
	page := map[string]any{
		"id": "p1",
		"properties": map[string]any{
			"Season":       map[string]any{"number": int64(2)},
			"Release Year": map[string]any{"number": 2026.0},
			"Name":         map[string]any{"title": []any{map[string]any{"plain_text": "A"}, map[string]any{"plain_text": "B"}}},
			"Status":       map[string]any{"status": map[string]any{"name": "Done"}},
			"Destination":  map[string]any{"select": nil},
			"Notes":        map[string]any{"rich_text": []any{map[string]any{"plain_text": "note"}}},
			"TMDB ID":      map[string]any{"number": int64(123)},
		},
	}
	row = NormalizePage(page)
	if v, _ := row.Get("title"); v != "AB" {
		t.Errorf("title = %v", v)
	}
	if v, _ := row.Get("season"); v != int64(2) {
		t.Errorf("season = %v", v)
	}
	if v, _ := row.Get("status"); v != "Done" {
		t.Errorf("status = %v", v)
	}
	if v, _ := row.Get("destination"); v != nil {
		t.Errorf("destination = %v", v)
	}
}
