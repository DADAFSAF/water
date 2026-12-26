package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"gopkg.in/yaml.v3"
)

var openAPIVersion = regexp.MustCompile(`^3\.[0-9]+\.[0-9]+$`)

type apiDocument struct {
	OpenAPI string                          `yaml:"openapi"`
	Paths   map[string]map[string]yaml.Node `yaml:"paths"`
}

type importPayload struct {
	Apply bool                   `json:"apply"`
	From  int64                  `json:"active_from_us"`
	To    *int64                 `json:"active_to_us,omitempty"`
	Items []catalog.EndpointSpec `json:"items"`
}

func importInput(args []string, in io.Reader) ([]string, io.Reader, error) {
	if len(args) == 0 || args[0] != "endpoints" {
		return args, in, nil
	}
	if (len(args) != 5 && len(args) != 6) || (args[1] != "preview" && args[1] != "import") {
		return nil, nil, errors.New(usage)
	}
	from, err := strconv.ParseInt(args[4], 10, 64)
	if err != nil {
		return nil, nil, errors.New("invalid active_from_us")
	}
	payload := importPayload{Apply: args[1] == "import", From: from}
	if len(args) == 6 {
		to, err := strconv.ParseInt(args[5], 10, 64)
		if err != nil || to <= from {
			return nil, nil, errors.New("invalid active_to_us")
		}
		payload.To = &to
	}
	payload.Items, err = parseEndpoints(in)
	if err != nil {
		return nil, nil, err
	}
	data, err := json.Marshal(payload)
	return args[:4], bytes.NewReader(data), err
}

func parseEndpoints(in io.Reader) ([]catalog.EndpointSpec, error) {
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit {
		return nil, errors.New("cannot read OpenAPI document up to 8 MiB")
	}
	var doc apiDocument
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if dec.Decode(&doc) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || !openAPIVersion.MatchString(doc.OpenAPI) {
		return nil, errors.New("expected one OpenAPI 3 JSON or YAML document")
	}
	var items []catalog.EndpointSpec
	for _, path := range slices.Sorted(maps.Keys(doc.Paths)) {
		if strings.HasPrefix(path, "x-") {
			continue
		}
		entries := doc.Paths[path]
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			if strings.HasPrefix(key, "x-") || slices.Contains([]string{"parameters", "servers", "description", "summary"}, key) {
				continue
			}
			item, err := operationMetadata(path, key, entries[key])
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	return items, (catalog.EndpointBatch{Items: items}).Validate()
}

func operationMetadata(path, key string, node yaml.Node) (catalog.EndpointSpec, error) {
	var meta struct {
		ID          string    `yaml:"operationId"`
		Summary     string    `yaml:"summary"`
		Description string    `yaml:"description"`
		Ref         yaml.Node `yaml:"$ref"`
	}
	if key == "$ref" || node.Kind != yaml.MappingNode || node.Decode(&meta) != nil || meta.Ref.Kind != 0 {
		return catalog.EndpointSpec{}, errors.New("expected inline path and operation metadata")
	}
	method := strings.ToUpper(key)
	name := strings.TrimSpace(meta.Summary)
	if name == "" {
		name = strings.TrimSpace(meta.ID)
	}
	if name == "" {
		name = method + " " + path
	}
	return catalog.EndpointSpec{Method: method, Path: path, Name: name, Description: meta.Description}, nil
}
