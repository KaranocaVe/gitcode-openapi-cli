package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
	"github.com/rest-sh/restish/cli"
	"github.com/rest-sh/restish/openapi"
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
	normal, metadata, err := normalize(spec)
	if err != nil {
		return nil, 0, "", err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(normal))
	origin, _ := url.Parse(catalog.APIOrigin)
	// A synthetic local location disables remote specification discovery.
	location := url.URL{Path: "/__gitcode_openapi__.json"}
	api, err := openapi.New().Load(*origin, location, &http.Response{
		Body: io.NopCloser(bytes.NewReader(normal)),
	})
	if err != nil {
		return nil, 0, "", err
	}
	result := catalog.Catalog{Source: catalog.SourceURL, Digest: digest}
	for _, op := range api.Operations {
		path, ok := strings.CutPrefix(op.URITemplate, catalog.APIOrigin)
		if !ok {
			return nil, 0, "", fmt.Errorf("Restish resolved an unexpected URL for %s", op.Name)
		}
		key := op.Method + " " + path
		entry, ok := metadata[key]
		if !ok || op.Name != entry.Name {
			return nil, 0, "", fmt.Errorf("Restish returned an unexpected operation %s (%s)", key, op.Name)
		}
		if err := validateRestishFlags(op); err != nil {
			return nil, 0, "", fmt.Errorf("%s: %w", key, err)
		}
		delete(metadata, key)
		entry.Path, entry.Method = path, op.Method
		entry.Short, entry.Long = op.Short, withoutGeneratedExample(op.Long)
		entry.Deprecated = op.Deprecated != ""
		entry.BodyMediaType = op.BodyMediaType
		entry.PathParams = catalogParams(op.PathParams)
		entry.QueryParams = catalogParams(op.QueryParams)
		entry.HeaderParams = catalogParams(op.HeaderParams)
		slices.SortFunc(entry.PathParams, func(a, b catalog.Param) int {
			return strings.Index(path, "{"+a.Name+"}") - strings.Index(path, "{"+b.Name+"}")
		})
		result.Commands = append(result.Commands, entry)
	}
	if len(metadata) != 0 {
		return nil, 0, "", fmt.Errorf("Restish omitted %d operations", len(metadata))
	}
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

func normalize(spec object) ([]byte, map[string]catalog.Operation, error) {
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
	metadata := make(map[string]catalog.Operation)
	names := make(map[string]string)
	for path, raw := range paths {
		if strings.HasPrefix(path, "x-") {
			continue
		}
		match := apiPath.FindStringSubmatch(path)
		item, ok := raw.(object)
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
			op[openapi.ExtName] = name
			entry.Version, entry.Name = match[1], name
			metadata[strings.ToUpper(method)+" "+path] = entry
		}
	}
	if len(metadata) == 0 {
		return nil, nil, errors.New("OpenAPI document has no operations")
	}
	data, err := json.Marshal(spec)
	return data, metadata, err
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
		// All media types are retained in the catalog. Give Restish a single,
		// deterministic media type to use when generating request help.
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
	}

	responses, ok := op["responses"].(object)
	if !ok || len(responses) == 0 {
		op["responses"] = object{"default": object{"description": "Undocumented response"}}
		return result, nil
	}
	codes := 0
	for status, raw := range responses {
		if strings.HasPrefix(status, "x-") {
			continue
		}
		if status != "default" && !statusCode.MatchString(status) {
			return result, fmt.Errorf("invalid response status %q", status)
		}
		codes++
		response, err := referencedObject(spec, raw)
		if err != nil || response == nil {
			return result, fmt.Errorf("invalid response object for %s", status)
		}
		if description, ok := response["description"].(string); !ok || description == "" {
			response["description"] = "HTTP " + status
		}
	}
	if codes == 0 {
		responses["default"] = object{"description": "Undocumented response"}
	}
	return result, nil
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
			// OpenAPI defaults query arrays to form+explode. Restish's scalar
			// form serializer includes the key, so keep scalars in simple form.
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
			required = append(required, (cli.Param{Name: name}).OptionName())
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

func withoutGeneratedExample(help string) string {
	before, after, found := strings.Cut(help, "\n## Input Example\n")
	if !found {
		return help
	}
	if next := strings.Index(after, "\n## Request Schema"); next >= 0 {
		return before + after[next:]
	}
	return before
}

func validateRestishFlags(op cli.Operation) error {
	seen := map[string]bool{}
	for _, p := range append(slices.Clone(op.QueryParams), op.HeaderParams...) {
		name := p.OptionName()
		if name == "" || seen[name] || catalog.ReservedFlag(name) {
			return fmt.Errorf("conflicting flag %q", name)
		}
		switch p.Type {
		case "string", "integer", "number", "boolean", "array[string]", "array[integer]", "array[boolean]", "array[number]":
		default:
			return fmt.Errorf("unsupported schema %s for flag %q", p.Type, name)
		}
		seen[name] = true
	}
	return nil
}

func catalogParams(input []*cli.Param) []catalog.Param {
	output := make([]catalog.Param, 0, len(input))
	for _, p := range input {
		output = append(output, catalog.Param{
			Name: p.Name, Option: p.OptionName(), Type: p.Type, Description: p.Description,
			Explode: p.Style == cli.StyleForm && p.Explode,
		})
	}
	return output
}
