package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

func loadCatalog(t *testing.T) catalog.Catalog {
	t.Helper()
	spec, err := catalog.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func invoke(t *testing.T, origin string, env map[string]string, input string, args ...string) (string, error) {
	t.Helper()
	base, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	root := newCommand(loadCatalog(t), "test", base, func(name string) string { return env[name] })
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetIn(strings.NewReader(input))
	root.SetArgs(args)
	err = root.Execute()
	return output.String(), err
}

func TestEveryEmbeddedOperationHasACommand(t *testing.T) {
	spec := loadCatalog(t)
	cmd := New(spec, "test")
	names := map[string]bool{}
	for _, op := range spec.Commands {
		key := op.Version + " " + op.Name
		if names[key] {
			t.Errorf("duplicate operation: %s", key)
		}
		names[key] = true
		opCmd, remaining, err := cmd.Find([]string{op.Version, op.Name})
		if err != nil || len(remaining) != 0 || opCmd.Name() != op.Name || !opCmd.Runnable() {
			t.Errorf("operation %s is unreachable: remaining=%v err=%v", key, remaining, err)
		}
		if opCmd.Flags().Lookup("access-token") != nil {
			t.Errorf("operation %s exposes a token query flag", key)
		}
	}
	if len(names) == 0 {
		t.Fatal("the embedded catalog is empty")
	}
}

func TestVersionedGetAndScopedAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v8/repos/cann/ops-nn/actions/runs" ||
			r.URL.RawQuery != "branch=feature%2Fone&per_page=1" ||
			r.Header.Get("Authorization") != "Bearer named-token" {
			t.Errorf("unexpected request %s headers=%v", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		io.WriteString(w, `{"id":9007199254740993}`)
	}))
	defer server.Close()
	out, err := invoke(t, server.URL, map[string]string{
		"GITCODE_TOKEN": "wrong", "GITCODE_TOKEN_WORK_PROJ": "named-token",
	}, "", "--account", "work-proj", "v8", "get-repos-actions-runs", "cann", "ops-nn",
		"--per-page", "1", "--branch", "feature/one", "--json")
	if err != nil || out != "{\n  \"id\": 9007199254740993\n}\n" {
		t.Fatalf("output=%q error=%v", out, err)
	}
}

func TestPathEscapingAndRawBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v5/repos/cann/tools/contents/a%2Fb%25%20c%3F%23" {
			t.Errorf("escaped path = %q", r.URL.EscapedPath())
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, " { \"content\": true } ")
	}))
	defer server.Close()

	out, err := invoke(t, server.URL, nil, "", "v5", "get-repos-contents-by-path", "cann", "tools", "a/b% c?#", "--raw")
	if err != nil || out != " { \"content\": true } " {
		t.Fatalf("output=%q error=%v", out, err)
	}
}

func TestJSONAndMultipartRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v5/repos/cann/tools/pulls":
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["title"] != "Hello" ||
				r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("invalid JSON body: %v, %v", payload, err)
			}
		case "/api/v5/audio/classification":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			f, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			content, err := io.ReadAll(f)
			if err != nil || string(content) != "test audio" || header.Filename != "sample.wav" ||
				r.FormValue("extra") != "some value" || r.URL.Query().Get("model") != "test-model" {
				t.Errorf("unexpected multipart payload: %q %s %v", content, header.Filename, err)
			}
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	_, err := invoke(t, server.URL, nil, `{"title":"Hello"}`, "v5", "post-repos-pulls", "cann", "tools", "--input", "-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample.wav")
	if err := os.WriteFile(path, []byte("test audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = invoke(t, server.URL, nil, "", "v5", "post-audio-classification",
		"--model", "test-model", "--file", "file="+path, "--form", "extra=some value")
	if err != nil {
		t.Fatal(err)
	}
}

func TestRawApiRedirectAndQueryRestrictions(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Private-Test") != "" {
			t.Errorf("cross-origin redirect forwarded credentials: %v", r.Header)
		}
		io.WriteString(w, "archive")
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer default-token" || r.Header.Get("X-Private-Test") != "private" {
			t.Errorf("original request missing credentials: %v", r.Header)
		}
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer server.Close()

	env := map[string]string{"GC_TOKEN": "default-token"}
	out, err := invoke(t, server.URL, env, "", "api", "get", "/api/v8/archive", "-H", "X-Private-Test: private")
	if err != nil || out != "archive" {
		t.Fatalf("output=%q error=%v", out, err)
	}
	for _, invalid := range []string{"https://example.test/api/v5/user", "/api/v5/../user", "/api/v5/user?access_token=value"} {
		_, err := invoke(t, server.URL, env, "", "api", "get", invalid)
		if err == nil {
			t.Errorf("accepted invalid API path %q", invalid)
		}
	}
}

func TestHTTPFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"message":"unauthorized"}`)
	}))
	defer server.Close()
	out, err := invoke(t, server.URL, nil, "", "v5", "get-user", "--json")
	if err == nil || !strings.Contains(err.Error(), "401 Unauthorized") || !strings.Contains(out, "unauthorized") {
		t.Fatalf("output=%q error=%v", out, err)
	}
}
