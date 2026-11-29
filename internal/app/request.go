package app

import (
	"bytes"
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
	"github.com/spf13/cobra"
)

const maxJSONSize = 32 << 20

var (
	versionedPath = regexp.MustCompile(`^/api/v[0-9]+(?:/|$)`)
	accountName   = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

func (s settings) request(cmd *cobra.Command, method, path string, query url.Values, headers http.Header, args []string, op *catalog.Operation, bodyOptions bodyOptions) error {
	if s.raw && s.json {
		return errors.New("--json and --raw are mutually exclusive")
	}
	if s.timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	target, err := requestURL(s.origin, path, query)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"GET", "HEAD", "OPTIONS", "POST", "PATCH", "PUT", "DELETE", "TRACE"}, method) {
		return fmt.Errorf("unsupported HTTP method %q", method)
	}
	if headers == nil {
		headers = http.Header{}
	}
	for _, h := range s.headers {
		key, value, ok := strings.Cut(h, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.EqualFold(key, "Host") {
			return errors.New("--header requires a valid Name: Value pair")
		}
		headers.Set(key, strings.TrimSpace(value))
	}
	if headers.Get("Authorization") == "" {
		token, err := s.token()
		if err != nil {
			return err
		}
		if token != "" {
			headers.Set("Authorization", "Bearer "+token)
		}
	}
	if headers.Get("User-Agent") == "" {
		headers.Set("User-Agent", "gitcode-openapi-cli")
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "application/json, */*")
	}

	body, mediaType, err := bodyOptions.requestBody(cmd.InOrStdin(), args, op, headers.Get("Content-Type"))
	if err != nil {
		return err
	}
	if body != nil {
		defer body.Close()
		if mediaType != "" {
			headers.Set("Content-Type", mediaType)
		}
	}
	req, err := http.NewRequestWithContext(cmd.Context(), method, target.String(), body)
	if err != nil {
		return err
	}
	req.Header = headers
	client := http.Client{
		Timeout: s.timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			initial := via[0]
			if s.noFollow || len(via) >= 10 ||
				(initial.Method != http.MethodGet && initial.Method != http.MethodHead) ||
				req.URL.User != nil || (initial.URL.Scheme == "https" && req.URL.Scheme != "https") {
				return http.ErrUseLastResponse
			}
			// Go can copy headers from the first request on every redirect.
			// Strip credentials when the redirect chain crosses origins.
			crossOrigin := req.URL.Scheme != initial.URL.Scheme || !strings.EqualFold(req.URL.Host, initial.URL.Host)
			for _, prev := range via[1:] {
				crossOrigin = crossOrigin || prev.URL.Scheme != initial.URL.Scheme || !strings.EqualFold(prev.URL.Host, initial.URL.Host)
			}
			if crossOrigin {
				for key := range req.Header {
					if key != "User-Agent" && key != "Accept" {
						req.Header.Del(key)
					}
				}
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		// Do not print the URL embedded in url.Error: it may contain
		// caller-supplied query values or a signed asset URL.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("%s request failed: %w", method, err)
	}
	defer resp.Body.Close()

	if err := s.writeResponse(cmd.OutOrStdout(), resp); err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	return nil
}

func requestURL(origin *url.URL, path string, query url.Values) (*url.URL, error) {
	target, err := url.ParseRequestURI(path)
	if err != nil || target.IsAbs() || target.Host != "" || !versionedPath.MatchString(target.EscapedPath()) {
		return nil, errors.New("endpoint must be a relative API path beginning with /api/vN/")
	}
	for _, segment := range strings.Split(target.EscapedPath(), "/") {
		decoded, _ := url.PathUnescape(segment)
		if decoded == "." || decoded == ".." {
			return nil, errors.New("API paths cannot contain dot segments")
		}
	}
	values, err := url.ParseQuery(target.RawQuery)
	if err != nil {
		return nil, errors.New("invalid API query string")
	}
	for key, entries := range query {
		values[key] = append(values[key], entries...)
	}
	for key := range values {
		if strings.EqualFold(key, "access_token") {
			return nil, errors.New("set a GitCode token in the environment or send an Authorization header")
		}
	}
	target.Scheme, target.Host = origin.Scheme, origin.Host
	target.RawQuery = values.Encode()
	return target, nil
}

func (s settings) token() (string, error) {
	account := s.account
	if account == "" {
		account = strings.TrimSpace(s.getenv("GITCODE_ACCOUNT"))
	}
	keys := []string{"GITCODE_TOKEN", "GC_TOKEN"}
	if account != "" {
		if !accountName.MatchString(account) {
			return "", errors.New("account must contain only letters, numbers, underscores or hyphens")
		}
		suffix := strings.ReplaceAll(strings.ToUpper(account), "-", "_")
		keys = []string{"GITCODE_TOKEN_" + suffix, "GC_TOKEN_" + suffix}
	}
	for _, key := range keys {
		if value := strings.TrimSpace(s.getenv(key)); value != "" {
			return value, nil
		}
	}
	if account != "" {
		return "", fmt.Errorf("no token configured in %s or %s", keys[0], keys[1])
	}
	return "", nil
}

func (s settings) writeResponse(out io.Writer, resp *http.Response) error {
	if s.include {
		if _, err := fmt.Fprintf(out, "%s %s\r\n", resp.Proto, resp.Status); err != nil {
			return err
		}
		if err := resp.Header.Write(out); err != nil {
			return err
		}
		if _, err := fmt.Fprint(out, "\r\n"); err != nil {
			return err
		}
	}
	contentType, _, _ := strings.Cut(strings.ToLower(resp.Header.Get("Content-Type")), ";")
	jsonContent := contentType == "application/json" || strings.HasSuffix(contentType, "+json")
	if s.raw || (!s.json && !jsonContent) {
		_, err := io.Copy(out, resp.Body)
		return err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONSize+1))
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	if len(data) > maxJSONSize {
		return errors.New("JSON response exceeds 32 MiB, use --raw to stream it")
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, bytes.TrimSpace(data), "", "  "); err != nil {
		if s.json {
			return fmt.Errorf("response is not valid JSON (HTTP %d): %w", resp.StatusCode, err)
		}
		_, err = out.Write(data)
		return err
	}
	formatted.WriteByte('\n')
	_, err = out.Write(formatted.Bytes())
	return err
}
