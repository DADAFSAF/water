package source

import (
	"errors"
	"slices"
	"strings"
)

// WindowProgress is source-reported evidence for one exact event-time window.
type WindowProgress struct {
	WatermarkUS *int64   `json:"watermark_us"`
	Required    []string `json:"required_partitions"`
	Ready       []string `json:"ready_partitions"`
}

// Coverage requires both a watermark at the exclusive end and all required partitions.
func (p WindowProgress) Coverage(endUS int64) (Coverage, error) {
	if len(p.Required) == 0 || p.Ready == nil || len(p.Required) > 1024 || len(p.Ready) > 1024 {
		return Coverage{}, errors.New("invalid window partition evidence")
	}
	present := make(map[string]bool, len(p.Ready))
	for _, name := range p.Ready {
		if strings.TrimSpace(name) == "" || present[name] {
			return Coverage{}, errors.New("invalid ready partition")
		}
		present[name] = true
	}
	var missing []string
	declared := make(map[string]bool, len(p.Required))
	for _, name := range p.Required {
		if strings.TrimSpace(name) == "" || declared[name] {
			return Coverage{}, errors.New("invalid required partition")
		}
		declared[name] = true
		if !present[name] {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	c := Coverage{MissingPartitions: missing}
	if p.WatermarkUS != nil {
		at := *p.WatermarkUS
		c.WatermarkUS = &at
	}
	complete := false
	switch {
	case len(missing) > 0:
		c.Reason = "required_partitions_missing"
	case c.WatermarkUS == nil:
		c.Reason = "watermark_unavailable"
	case *c.WatermarkUS < endUS:
		c.Reason = "watermark_before_window_end"
	default:
		complete = true
	}
	c.Complete = &complete
	return c, nil
}
