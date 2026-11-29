package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/danielgtaylor/shorthand/v2"
	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

type bodyOptions struct {
	input, contentType string
	forms, files       []string
}

func (s bodyOptions) requestBody(stdin io.Reader, args []string, operation *catalog.Operation, headerType string) (io.ReadCloser, string, error) {
	media := s.contentType
	if media == "" {
		media = headerType
	}
	if media == "" && operation != nil {
		media = operation.BodyMediaType
	}

	form := len(s.forms)+len(s.files) > 0
	if (form && (s.input != "" || len(args) > 0)) || (s.input != "" && len(args) > 0) {
		return nil, "", errors.New("provide a single body using --input, positional body data, or form fields")
	}
	if form {
		if media == "" {
			media = "application/x-www-form-urlencoded"
			if len(s.files) > 0 {
				media = "multipart/form-data"
			}
		}
		return s.formBody(media)
	}
	if s.input == "" && len(args) == 0 {
		if operation != nil && operation.BodyRequired {
			return nil, "", errors.New("this endpoint requires a request body")
		}
		return nil, "", nil
	}
	if media == "" {
		media = "application/json"
	}
	if s.input == "-" {
		return io.NopCloser(stdin), media, nil
	}
	if s.input != "" {
		file, err := os.Open(s.input)
		return file, media, err
	}
	if len(args) == 1 && json.Valid([]byte(args[0])) {
		return io.NopCloser(strings.NewReader(args[0])), media, nil
	}
	if !strings.Contains(media, "json") {
		return nil, "", fmt.Errorf("use --input or --form to construct a %s request", media)
	}
	data, _, err := shorthand.GetInput(args, shorthand.ParseOptions{EnableObjectDetection: true})
	if err != nil {
		return nil, "", fmt.Errorf("invalid request body: %w", err)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, "", err
	}
	return io.NopCloser(bytes.NewReader(encoded)), media, nil
}

type formValue struct {
	name, value string
}

func parseFields(fields []string) ([]formValue, error) {
	result := make([]formValue, 0, len(fields))
	for _, field := range fields {
		name, value, ok := strings.Cut(field, "=")
		if !ok || name == "" || strings.ContainsAny(name, "\r\n") {
			return nil, errors.New("form fields and files require NAME=VALUE")
		}
		result = append(result, formValue{name, value})
	}
	return result, nil
}

func (s bodyOptions) formBody(media string) (io.ReadCloser, string, error) {
	mediaType, _, err := mime.ParseMediaType(media)
	if err != nil {
		return nil, "", err
	}
	fields, err := parseFields(s.forms)
	if err != nil {
		return nil, "", err
	}
	switch mediaType {
	case "application/x-www-form-urlencoded":
		if len(s.files) > 0 {
			return nil, "", errors.New("--file requires multipart/form-data")
		}
		values := url.Values{}
		for _, field := range fields {
			values.Add(field.name, field.value)
		}
		return io.NopCloser(strings.NewReader(values.Encode())), mediaType, nil
	case "multipart/form-data":
		files, err := parseFields(s.files)
		if err != nil {
			return nil, "", err
		}
		for _, entry := range files {
			info, err := os.Stat(entry.value)
			if err != nil {
				return nil, "", err
			}
			if !info.Mode().IsRegular() || strings.ContainsAny(filepath.Base(entry.value), "\r\n") {
				return nil, "", fmt.Errorf("invalid upload file %q", entry.value)
			}
		}
		reader, writer := io.Pipe()
		encoder := multipart.NewWriter(writer)
		go func() {
			err := writeParts(encoder, fields, files)
			if err == nil {
				err = encoder.Close()
			}
			writer.CloseWithError(err)
		}()
		return reader, encoder.FormDataContentType(), nil
	default:
		return nil, "", fmt.Errorf("--form and --file cannot be used with %s", mediaType)
	}
}

func writeParts(writer *multipart.Writer, fields, files []formValue) error {
	for _, field := range fields {
		if err := writer.WriteField(field.name, field.value); err != nil {
			return err
		}
	}
	for _, entry := range files {
		part, err := writer.CreateFormFile(entry.name, filepath.Base(entry.value))
		if err != nil {
			return err
		}
		file, err := os.Open(entry.value)
		if err != nil {
			return err
		}
		_, err = io.Copy(part, file)
		file.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
