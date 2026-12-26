package httpobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"

	"github.com/DADAFSAF/water/internal/source"
)

var _ source.MemberReader = (*Reader)(nil)

// ReadMembers obtains the relation history and point values in one source snapshot.
func (r *Reader) ReadMembers(ctx context.Context, q source.MemberQuery) (source.MemberSnapshot, error) {
	if !r.memberSums {
		return source.MemberSnapshot{}, source.ErrObservationUnsupported
	}
	args := url.Values{
		"view": {"members"}, "project_id": {q.Project}, "dataset": {q.Dataset}, "contract": {q.Contract},
		"group_id": {q.Group}, "measure": {q.Measure}, "unit": {q.Unit},
		"membership_at_us": {strconv.FormatInt(q.At, 10)}, "sample_at_us": {strconv.FormatInt(q.ValueAt, 10)}, "as_of_us": {strconv.FormatInt(q.Cutoff, 10)},
	}
	if q.GroupKey != nil {
		args.Del("group_id")
		key, _ := json.Marshal(q.GroupKey)
		args.Set("group_key", string(key))
	}
	for _, k := range q.MemberKeys {
		args.Add("member_keys", k)
	}
	for _, k := range q.GroupKeys {
		args.Add("group_keys", k)
	}
	for _, step := range q.Path {
		args.Add("direction", step)
	}
	var wire struct {
		Path     []string `json:"relationship_path"`
		Project  string   `json:"project_id"`
		Dataset  string   `json:"dataset"`
		Contract string   `json:"contract"`
		source.MemberSnapshot
	}
	if err := r.readJSON(ctx, args, &wire); err != nil {
		return source.MemberSnapshot{}, err
	}
	if !slices.Equal(wire.MemberKeys, q.MemberKeys) || !slices.Equal(wire.GroupKeys, q.GroupKeys) || !slices.Equal(wire.GroupKey, q.GroupKey) {
		return source.MemberSnapshot{}, errors.New("member identity mismatch")
	}
	if !slices.Equal(wire.Path, q.Path) || wire.Project != q.Project || wire.Dataset != q.Dataset || wire.Contract != q.Contract || wire.Group != q.Group ||
		wire.Measure != q.Measure || wire.Unit != q.Unit || wire.At == nil || *wire.At != q.At || wire.ValueAt == nil || *wire.ValueAt != q.ValueAt ||
		wire.Cutoff == nil || *wire.Cutoff != q.Cutoff {
		return source.MemberSnapshot{}, errors.New("member snapshot scope mismatch")
	}
	return wire.MemberSnapshot, nil
}
