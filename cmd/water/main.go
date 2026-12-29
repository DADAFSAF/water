// Command water sends typed operations to Water and preserves response JSON.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

const usage = `water contract | catalog PROJECT [BEFORE] [--limit N] | model {show|import|preview|publish} PROJECT CODE_OR_ID
water model capabilities PROJECT | model published-capabilities PROJECT PUBLICATION
water diagnose PROJECT PUBLICATION DATASET < observation.json
water model preview-observations PROJECT CODE DATASET
water model history PROJECT DEFINITION [BEFORE] [--request-id ID] | model inspect PROJECT DEFINITION PUBLICATION
water model rollback PROJECT DEFINITION
water endpoints {preview|import} PROJECT MODULE FROM_US [TO_US] < openapi.yaml
water template {generate|preview} PROJECT
water query [--mode timeline|member-sum|property-history] | query --mode elapsed PROJECT PUBLICATION
water query --mode current-elapsed PROJECT DEFINITION
water query --mode {snapshot|observations|published-count|published-member-sum|analysis} PROJECT PUBLICATION DATASET
water query --mode {count|details|current-observations|sql-results} PROJECT DEFINITION DATASET
water analyze PROJECT DEFINITION DATASET | run {start KEY|show ID|cancel ID}
Requests with JSON bodies read stdin. See doc/external/clients.md`

func main() {
	if len(os.Args) == 1 || os.Args[1] == "--help" {
		fmt.Println(usage)
		return
	}
	err := execute(os.Args[1:], os.Getenv("WATER_BASE_URL"), os.Getenv("WATER_TOKEN"), os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func endpoint(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("invalid WATER_BASE_URL")
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && (!local || u.Scheme != "http") {
		return "", errors.New("use HTTPS or loopback HTTP")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func execute(args []string, base, token string, in io.Reader, out, diagnostic io.Writer) error {
	if len(args) > 0 && args[0] == "diagnose" {
		return diagnose(args[1:], base, token, in, out, diagnostic)
	}
	return executeOperation(args, base, token, in, out, diagnostic)
}

func executeOperation(args []string, base, token string, in io.Reader, out, diagnostic io.Writer) error {
	key, args, err := taskKey(args)
	if err != nil {
		return err
	}
	args, in, err = importInput(args, in)
	if err != nil {
		return err
	}
	op, path, err := resolve(args)
	if err != nil {
		return err
	}
	req, err := request(base, op, path)
	if err != nil {
		return err
	}
	if path != "/openapi.json" {
		if token == "" {
			return errors.New("missing WATER_TOKEN")
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Prefer", "respond-async")
		req.Header.Set("Idempotency-Key", key)
	}
	return dispatch(op, req, in, out, diagnostic)
}

func dispatch(op operation, req *http.Request, in io.Reader, out, diagnostic io.Writer) error {
	if op.input {
		if err := attachJSON(req, in); err != nil {
			return err
		}
	}
	return send(op, req, out, diagnostic)
}

func attachJSON(req *http.Request, in io.Reader) error {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(data) > limit || !jsoncheck.Unambiguous(data) || bytes.TrimSpace(data)[0] != '{' {
		return errors.New("expected UTF-8 JSON object on stdin up to 1 MiB")
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/json")
	return nil
}

func send(op operation, req *http.Request, out, diagnostic io.Writer) error {
	client := http.Client{Timeout: budget.Client, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("request to Water failed")
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = fmt.Fprintf(diagnostic, "HTTP %d request_id=%s\n", res.StatusCode, res.Header.Get("X-Request-ID"))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode >= 400 {
			_, _ = io.Copy(diagnostic, io.LimitReader(res.Body, 4096))
		}
		return errors.New("request rejected by Water")
	}
	return writeResponse(op, req, res, out)
}

func writeResponse(op operation, req *http.Request, res *http.Response, out io.Writer) error {
	if res.StatusCode != op.success {
		return fmt.Errorf("expected HTTP %d from Water", op.success)
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return errors.New("expected JSON response")
	}
	if req.Header.Get("Prefer") == "respond-async" {
		return writeRunReceipt(out, res)
	}
	if strings.HasPrefix(op.path, "/v1/runs/") {
		id := req.URL.Path
		if req.Method == http.MethodPost {
			id = strings.TrimSuffix(req.URL.Path, "/cancel")
		}
		return writeRunStatus(out, res, path.Base(id))
	}
	return writeDocument(out, res.Body, op.response)
}

func writeDocument(out io.Writer, body io.Reader, contract []fields) error {
	// A broken upstream connection must not leave a partial document on stdout.
	const limit = 64 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return fmt.Errorf("read Water response: %w", err)
	}
	if len(data) > limit {
		return errors.New("response from Water exceeds 64 MiB")
	}
	if !jsoncheck.Unambiguous(data) || bytes.TrimSpace(data)[0] != '{' {
		return errors.New("expected one JSON object from Water")
	}
	if err := validateDocument(data, contract); err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

var runID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// Validate the small receipt before exposing any bytes to a polling script.
func writeRunReceipt(out io.Writer, res *http.Response) error {
	if res.StatusCode != http.StatusAccepted {
		return errors.New("expected HTTP 202 for an asynchronous run")
	}
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read run receipt: %w", err)
	}
	receipt := runFields(data)
	var id string
	if len(data) > limit || len(receipt) != 1 || json.Unmarshal(receipt["run_id"], &id) != nil || !runID.MatchString(id) {
		return errors.New("invalid Water run receipt")
	}
	_, err = out.Write(data)
	return err
}

func taskKey(args []string) (string, []string, error) {
	if len(args) < 2 || args[0] != "run" || args[1] != "start" {
		return "", args, nil
	}
	invalid := errors.New("run start requires one visible ASCII idempotency key")
	if len(args) != 3 || len(args[2]) == 0 || len(args[2]) > 256 {
		return "", nil, invalid
	}
	for _, r := range args[2] {
		if r < 33 || r > 126 || r == ',' {
			return "", nil, invalid
		}
	}
	return args[2], args[:2], nil
}

func request(base string, op operation, path string) (*http.Request, error) {
	root, err := endpoint(base)
	if err != nil {
		return nil, err
	}
	return http.NewRequest(op.method, root+path, nil)
}
