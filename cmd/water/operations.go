package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/doc/external"
)

type operation struct {
	response     []fields
	method, path string
	input        bool
	success      int
}

var commands = map[string]string{
	"model capabilities": "checkSourceCapabilities", "model published-capabilities": "readPublishedCapabilities",
	"model history": "listDefinitionReleases", "model inspect": "inspectDefinitionRelease", "model rollback": "rollbackDefinition",
	"endpoints preview": "importEndpoints", "endpoints import": "importEndpoints",
	"template generate": "generatePGTemplate", "template preview": "previewPGTemplate",
	"contract": "getContract", "catalog": "listElapsedPublications",
	"model show": "readProjectDraft", "model import": "saveProjectDraft",
	"model preview": "previewElapsedDraft", "model publish": "publishProjectDraft",
	"model preview-observations":        "previewDraftObservations",
	"query --mode analysis":             "runPublishedAnalysis",
	"query --mode published-member-sum": "readPublishedMemberSum",
	"query --mode property-history":     "inspectPropertyHistory",
	"query --mode member-sum":           "sumMembers",
	"query":                             "queryObservations", "query --mode timeline": "timeline",
	"query --mode current-elapsed": "readCurrentElapsed",
	"query --mode elapsed":         "readPublishedElapsed", "query --mode snapshot": "readPublishedSnapshot",
	"query --mode current-observations": "readCurrentObservations",
	"query --mode observations":         "readPublishedObservations",
	"query --mode count":                "readCurrentCount",
	"query --mode sql-results":          "readPGTemplateResult",
	"query --mode details":              "readCurrentStatisticsDetails",
	"query --mode published-count":      "readPublishedCount",
	"analyze":                           "compareBusinessDayCounts",
	"run start":                         "runEvolution", "run show": "getEvolutionRun", "run cancel": "cancelEvolutionRun",
}

// Resolve the HTTP verb, body requirement and path from the same contract as waterd.
func lookup(id string) (operation, error) {
	var doc struct {
		Paths      map[string]map[string]json.RawMessage
		Components struct{ Schemas map[string]json.RawMessage }
	}
	if err := json.Unmarshal([]byte(external.Contract()), &doc); err != nil {
		return operation{}, err
	}
	for path, item := range doc.Paths {
		for method, raw := range item {
			var info struct {
				OperationID string
				RequestBody json.RawMessage
				Responses   map[string]json.RawMessage
			}
			if method != "parameters" && json.Unmarshal(raw, &info) == nil && info.OperationID == id {
				status, err := successStatus(id, info.Responses)
				if err != nil {
					return operation{}, err
				}
				response, err := responseContract(id, info.Responses[strconv.Itoa(status)], doc.Components.Schemas)
				return operation{response: response, method: strings.ToUpper(method), path: path, input: len(info.RequestBody) > 0, success: status}, err
			}
		}
	}
	return operation{}, errors.New("missing operation in embedded contract")
}

func resolve(args []string) (operation, string, error) {
	for n := min(3, len(args)); n > 0; n-- {
		id, ok := commands[strings.Join(args[:n], " ")]
		if !ok {
			continue
		}
		op, err := lookup(id)
		if err != nil {
			return op, "", err
		}
		path, err := commandPath(id, op.path, args[n:])
		return op, path, err
	}
	return operation{}, "", errors.New(usage)
}

func bindPath(pattern string, args []string) (string, error) {
	parts := strings.Split(pattern, "/")
	for i, s := range parts {
		if !strings.HasPrefix(s, "{") {
			continue
		}
		if len(args) == 0 || args[0] == "" || args[0] == "." || args[0] == ".." || strings.ContainsAny(args[0], "/\\") {
			return "", errors.New("invalid or missing " + s)
		}
		parts[i] = url.PathEscape(args[0])
		args = args[1:]
	}
	if len(args) > 0 {
		return "", errors.New("unexpected arguments")
	}
	return strings.Join(parts, "/"), nil
}

func commandPath(id, pattern string, args []string) (string, error) {
	if (id == "getEvolutionRun" || id == "cancelEvolutionRun") && (len(args) != 1 || !runID.MatchString(args[0])) {
		return "", errors.New("invalid run ID")
	}
	if id == "listElapsedPublications" {
		return catalogPath(pattern, args)
	}
	if id != "listDefinitionReleases" {
		return bindPath(pattern, args)
	}
	return historyPath(pattern, args)
}

func historyPath(pattern string, args []string) (string, error) {
	params := url.Values{}
	if len(args) >= 4 && args[len(args)-2] == "--request-id" {
		id := args[len(args)-1]
		if strings.TrimSpace(id) == "" || len(id) > 128 {
			return "", errors.New("invalid publication request ID")
		}
		params.Set("request_id", id)
		args = args[:len(args)-2]
	}
	if len(args) == 3 {
		if args[2] == "" || args[2] == "--request-id" {
			return "", errors.New("empty publication cursor")
		}
		params.Set("before", args[2])
		args = args[:2]
	}
	path, err := bindPath(pattern, args)
	if err != nil || len(params) == 0 {
		return path, err
	}
	return path + "?" + params.Encode(), nil
}

// catalogPath keeps pagination explicit so a caller can replay one page at a time.
func catalogPath(pattern string, args []string) (string, error) {
	params := url.Values{}
	if len(args) >= 3 && args[len(args)-2] == "--limit" {
		limit, err := strconv.Atoi(args[len(args)-1])
		if err != nil || limit < 1 || limit > 100 {
			return "", errors.New("catalog limit must be between 1 and 100")
		}
		params.Set("limit", strconv.Itoa(limit))
		args = args[:len(args)-2]
	}
	if len(args) == 2 {
		if args[1] == "" || args[1] == "--limit" {
			return "", errors.New("missing publication cursor or page size")
		}
		params.Set("before", args[1])
		args = args[:1]
	}
	path, err := bindPath(pattern, args)
	if err != nil || len(params) == 0 {
		return path, err
	}
	return path + "?" + params.Encode(), nil
}

func successStatus(id string, responses map[string]json.RawMessage) (int, error) {
	status := 0
	for code := range responses {
		if len(code) != 3 || code[0] != '2' {
			continue
		}
		n, err := strconv.Atoi(code)
		if err != nil {
			return 0, errors.New("invalid success status in contract")
		}
		// Only run start negotiates async delivery. A synchronous 200 is not a receipt.
		if id == "runEvolution" && n != 202 {
			continue
		}
		if status != 0 {
			return 0, errors.New("ambiguous success status in contract")
		}
		status = n
	}
	if status == 0 {
		return 0, errors.New("missing success status in contract")
	}
	return status, nil
}
