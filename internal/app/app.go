// Package app exposes the commands generated from the GitCode API catalog.
package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type settings struct {
	origin                       *url.URL
	account                      string
	headers                      []string
	raw, json, include, noFollow bool
	timeout                      time.Duration
	getenv                       func(string) string
}

func New(spec catalog.Catalog, version string) *cobra.Command {
	origin, _ := url.Parse(catalog.APIOrigin)
	return newCommand(spec, version, origin, os.Getenv)
}

func newCommand(spec catalog.Catalog, version string, origin *url.URL, getenv func(string) string) *cobra.Command {
	opts := settings{origin: origin, getenv: getenv}
	root := &cobra.Command{
		Use:           "gitcode-openapi-cli",
		Short:         "GitCode REST API commands generated from the official OpenAPI specification",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	flags := root.PersistentFlags()
	flags.StringVar(&opts.account, "account", "", "select a named token from GITCODE_TOKEN_<ACCOUNT>")
	flags.StringArrayVarP(&opts.headers, "header", "H", nil, "HTTP header in Name: Value form (repeatable)")
	flags.BoolVar(&opts.raw, "raw", false, "stream the response body without formatting")
	flags.BoolVar(&opts.json, "json", false, "require a JSON response body and format it")
	flags.BoolVarP(&opts.include, "include", "i", false, "include HTTP status and response headers")
	flags.BoolVar(&opts.noFollow, "no-follow", false, "return redirects without following them")
	flags.DurationVar(&opts.timeout, "timeout", 60*time.Second, "HTTP request timeout")

	var rawBody bodyOptions
	raw := &cobra.Command{
		Use:   "api METHOD /api/vN/PATH [BODY...]",
		Short: "Call an API path directly",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.request(cmd, strings.ToUpper(args[0]), args[1], nil, nil, args[2:], nil, rawBody)
		},
	}
	addBodyFlags(raw.Flags(), &rawBody)
	root.AddCommand(raw)
	var versions []string
	groups := make(map[string]*cobra.Command)
	for _, op := range spec.Commands {
		group := groups[op.Version]
		if group == nil {
			group = &cobra.Command{Use: op.Version, Short: "GitCode API " + op.Version}
			groups[op.Version] = group
			versions = append(versions, op.Version)
			root.AddCommand(group)
		}
		group.AddCommand(operationCommand(&opts, op))
	}
	root.AddCommand(&cobra.Command{
		Use:   "spec",
		Short: "Show the embedded specification's source and digest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Source   string   `json:"source"`
				SHA256   string   `json:"sha256"`
				Versions []string `json:"versions"`
				Count    int      `json:"operations"`
			}{spec.Source, spec.Digest, versions, len(spec.Commands)})
		},
	})
	return root
}

func addBodyFlags(flags *pflag.FlagSet, opts *bodyOptions) {
	flags.StringVar(&opts.input, "input", "", "request body from a file, or - to read stdin")
	flags.StringVar(&opts.contentType, "content-type", "", "override the request body's media type")
	flags.StringArrayVarP(&opts.forms, "form", "F", nil, "form field in NAME=VALUE form (repeatable)")
	flags.StringArrayVar(&opts.files, "file", nil, "multipart file in NAME=PATH form (repeatable)")
}

type binding struct {
	param  catalog.Param
	values func() []string
}

func operationCommand(opts *settings, op catalog.Operation) *cobra.Command {
	var usage strings.Builder
	usage.WriteString(op.Name)
	for _, p := range op.PathParams {
		fmt.Fprintf(&usage, " <%s>", p.Option)
	}
	useArgs := cobra.ExactArgs(len(op.PathParams))
	if len(op.MediaTypes) > 0 {
		usage.WriteString(" [BODY...]")
		useArgs = cobra.MinimumNArgs(len(op.PathParams))
	}
	cmd := &cobra.Command{
		Use:   usage.String(),
		Short: op.Short,
		Long:  op.Method + " " + op.Path + "\n\n" + op.Long,
		Args:  useArgs,
		// Preserve access to operations marked deprecated in upstream help.
	}
	if op.Short == "" {
		cmd.Short = op.Method + " " + op.Path
	}
	if op.Deprecated {
		cmd.Long = "Deprecated upstream.\n\n" + cmd.Long
	}
	var body bodyOptions
	if len(op.MediaTypes) > 0 {
		addBodyFlags(cmd.Flags(), &body)
	}
	queryFlags := addParamFlags(cmd.Flags(), op.QueryParams)
	headerFlags := addParamFlags(cmd.Flags(), op.HeaderParams)
	for _, name := range op.RequiredFlags {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		path := op.Path
		// Replace against the original template without reinterpreting user input.
		for i, p := range op.PathParams {
			if args[i] == "" {
				return fmt.Errorf("path argument %s is empty", p.Option)
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(args[i]))
		}
		query := url.Values{}
		headers := http.Header{}
		collectFlags(cmd.Flags(), queryFlags, query.Add)
		collectFlags(cmd.Flags(), headerFlags, headers.Add)

		return opts.request(cmd, op.Method, path, query, headers, args[len(op.PathParams):], &op, body)
	}
	return cmd
}

func addParamFlags(flags *pflag.FlagSet, params []catalog.Param) []binding {
	result := make([]binding, 0, len(params))
	for _, p := range params {
		name, description := p.Option, p.Description
		var values func() []string
		switch p.Type {
		case "boolean":
			values = scalarFlag(flags.Bool(name, false, description))
		case "integer":
			values = scalarFlag(flags.Int64(name, 0, description))
		case "number":
			values = scalarFlag(flags.Float64(name, 0, description))
		case "array[string]":
			values = arrayFlag(flags.StringSlice(name, nil, description), p.Explode)
		case "array[boolean]":
			values = arrayFlag(flags.BoolSlice(name, nil, description), p.Explode)
		case "array[integer]":
			values = arrayFlag(flags.Int64Slice(name, nil, description), p.Explode)
		case "array[number]":
			values = arrayFlag(flags.Float64Slice(name, nil, description), p.Explode)
		default:
			values = scalarFlag(flags.String(name, "", description))
		}
		result = append(result, binding{p, values})
	}
	return result
}

func scalarFlag[T any](value *T) func() []string {
	return func() []string {
		return []string{fmt.Sprint(*value)}
	}
}

func arrayFlag[T any](values *[]T, explode bool) func() []string {
	return func() []string {
		result := make([]string, 0, len(*values))
		for _, value := range *values {
			result = append(result, fmt.Sprint(value))
		}
		if !explode && len(result) > 0 {
			return []string{strings.Join(result, ",")}
		}
		return result
	}
}

func collectFlags(flags *pflag.FlagSet, parameters []binding, add func(string, string)) {
	for _, binding := range parameters {
		if !flags.Changed(binding.param.Option) {
			continue
		}
		for _, value := range binding.values() {
			add(binding.param.Name, value)
		}
	}
}
