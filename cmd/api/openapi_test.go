package main

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/config"
)

const openAPIPath = "../../docs/api/openapi.yaml"

// publicRole marks operations that need no API key.
const publicRole = "public"

// specOperations maps "METHOD /path" of every operation in the OpenAPI
// document to the role it requires: its x-required-role, or publicRole for
// "security: []". A line scan is enough for the document's fixed layout
// (paths at two spaces, methods at four, their fields at six) and avoids a
// YAML dependency.
func specOperations(t *testing.T) map[string]string {
	t.Helper()

	file, err := os.Open(openAPIPath)
	if err != nil {
		t.Fatalf("open OpenAPI document: %v", err)
	}
	defer file.Close()

	pathLine := regexp.MustCompile(`^  (/\S*):$`)
	methodLine := regexp.MustCompile(`^    (get|put|post|delete|patch|head|options):$`)
	roleLine := regexp.MustCompile(`^      x-required-role: (\w+)$`)

	operations := map[string]string{}
	inPaths, currentPath, currentOperation := false, "", ""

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
			currentOperation = method + " " + currentPath
			operations[currentOperation] = ""
		case roleLine.MatchString(line):
			operations[currentOperation] = roleLine.FindStringSubmatch(line)[1]
		case line == "      security: []":
			operations[currentOperation] = publicRole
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

// routerPatterns maps the patterns registered in newRouter to their role
// (publicRole for mux.HandleFunc), read from this package's source:
// http.ServeMux cannot list its patterns.
func routerPatterns(t *testing.T) map[string]string {
	t.Helper()

	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}

	open := regexp.MustCompile(`mux\.HandleFunc\(\s*"([A-Z]+ /[^"]*)"`)
	protected := regexp.MustCompile(`route\(\s*"([A-Z]+ /[^"]*)",\s*(\w+),`)

	patterns := map[string]string{}
	for _, match := range open.FindAllStringSubmatch(string(source), -1) {
		patterns[match[1]] = publicRole
	}
	for _, match := range protected.FindAllStringSubmatch(string(source), -1) {
		patterns[match[1]] = match[2]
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
	mux, ok := newRouter(nil, nil, config.Notify{}, nil, nil).(*http.ServeMux)
	if !ok {
		t.Fatal("newRouter does not return a *http.ServeMux")
	}

	for operation := range specOperations(t) {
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

	for pattern, role := range routerPatterns(t) {
		documentedRole, ok := documented[pattern]
		switch {
		case !ok:
			t.Errorf("route %q is missing from %s", pattern, openAPIPath)
		case documentedRole != role:
			t.Errorf("route %q requires %q, but %s documents %q (x-required-role or security: [])",
				pattern, role, openAPIPath, documentedRole)
		}
	}
}
