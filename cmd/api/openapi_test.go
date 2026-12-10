package main

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const openAPIPath = "../../docs/api/openapi.yaml"

// specOperations returns "METHOD /path" for every operation in the OpenAPI
// document. A line scan is enough for the document's fixed layout (paths at
// two spaces, methods at four) and avoids a YAML dependency.
func specOperations(t *testing.T) []string {
	t.Helper()

	file, err := os.Open(openAPIPath)
	if err != nil {
		t.Fatalf("open OpenAPI document: %v", err)
	}
	defer file.Close()

	pathLine := regexp.MustCompile(`^  (/\S*):$`)
	methodLine := regexp.MustCompile(`^    (get|put|post|delete|patch|head|options):$`)

	var operations []string
	inPaths, currentPath := false, ""

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false // next top-level key
		case !inPaths:
		case pathLine.MatchString(line):
			currentPath = pathLine.FindStringSubmatch(line)[1]
		case methodLine.MatchString(line):
			method := strings.ToUpper(methodLine.FindStringSubmatch(line)[1])
			operations = append(operations, method+" "+currentPath)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read OpenAPI document: %v", err)
	}

	if len(operations) == 0 {
		t.Fatal("no operations found in the OpenAPI document")
	}
	return operations
}

// routerPatterns returns the patterns registered in newRouter, read from
// this package's source: http.ServeMux cannot list its patterns.
func routerPatterns(t *testing.T) []string {
	t.Helper()

	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}

	registration := regexp.MustCompile(`mux\.HandleFunc\(\s*"([A-Z]+ /[^"]*)"`)

	var patterns []string
	for _, match := range registration.FindAllStringSubmatch(string(source), -1) {
		patterns = append(patterns, match[1])
	}
	if len(patterns) == 0 {
		t.Fatal("no routes found in main.go")
	}
	return patterns
}

// Every documented operation must reach the route of the same pattern.
// ServeMux.Handler matches without calling the handler, so no database is
// needed.
func TestOpenAPIOperationsAreRouted(t *testing.T) {
	mux, ok := newRouter(nil).(*http.ServeMux)
	if !ok {
		t.Fatal("newRouter does not return a *http.ServeMux")
	}

	for _, operation := range specOperations(t) {
		method, path, _ := strings.Cut(operation, " ")
		concrete := strings.ReplaceAll(path, "{id}", "00000000-0000-0000-0000-000000000000")

		_, pattern := mux.Handler(httptest.NewRequest(method, concrete, nil))
		if pattern != operation {
			t.Errorf("%s: routed to %q, want the pattern %q", operation, pattern, operation)
		}
	}
}

// Every route must be documented.
func TestRoutesAreDocumented(t *testing.T) {
	documented := specOperations(t)

	for _, pattern := range routerPatterns(t) {
		if !slices.Contains(documented, pattern) {
			t.Errorf("route %q is missing from %s", pattern, openAPIPath)
		}
	}
}
