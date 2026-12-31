package jellyfin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestItemFromMap(t *testing.T) {
	item, err := JellyfinItemFromMap(map[string]any{
		"Id":                "item-1",
		"Name":              "Episode",
		"Type":              "Episode",
		"Path":              "/library/Show/Season 02/Show - S02E03.mkv",
		"ParentIndexNumber": int64(2),
		"IndexNumber":       int64(3),
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.ID != "item-1" || item.Name != "Episode" || item.ItemType != "Episode" {
		t.Errorf("item = %+v", item)
	}
	if item.Season == nil || *item.Season != 2 || item.Episode == nil || *item.Episode != 3 {
		t.Errorf("season/episode = %v/%v", item.Season, item.Episode)
	}
	if item.Path == nil || *item.Path == "" {
		t.Errorf("path = %v", item.Path)
	}

	noPath, err := JellyfinItemFromMap(map[string]any{
		"Id":                "item-2",
		"ParentIndexNumber": 2.0,
		"IndexNumber":       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if noPath.Path != nil || noPath.Season != nil || noPath.Episode != nil {
		t.Errorf("defaults wrong: %+v", noPath)
	}
	if noPath.Name != "" || noPath.ItemType != "" {
		t.Errorf("name/type defaults = %q %q", noPath.Name, noPath.ItemType)
	}
	if _, err := JellyfinItemFromMap(map[string]any{}); err == nil {
		t.Error("missing Id accepted")
	}
}

func TestRefreshPostsWithToken(t *testing.T) {
	var method, path, token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		token = r.Header.Get("X-Emby-Token")
	}))
	defer server.Close()
	client := NewJellyfinClient(JellyfinConfig{BaseURL: server.URL, APIKey: "secret"})
	if err := client.RefreshLibrary(); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/Library/Refresh" || token != "secret" {
		t.Errorf("request = %s %s token=%q", method, path, token)
	}
}

func TestEpisodesQueryAndParse(t *testing.T) {
	var rawURL string
	var accept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawURL = r.URL.String()
		accept = r.Header.Get("Accept")
		body, _ := json.Marshal(map[string]any{
			"Items": []any{
				map[string]any{
					"Id":                "item-1",
					"Name":              "Episode",
					"Type":              "Episode",
					"ParentIndexNumber": 0,
					"IndexNumber":       2,
				},
			},
		})
		w.Write(body)
	}))
	defer server.Close()
	client := NewJellyfinClient(JellyfinConfig{BaseURL: server.URL, APIKey: "secret", UserID: "user-1"})
	items, err := client.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rawURL, "IncludeItemTypes=Episode") || !strings.Contains(rawURL, "UserId=user-1") || !strings.Contains(rawURL, "ParentIndexNumber") {
		t.Errorf("url = %q", rawURL)
	}
	if accept != "application/json" {
		t.Errorf("accept = %q", accept)
	}
	if len(items) != 1 || items[0].Season == nil || *items[0].Season != 0 || items[0].Episode == nil || *items[0].Episode != 2 {
		t.Errorf("items = %+v", items)
	}
}

func TestItemsRecursiveFlagAndFields(t *testing.T) {
	var rawURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawURL = r.URL.String()
		w.Write([]byte(`{"Items":[]}`))
	}))
	defer server.Close()
	client := NewJellyfinClient(JellyfinConfig{BaseURL: server.URL + "/", APIKey: "secret", Timeout: time.Second})
	recursive := false
	if _, err := client.Items(ItemsOptions{ItemType: "Movie", Recursive: &recursive, Fields: []string{"Path", "ProviderIds"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rawURL, "Recursive=false") || !strings.Contains(rawURL, "IncludeItemTypes=Movie") || !strings.Contains(rawURL, "Fields=Path%2CProviderIds") {
		t.Errorf("url = %q", rawURL)
	}
}

func TestHTTPErrorRaises(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		io.WriteString(w, "bad token")
	}))
	defer server.Close()
	client := NewJellyfinClient(JellyfinConfig{BaseURL: server.URL, APIKey: "wrong"})
	err := client.RefreshLibrary()
	jellyfinErr, ok := err.(*JellyfinError)
	if !ok || !strings.Contains(jellyfinErr.Message, "HTTP 401") || !strings.Contains(jellyfinErr.Message, "bad token") {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalidItemList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Items":"nope"}`))
	}))
	defer server.Close()
	client := NewJellyfinClient(JellyfinConfig{BaseURL: server.URL, APIKey: "secret"})
	if _, err := client.Items(ItemsOptions{}); err == nil || !strings.Contains(err.Error(), "invalid item list") {
		t.Errorf("err = %v", err)
	}
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	}))
	defer badJSON.Close()
	badClient := NewJellyfinClient(JellyfinConfig{BaseURL: badJSON.URL, APIKey: "secret"})
	if _, err := badClient.Items(ItemsOptions{}); err == nil {
		t.Error("bad JSON accepted")
	}
}
