package notion

import "github.com/markmybytes/media-curator/internal/output"

// SetStatusProperties mirrors the properties dict of notion set-status.
func SetStatusProperties(status string) output.Object {
	return output.Obj("Status", Select(status))
}

// SetStatusDryRunPayload mirrors the notion set-status --dry-run payload.
func SetStatusDryRunPayload(pageID, status string) output.Object {
	return output.Obj(
		"dry_run", true,
		"page_id", pageID,
		"planned", output.Obj("properties", SetStatusProperties(status)),
	)
}

// SetStatusPayload mirrors the notion set-status success payload.
func SetStatusPayload(pageID, status string, updated any) output.Object {
	return output.Obj("page_id", pageID, "status", status, "updated", updated)
}

// RowCreateProperties mirrors the properties dict of notion row-create:
// Name, Destination, Status (Todo), then optional Season, Release Year, TMDB ID.
func RowCreateProperties(title, destination string, season, year, tmdbID *int64) output.Object {
	properties := output.Obj(
		"Name", map[string]any{"title": []any{map[string]any{"text": map[string]any{"content": title}}}},
		"Destination", Select(destination),
		"Status", Select("Todo"),
	)
	if season != nil {
		properties.Set("Season", Number(*season))
	}
	if year != nil {
		properties.Set("Release Year", Number(*year))
	}
	if tmdbID != nil {
		properties.Set("TMDB ID", Number(*tmdbID))
	}
	return properties
}

// RowCreateDryRunPayload mirrors the notion row-create --dry-run payload.
func RowCreateDryRunPayload(properties output.Object) output.Object {
	return output.Obj("dry_run", true, "planned", output.Obj("properties", properties))
}

// RowCreatePayload mirrors the notion row-create success payload.
func RowCreatePayload(pageID, pageURL any) output.Object {
	return output.Obj("page_id", pageID, "url", pageURL)
}
