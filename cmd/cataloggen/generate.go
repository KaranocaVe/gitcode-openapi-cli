package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

type object = map[string]any

var (
	httpMethods   = []string{"delete", "get", "head", "options", "patch", "post", "put", "trace"}
	apiPath       = regexp.MustCompile(`^/api/(v[0-9]+)/([a-zA-Z0-9_./{}-]+)$`)
	templateParam = regexp.MustCompile(`\{([a-zA-Z0-9_-]+)\}`)
	nonName       = regexp.MustCompile(`[^a-z0-9]+`)
	statusCode    = regexp.MustCompile(`^[1-5]([0-9]{2}|XX)$`)
)

func generate(data []byte) ([]byte, int, string, error) {
	spec, err := decodeSpec(data)
	if err != nil {
		return nil, 0, "", err
	}
	normal, operations, err := normalize(spec)
	if err != nil {
		return nil, 0, "", err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(normal))
	result := catalog.Catalog{Source: catalog.SourceURL, Digest: digest, Commands: operations}
	slices.SortFunc(result.Commands, func(a, b catalog.Operation) int {
		return strings.Compare(a.Version+"/"+a.Name, b.Version+"/"+b.Name)
	})
	out, err := json.MarshalIndent(result, "", "  ")
	return append(out, '\n'), len(result.Commands), digest, err
}

func decodeSpec(data []byte) (object, error) {
	var spec object
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&spec); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected a single JSON OpenAPI document")
	}
	version, _ := spec["openapi"].(string)
	if !strings.HasPrefix(version, "3.") {
		return nil, fmt.Errorf("unsupported OpenAPI version %q", version)
	}
	return spec, nil
}

func normalize(spec object) ([]byte, []catalog.Operation, error) {
	if err := cleanExtensionsAndRefs(spec); err != nil {
		return nil, nil, err
	}
	spec["servers"] = []any{object{"url": catalog.APIOrigin}}
	spec["info"] = object{"title": "GitCode API", "version": "1"}
	delete(spec, "security")
	if components, ok := spec["components"].(object); ok {
		delete(components, "securitySchemes")
	}

	paths, ok := spec["paths"].(object)
	if !ok || len(paths) == 0 {
		return nil, nil, errors.New("OpenAPI document has no paths")
	}
	var operations []catalog.Operation
	names := make(map[string]string)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if strings.HasPrefix(path, "x-") {
			continue
		}
		match := apiPath.FindStringSubmatch(path)
		item, ok := paths[path].(object)
		if match == nil || !ok || strings.Contains(path, "//") || hasDotSegment(path) {
			return nil, nil, fmt.Errorf("invalid API path %q", path)
		}
		if _, ok := item["$ref"]; ok {
			return nil, nil, fmt.Errorf("path item references are unsupported: %s", path)
		}
		delete(item, "servers")
		inherited := item["parameters"]
		delete(item, "parameters")
		for _, method := range httpMethods {
			if _, ok := item[method]; !ok {
				continue
			}
			op, ok := item[method].(object)
			if !ok {
				return nil, nil, fmt.Errorf("%s %s is not an operation object", method, path)
			}
			name := commandName(method, match[2])
			id := match[1] + "/" + name
			if previous, duplicate := names[id]; duplicate {
				return nil, nil, fmt.Errorf("command %s maps to both %s and %s", id, previous, path)
			}
			names[id] = path
			entry, err := normalizeOperation(spec, op, inherited, path)
			if err != nil {
				return nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			op["operationId"] = name
			// Keep the published normalized document and digest compatible.
			op["x-cli-name"] = name
			entry.Version, entry.Name = match[1], name
			entry.Method, entry.Path = strings.ToUpper(method), path
			operations = append(operations, entry)
		}
	}
	if len(operations) == 0 {
		return nil, nil, errors.New("OpenAPI document has no operations")
	}
	data, err := json.Marshal(spec)
	return data, operations, err
}

func cleanExtensionsAndRefs(value any) error {
	switch v := value.(type) {
	case object:
		for key, item := range v {
			if strings.HasPrefix(strings.ToLower(key), "x-cli-") {
				delete(v, key)
				continue
			}
			if key == "$ref" || key == "$dynamicRef" {
				ref, ok := item.(string)
				if !ok || !strings.HasPrefix(ref, "#/") {
					return fmt.Errorf("external or malformed specification reference %q", item)
				}
			}
			if err := cleanExtensionsAndRefs(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := cleanExtensionsAndRefs(item); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeOperation(spec, op object, inherited any, path string) (catalog.Operation, error) {
	var result catalog.Operation
	delete(op, "servers")
	delete(op, "security")
	params, required, err := normalizeParameters(spec, path, inherited, op["parameters"])
	if err != nil {
		return result, err
	}
	op["parameters"] = params
	result.RequiredFlags = required

	body, err := referencedObject(spec, op["requestBody"])
	if err != nil {
		return result, err
	}
	if body != nil {
		result.BodyRequired, _ = body["required"].(bool)
		content, ok := body["content"].(object)
		if !ok || len(content) == 0 {
			return result, errors.New("request body has no media types")
		}
		for media := range content {
			result.MediaTypes = append(result.MediaTypes, media)
		}
		slices.Sort(result.MediaTypes)
		// Keep all media types in the catalog and use one deterministic default.
		chosen := result.MediaTypes[0]
		for _, preferred := range []string{"application/yaml", "application/json"} {
			if _, ok := content[preferred]; ok {
				chosen = preferred
			}
		}
		op["requestBody"] = object{
			"required": result.BodyRequired,
			"content":  object{chosen: content[chosen]},
		}
		result.BodyMediaType = chosen
	}

	if err := normalizeResponses(spec, op); err != nil {
		return result, err
	}
	result.Short, _ = op["summary"].(string)
	result.Deprecated, _ = op["deprecated"].(bool)
	result.Long, err = operationHelp(spec, op, params, path, &result)
	return result, err
}

func normalizeResponses(spec, op object) error {
	responses, ok := op["responses"].(object)
	if !ok || len(responses) == 0 {
		op["responses"] = object{"default": object{"description": "Undocumented response"}}
		return nil
	}
	codes := 0
	for _, status := range slices.Sorted(maps.Keys(responses)) {
		if strings.HasPrefix(status, "x-") {
			continue
		}
		if status != "default" && !statusCode.MatchString(status) {
			return fmt.Errorf("invalid response status %q", status)
		}
		codes++
		response, err := referencedObject(spec, responses[status])
		if err != nil || response == nil {
			return fmt.Errorf("invalid response object for %s", status)
		}
		if description, ok := response["description"].(string); !ok || description == "" {
			response["description"] = "HTTP " + status
		}
	}
	if codes == 0 {
		responses["default"] = object{"description": "Undocumented response"}
	}
	return nil
}

func normalizeParameters(spec object, path string, groups ...any) ([]any, []string, error) {
	params := make([]any, 0)
	index := make(map[string]int)
	for _, value := range groups {
		if value == nil {
			continue
		}
		group, ok := value.([]any)
		if !ok {
			return nil, nil, errors.New("parameters must be an array")
		}
		for _, raw := range group {
			param, err := referencedObject(spec, raw)
			if err != nil || param == nil {
				return nil, nil, errors.New("invalid OpenAPI parameter")
			}
			name, _ := param["name"].(string)
			where, _ := param["in"].(string)
			if name == "" {
				return nil, nil, errors.New("OpenAPI parameter name is empty")
			}
			if (where == "query" && strings.EqualFold(name, "access_token")) ||
				(where == "header" && strings.EqualFold(name, "Authorization")) {
				continue
			}
			switch where {
			case "path", "query", "header":
			default:
				return nil, nil, fmt.Errorf("unsupported parameter location %q for %q", where, name)
			}
			key := where + "/" + name
			if i, exists := index[key]; exists {
				params[i] = param
				continue
			}
			index[key] = len(params)
			params = append(params, param)
		}
	}
	var required []string
	for _, raw := range params {
		param := raw.(object)
		name := param["name"].(string)
		if param["in"] == "path" && !strings.Contains(path, "{"+name+"}") {
			return nil, nil, fmt.Errorf("path has no parameter %q", name)
		}
		if param["in"] == "query" {
			// Query arrays default to repeated values. Retain the original
			// normalized representation of scalar query parameters.
			schema, err := referencedObject(spec, param["schema"])
			if err != nil {
				return nil, nil, err
			}
			if schema["type"] == "array" {
				if param["style"] == nil {
					param["style"] = "form"
				}
				if param["style"] == "form" && param["explode"] == nil {
					param["explode"] = true
				}
			} else {
				param["style"] = "simple"
			}
		}
		isRequired, _ := param["required"].(bool)
		if param["in"] != "path" && isRequired {
			required = append(required, strcase.ToDelimited(name, '-'))
		}
	}
	for _, match := range templateParam.FindAllStringSubmatch(path, -1) {
		name := match[1]
		if _, ok := index["path/"+name]; !ok {
			params = append(params, object{
				"in": "path", "name": name, "required": true, "schema": object{"type": "string"},
			})
			index["path/"+name] = len(params) - 1
		}
	}
	if strings.ContainsAny(templateParam.ReplaceAllString(path, ""), "{}") {
		return nil, nil, errors.New("invalid path parameter braces")
	}
	slices.Sort(required)
	return params, required, nil
}

func referencedObject(spec object, value any) (object, error) {
	seen := make(map[string]bool)
	for value != nil {
		data, ok := value.(object)
		if !ok {
			return nil, errors.New("expected an OpenAPI object")
		}
		ref, ok := data["$ref"].(string)
		if !ok {
			return data, nil
		}
		if seen[ref] {
			return nil, fmt.Errorf("circular OpenAPI reference %s", ref)
		}
		seen[ref] = true
		value = spec
		for _, token := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			key := strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
			parent, _ := value.(object)
			value = parent[key]
			if value == nil {
				return nil, fmt.Errorf("unresolved OpenAPI reference %s", ref)
			}
		}
	}
	return nil, nil
}

func commandName(method, path string) string {
	repoResource := strings.TrimPrefix(path, "repos/{owner}/{repo}")
	if path != repoResource && (repoResource == "" || strings.HasPrefix(repoResource, "/")) {
		path = "repos" + repoResource
	}
	path = templateParam.ReplaceAllString(path, "by-${1}")
	return method + "-" + strings.Trim(nonName.ReplaceAllString(strings.ToLower(path), "-"), "-")
}

func hasDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}
