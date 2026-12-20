package semantic

import (
	"errors"
	"slices"
)

// PathRequired lists the eligible ordered directions for a related metric.
type PathRequired struct {
	Choices [][]string
}

// Error leaves the structured choices available to the caller.
func (e *PathRequired) Error() string { return "select a declared relationship path" }

// BindRelatedMetric resolves only paths supplied by the pinned binding.
// Pass the requested directions in m.Path and trusted candidates separately.
// BindMetric retains its original meaning for direct facts with no path.
func (o Ontology) BindRelatedMetric(m MetricRef, target string, candidates [][]string) (BoundMetric, error) {
	if m.Schema != o.ref {
		return BoundMetric{}, errors.New("invalid metric schema")
	}
	paths, err := o.eligiblePaths(m, target, candidates)
	if err != nil {
		return BoundMetric{}, err
	}
	if len(m.Path) == 0 {
		if len(paths) != 1 {
			return BoundMetric{}, &PathRequired{Choices: paths}
		}
		m.Path = paths[0]
	}
	for _, p := range paths {
		if slices.Equal(p, m.Path) {
			return o.BindMetric(m)
		}
	}
	return BoundMetric{}, errors.New("requested relationship path is not bound")
}

func (o Ontology) eligiblePaths(m MetricRef, target string, candidates [][]string) ([][]string, error) {
	if _, ok := o.types[target]; !ok || len(candidates) == 0 {
		return nil, errors.New("missing target type or relationship paths")
	}
	paths := make([][]string, 0, len(candidates))
	for _, path := range candidates {
		end, err := o.pathTarget(m.FactType, path)
		if err != nil {
			return nil, err
		}
		if len(path) == 0 || end != target {
			return nil, errors.New("relationship path does not reach target type")
		}
		paths = append(paths, slices.Clone(path))
	}
	slices.SortFunc(paths, slices.Compare[[]string])
	return slices.CompactFunc(paths, slices.Equal[[]string]), nil
}
