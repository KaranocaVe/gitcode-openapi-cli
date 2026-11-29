package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/karanocave/gitcode-openapi-cli/internal/catalog"
)

const maxSpecSize = 8 << 20

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "cataloggen:", err)
		os.Exit(1)
	}
}

func run() error {
	input := flag.String("input", "", "read an OpenAPI JSON file instead of fetching the official document")
	output := flag.String("output", "internal/catalog/catalog.json", "generated command catalog")
	check := flag.Bool("check", false, "report a difference without writing")
	flag.Parse()

	data, err := readSpec(*input)
	if err != nil {
		return err
	}
	generated, count, digest, err := generate(data)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%d operations, normalized OpenAPI SHA-256 %s\n", count, digest)

	if *check {
		existing, err := os.ReadFile(*output)
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, generated) {
			return fmt.Errorf("%s differs from the generated catalog", *output)
		}
		return nil
	}
	return writeCatalog(*output, generated)
}

func readSpec(input string) ([]byte, error) {
	var body io.ReadCloser
	if input != "" {
		file, err := os.Open(input)
		if err != nil {
			return nil, err
		}
		body = file
	} else {
		client := http.Client{
			Timeout: 45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, err := client.Get(catalog.SourceURL)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("official OpenAPI returned HTTP %d", resp.StatusCode)
		}
		body = resp.Body
	}
	defer body.Close()

	data, err := io.ReadAll(io.LimitReader(body, maxSpecSize+1))
	if len(data) > maxSpecSize {
		return nil, errors.New("OpenAPI document exceeds 8 MiB")
	}
	return data, err
}

func writeCatalog(output string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(output), ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	if err := file.Chmod(0o644); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), output)
}
