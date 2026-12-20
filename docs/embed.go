package docs

import _ "embed"

//go:generate sh -c "cd .. && go run ./cmd/contract"
//go:embed openapi.json
var OpenAPI []byte

//go:embed routes.json
var Routes []byte
