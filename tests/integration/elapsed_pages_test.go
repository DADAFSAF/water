//go:build integration

package integration

import "testing"

// The same snapshot may use either representation of an empty partition list.
func setRevisionPages(page map[string]any, id, cursor string, rows []map[string]any) {
	switch id {
	case "page-correct", "page-retract", "page-conflict", "page-watermark", "page-null":
	default:
		return
	}
	page["snapshot_ref"] = "snapshot-receipt"
	coverage := page["coverage"].(map[string]any)
	if cursor == "" {
		page["next_cursor"] = "continue"
		if id == "page-retract" {
			coverage["missing_partitions"] = []string{}
		}
		return
	}
	if id != "page-retract" {
		coverage["missing_partitions"] = []string{}
	}
	rows[0]["revision"] = 2
	rows[0]["occurred_at_us"] = 19
	rows[0]["available_at_us"] = 21
	switch id {
	case "page-retract":
		rows[0]["retracted"] = true
	case "page-conflict":
		page["items"] = append(rows, map[string]any{"record_id": "v1", "object_id": id, "revision": 1, "occurred_at_us": 16, "available_at_us": 18, "retracted": false})
	case "page-watermark":
		coverage["watermark_us"] = 0
	case "page-null":
		coverage["watermark_us"] = nil
	}
}

func checkRevisionPages(t *testing.T, id string, got, end map[string]any) {
	t.Helper()
	switch id {
	case "page-watermark", "page-null":
		assertAcceptedElapsedPage(t, got, end)
	case "page-correct", "page-retract", "page-conflict":
		page := end["page"].(map[string]any)
		items := page["items"].([]any)
		if end["pages_read"] != float64(2) || page["next_cursor"] != nil || len(items) < 2 ||
			items[0].(map[string]any)["revision"] != float64(1) || items[1].(map[string]any)["revision"] != float64(2) {
			t.Fatal(id, end)
		}
	}
}
