package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

const fixture = `{
  "openapi": "3.0.3",
  "info": {"title": "AtomGit", "version": "0.0.1"},
  "servers": [{"url": "https://api.atomgit.test"}],
  "paths": {
    "/api/v5/repos/{owner}/{repo}/issues": {
      "parameters": [{"name": "owner", "in": "path", "required": true, "schema": {"type": "string"}}],
      "get": {
        "operationId": "unstable-source-name",
        "x-cli-ignore": true,
        "parameters": [
          {"name": "access_token", "in": "query", "required": true, "schema": {"type": "string"}},
          {"name": "filter", "in": "query", "required": true, "schema": {"type": "string"}},
          {"name": "labels", "in": "query", "schema": {"type": "array", "items": {"type": "string"}}}
        ],
        "responses": {"200": {"description": ""}}
      },
      "post": {
        "summary": "Create issue",
        "servers": [{"url": "https://other.test"}],
        "requestBody": {"required": true, "content": {
          "application/json": {"schema": {"type": "object"}},
          "application/x-www-form-urlencoded": {"schema": {"type": "object"}}
        }}
      }
    },
    "/api/v8/repos/{owner}/{repo}/actions/runs/{run_id}": {
      "delete": {"responses": {"204": {"description": "Deleted"}}}
    }
  }
}`

func TestGenerateCompletenessAndDeterminism(t *testing.T) {
	a, n, sha, err := generate([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := generate([]byte("\n" + fixture + "\n"))
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("generation differs for equivalent JSON: %v", err)
	}
	if n != 3 || len(sha) != 64 {
		t.Fatalf("operations=%d SHA-256=%s", n, sha)
	}
	var result catalog.Catalog
	if err := json.Unmarshal(a, &result); err != nil {
		t.Fatal(err)
	}
	get, post, del := result.Commands[0], result.Commands[1], result.Commands[2]
	if get.Name != "get-repos-issues" || get.PathParams[0].Name != "owner" || get.PathParams[1].Name != "repo" {
		t.Fatalf("generated command or positional parameters differ: %+v", get)
	}
	if len(get.RequiredFlags) != 1 || get.RequiredFlags[0] != "filter" ||
		len(get.QueryParams) != 2 || !get.QueryParams[1].Explode {
		t.Fatalf("flag metadata differs: %+v", get)
	}
	if strings.Contains(string(a), "access_token") || strings.Contains(string(a), ".test") ||
		!strings.Contains(get.Long, "HTTP 200") {
		t.Fatalf("credential handling, origin pinning or response repair failed")
	}
	if !post.BodyRequired || post.BodyMediaType != "application/json" || len(post.MediaTypes) != 2 ||
		!strings.Contains(post.Long, "Undocumented response") {
		t.Fatalf("generated request body differs: %+v", post)
	}
	if del.Name != "delete-repos-actions-runs-by-run-id" || del.Version != "v8" {
		t.Fatalf("versioned name differs: %+v", del)
	}

	revised := strings.Replace(fixture, "Create issue", "Open a new issue", 1)
	_, _, revisedSHA, err := generate([]byte(revised))
	if err != nil || revisedSHA == sha {
		t.Fatalf("operation change did not change the digest: %v", err)
	}
}

func TestGenerateRejectsUnexpectedInput(t *testing.T) {
	for _, test := range []struct {
		name, input, message string
	}{
		{"external reference", strings.Replace(fixture, `"responses": {"200": {"description": ""}}`, `"responses": {"200": {"$ref": "https://example.test/schema.json"}}`, 1), "external"},
		{"unsafe path", strings.Replace(fixture, "/api/v5/repos/", "/api/v5/../repos/", 1), "invalid API path"},
		{"empty catalog", `{"openapi":"3.0.3","paths":{}}`, "no paths"},
		{"trailing JSON", fixture + "{}", "single JSON"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, _, err := generate([]byte(test.input))
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestGeneratePreservesReferencedSchemaHelp(t *testing.T) {
	const source = `{
	  "openapi": "3.0.3",
	  "components": {
	    "parameters": {
	      "Conditional": {
	        "name": "If-Match", "in": "header", "required": true,
	        "description": "Revision constraint", "schema": {"type": "string"}
	      }
	    },
	    "schemas": {
	      "Item": {
	        "type": "object", "required": ["id"], "properties": {
	          "id": {"type": "integer", "description": "Item ID"},
	          "signed": {"type": "boolean", "readOnly": true},
	          "secret": {"type": "string", "writeOnly": true},
	          "children": {"type": "array", "items": {"$ref": "#/components/schemas/Item"}}
	        }
	      }
	    }
	  },
	  "paths": {
	    "/api/v5/items/{id}": {
	      "patch": {
	        "parameters": [
	          {"$ref": "#/components/parameters/Conditional"},
	          {"name": "pick", "in": "query", "style": "form", "explode": false,
	           "schema": {"type": "array", "items": {"type": "integer"}}}
	        ],
	        "requestBody": {"content": {
	          "application/json": {"schema": {"$ref": "#/components/schemas/Item"}}
	        }},
	        "responses": {"200": {
	          "description": "Complete",
	          "headers": {"ETag": {"schema": {"type": "string"}}},
	          "content": {"application/json": {
	            "schema": {"$ref": "#/components/schemas/Item"}
	          }}
	        }}
	      }
	    }
	  }
	}`
	generated, count, _, err := generate([]byte(source))
	if err != nil || count != 1 {
		t.Fatalf("generated %d operations, err=%v", count, err)
	}
	var result catalog.Catalog
	if err := json.Unmarshal(generated, &result); err != nil {
		t.Fatal(err)
	}
	op := result.Commands[0]
	if op.HeaderParams[0].Name != "If-Match" || op.HeaderParams[0].Description != "Revision constraint" ||
		!slices.Equal(op.RequiredFlags, []string{"if-match"}) ||
		op.QueryParams[0].Type != "array[integer]" || op.QueryParams[0].Explode {
		t.Fatalf("incorrect header or query flags: %+v", op)
	}
	req, response, ok := strings.Cut(op.Long, "## Response 200 (application/json)")
	if !ok || !strings.Contains(req, "## Request Schema (application/json)") ||
		!strings.Contains(req, "id*: (integer) Item ID") || !strings.Contains(req, "secret: (string)") ||
		strings.Contains(req, "signed:") || !strings.Contains(req, "<recursive ref>") ||
		!strings.Contains(response, "signed: (boolean)") || strings.Contains(response, "secret:") ||
		!strings.Contains(response, "Headers: ETag") {
		t.Fatalf("incorrect request or response help:\n%s", op.Long)
	}

	unresolved := strings.Replace(source, "#/components/schemas/Item", "#/components/schemas/Missing", 1)
	if _, _, _, err := generate([]byte(unresolved)); err == nil || !strings.Contains(err.Error(), "unresolved OpenAPI reference") {
		t.Fatalf("unexpected missing reference error: %v", err)
	}
}
