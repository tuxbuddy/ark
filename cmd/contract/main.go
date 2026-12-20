// Generate embedded OpenAPI and the route list consumed by Hertz.
package main

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type route struct {
	Method    string `json:"method"`
	Path      string `json:"path"`
	Operation string `json:"operationId"`
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func encoded(v any) []byte {
	b, e := json.MarshalIndent(v, "", "  ")
	check(e)
	return append(b, '\n')
}
func main() {
	raw, e := os.ReadFile("idl/openapi.yaml")
	check(e)
	for file, data := range generate(raw) {
		check(os.WriteFile("docs/"+file, data, 0644))
	}
}

func generate(raw []byte) map[string][]byte {
	var spec map[string]any
	check(yaml.Unmarshal(raw, &spec))
	var routes []route
	param := regexp.MustCompile(`\{(\w+)\}`)
	for path, entry := range spec["paths"].(map[string]any) {
		for method, op := range entry.(map[string]any) {
			if method == "parameters" {
				continue
			}
			routes = append(routes, route{strings.ToUpper(method), param.ReplaceAllString(path, ":$1"), op.(map[string]any)["operationId"].(string)})
		}
	}
	slices.SortFunc(routes, func(a, b route) int { return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method) })
	return map[string][]byte{"routes.json": encoded(routes), "openapi.json": encoded(spec)}
}
