package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type diagnosticBinding struct {
	Binding string `json:"binding_id"`
	Digest  string `json:"binding_digest"`
	Dataset string `json:"dataset"`
}

type sourceDecision struct {
	diagnosticBinding
	Operations map[string]struct {
		Supported bool   `json:"supported"`
		Code      string `json:"code"`
	} `json:"operations"`
}

type diagnosticSession struct {
	base, token string
	diagnostic  io.Writer
}

func diagnose(args []string, base, token string, in io.Reader, out, diagnostic io.Writer) error {
	if len(args) != 3 || token == "" {
		return errors.New("require WATER_TOKEN and diagnose PROJECT PUBLICATION DATASET")
	}
	if err := probeCatalog(base, diagnostic); err != nil {
		return err
	}
	session := diagnosticSession{base, token, diagnostic}
	bound, err := session.probeBinding(args)
	if err != nil {
		return err
	}
	return session.probeObservation(bound, args, in, out)
}

// Expose only the HTTP status and request ID, never source data or error bodies.
func (s diagnosticSession) read(cmd []string, in io.Reader, out io.Writer) error {
	var details bytes.Buffer
	err := executeOperation(cmd, s.base, s.token, in, out, &details)
	line, _, _ := strings.Cut(details.String(), "\n")
	if line != "" {
		_, _ = fmt.Fprintln(s.diagnostic, line)
	}
	return err
}

func probeCatalog(base string, diagnostic io.Writer) error {
	req, err := request(base, operation{method: http.MethodGet}, "/readyz")
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("catalog readiness request failed")
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = fmt.Fprintf(diagnostic, "catalog HTTP %d request_id=%s\n", res.StatusCode, res.Header.Get("X-Request-ID"))
	if res.StatusCode != http.StatusOK || res.Header.Get("X-Request-ID") == "" {
		return errors.New("water catalog is not ready or response is unconfirmed")
	}
	return nil
}

func (s diagnosticSession) probeBinding(args []string) (diagnosticBinding, error) {
	var res struct {
		Project     string           `json:"project_id"`
		Publication string           `json:"publication_id"`
		Items       []sourceDecision `json:"items"`
	}
	var data bytes.Buffer
	payload, err := json.Marshal(map[string][]string{"datasets": {args[2]}})
	if err != nil {
		return diagnosticBinding{}, err
	}
	cmd := []string{"model", "published-capabilities", args[0], args[1]}
	if err := s.read(cmd, bytes.NewReader(payload), &data); err != nil {
		return diagnosticBinding{}, fmt.Errorf("capability check: %w", err)
	}
	if json.Unmarshal(data.Bytes(), &res) != nil || res.Project != args[0] || res.Publication != args[1] || len(res.Items) != 1 {
		return diagnosticBinding{}, errors.New("capability response does not match project or publication")
	}
	row := res.Items[0]
	if row.Dataset != args[2] || row.Binding == "" || row.Digest == "" {
		return diagnosticBinding{}, errors.New("capability binding mismatch")
	}
	if decision := row.Operations["observations"]; !decision.Supported {
		return diagnosticBinding{}, fmt.Errorf("observation unavailable: %q", decision.Code)
	}
	return row.diagnosticBinding, nil
}

func (s diagnosticSession) probeObservation(bound diagnosticBinding, args []string, in io.Reader, out io.Writer) error {
	var result struct {
		diagnosticBinding
		Publication string `json:"publication_id"`
		Page        struct {
			Object   string `json:"object_id"`
			Coverage struct {
				Complete *bool `json:"complete"`
			} `json:"coverage"`
		} `json:"page"`
	}
	var data, input bytes.Buffer
	cmd := append([]string{"query", "--mode", "observations"}, args...)
	if err := s.read(cmd, io.TeeReader(in, &input), &data); err != nil {
		return fmt.Errorf("observation read: %w", err)
	}
	var request struct {
		Object string `json:"object_id"`
	}
	if json.Unmarshal(input.Bytes(), &request) != nil || json.Unmarshal(data.Bytes(), &result) != nil || result.Publication != args[1] || result.diagnosticBinding != bound || result.Page.Coverage.Complete == nil || result.Page.Object == "" || result.Page.Object != request.Object {
		return errors.New("observation evidence missing or binding mismatch")
	}
	return json.NewEncoder(out).Encode(map[string]any{"catalog_ready": true, "observation_read": true, "coverage_complete": *result.Page.Coverage.Complete, "publication_id": result.Publication, "binding_id": bound.Binding, "dataset": bound.Dataset})
}
