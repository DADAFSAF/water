package task

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"runtime/debug"
	"slices"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Provenance identifies the evidence, rules and implementation behind a successful replay.
type Provenance struct {
	DataVersion      string `json:"data_version"`
	RuleVersion      string `json:"rule_version"`
	AlgorithmVersion string `json:"algorithm_version"`
	InputDigest      string `json:"input_digest"`
	ResultDigest     string `json:"result_digest"`
}

// replayDigest hashes ordered, JSON-safe values without exposing the original content.
func replayDigest(value any) (string, error) {

	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// linkedYi never identifies a local replacement as a published module.
func linkedYi() string {

	if build, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range build.Deps {
			if dep.Path == "github.com/DADAFSAF/yi" && dep.Replace == nil && dep.Version != "" && dep.Sum != "" {
				return dep.Version + "#" + dep.Sum
			}
		}
	}
	return "unknown"
}

// Source binds the resolved definition to the authorized publication scope.
type Source struct {
	// Standalone separates the default HTTP task owner from the trusted history scope.
	Standalone  bool
	History     *History
	Scope       string
	Publication string
	Definition  semantic.Definition
}

// provenance hashes every distinct visible revision, including superseded and retracted ones.
func provenance(src Source, seen map[revisionKey]Change, out Result) (*Provenance, error) {
	visible := make([]Change, 0, len(seen))
	for _, c := range seen {
		visible = append(visible, c)
	}
	slices.SortFunc(visible, func(a, b Change) int {
		if a.ID != b.ID {
			return cmp.Compare(a.ID, b.ID)
		}
		return cmp.Compare(a.Revision, b.Revision)
	})
	evidence := []any{src.Scope, out.Object, out.Axis, visible}
	if src.History != nil {
		evidence = append(evidence, src.History.BindingDigest)
	}
	if out.Coverage != nil {
		evidence = append(evidence, out.Coverage)
	}
	data, err := replayDigest(evidence)
	if err != nil {
		return nil, err
	}
	rule, err := replayDigest([]any{"water/visible-revision/v1", src.Publication, src.Definition})
	if err != nil {
		return nil, err
	}
	input, err := replayDigest([]any{data, rule, out.Initial, out.Start, out.End, out.Cutoff})
	if err != nil {
		return nil, err
	}
	out.Provenance = nil
	result, err := replayDigest(out)
	if err != nil {
		return nil, err
	}
	return &Provenance{DataVersion: data, RuleVersion: rule, InputDigest: input, ResultDigest: result,
		AlgorithmVersion: "water/evolution/v1;yi@" + linkedYi()}, nil
}
