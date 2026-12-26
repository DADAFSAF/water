package main

import (
	"io"
	"strings"
	"testing"
)

func TestEndpointInput(t *testing.T) {
	raw := `openapi: 3.0.3
servers: [{url: "https://unused.invalid"}]
paths:
  /z:
    parameters: []
    delete:
      operationId: remove
      description: 删除记录
  /a:
    get:
      summary: 只读
`
	args, in, err := importInput(strings.Fields("endpoints preview P 12 0 50"), strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	op, path, err := resolve(args)
	if err != nil || op.method != "POST" || path != "/v1/projects/P/modules/12/endpoint-imports" {
		t.Fatal(path, err)
	}
	data, err := io.ReadAll(in)
	if err != nil || string(data) != `{"apply":false,"active_from_us":0,"active_to_us":50,"items":[{"name":"只读","description":"","method":"GET","path":"/a"},{"name":"remove","description":"删除记录","method":"DELETE","path":"/z"}]}` {
		t.Fatal(string(data), err)
	}
}

func TestRejectAmbiguousDocument(t *testing.T) {
	for _, paths := range []string{
		"{}",
		"{/a: {get: {}}, /a: {post: {}}}",
		"{/a: {get: {}, get: {}}}",
		"{'/a/{id}': {get: {}}, '/a/{name}': {get: {}}}",
		"{/a: {$ref: 'other.yaml'}}",
		"{/a: {bad: {}}}",
		"{/a: {get: {$ref: ''}}}",
		"{/a: {get: {$ref: null}}}",
		"{/a: {get: {<<: {$ref: other.yaml}}}}",
		"{/a: {get: {}}}\n---\n{}",
	} {
		if _, err := parseEndpoints(strings.NewReader("openapi: 3.1.0\npaths: " + paths)); err == nil {
			t.Fatal(paths)
		}
	}
}

func TestRejectMalformedOpenAPIVersion(t *testing.T) {
	for _, version := range []string{"3.", "3.bad", "3.0", "3.0.0.extra", "3.1.0junk"} {
		if _, err := parseEndpoints(strings.NewReader("openapi: " + version + "\npaths: {/a: {get: {}}}")); err == nil {
			t.Errorf("accepted %q", version)
		}
	}
}
