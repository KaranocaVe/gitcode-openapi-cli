package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

func operationHelp(spec, op object, params []any, path string, entry *catalog.Operation) (string, error) {
	var description, arguments, options strings.Builder
	text, _ := op["description"].(string)
	description.WriteString(text)

	flags := make(map[string]bool)
	for _, raw := range params {
		param := raw.(object)
		name := param["name"].(string)
		option := strcase.ToDelimited(name, '-')
		desc, _ := param["description"].(string)
		schema, err := referencedObject(spec, param["schema"])
		if err != nil {
			return "", err
		}
		kind, err := paramType(spec, schema)
		if err != nil {
			return "", err
		}
		explode, _ := param["explode"].(bool)
		binding := catalog.Param{
			Name: name, Option: option, Description: desc, Type: kind,
			Explode: param["style"] == "form" && explode,
		}
		var builder *strings.Builder
		switch param["in"] {
		case "path":
			entry.PathParams = append(entry.PathParams, binding)
			builder = &arguments
		case "query":
			entry.QueryParams = append(entry.QueryParams, binding)
			builder = &options
		case "header":
			entry.HeaderParams = append(entry.HeaderParams, binding)
			builder = &options
		}
		if builder == &options {
			if option == "" || flags[option] || catalog.ReservedFlag(option) {
				return "", fmt.Errorf("conflicting flag %q", option)
			}
			flags[option] = true
			option = "--" + option
		}
		schemaText, err := describeSchema(spec, param["schema"], "  ", false)
		if err != nil {
			return "", err
		}
		if schema == nil {
			schemaText = "(" + kind + "): " + desc
		}
		fmt.Fprintf(builder, "  %s: %s\n", option, schemaText)
	}
	slices.SortFunc(entry.PathParams, func(a, b catalog.Param) int {
		return strings.Index(path, "{"+a.Name+"}") - strings.Index(path, "{"+b.Name+"}")
	})
	if arguments.Len() > 0 {
		fmt.Fprintf(&description, "\n## Argument Schema:\n```schema\n{\n%s}\n```\n", arguments.String())
	}
	if options.Len() > 0 {
		fmt.Fprintf(&description, "\n## Option Schema:\n```schema\n{\n%s}\n```\n", options.String())
	}
	if body, ok := op["requestBody"].(object); ok {
		content := body["content"].(object)
		media := entry.BodyMediaType
		mt, ok := content[media].(object)
		if !ok {
			return "", fmt.Errorf("invalid request body media type %q", media)
		}
		if mt["schema"] != nil {
			schemaText, err := describeSchema(spec, mt["schema"], "", false)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&description, "\n## Request Schema (%s)\n\n```schema\n%s\n```\n", media, schemaText)
		}
	}
	if err := writeResponses(&description, spec, op["responses"].(object)); err != nil {
		return "", err
	}
	return strings.Trim(description.String(), "\n") + "\n", nil
}

func paramType(spec, schema object) (string, error) {
	kind, _ := schema["type"].(string)
	if kind == "" {
		kind = "string"
	}
	if kind != "array" {
		if slices.Contains([]string{"boolean", "integer", "number", "string"}, kind) {
			return kind, nil
		}
		return "", fmt.Errorf("unsupported parameter type %q", kind)
	}
	items, err := referencedObject(spec, schema["items"])
	if err != nil {
		return "", err
	}
	itemType, _ := items["type"].(string)
	if !slices.Contains([]string{"boolean", "integer", "number", "string"}, itemType) {
		return "", fmt.Errorf("unsupported array parameter item type %q", itemType)
	}
	return "array[" + itemType + "]", nil
}

type responseGroup struct {
	codes             []string
	media, schemaText string
}

func writeResponses(help *strings.Builder, spec, responses object) error {
	groups := make([]responseGroup, 0)
	bySchema := make(map[string]int)
	for _, code := range slices.Sorted(maps.Keys(responses)) {
		if strings.HasPrefix(code, "x-") {
			continue
		}
		response, err := referencedObject(spec, responses[code])
		if err != nil {
			return err
		}
		content, _ := response["content"].(object)
		if len(content) == 0 {
			content = object{"": object{}}
		}
		for _, media := range slices.Sorted(maps.Keys(content)) {
			entry, ok := content[media].(object)
			if !ok {
				return fmt.Errorf("invalid response media type %q", media)
			}
			var schemaText string
			if entry["schema"] != nil {
				schemaText, err = describeSchema(spec, entry["schema"], "", true)
				if err != nil {
					return err
				}
			}
			key := media + "\n" + schemaText
			index, found := bySchema[key]
			if !found {
				index = len(groups)
				bySchema[key] = index
				groups = append(groups, responseGroup{media: media, schemaText: schemaText})
			}
			groups[index].codes = append(groups[index].codes, code)
		}
	}
	for _, group := range groups {
		heading := "Responses " + strings.Join(group.codes, "/")
		if len(group.codes) == 1 {
			heading = "Response " + group.codes[0]
		}
		if group.media != "" {
			heading += " (" + group.media + ")"
		}
		fmt.Fprintf(help, "\n## %s\n", heading)
		if len(group.codes) == 1 {
			response, err := referencedObject(spec, responses[group.codes[0]])
			if err != nil {
				return err
			}
			fmt.Fprintf(help, "\n%s\n", response["description"])
			if headers, ok := response["headers"].(object); ok && len(headers) > 0 {
				fmt.Fprintf(help, "\nHeaders: %s\n", strings.Join(slices.Sorted(maps.Keys(headers)), ", "))
			}
		} else if group.schemaText == "" {
			help.WriteString("\nResponse has no body\n")
		}
		if group.schemaText != "" {
			fmt.Fprintf(help, "\n```schema\n%s\n```\n", group.schemaText)
		}
	}
	return nil
}

func describeSchema(spec object, value any, indent string, response bool) (string, error) {
	var out strings.Builder
	render := schemaRenderer{spec: spec, response: response, references: make(map[string]bool)}
	err := render.write(&out, value, indent)
	return out.String(), err
}

type schemaRenderer struct {
	spec       object
	response   bool
	references map[string]bool
	nodes      int
}

func (r *schemaRenderer) write(out *strings.Builder, value any, indent string) error {
	r.nodes++
	if r.nodes > 8192 || len(indent) > 256 {
		return fmt.Errorf("schema help exceeds nesting or expansion limit")
	}
	schema, _ := value.(object)
	if ref, ok := schema["$ref"].(string); ok {
		if r.references[ref] {
			out.WriteString("<recursive ref>")
			return nil
		}
		r.references[ref] = true
		defer delete(r.references, ref)
	}
	schema, err := referencedObject(r.spec, value)
	if err != nil {
		return err
	}
	for _, name := range []string{"allOf", "oneOf", "anyOf"} {
		children, _ := schema[name].([]any)
		if len(children) != 0 {
			return r.writeAlternatives(out, name, children, indent)
		}
	}
	kind := helpType(schema)
	switch kind {
	case "array":
		if schema["items"] == nil {
			out.WriteString("[<any>]")
			return nil
		}
		fmt.Fprintf(out, "[\n%s  ", indent)
		if err := r.write(out, schema["items"], indent+"  "); err != nil {
			return err
		}
		fmt.Fprintf(out, "\n%s]", indent)
	case "object":
		return r.writeObject(out, schema, indent)
	case "":
		out.WriteString("<any>")
	default:
		writeScalar(out, kind, schema)
	}
	return nil
}

func helpType(schema object) string {
	if kind, ok := schema["type"].(string); ok {
		return kind
	}
	if types, ok := schema["type"].([]any); ok {
		for _, raw := range types {
			if kind, _ := raw.(string); kind != "" && kind != "null" {
				return kind
			}
		}
	}
	if schema["properties"] != nil || schema["additionalProperties"] != nil {
		return "object"
	}
	if schema["items"] != nil {
		return "array"
	}
	return ""
}

func (r *schemaRenderer) writeAlternatives(out *strings.Builder, name string, children []any, indent string) error {
	out.WriteString(name + "{\n")
	for _, child := range children {
		out.WriteString(indent + "  ")
		if err := r.write(out, child, indent+"  "); err != nil {
			return err
		}
		out.WriteByte('\n')
	}
	out.WriteString(indent + "}")
	return nil
}

func (r *schemaRenderer) writeObject(out *strings.Builder, schema object, indent string) error {
	properties, _ := schema["properties"].(object)
	required, _ := schema["required"].([]any)
	additional := schema["additionalProperties"]
	if len(properties) == 0 && additional == nil {
		out.WriteString("(object)")
		return nil
	}
	out.WriteString("{\n")
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		property, err := referencedObject(r.spec, properties[name])
		if err != nil {
			return err
		}
		if (!r.response && property["readOnly"] == true) || (r.response && property["writeOnly"] == true) {
			continue
		}
		label := name
		if slices.Contains(required, any(name)) {
			label += "*"
		}
		fmt.Fprintf(out, "%s  %s: ", indent, label)
		if err := r.write(out, properties[name], indent+"  "); err != nil {
			return err
		}
		out.WriteByte('\n')
	}
	switch value := additional.(type) {
	case object:
		fmt.Fprintf(out, "%s  <any>: ", indent)
		if err := r.write(out, value, indent+"  "); err != nil {
			return err
		}
		out.WriteByte('\n')
	case bool:
		if value {
			fmt.Fprintf(out, "%s  <any>: <any>\n", indent)
		}
	}
	out.WriteString(indent + "}")
	return nil
}

func writeScalar(out *strings.Builder, kind string, schema object) {
	fmt.Fprintf(out, "(%s", kind)
	if schema["nullable"] == true {
		out.WriteString(" nullable:true")
	}
	for _, bound := range []struct{ key, exclusive, label string }{
		{"minimum", "exclusiveMinimum", "Min"}, {"maximum", "exclusiveMaximum", "Max"},
	} {
		if value, ok := schema[bound.exclusive].(json.Number); ok {
			fmt.Fprintf(out, " exclusive%s:%s", bound.label, constraintNumber(value))
		} else if value := schema[bound.key]; value != nil {
			label := strings.ToLower(bound.label)
			if schema[bound.exclusive] == true {
				label = "exclusive" + bound.label
			}
			fmt.Fprintf(out, " %s:%s", label, constraintNumber(value))
		}
	}
	for _, tag := range []struct{ key, label string }{
		{"multipleOf", "multiple"}, {"default", "default"}, {"format", "format"},
		{"pattern", "pattern"}, {"minLength", "minLen"}, {"maxLength", "maxLen"},
	} {
		if value := schema[tag.key]; value != nil {
			data := fmt.Sprint(value)
			if tag.key == "default" {
				data = jsonValue(value)
			}
			fmt.Fprintf(out, " %s:%s", tag.label, data)
		}
	}
	if values, ok := schema["enum"].([]any); ok && len(values) > 0 {
		parts := make([]string, 0, len(values))
		for _, value := range values {
			parts = append(parts, jsonValue(value))
		}
		fmt.Fprintf(out, " enum:%s", strings.Join(parts, ","))
	}
	out.WriteByte(')')
	doc, _ := schema["title"].(string)
	if doc == "" {
		doc, _ = schema["description"].(string)
	}
	if doc != "" {
		out.WriteString(" " + doc)
	}
}

func constraintNumber(value any) string {
	if number, ok := value.(json.Number); ok {
		if parsed, err := number.Float64(); err == nil {
			return fmt.Sprintf("%g", parsed)
		}
	}
	return fmt.Sprint(value)
}

func jsonValue(value any) string {
	// All values here came from decoding valid JSON.
	data, _ := json.Marshal(value)
	return string(data)
}
