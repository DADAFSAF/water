package postgres

import (
	"context"
	"encoding/json"

	"github.com/DADAFSAF/water/internal/source"
)

// readCount selects progress and statistics in the same statement snapshot.
func (r countReader) readCount(ctx context.Context, q source.AggregateQuery, statement string, filters []any) (countResult, source.Coverage, error) {
	var result countResult
	var raw []byte
	unknown := source.Coverage{Reason: "window_coverage_unavailable"}
	args := append([]any{q.Project, q.StartUS, q.EndUS, q.AsOfUS}, filters...)
	if r.progress == "" {
		err := r.db.QueryRowContext(ctx, statement, args...).Scan(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &result)
		}
		return result, unknown, err
	}
	progress := r.progressSQL()
	var data []byte
	err := r.db.QueryRowContext(ctx, "SELECT ("+statement+"), ("+progress+")", args...).Scan(&raw, &data)
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	if err != nil || len(data) == 0 {
		return result, unknown, err
	}
	var evidence source.WindowProgress
	if err := json.Unmarshal(data, &evidence); err != nil {
		return result, unknown, err
	}
	coverage, err := evidence.Coverage(q.EndUS)
	return result, coverage, err
}

func (r countReader) progressSQL() string {
	return `SELECT jsonb_build_object('watermark_us',watermark_us,'required_partitions',required_partitions,'ready_partitions',ready_partitions)
 FROM ` + quote(r.schema) + "." + quote(r.progress) + `
 WHERE project_id=$1 AND window_start_us=$2 AND window_end_us=$3 AND available_at_us<=$4
 ORDER BY available_at_us DESC FETCH FIRST 1 ROW WITH TIES`
}
