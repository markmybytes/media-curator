package notion

import (
	"strconv"

	"github.com/markmybytes/media-curator/internal/output"
)

// TorrentNameProperty is the Notion property ensured by sync (write-only).
const TorrentNameProperty = "Torrent Name"

// propertySpec maps a Notion property name to the snake_case row key.
type propertySpec struct {
	Name  string
	Field string
}

// propertyMap is the Python status.py _PROPERTY_MAP order.
var propertyMap = []propertySpec{
	{"Name", "title"},
	{"Destination", "destination"},
	{"Season", "season"},
	{"Release Year", "release_year"},
	{"Status", "status"},
	{"TMDB ID", "tmdb_id"},
	{"Notes", "notes"},
}

// ReadProperties is the ordered filter_properties list (NOTION_READ_PROPERTIES).
var ReadProperties = func() []string {
	names := make([]string, 0, len(propertyMap))
	for _, spec := range propertyMap {
		names = append(names, spec.Name)
	}
	return names
}()

func plainText(value any) string {
	items, ok := value.([]any)
	if !ok {
		return ""
	}
	out := ""
	for _, item := range items {
		dict, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := dict["plain_text"].(string); ok {
			out += text
		}
	}
	return out
}

func pyString(value any) string {
	switch t := value.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case bool:
		if t {
			return "True"
		}
		return "False"
	case nil:
		return "None"
	default:
		return output.Repr(value)
	}
}

func propertyValue(propAny any) any {
	prop, ok := propAny.(map[string]any)
	if !ok {
		return nil
	}
	for _, key := range []string{"title", "rich_text"} {
		if value, ok := prop[key]; ok {
			return plainText(value)
		}
	}
	for _, key := range []string{"select", "status"} {
		if value, ok := prop[key]; ok {
			dict, ok := value.(map[string]any)
			if !ok {
				return nil
			}
			name, exists := dict["name"]
			if !exists || name == nil {
				return nil
			}
			return pyString(name)
		}
	}
	if value, ok := prop["multi_select"]; ok {
		items, ok := value.([]any)
		if !ok {
			return []any{}
		}
		result := make([]any, 0, len(items))
		for _, item := range items {
			dict, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, exists := dict["name"]
			if !exists || name == nil {
				continue
			}
			result = append(result, pyString(name))
		}
		return result
	}
	if value, ok := prop["number"]; ok {
		switch value.(type) {
		case int64, int, float64:
			return value
		default:
			return nil
		}
	}
	if value, ok := prop["url"]; ok {
		if s, ok := value.(string); ok {
			return s
		}
		return nil
	}
	return nil
}

// NormalizePage flattens a Notion page into the snake_case row keys used by
// list output and the status report.
func NormalizePage(page map[string]any) output.Object {
	properties, ok := page["properties"].(map[string]any)
	if !ok {
		properties = map[string]any{}
	}
	var pageID any
	if id, ok := page["id"].(string); ok {
		pageID = id
	}
	row := output.Object{{Key: "page_id", Value: pageID}}
	for _, spec := range propertyMap {
		var prop any
		if properties != nil {
			prop = properties[spec.Name]
		}
		row = append(row, output.Field{Key: spec.Field, Value: propertyValue(prop)})
	}
	return row
}

// ListFilter builds the Notion filter from --status and --destination values.
func ListFilter(status, destination string) any {
	conditions := []any{}
	if status != "" {
		conditions = append(conditions, map[string]any{
			"property": "Status",
			"select":   map[string]any{"equals": status},
		})
	}
	if destination != "" {
		conditions = append(conditions, map[string]any{
			"property": "Destination",
			"select":   map[string]any{"equals": destination},
		})
	}
	if len(conditions) == 0 {
		return nil
	}
	if len(conditions) == 1 {
		return conditions[0]
	}
	return map[string]any{"and": conditions}
}

func truthy(value any) bool {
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
	case []any:
		return len(t) > 0
	default:
		return true
	}
}

// ListRows mirrors CLI notion list: it queries the data source page by page
// with filter_properties, normalizes rows and returns {"rows", "limited"}.
// limit nil fetches all pages; limit stops early and reports limited when the
// source had more rows or pages.
func (c *NotionClient) ListRows(dataSourceID string, filter any, limit *int) (output.Object, error) {
	rows := []output.Object{}
	var cursor *string
	limited := false
	for {
		pageSize := 100
		if limit != nil {
			remaining := *limit - len(rows)
			if remaining < 1 {
				remaining = 1
			}
			if remaining > 100 {
				remaining = 100
			}
			pageSize = remaining
		}
		response, err := c.QueryDataSource(dataSourceID, QueryOptions{
			Filter:        filter,
			StartCursor:   cursor,
			PageSize:      pageSize,
			PropertyNames: ReadProperties,
		})
		if err != nil {
			return nil, err
		}
		if results, ok := response["results"].([]any); ok {
			for _, pageAny := range results {
				page, ok := pageAny.(map[string]any)
				if !ok {
					continue
				}
				rows = append(rows, NormalizePage(page))
			}
		}
		hasMore := truthy(response["has_more"])
		cursor = nil
		if next, ok := response["next_cursor"].(string); ok && next != "" {
			cursor = &next
		}
		if limit != nil && len(rows) >= *limit {
			if len(rows) > *limit || hasMore {
				limited = true
			}
			rows = rows[:*limit]
			break
		}
		if !hasMore || cursor == nil {
			break
		}
	}
	rowValues := make([]any, len(rows))
	for i, row := range rows {
		rowValues[i] = row
	}
	return output.Obj("rows", rowValues, "limited", limited), nil
}
